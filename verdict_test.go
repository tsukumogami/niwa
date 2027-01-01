package niwa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// verdictOnlyInDocument lists the members of the verdicts document that no
// exported field has, each with the reason.
var verdictOnlyInDocument = map[string]string{
	"schema":   "names the document's format, which only a reader of the JSON needs",
	"judgment": "names the groups of checks this niwa makes, the same for every instance",

	"lookups_stopped.not_checked": "the instances left unchecked, which for one instance's verdict is that one",

	"units.checks.reason":       "a fixed word for one cause of a liveness check, which WriteJSON gives a caller",
	"units.checks.paths":        "where in the instance the check looked; Evidence says what it found",
	"units.checks.items.repo":   "what Evidence says, in parts",
	"units.checks.items.kind":   "what Evidence says, in parts",
	"units.checks.items.branch": "what Evidence says, in parts",
	"units.checks.sessions":     "the sessions Evidence names",
	"units.checks.review":       "when niwa says again that the instance is kept",
	"units.checks.due":          "whether review has passed",

	"units.paths.path":   "how the instance's files were classed; a file that keeps it is a check",
	"units.paths.class":  "how the instance's files were classed; a file that keeps it is a check",
	"units.paths.notice": "how the instance's files were classed; a file that keeps it is a check",

	"units.trim":             "build trees niwa reap may delete from an instance it keeps",
	"units.trim_kept.tree":   "a build tree niwa reap leaves in an instance it keeps",
	"units.trim_kept.reason": "a build tree niwa reap leaves in an instance it keeps",
}

// overOnly and releasedOnly are the reasons for the members of two objects
// that only describe how the answer came about.
const (
	overOnly     = "what the workspace's over command said; the answer already counts it"
	releasedOnly = "work a person released, which so keeps nothing"
)

// answer is the members a caller acts on. None may be document only.
var answer = []string{"units.verdict", "units.reached", "units.removal_answer", "units.gone", "units.out_of_time"}

// Every member of the verdicts document has an exported field or is listed as
// document only, and none of answer is listed.
func TestEveryVerdictMemberIsProjectedOrListed(t *testing.T) {
	n := 0
	var doc removalpass.VerdictsDoc
	fill(reflect.ValueOf(&doc).Elem(), &n)
	fields := func() string {
		v := *projectVerdict(doc)
		v.doc = removalpass.VerdictsDoc{}
		return fmt.Sprintf("%+v", v)
	}
	before := fields()
	seen := map[string]bool{}
	leaves(reflect.ValueOf(&doc).Elem(), "", func(name string, v reflect.Value) {
		seen[name] = true
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		if v.Kind() == reflect.Bool {
			v.SetBool(!v.Bool())
		} else {
			fill(v, &n)
		}
		projected := fields() != before
		v.Set(old)

		reason := verdictOnlyInDocument[name]
		switch {
		case strings.HasPrefix(name, "units.over."):
			reason = overOnly
		case strings.HasPrefix(name, "units.released."):
			reason = releasedOnly
		}
		if projected == (reason != "") {
			t.Errorf("the document's member %s: has an exported field is %t, and the reason it has none is %q", name, projected, reason)
		}
	})
	for name := range verdictOnlyInDocument {
		if !seen[name] {
			t.Errorf("verdictOnlyInDocument names %s, which the document doesn't have", name)
		}
	}
	for _, name := range answer {
		if _, listed := verdictOnlyInDocument[name]; listed || !seen[name] {
			t.Errorf("%s has to be in the document and have an exported field", name)
		}
	}
}

// asked is RemovalVerdict's document and error for s's instance. A verdict
// beside an error is an error no caller of asked expects.
func asked(ctx context.Context, s fixturews.Session, l *InstanceLock) (string, error) {
	v, err := RemovalVerdict(ctx, s.Dir, VerdictOptions{Lock: l})
	if err != nil {
		if v != nil {
			err = fmt.Errorf("a verdict came with the error %v", err)
		}
		return "", err
	}
	return document(v)
}

var markedAt = regexp.MustCompile(`"marked_at": "[^"]+"`)

