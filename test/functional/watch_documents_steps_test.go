package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Steps for the watch document source: a fake forge that answers the calls a
// watch pass makes (the login, an empty review search, the default branch's
// tip with an ETag, and the GraphQL directory listing and document read)
// from the local git server's bare repositories, so a scenario commits a
// document change with git and the next `niwa watch --once` sees it.

// docForgeServer is the fake forge. It reads repositories straight from the
// local git server's root: owner/repo is <root>/owner/repo.git.
type docForgeServer struct {
	srv  *httptest.Server
	root string

	mu       sync.Mutex
	graphql  int // GraphQL requests (listings and reads)
	headReqs int // default-branch tip requests
}

var (
	docForgesMu sync.Mutex
	docForges   = map[*testState]*docForgeServer{}
)

func registerWatchDocumentSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a fake document forge serves the local git server$`, aFakeDocumentForgeServesTheLocalGitServer)
	ctx.Step(`^the repo "([^"]*)" has the file "([^"]*)" with:$`, theRepoHasTheFileWith)
	ctx.Step(`^the document state records "([^"]*)" as "([^"]*)"$`, theDocumentStateRecordsAs)
	ctx.Step(`^the workspace has no document state$`, theWorkspaceHasNoDocumentState)
	ctx.Step(`^(\d+) document sessions? (?:was|were) staged$`, documentSessionsWereStaged)
	ctx.Step(`^the fake document forge received no document requests$`, theFakeDocumentForgeReceivedNoDocumentRequests)
	ctx.Step(`^stand-ins for the OS sandbox and a koto in the document session range are on PATH$`, standInsForTheSandboxAndKotoAreOnPath)
	ctx.Step(`^a live staged review session for "([^"]*)" holds a place$`, aLiveStagedReviewSessionHoldsAPlace)
	ctx.Step(`^the staged review session for "([^"]*)" has ended$`, theStagedReviewSessionHasEnded)
	ctx.Step(`^a staged document session "([^"]*)" in the workspace waits on its question under a stub koto$`, aStagedDocumentSessionInTheWorkspaceWaits)
	ctx.Step(`^the discarded draft "([^"]*)" in the workspace has no record, instance or live store, and its decided store remains$`, theDiscardedDraftIsCleanedUp)
	ctx.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		s := getState(ctx)
		docForgesMu.Lock()
		f := docForges[s]
		delete(docForges, s)
		docForgesMu.Unlock()
		if f != nil {
			f.srv.Close()
		}
		return ctx, err
	})
}

func aFakeDocumentForgeServesTheLocalGitServer(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil || s.gitServer == nil {
		return ctx, fmt.Errorf("a local git server must be set up first")
	}
	f := &docForgeServer{root: s.gitServer.root}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	docForgesMu.Lock()
	docForges[s] = f
	docForgesMu.Unlock()
	s.envOverrides["NIWA_GITHUB_API_URL"] = f.srv.URL
	s.envOverrides["GH_TOKEN"] = "gho_fakedocforge"
	return ctx, nil
}

func (f *docForgeServer) bareRepo(owner, repo string) string {
	return filepath.Join(f.root, owner, repo+".git")
}