// document is v's document without the time an over answer was given.
func document(v *Verdict) (string, error) {
	var doc strings.Builder
	err := v.WriteJSON(&doc)
	return markedAt.ReplaceAllString(doc.String(), ""), err
}

// A lock on another instance, and a released one, are refused before the over
// command runs.
func TestVerdictUnderTheWrongLock(t *testing.T) {
	w := inside(t)
	ran := filepath.Join(filepath.Dir(w.Home), "ran")
	w.SetOver(t, "touch '"+ran+"'")
	other, released := lock(t, w.Running, "other"), lock(t, w.Stopped, "released")
	released.Release()
	for reason, l := range map[string]*InstanceLock{"lock-other-instance": other, "lock-released": released} {
		if doc, err := asked(t.Context(), w.Stopped, l); reasonOf(err) != reason || doc != "" {
			t.Errorf("got %q and %v, want the reason %s", doc, err, reason)
		}
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the over command ran: %v", err)
	}
	if _, err := asked(t.Context(), w.Stopped, nil); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("a verdict without a lock didn't run the over command, so the test shows nothing: %v", err)
	}
}

// gitIn runs git in dir, in w's environment, and gives what it printed.
func gitIn(t *testing.T, w *fixturews.Workspace, dir string) func(args ...string) string {
	return func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=fixture", "-c", "user.email=fixture@example.com"}, args...)...)
		cmd.Dir, cmd.Env = dir, w.Env()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
}

// A commit only git's logs still name keeps the instance, and the verdict
// names it. Asking leaves nothing behind for niwa reap's next pass.
func TestVerdictKeepsACommitOnlyTheLogsHold(t *testing.T) {
	w := inside(t)
	// niwa reap remembers nothing of an instance with no creation time.
	state, err := workspace.LoadState(w.Stopped.Dir)
	must(t, err)
	state.Created = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	must(t, workspace.SaveState(w.Stopped.Dir, state))
	repo := w.AddRepository(t, w.Stopped)
	git := gitIn(t, w, repo)
	naming := func(commit string) []Reason {
		t.Helper()
		v, err := RemovalVerdict(t.Context(), w.Stopped.Dir, VerdictOptions{})
		must(t, err)
		if !v.Reached {
			t.Fatalf("the instance wasn't judged: %+v", *v)
		}
		return slices.DeleteFunc(v.Reasons, func(r Reason) bool { return !strings.Contains(r.Evidence, commit[:12]) })
	}

	git("checkout", "-q", "--detach")
	must(t, os.WriteFile(filepath.Join(repo, "work.txt"), []byte("lost work\n"), 0o644))
	git("add", "work.txt")
	git("commit", "-q", "-m", "lost work")
	commit := git("rev-parse", "HEAD")
	git("branch", "saved")
	git("checkout", "-q", "main")
	for _, r := range naming(commit) {
		if strings.Contains(r.Evidence, "is on no branch") {
			t.Errorf("a commit a branch holds is called lost: %+v", r)
		}
	}
	git("branch", "-q", "-D", "saved")
	got := naming(commit)
	if len(got) != 1 || got[0].Answer != AnswerHeld || !strings.Contains(got[0].Evidence, "is on no branch, tag, stash or remote") {
		t.Errorf("the reasons that name the commit are %+v, want one that says nothing holds it", got)
	}
	left, err := filepath.Glob(filepath.Join(hostdir.LedgerDir(w.Home, w.Root), "*"+hostdir.LeftoversSuffix))
	must(t, err)
	if len(left) != 0 {
		t.Errorf("asking for a verdict recorded what it judged: %v", left)
	}
}

// A branch whose pull request GitHub wouldn't look up isn't taken as merged,
// and the verdict says why the lookups stopped. The next call asks again.
//
// Only the loopback address is asked. The remote names GitHub, which is what
// makes niwa look a pull request up, and git finds a local folder for it. The
// removal rule, which would read the remote with a git that finds no such
// folder, is replaced by one that keeps nothing: what keeps the instance is
// the branch.
func TestVerdictWhenGitHubLimitsTheRate(t *testing.T) {
	w := inside(t)
	repo, bare := w.AddRepository(t, w.Stopped), filepath.Join(t.TempDir(), "remote.git")
	const url = "https://github.com/acme/repo.git"
	git := gitIn(t, w, repo)
	git("clone", "-q", "--bare", ".", bare)
	git("config", "url."+bare+".insteadOf", url)
	git("remote", "add", "origin", url)
	git("fetch", "-q", "origin")
	git("checkout", "-q", "-b", "work")
	must(t, os.WriteFile(filepath.Join(repo, "work.txt"), []byte("work\n"), 0o644))
	git("add", "work.txt")
	git("commit", "-q", "-m", "work")
	git("push", "-q", "-u", "origin", "work")

	var requests atomic.Int32
	forge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message": "API rate limit exceeded for user ID 1."}`)
	}))
	t.Cleanup(forge.Close)
	swap(t, &removalpass.RemovalAPIURL, func() string { return forge.URL })
	swap(t, &removalpass.EvaluateFunc, func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
		return removal.Verdict{Kind: removal.Reap}
	})
	swap(t, &removalpass.ExtraScanOptions, []workspace.ScanOption{
		workspace.WithGitCommand(func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
			cmd.Env = append(w.Env(), env...)
			return cmd, nil
		}),
		workspace.WithRemoteFetch(nil),
	})

	for call := range int32(2) {
		v, err := RemovalVerdict(t.Context(), w.Stopped.Dir, VerdictOptions{})
		must(t, err)
		if !v.Reached || v.LookupsStopped != "rate-limit" || v.RemovalAnswer != AnswerCouldNotCheck {
			t.Errorf("call %d: got %+v, want a branch that couldn't be checked for the rate limit", call+1, *v)
		}
		var text bytes.Buffer
		must(t, v.WriteJSON(&text))
		var doc struct {
			Stopped struct{ Reason string } `json:"lookups_stopped"`
		}
		must(t, json.Unmarshal(text.Bytes(), &doc))
		if doc.Stopped.Reason != v.LookupsStopped {
			t.Errorf("call %d: the document gives the reason %q, and the field %q", call+1, doc.Stopped.Reason, v.LookupsStopped)
		}
		if got := requests.Load(); got != call+1 {
			t.Errorf("after call %d GitHub had been asked %d times, want once a call", call+1, got)
		}
	}
}

// Ending the context stops the over command and what it started.
func TestVerdictWhoseContextEnds(t *testing.T) {
	w := inside(t)
	pids := filepath.Join(filepath.Dir(w.Home), "pids")
	w.SetOver(t, "sleep 60 & echo $$ $! > '"+pids+".new'; mv '"+pids+".new' '"+pids+"'; wait")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		eventually(func() bool { _, err := os.Stat(pids); return err == nil })
		cancel()
	}()
	if doc, err := asked(ctx, w.Stopped, nil); !errors.Is(err, context.Canceled) || doc != "" {
		t.Errorf("got %q and %v, want the context's error", doc, err)
	}
	data, err := os.ReadFile(pids)
	must(t, err)
	ids := strings.Fields(string(data))
	if len(ids) != 2 {
		t.Fatalf("the over command wrote %q, want two process ids", data)
	}
	for _, id := range ids {
		pid, err := strconv.Atoi(id)
		must(t, err)
		// The system takes a moment to forget an orphan it was told to end.
		if !eventually(func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }) {
			t.Errorf("process %d is still running", pid)
		}
	}
}

// quotingVault gives madeUpValue for one key, and for every other an error that
// quotes it, beside an address with a password in it.
type quotingVault struct{ name string }

const (
	madeUpValue    = "made-up-value-4c19d7"
	madeUpPassword = "made-up-password-85e2b0"
)

func (quotingVault) Kind() string   { return "quoting" }
func (q quotingVault) Name() string { return q.name }
func (quotingVault) Close() error   { return nil }

func (quotingVault) Open(_ context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	name, _ := cfg["name"].(string)
	return quotingVault{name: name}, nil
}

func (q quotingVault) Resolve(_ context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	if ref.Key == "given" {
		return secret.New([]byte(madeUpValue), secret.Origin{ProviderName: q.name, Key: ref.Key}), vault.VersionToken{Token: "t"}, nil
	}
	return secret.Value{}, vault.VersionToken{}, fmt.Errorf("after %s, https://reader:%s@vault.example/ broke off", madeUpValue, madeUpPassword)
}