func (f *docForgeServer) handle(w http.ResponseWriter, r *http.Request) {
	if f.serveReview(w, r) {
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/user":
		_, _ = w.Write([]byte(`{"login":"dev"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
		_, _ = w.Write([]byte(`{"total_count":0,"items":[]}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/"):
		f.handleHead(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/graphql":
		f.handleGraphQL(w, r)
	default:
		http.Error(w, "fake document forge: unhandled "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

// handleHead answers GET /repos/{owner}/{repo}/commits/HEAD with the bare
// repository's tip and an ETag, and 304 when If-None-Match matches it.
func (f *docForgeServer) handleHead(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/repos/"), "/")
	if len(parts) != 4 || parts[2] != "commits" || parts[3] != "HEAD" {
		http.Error(w, "fake document forge: unhandled "+r.URL.Path, http.StatusNotFound)
		return
	}
	f.mu.Lock()
	f.headReqs++
	f.mu.Unlock()
	out, err := fixtureGitBare(f.bareRepo(parts[0], parts[1]), "rev-parse", "HEAD")
	if err != nil {
		http.Error(w, "no such repository", http.StatusNotFound)
		return
	}
	tip := strings.TrimSpace(string(out))
	etag := `"` + tip + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write([]byte(tip))
}

// handleGraphQL answers the two queries the document source sends: a read
// (an "expr" variable naming commit:path) and a listing (one commit:dir
// variable per directory alias).
func (f *docForgeServer) handleGraphQL(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.graphql++
	f.mu.Unlock()
	var req struct {
		Variables map[string]string `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	bare := f.bareRepo(req.Variables["owner"], req.Variables["name"])
	repository := map[string]any{}
	if expr, ok := req.Variables["expr"]; ok {
		out, err := fixtureGitBare(bare, "cat-file", "-p", expr)
		if err != nil {
			repository["object"] = nil
		} else {
			repository["object"] = map[string]any{"text": string(out), "byteSize": len(out), "isBinary": false}
		}
	} else {
		for alias, spec := range req.Variables {
			if alias == "owner" || alias == "name" {
				continue
			}
			out, err := fixtureGitBare(bare, "ls-tree", spec)
			if err != nil {
				repository[alias] = nil
				continue
			}
			var entries []map[string]string
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				meta, name, ok := strings.Cut(line, "\t")
				if !ok {
					continue
				}
				fields := strings.Fields(meta)
				if len(fields) != 3 {
					continue
				}
				entries = append(entries, map[string]string{"name": name, "type": fields[1], "oid": fields[2]})
			}
			repository[alias] = map[string]any{"entries": entries}
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": repository}})
}

// theRepoHasTheFileWith commits one file to the named bare repository on the
// local git server, creating the repository on first use.
func theRepoHasTheFileWith(ctx context.Context, name, path string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil || s.gitServer == nil {
		return ctx, fmt.Errorf("a local git server must be set up first")
	}
	bare := filepath.Join(s.gitServer.root, name+".git")
	if _, err := os.Stat(bare); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
			return ctx, err
		}
		url, err := s.gitServer.createRepoWithSpec(name, map[string]string{path: body.Content}, nil)
		if err != nil {
			return ctx, err
		}
		s.repoURLs[name] = url
		return ctx, nil
	}
	workDir, err := os.MkdirTemp(s.gitServer.root, "clone-*")
	if err != nil {
		return ctx, err
	}
	defer os.RemoveAll(workDir)
	if out, err := fixtureGit(s.gitServer.root, "clone", "file://"+bare, workDir); err != nil {
		return ctx, fmt.Errorf("git clone: %w\n%s", err, out)
	}
	target := filepath.Join(workDir, path)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(target, []byte(body.Content), 0o644); err != nil {
		return ctx, err
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "update " + path}, {"push", "origin", "HEAD"}} {
		if out, err := fixtureGitCommit(workDir, args...); err != nil {
			return ctx, fmt.Errorf("git %s: %w\n%s", args[0], err, out)
		}
	}
	return ctx, nil
}

func readDocumentState(s *testState) (map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(s.workspaceRoot, ".niwa", "watch", "documents.json"))
	if err != nil {
		return nil, fmt.Errorf("reading document state: %w\nstdout:\n%s\nstderr:\n%s", err, s.stdout, s.stderr)
	}
	var st map[string]any
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	return st, nil
}

// theDocumentStateRecordsAs checks the state of the one document entry whose
// path is path.
func theDocumentStateRecordsAs(ctx context.Context, path, state string) error {
	s := getState(ctx)
	st, err := readDocumentState(s)
	if err != nil {
		return err
	}
	docs, _ := st["documents"].(map[string]any)
	for _, v := range docs {
		e, _ := v.(map[string]any)
		if e["path"] == path {
			if e["state"] != state {
				return fmt.Errorf("%s is %v, want %s", path, e["state"], state)
			}
			return nil
		}
	}
	return fmt.Errorf("no document entry for %s in %v", path, docs)
}

func theWorkspaceHasNoDocumentState(ctx context.Context) error {
	s := getState(ctx)
	p := filepath.Join(s.workspaceRoot, ".niwa", "watch", "documents.json")
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		return fmt.Errorf("%s exists (err %v)", p, err)
	}
	return nil
}

// documentSessionsWereStaged counts the staged records of kind document.
func documentSessionsWereStaged(ctx context.Context, want int) error {
	s := getState(ctx)
	dir := filepath.Join(s.workspaceRoot, ".niwa", "watch")
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	got := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "documents.json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		var rec map[string]any
		if json.Unmarshal(data, &rec) == nil && rec["kind"] == "document" {
			got++
		}
	}
	if got != want {
		return fmt.Errorf("%d document sessions staged, want %d\nstdout:\n%s\nstderr:\n%s", got, want, s.stdout, s.stderr)
	}
	return nil
}

func theFakeDocumentForgeReceivedNoDocumentRequests(ctx context.Context) error {
	s := getState(ctx)
	docForgesMu.Lock()
	f := docForges[s]
	docForgesMu.Unlock()
	if f == nil {
		return fmt.Errorf("no fake document forge")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.graphql != 0 || f.headReqs != 0 {
		return fmt.Errorf("the forge got %d GraphQL and %d tip requests, want none", f.graphql, f.headReqs)
	}
	return nil
}

// standInsForTheSandboxAndKotoAreOnPath puts a bwrap and a socat that
// succeed, and a koto that reports a version in the document session range,
// in the scenario's fake-binary directory, so a watch_sandbox = "required"
// pass gets past its capability probe and stages documents with no real OS
// sandbox. Nothing the fake claude runs uses them. The fake claude must be
// installed first: its directory is the one on PATH.
func standInsForTheSandboxAndKotoAreOnPath(ctx context.Context) error {
	s := getState(ctx)
	if s == nil || s.pathPrefix == "" {
		return fmt.Errorf("a fake claude must be installed first")
	}
	scripts := map[string]string{
		"bwrap": "#!/bin/sh\nexit 0\n",
		"socat": "#!/bin/sh\nexit 0\n",
		"koto": `#!/bin/sh
if [ "$1" = version ] && [ "$2" = --json ]; then
  printf '{"version":"0.49.0","commit":"stub","built_at":"stub"}\n'
  exit 0
fi
if [ "$1" = version ]; then
  printf 'koto 0.49.0 (stub)\n'
  exit 0
fi
echo "koto: stubbed by the functional suite" >&2
exit 3
`,
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(s.pathPrefix, name), []byte(body), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// stagedReviewHandle is the handle a planted review for owner/repo#n takes.
func stagedReviewHandle(ref string) (handle string, owner, repo string, n int, err error) {
	owner, rest, ok := strings.Cut(ref, "/")
	if !ok {
		return "", "", "", 0, fmt.Errorf("%q isn't owner/repo#n", ref)
	}
	repo, num, ok := strings.Cut(rest, "#")
	if !ok {
		return "", "", "", 0, fmt.Errorf("%q isn't owner/repo#n", ref)
	}
	if _, err := fmt.Sscanf(num, "%d", &n); err != nil {
		return "", "", "", 0, fmt.Errorf("%q isn't owner/repo#n", ref)
	}
	return fmt.Sprintf("watch_%s_%s_%d", owner, repo, n), owner, repo, n, nil
}

// aLiveStagedReviewSessionHoldsAPlace plants a staged review record for ref
// whose instance has a running Claude Code job, as a review an earlier pass
// staged and the developer hasn't dismissed. It counts toward
// watch_max_staged on every pass until it ends.
func aLiveStagedReviewSessionHoldsAPlace(ctx context.Context, ref string) error {
	s := getState(ctx)
	handle, owner, repo, n, err := stagedReviewHandle(ref)
	if err != nil {
		return err
	}
	inst := filepath.Join(s.workspaceRoot, "ws+"+handle)
	if err := os.MkdirAll(inst, 0o755); err != nil {
		return err
	}
	rec := watch.StagedRecord{Handle: handle, Owner: owner, Repo: repo, Number: n, InstancePath: inst, Launched: true}
	if err := watch.SaveStagedRecord(s.workspaceRoot, rec); err != nil {
		return err
	}
	jobDir := filepath.Join(s.homeDir, ".claude", "jobs", "plant"+fmt.Sprint(n))
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		return err
	}
	state := fmt.Sprintf(`{"sessionId":"00000000-0000-4000-8000-%012d","template":"bg","state":"running","cwd":%q}`+"\n", n, inst)
	return os.WriteFile(filepath.Join(jobDir, "state.json"), []byte(state), 0o644)
}

// theStagedReviewSessionHasEnded marks the planted review's job done, as
// dismissing the session does, so the next pass reads it as gone.
func theStagedReviewSessionHasEnded(ctx context.Context, ref string) error {
	s := getState(ctx)
	_, _, _, n, err := stagedReviewHandle(ref)
	if err != nil {
		return err
	}
	state := fmt.Sprintf(`{"sessionId":"00000000-0000-4000-8000-%012d","template":"bg","state":"done","cwd":""}`+"\n", n)
	return os.WriteFile(filepath.Join(s.homeDir, ".claude", "jobs", "plant"+fmt.Sprint(n), "state.json"), []byte(state), 0o644)
}

// aStagedDocumentSessionInTheWorkspaceWaits plants a launched staged
// document session in the workspace niwa init made at the workspace root,
// named "ws", the way the decide steps plant one.
func aStagedDocumentSessionInTheWorkspaceWaits(ctx context.Context, handle string) (context.Context, error) {
	s := getState(ctx)
	return ctx, plantStagedDocument(s, s.workspaceRoot, "ws", handle)
}

// theDiscardedDraftIsCleanedUp checks what a pass leaves of a discarded
// draft: no staged record, no instance and no live/ store, and a decided/
// copy still holding the decision.
func theDiscardedDraftIsCleanedUp(ctx context.Context, handle string) error {
	s := getState(ctx)
	if _, err := watch.LoadStagedRecord(s.workspaceRoot, handle); err == nil {
		return fmt.Errorf("the staged record of %s is still there", handle)
	}
	inst := filepath.Join(s.workspaceRoot, "ws+"+handle)
	if _, err := os.Lstat(inst); !os.IsNotExist(err) {
		return fmt.Errorf("the instance %s is still there (%v)", inst, err)
	}
	store, err := watch.NewKotoStore(s.homeDir, s.workspaceRoot, filepath.Join(s.homeDir, ".koto"), handle)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(store.Live); !os.IsNotExist(err) {
		return fmt.Errorf("live/ is still there (%v)", err)
	}
	data, err := os.ReadFile(filepath.Join(store.Decided(), "stub-decision"))
	if err != nil {
		return fmt.Errorf("decided/ lost its decision: %w", err)
	}
	if !strings.HasSuffix(strings.TrimSpace(string(data)), " rejected") {
		return fmt.Errorf("decided/ holds %q, not the discard", data)
	}
	return nil
}