// beforeRemove makes w's removal command one that leaves a file, and needs two
// secrets of a vault of the given kind. It returns the file's path.
func beforeRemove(t *testing.T, w *fixturews.Workspace, kind string) string {
	t.Helper()
	ran := filepath.Join(filepath.Dir(w.Home), "removal-command-ran")
	w.Configure(t, `[vault.providers.team]
kind = "`+kind+`"

[env.secrets]
FIRST_KEY = "vault://team/given"
SECOND_KEY = "vault://team/broken"

[session.before_remove]
command = "touch '`+ran+`'"
secrets = ["FIRST_KEY", "SECOND_KEY"]
`)
	return ran
}

// standardError sends what this process writes to its standard error to a file
// until t ends, and returns a reader of it.
func standardError(t *testing.T) func() string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	must(t, err)
	t.Cleanup(func() { f.Close() })
	swap(t, &os.Stderr, f)
	return func() string {
		t.Helper()
		b, err := os.ReadFile(f.Name())
		must(t, err)
		return string(b)
	}
}

// What resolving the removal command's secrets ran into comes back as one
// warning, without the secrets its text quoted, and the reason doesn't say it
// again.
func TestVerdictWarnsOfSecretsWithoutTheirValues(t *testing.T) {
	w := inside(t)
	ran := beforeRemove(t, w, "quoting")
	reg := vault.NewRegistry()
	must(t, reg.Register(quotingVault{}))
	swap(t, &removalpass.ResolveHookSecrets, func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		req.Registry = reg
		return workspace.ResolveHookSecrets(ctx, req)
	})
	stderr := standardError(t)

	v, err := RemovalVerdict(t.Context(), w.Stopped.Dir, VerdictOptions{})
	must(t, err)
	if v.RemovalAnswer != AnswerCouldNotCheck {
		t.Errorf("the answer is %q, want %q", v.RemovalAnswer, AnswerCouldNotCheck)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the removal command ran without its secrets: %v", err)
	}
	const said = "after ***, https://vault.example/ broke off"
	if len(v.Warnings) != 1 || !strings.HasPrefix(v.Warnings[0], "niwa: warning: before_remove: ") || !strings.Contains(v.Warnings[0], said) {
		t.Errorf("the warnings are %q, want one that says %q", v.Warnings, said)
	}
	if !slices.ContainsFunc(v.Reasons, func(r Reason) bool { return strings.Contains(r.Evidence, "SECOND_KEY") }) {
		t.Errorf("no reason names the key with no value: %+v", v.Reasons)
	}
	doc, err := document(v)
	must(t, err)
	if strings.Contains(doc, "broke off") || strings.Contains(fmt.Sprint(v.Reasons), "broke off") {
		t.Errorf("the reason repeats the warning:\n%s", doc)
	}
	printed := stderr()
	if printed != "" {
		t.Errorf("the library wrote to standard error: %q", printed)
	}
	for _, s := range []string{madeUpValue, madeUpPassword} {
		if strings.Contains(fmt.Sprintf("%+v", *v)+doc+printed, s) {
			t.Errorf("%s reached the caller", s)
		}
	}
}

// A caller that gives up while the secrets are resolved gets its context's
// error. Resolving then says its own time ran out, which isn't so, and nobody
// is told that.
func TestVerdictGivenUpWhileSecretsResolve(t *testing.T) {
	w := inside(t)
	ran := beforeRemove(t, w, "quoting")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const untrue = "resolving took longer than 1m0s and was abandoned"
	resolved := false
	swap(t, &removalpass.ResolveHookSecrets, func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		cancel()
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Error("the caller's giving up didn't reach the resolver")
		}
		resolved = true
		return &workspace.HookSecrets{Missing: req.Names, Problem: untrue}
	})
	stderr := standardError(t)

	v, err := RemovalVerdict(ctx, w.Stopped.Dir, VerdictOptions{})
	if !resolved {
		t.Fatal("no secret was asked for, so the test shows nothing")
	}
	if v != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %+v and %v, want only the context's error", v, err)
	}
	if said := err.Error() + stderr(); strings.Contains(said, "took longer") || strings.Contains(said, "abandoned") {
		t.Errorf("the caller was told of a time limit that didn't pass: %s", said)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the removal command ran: %v", err)
	}
}

// eventually waits up to ten seconds for cond.
func eventually(cond func() bool) bool {
	for range 1000 {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// One of each answer can be read by several goroutines, and written by them
// where it has a document.
func TestSharedAnswers(t *testing.T) {
	w := inside(t)
	v, err := RemovalVerdict(t.Context(), w.Running.Dir, VerdictOptions{})
	must(t, err)
	l, err := ListSessions(t.Context(), SessionsOptions{})
	must(t, err)
	a, err := SessionAuthority(t.Context(), w.Running.Dir, w.Running.ID, AuthorityOptions{Points: []string{"merge-pr", "close"}})
	must(t, err)
	r, err := ReadLaunchRecords(t.Context(), w.Root)
	must(t, err)
	recordSteps(t, w.Running)
	g, err := ReadGateRecord(t.Context(), w.Running.ID)
	must(t, err)
	write := func() string {
		var b strings.Builder
		if err := errors.Join(v.WriteJSON(&b), l.WriteJSON(&b), a.WriteJSON(&b), g.WriteJSON(&b)); err != nil {
			t.Error(err)
		}
		return fmt.Sprintf("%s%+v%+v%+v%+v%+v", b.String(), *v, *l, *a, *r, *g)
	}
	want := write()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got := write(); got != want {
				t.Errorf("one goroutine among others wrote\n%s\nand one alone\n%s", got, want)
			}
		})
	}
	wg.Wait()
}

// waiting reports whether a goroutine is in the named method of InstanceLock.
func waiting(method string) bool {
	buf := make([]byte, 1<<20)
	return strings.Contains(string(buf[:runtime.Stack(buf, true)]), "(*InstanceLock)."+method+"(")
}

// Two verdicts under one lock that is released meanwhile: the one that is
// being read is whole, and the other is whole or refused.
func TestOneLockUnderTwoVerdictsAndARelease(t *testing.T) {
	w := inside(t)
	want, err := asked(t.Context(), w.Stopped, nil)
	must(t, err)
	l := lock(t, w.Stopped, "shared")

	reading, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	pass := removalpass.VerdictPassFunc
	swap(t, &removalpass.VerdictPassFunc, func(ctx context.Context, root string, mode removalpass.PassMode, scope removalpass.PassScope) (removalpass.PassResult, error) {
		once.Do(func() { close(reading) })
		<-proceed
		return pass(ctx, root, mode, scope)
	})
	var wg sync.WaitGroup
	ask := func(mayBeRefused bool) {
		doc, err := asked(t.Context(), w.Stopped, l)
		if refused := mayBeRefused && doc == "" && reasonOf(err) == "lock-released"; !refused && (err != nil || doc != want) {
			t.Errorf("got %v and\n%s\nwant\n%s", err, doc, want)
		}
	}
	wg.Go(func() { ask(false) })
	<-reading
	wg.Go(func() { ask(true) })
	if !eventually(func() bool { return waiting("take") }) {
		t.Error("the second verdict isn't waiting for the lock")
	}
	wg.Go(l.Release)
	if !eventually(func() bool { return waiting("Release") }) {
		t.Error("Release isn't waiting for the verdict")
	}
	close(proceed)
	wg.Wait()
	if _, err := asked(t.Context(), w.Stopped, l); reasonOf(err) != "lock-released" {
		t.Errorf("after Release, got %v", err)
	}
}

// Calls that overlap, each with itself and with each other one, on one
// instance and on two, give what a call gives alone or beside another niwa
// process.
func TestCallsAtTheSameTime(t *testing.T) {
	w := inside(t)

	// meet holds each call where its work starts until the other is there.
	var meet func()
	at := func() { meet() }
	list, pass, try, check := sessionlist.List, removalpass.VerdictPassFunc, instancelock.TryFunc, authcheck.Check
	swap(t, &sessionlist.List, func(ctx context.Context, o sessionlist.Options) (sessionlist.Document, error) {
		at()
		return list(ctx, o)
	})
	swap(t, &removalpass.VerdictPassFunc, func(ctx context.Context, root string, mode removalpass.PassMode, scope removalpass.PassScope) (removalpass.PassResult, error) {
		at()
		return pass(ctx, root, mode, scope)
	})
	swap(t, &instancelock.TryFunc, func(instancePath, holder string) (func(), error) {
		// A verdict tries the lock too, and has met the other call already.
		if holder == instancelock.HolderLine("overlap") {
			at()
		}
		return try(instancePath, holder)
	})
	swap(t, &authcheck.Check, func(ctx context.Context, id string, found workspace.FoundInstance, points []string, find authcheck.Finder) (authority.CheckDoc, error) {
		at()
		return check(ctx, id, found, points, find)
	})

	held := func(s fixturews.Session) string {
		doc, err := standing(context.Background(), s, "merge-pr", "close")
		if err != nil {
			t.Error(err)
		}
		return doc
	}
	launches := func() string {
		l, err := ReadLaunchRecords(context.Background(), w.Root)
		if err != nil {
			t.Error(err)
			return ""
		}
		return fmt.Sprintf("%+v", *l)
	}

	sessions := func() string {
		l, err := ListSessions(context.Background(), SessionsOptions{})
		if err != nil {
			t.Error(err)
			return ""
		}
		var doc strings.Builder
		if err := l.WriteJSON(&doc); err != nil {
			t.Error(err)
		}
		return doc.String()
	}
	// The holder of a lock is any of the calls, or a niwa command they stand
	// for, so its name isn't compared.
	holder := regexp.MustCompile(`[a-z][a-z -]*\(pid \d+\)`)
	verdict := func(s fixturews.Session, l *InstanceLock) string {
		doc, err := asked(context.Background(), s, l)
		if err != nil {
			t.Error(err)
		}
		return holder.ReplaceAllString(doc, "<holder>")
	}

	meet = func() {}
	wantSessions := sessions()
	if !strings.Contains(wantSessions, `"sessions":[{`) {
		t.Fatalf("a call alone listed no session:\n%s", wantSessions)
	}
	wantHeld := map[string]string{w.Running.Dir: held(w.Running), w.Stopped.Dir: held(w.Stopped)}
	wantLaunches := launches()
	wantSteps := map[string]string{}
	for _, s := range []fixturews.Session{w.Running, w.Stopped} {
		recordSteps(t, s)
		doc, err := recorded(context.Background(), s.ID)
		must(t, err)
		wantSteps[s.Dir] = doc
	}
	if wantHeld[w.Running.Dir] == wantHeld[w.Stopped.Dir] || !strings.Contains(wantLaunches, w.Running.DispatchID) {
		t.Fatalf("alone, the calls gave\n%s\nand\n%s", wantHeld, wantLaunches)
	}
	alone, beside := map[string]string{}, map[string]string{}
	for _, s := range []fixturews.Session{w.Running, w.Stopped} {
		alone[s.Dir] = verdict(s, nil)
		release, err := try(s.Dir, "overlap (pid 1)")
		must(t, err)
		beside[s.Dir] = verdict(s, nil)
		release()
		if alone[s.Dir] == beside[s.Dir] || alone[s.Dir] == "" {
			t.Fatalf("%s: the verdict beside a holder is\n%s\nand alone\n%s", s.Instance, beside[s.Dir], alone[s.Dir])
		}
	}

	// shared says that the other call, or the test, may hold the lock of the
	// call's instance.
	type call struct {
		name string
		do   func(s fixturews.Session, held *InstanceLock, shared bool)
	}
	const withALock = "RemovalVerdict with a lock"
	calls := []call{
		{"ListSessions", func(fixturews.Session, *InstanceLock, bool) {
			if got := sessions(); got != wantSessions {
				t.Errorf("ListSessions gave\n%s\nand alone\n%s", got, wantSessions)
			}
		}},
		{"LockInstance", func(s fixturews.Session, _ *InstanceLock, shared bool) {
			l, err := LockInstance(s.Dir, "overlap")
			if err != nil && !(shared && errors.Is(err, ErrLockHeld)) {
				t.Error(err)
			}
			l.Release()
		}},
		{"RemovalVerdict", func(s fixturews.Session, _ *InstanceLock, shared bool) {
			if got := verdict(s, nil); got != alone[s.Dir] && !(shared && got == beside[s.Dir]) {
				t.Errorf("RemovalVerdict gave\n%s\nalone\n%s\nand beside a holder\n%s", got, alone[s.Dir], beside[s.Dir])
			}
		}},
		{withALock, func(s fixturews.Session, held *InstanceLock, _ bool) {
			if got := verdict(s, held); got != alone[s.Dir] {
				t.Errorf("RemovalVerdict with a lock gave\n%s\nand alone\n%s", got, alone[s.Dir])
			}
		}},
		{"SessionAuthority", func(s fixturews.Session, _ *InstanceLock, _ bool) {
			if got := held(s); got != wantHeld[s.Dir] {
				t.Errorf("SessionAuthority gave\n%s\nand alone\n%s", got, wantHeld[s.Dir])
			}
		}},
		{"ReadLaunchRecords", func(fixturews.Session, *InstanceLock, bool) {
			at()
			if got := launches(); got != wantLaunches {
				t.Errorf("ReadLaunchRecords gave\n%s\nand alone\n%s", got, wantLaunches)
			}
		}},
		{"ReadGateRecord", func(s fixturews.Session, _ *InstanceLock, _ bool) {
			at()
			if got, err := recorded(context.Background(), s.ID); err != nil || got != wantSteps[s.Dir] {
				t.Errorf("ReadGateRecord gave %v and\n%s\nand alone\n%s", err, got, wantSteps[s.Dir])
			}
		}},
	}
	overlapped := []string{
		"CallerStanding",  // TestCallerStandingBesideEveryCall
		"PrepareInstance", // TestPrepareInstanceBesideEveryCall
		"RegisterSession", // TestRegisteringAndEndingBesideEveryCall
		"ComposeLaunch",   // TestRegisteringAndEndingBesideEveryCall
		"ConfirmHooks",    // TestRegisteringAndEndingBesideEveryCall
		"EndHold",         // TestRegisteringAndEndingBesideEveryCall
	}
	for _, c := range calls {
		if c.name != withALock {
			overlapped = append(overlapped, c.name)
		}
	}
	overlapsEvery(t, overlapped)
	takesTheLock := func(c call) bool {
		return slices.Contains([]string{"LockInstance", "RemovalVerdict", withALock}, c.name)
	}
	for i, a := range calls {
		for _, b := range calls[i:] {
			for _, second := range []fixturews.Session{w.Stopped, w.Running} {
				meet = func() {}
				locked := map[string]*InstanceLock{}
				for _, c := range []struct {
					call
					s fixturews.Session
				}{{a, w.Stopped}, {b, second}} {
					if c.name == withALock && locked[c.s.Dir] == nil {
						l, err := LockInstance(c.s.Dir, "overlap")
						must(t, err)
						locked[c.s.Dir] = l
					}
				}
				var both sync.WaitGroup
				both.Add(2)
				meet = func() { both.Done(); both.Wait() }
				if a.name == withALock && b.name == a.name && second == w.Stopped {
					// Verdicts under one lock take turns. The first goes on
					// once the second waits for it.
					var once sync.Once
					meet = func() {
						once.Do(func() {
							if !eventually(func() bool { return waiting("take") }) {
								t.Error("no second verdict waited for the lock")
							}
						})
					}
				}
				var wg sync.WaitGroup
				same := second.Dir == w.Stopped.Dir
				wg.Go(func() { a.do(w.Stopped, locked[w.Stopped.Dir], same && takesTheLock(b)) })
				wg.Go(func() { b.do(second, locked[second.Dir], same && takesTheLock(a)) })
				wg.Wait()
				if t.Failed() {
					t.Fatalf("%s beside %s on %s failed", a.name, b.name, second.Instance)
				}
				for _, l := range locked {
					l.Release()
				}
			}
		}
	}
}
