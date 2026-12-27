package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// cleanupFixture is a registered workspace whose Claude Code listing, claude
// rm, job-directory vet, instance lock and process listing are fakes, with
// the agents' record stores and the home directory under temporary
// directories. rows is the listing, listErr its failure; rmErr is claude rm's
// failure and rmHook runs inside it; vetErr is the vet's failure; procs
// answers the process listing's nth call, counting from 1. rms holds the
// short id of every claude rm, vets the short id of every row vetted, locks
// the path of every lock taken and procCalls the number of process listings.
type cleanupFixture struct {
	root, jobs, inst string

	rows    []removalpass.ClaudeSessionRow
	listErr error
	rmErr   error
	rmHook  func()
	vetErr  error
	procs   func(n int) *removal.Listing

	rms       []string
	vets      []string
	locks     []string
	procCalls int
}

func newCleanupFixture(t *testing.T) *cleanupFixture {
	t.Helper()
	f := &cleanupFixture{root: probeWorkspace(t)}
	probeRegistry(t, probeEntry("ws", f.root))
	f.inst = filepath.Join(f.root, tgtAlpha.instanceName)

	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	for _, ag := range []agent.Agent{agent.AgentClaude, agent.AgentCodex} {
		if spec, ok := enginebase.DispatchLaunchSpec(ag); ok && spec.Records.HomeEnv != "" {
			t.Setenv(spec.Records.HomeEnv, "")
		}
	}
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		t.Fatal("no launch spec for the Claude agent")
	}
	f.jobs = removal.RecordStoreRoot(spec.Records, home, os.Getenv)
	if f.jobs == "" {
		t.Fatal("no job store under the temporary home")
	}

	savedHome, savedList, savedRm := enginebase.HomeDir, removalpass.ListClaudeSessionsFunc, removalpass.RemoveClaudeSessionFunc
	savedLock, savedProcs, savedVet, savedPlace := instancelock.TryFunc, removalpass.ListProcessesFunc, cleanupVetFunc, cleanupPlace
	t.Cleanup(func() {
		enginebase.HomeDir, removalpass.ListClaudeSessionsFunc, removalpass.RemoveClaudeSessionFunc = savedHome, savedList, savedRm
		instancelock.TryFunc, removalpass.ListProcessesFunc, cleanupVetFunc, cleanupPlace = savedLock, savedProcs, savedVet, savedPlace
	})
	// No process is above niwa, so a listed pid never happens to be one of the
	// test run's own ancestors.
	savedParent := helperParentPID
	t.Cleanup(func() { helperParentPID = savedParent })
	helperParentPID = func() int { return 1 }
	// A person at a terminal unless a test places the caller otherwise.
	cleanupPlace = func(string) attribution.Attribution { return testPerson }
	enginebase.HomeDir = func() string { return home }
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if f.listErr != nil {
			return nil, f.listErr
		}
		return f.rows, nil
	}
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		f.rms = append(f.rms, id)
		if f.rmHook != nil {
			f.rmHook()
		}
		if f.rmErr != nil {
			return "claude rm printed this", f.rmErr
		}
		return "", nil
	}
	cleanupVetFunc = func(_ context.Context, _ *removalpass.ClaudeCalls, rows []removalpass.ClaudeSessionRow) error {
		for _, r := range rows {
			f.vets = append(f.vets, r.ID)
		}
		return f.vetErr
	}
	instancelock.TryFunc = func(instancePath, holder string) (func(), error) {
		f.locks = append(f.locks, instancePath)
		return func() {}, nil
	}
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		f.procCalls++
		if f.procs != nil {
			return f.procs(f.procCalls)
		}
		return &removal.Listing{}
	}
	return f
}

// seed writes s's records, its instance directory, a stopped job record and
// a listing row with no live process: a finished session cleanup removes.
func (f *cleanupFixture) seed(t *testing.T, s tgtSession) {
	t.Helper()
	tgtSeed(t, f.root, s)
	makeCleanupInstance(t, filepath.Join(f.root, s.instanceName))
	f.job(t, s.sessionID, stopJob(s.sessionID, stopJobStopped))
	f.rows = append(f.rows, stopDoneRow(s))
}

// job writes body as the job state of the session with id sessionID.
func (f *cleanupFixture) job(t *testing.T, sessionID, body string) {
	t.Helper()
	dir := filepath.Join(f.jobs, sessionID[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// makeCleanupInstance makes dir a niwa instance holding no repositories.
func makeCleanupInstance(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{
		"schema_version":  1,
		"instance_name":   filepath.Base(dir),
		"instance_number": 1,
		"root":            dir,
		"created":         time.Now().Format(time.RFC3339),
		"last_applied":    time.Now().Format(time.RFC3339),
		"repos":           map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".niwa", "instance.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// run runs niwa cleanup with args against the fixture's workspace and returns
// its standard output and standard error.
func (f *cleanupFixture) run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return runCleanupCommand(t, append([]string{"--workspace", f.root}, args...)...)
}

// runCleanupCommand runs a fresh niwa cleanup command with args.
func runCleanupCommand(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := newCleanupCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// runCleanupCommandOut is runCleanupCommand without standard error, in the
// shape runStopCommand returns.
func runCleanupCommandOut(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, _, err := runCleanupCommand(t, args...)
	return out, err
}

// cleanupGate declares a before-removal gate in root's workspace config that
// logs one line per ask, "<step> <path> <session ids>", and refuses the step
// refuseStep (none when empty) with a stated reason. It returns the log.
func cleanupGate(t *testing.T, root, refuseStep string) string {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "gate.log")
	command := fmt.Sprintf(`printf '%%s %%s %%s\n' "$NIWA_REMOVE_STEP" "$NIWA_REMOVE_PATH" "$NIWA_SESSION_IDS" >> '%s'`, logPath)
	if refuseStep != "" {
		command += fmt.Sprintf(`; if [ "$NIWA_REMOVE_STEP" = %s ]; then echo 'held by the workspace policy'; exit 3; fi`, refuseStep)
	}
	appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q", command))
	return logPath
}

// readCleanupLog is the log's contents, empty when nothing was written.
func readCleanupLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// cleanupDocRead is a niwa.cleanup/v1 document as a reader decodes it.
type cleanupDocRead struct {
	Schema  string                 `json:"schema"`
	Session map[string]string      `json:"session"`
	Records []clidoc.RecordOutcome `json:"records"`
	Losses  []clidoc.Loss          `json:"losses"`
}

// decodeCleanupDoc checks out is exactly one niwa.cleanup/v1 document with
// schema first, and decodes it.
func decodeCleanupDoc(t *testing.T, out string) cleanupDocRead {
	t.Helper()
	if !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Fatalf("want one line ending in a newline, got %q", out)
	}
	if !strings.HasPrefix(out, `{"schema":"`+clidoc.KindCleanup+`",`) {
		t.Errorf("schema isn't the first key: %q", out)
	}
	var doc cleanupDocRead
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return doc
}

// cleanupOutcomes maps each record's name to its outcome.
func cleanupOutcomes(records []clidoc.RecordOutcome) map[string]string {
	out := map[string]string{}
	for _, r := range records {
		out[r.Name] = r.Outcome
	}
	return out
}

// assertCleanupRefused checks err is cleanup's refusal of target with word,
// not a usage error, and that out holds the matching niwa.refusal/v1
// document, which it returns.
func assertCleanupRefused(t *testing.T, out string, err error, target, word string) (*workerRefusal, clidoc.Refusal) {
	t.Helper()
	var ur *usageRefusal
	if errors.As(err, &ur) {
		t.Fatalf("error = %v, a usage error; want a refusal that exits 1", err)
	}
	// The unpushed-work refusal is destroy's refusal; it is read here as the
	// refusal fields every other cleanup refusal carries.
	var wr *workerRefusal
	var he *handRefusalError
	if errors.As(err, &he) {
		wr = &workerRefusal{Verb: verbCleanup, Target: target, State: he.RefusalReason(), Detail: he.Error(), DocDetail: he.RefusalDetail()}
	} else {
		wr = tgtRefusal(t, err)
	}
	if wr.Verb != verbCleanup || wr.Target != target || wr.State != word {
		t.Errorf("refusal = %s %q %q (%s), want %s %q %q", wr.Verb, wr.Target, wr.State, wr.Detail, verbCleanup, target, word)
	}
	doc := decodeRefusal(t, []byte(out))
	if doc.Command != verbCleanup || doc.Reason != word || doc.Request["target"] != target {
		t.Errorf("refusal document = %+v, want command %s, reason %s, target %q", doc, verbCleanup, word, target)
	}
	return wr, doc
}

// assertCleanupKeptAll checks s's instance directory, its session record and
// its agent entry are all still there: claude rm never ran.
func assertCleanupKeptAll(t *testing.T, f *cleanupFixture, s tgtSession) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(f.root, s.instanceName, ".niwa", "instance.json")); err != nil {
		t.Errorf("the instance directory was touched: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, s.sessionID); err != nil {
		t.Errorf("the session record is gone: %v", err)
	}
	if len(f.rms) != 0 {
		t.Errorf("claude rm ran for %v; a refusal must remove nothing", f.rms)
	}
}

func TestCleanupIsWiredIntoRoot(t *testing.T) {
	for _, c := range rootCmd.Commands() {
		if c.Name() != verbCleanup {
			continue
		}
		ws := c.Flags().Lookup(cleanupWorkspaceFlag)
		if ws == nil || ws.Shorthand != "w" {
			t.Errorf("cleanup has no --%s/-w flag", cleanupWorkspaceFlag)
		}
		for _, name := range []string{cleanupDiscardUnpushedFlag, cleanupJSONFlag} {
			if c.Flags().Lookup(name) == nil {
				t.Errorf("cleanup has no --%s flag", name)
			}
		}
		return
	}
	t.Fatal("niwa cleanup isn't registered on the root command")
}

// A wrong command line is a usage error: exit code 2, and under --json a
// refusal with reason usage. Nothing is read or removed.
func TestCleanupUsageErrors(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)

	cases := []struct {
		name string
		args []string
	}{
		{"no target", []string{"--workspace", f.root, "--json"}},
		{"an empty target", []string{"--workspace", f.root, "--json", ""}},
		{"a target starting with a dash", []string{"--workspace", f.root, "--json", "--", "-x"}},
		{"two targets", []string{"--workspace", f.root, "--json", "a", "b"}},
		{"an empty workspace", []string{"--workspace", "", "--json", tgtAlpha.instanceName}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := runCleanupCommand(t, tc.args...)
			var ur *usageRefusal
			if !errors.As(err, &ur) {
				t.Fatalf("error = %v (%T), want a usage refusal", err, err)
			}
			var xe *exitCodeError
			if !errors.As(err, &xe) || xe.code != 2 {
				t.Errorf("exit code error %v, want code 2", xe)
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonUsage || doc.Command != verbCleanup {
				t.Errorf("refusal document = %+v, want command cleanup and reason usage", doc)
			}
		})
	}
	if len(f.locks) != 0 || f.procCalls != 0 {
		t.Errorf("a usage error locked %v and listed processes %d times", f.locks, f.procCalls)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// A flag cobra can't parse is a usage error too: exit code 2, with the usage
// document only when --json was parsed before the flag that failed. Nothing
// is read or removed.
func TestCleanupFlagErrorsAreUsageErrors(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)

	cases := []struct {
		name    string
		args    []string
		wantDoc bool
	}{
		{"an unknown flag under --json", []string{"--workspace", f.root, "--json", "--bogus", tgtAlpha.instanceName}, true},
		{"a flag missing its value under --json", []string{"--json", tgtAlpha.instanceName, "--workspace"}, true},
		{"an unknown flag without --json", []string{"--workspace", f.root, "--bogus", tgtAlpha.instanceName}, false},
		{"--json after the unknown flag", []string{"--workspace", f.root, "--bogus", "--json", tgtAlpha.instanceName}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := runCleanupCommand(t, tc.args...)
			var ur *usageRefusal
			if !errors.As(err, &ur) {
				t.Fatalf("error = %v (%T), want a usage refusal", err, err)
			}
			if code := wsExitCode(err); code != 2 {
				t.Errorf("exit code %d, want 2", code)
			}
			if !strings.HasPrefix(err.Error(), "niwa: error: "+verbCleanup+": ") {
				t.Errorf("human line = %q", err.Error())
			}
			if !tc.wantDoc {
				if out != "" {
					t.Errorf("standard output = %q, want nothing", out)
				}
				return
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonUsage || doc.Command != verbCleanup {
				t.Errorf("refusal document = %+v, want command cleanup and reason usage", doc)
			}
		})
	}
	if len(f.locks) != 0 || f.procCalls != 0 {
		t.Errorf("a flag error locked %v and listed processes %d times", f.locks, f.procCalls)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// Without --workspace, stop and cleanup run from a folder outside any
// workspace refuse not-in-workspace, the word workspace check gives such a
// folder, and the human line still says how to name one.
func TestSessionCommandsOutsideAWorkspaceRefuseNotInWorkspace(t *testing.T) {
	cases := []struct {
		verb string
		run  func(t *testing.T, args ...string) (string, error)
	}{
		{verbStop, runStopCommand},
		{verbCleanup, runCleanupCommandOut},
	}
	for _, tc := range cases {
		verb := tc.verb
		t.Run(verb, func(t *testing.T) {
			chdir(t, canonicalTempDir(t))
			out, err := tc.run(t, "--json", tgtAlpha.sessionID)
			if err == nil {
				t.Fatalf("niwa %s outside a workspace succeeded: %s", verb, out)
			}
			var wr *enginebase.Refusal
			if !errors.As(err, &wr) || wr.RefusalReason() != clidoc.ReasonNotInWorkspace {
				t.Fatalf("error %v (%T), want a not-in-workspace refusal", err, err)
			}
			if want := "run " + verb + " from within a workspace or pass --workspace"; !strings.Contains(err.Error(), want) {
				t.Errorf("error %q doesn't say %q", err, want)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != clidoc.ReasonNotInWorkspace || doc.Root != "" || doc.Request["target"] != tgtAlpha.sessionID {
				t.Errorf("refusal document = %+v", doc)
			}
		})
	}
}

// A --workspace value that isn't a registered root or name refuses
// workspace-unknown and runs no gate, on-reap command or removal.
func TestCleanupRefusesAnUnknownWorkspace(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	other := probeWorkspace(t)
	gateLog := cleanupGate(t, other, "")
	ownLog := cleanupGate(t, f.root, "")

	for _, value := range []string{other, "no-such-workspace"} {
		out, _, err := runCleanupCommand(t, "--workspace", value, "--json", tgtAlpha.sessionID)
		probeWorkspaceUnknown(t, err)
		doc := decodeRefusal(t, []byte(out))
		if doc.Reason != clidoc.ReasonWorkspaceUnknown || doc.Request["workspace"] != value || doc.Request["target"] != tgtAlpha.sessionID {
			t.Errorf("%q: refusal document = %+v", value, doc)
		}
	}
	if got := readCleanupLog(t, gateLog) + readCleanupLog(t, ownLog); got != "" {
		t.Errorf("the gate ran for an unknown workspace: %q", got)
	}
	if len(f.locks) != 0 || f.procCalls != 0 {
		t.Errorf("locked %v and listed processes %d times", f.locks, f.procCalls)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// A target no session matches refuses unknown-target; one that names two
// sessions through two different identifiers refuses ambiguous-target.
// Nothing is removed either way.
func TestCleanupRefusesUnknownAndAmbiguousTargets(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	// beta's session name is alpha's instance name: a cross-class collision.
	beta := tgtBeta
	beta.sessionName = tgtAlpha.instanceName
	f.seed(t, beta)

	out, _, err := f.run(t, "--json", "zzzzzzzz")
	assertCleanupRefused(t, out, err, "zzzzzzzz", retaskUnknownTarget)

	out, _, err = f.run(t, "--json", tgtAlpha.instanceName)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.instanceName, retaskAmbiguousTarget)
	// The refusal lists the matches one per line; the document keeps each
	// of them on its one line.
	for _, id := range []string{tgtAlpha.sessionID, beta.sessionID} {
		if !strings.Contains(doc.Detail, "; session "+id+": ") {
			t.Errorf("detail = %q, want it to list session %s", doc.Detail, id)
		}
	}

	assertCleanupKeptAll(t, f, tgtAlpha)
	assertCleanupKeptAll(t, f, beta)
	if len(f.locks) != 0 {
		t.Errorf("locked %v for a target that resolved to no one session", f.locks)
	}
}

// The instance is the derived path, and a derived path cleanup can't trust
// refuses state-unknown with nothing removed: a symbolic link, a directory
// that isn't a niwa instance, or a record whose stored path disagrees.
func TestCleanupRefusesAnInstancePathItCantTrust(t *testing.T) {
	t.Run("a symbolic link", func(t *testing.T) {
		f := newCleanupFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
		f.rows = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
		linked := filepath.Join(canonicalTempDir(t), tgtAlpha.instanceName)
		makeCleanupInstance(t, linked)
		if err := os.Symlink(linked, f.inst); err != nil {
			t.Fatal(err)
		}

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
		if _, err := os.Stat(filepath.Join(linked, ".niwa", "instance.json")); err != nil {
			t.Errorf("the link's target was touched: %v", err)
		}
		if fi, err := os.Lstat(f.inst); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("the link was touched: %v", err)
		}
		if len(f.rms) != 0 || f.procCalls != 0 {
			t.Errorf("claude rm ran for %v, processes listed %d times", f.rms, f.procCalls)
		}
	})

	t.Run("not an instance", func(t *testing.T) {
		f := newCleanupFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
		f.rows = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
		writeTestFile(t, filepath.Join(f.inst, "keep.txt"), "kept\n")

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
		if _, err := os.Stat(filepath.Join(f.inst, "keep.txt")); err != nil {
			t.Errorf("the directory was touched: %v", err)
		}
		if len(f.rms) != 0 {
			t.Errorf("claude rm ran for %v", f.rms)
		}
	})

	t.Run("a stored path that disagrees", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		elsewhere := filepath.Join(canonicalTempDir(t), tgtAlpha.instanceName)
		makeCleanupInstance(t, elsewhere)
		m, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID)
		if err != nil {
			t.Fatal(err)
		}
		m.InstancePath = elsewhere
		if err := workspace.WriteSessionMapping(f.root, m); err != nil {
			t.Fatal(err)
		}
		gateLog := cleanupGate(t, f.root, "")

		// A session record that fails a check: invalid-record, as stop gives.
		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskInvalidRecord)
		if !strings.Contains(wr.Detail, f.inst) {
			t.Errorf("detail %q doesn't name the derived path %s", wr.Detail, f.inst)
		}
		// The human text quotes the stored path; the document names the
		// field and never its value.
		if !strings.Contains(err.Error(), elsewhere) {
			t.Errorf("human text %q doesn't quote the stored path %s", err.Error(), elsewhere)
		}
		if strings.Contains(doc.Detail, elsewhere) || !strings.Contains(doc.Detail, "instance path") {
			t.Errorf("document detail %q quotes the stored path or doesn't name the field", doc.Detail)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
		if _, err := os.Stat(filepath.Join(elsewhere, ".niwa", "instance.json")); err != nil {
			t.Errorf("the recorded directory was touched: %v", err)
		}
		if got := readCleanupLog(t, gateLog); got != "" {
			t.Errorf("the gate was asked: %q", got)
		}
	})
}

// A session record fault gets the word stop gives the same fault: an
// instance name niwa derives no path from refuses invalid-record, and an
// agent niwa doesn't know refuses agent-unsupported. Nothing is locked or
// removed.
func TestCleanupRecordFaultsUseStopsWords(t *testing.T) {
	cases := []struct {
		name         string
		instanceName string
		agent        string
		word         string
	}{
		{"an instance name with no derived path", "bad/name", string(agent.AgentClaude), retaskInvalidRecord},
		{"an agent niwa doesn't know", tgtAlpha.instanceName, "no-such-agent", retaskAgentUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID:    tgtAlpha.sessionID,
				InstanceName: tc.instanceName,
				Agent:        tc.agent,
				Handle:       tgtAlpha.handle,
			}); err != nil {
				t.Fatal(err)
			}

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			if len(f.locks) != 0 || f.procCalls != 0 || len(f.rms) != 0 {
				t.Errorf("locked %v, listed processes %d times and ran claude rm for %v", f.locks, f.procCalls, f.rms)
			}
			if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
				t.Errorf("the session record is gone: %v", err)
			}
		})
	}
}

// The session's own state comes first in the refusal: a running session
// refuses session-running, pointing at niwa stop; a state that can't be read
// refuses state-unknown; another session working in the instance refuses
// instance-shared. The gate isn't asked, the processes are still listed once,
// and nothing is removed.
func TestCleanupReadsTheSessionsStateFirst(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture)
		word  string
	}{
		{"a running session", func(t *testing.T, f *cleanupFixture) {
			f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
		}, cleanupSessionRunning},
		{"a job record that can't be read", func(t *testing.T, f *cleanupFixture) {
			f.job(t, tgtAlpha.sessionID, "{not json")
		}, retaskStateUnknown},
		{"an unlisted session whose job record names another", func(t *testing.T, f *cleanupFixture) {
			f.rows = nil
			f.job(t, tgtAlpha.sessionID, stopJob(tgtBeta.sessionID, stopJobStopped))
		}, retaskStateUnknown},
		{"a listing that fails", func(t *testing.T, f *cleanupFixture) {
			f.listErr = errors.New("unparseable row")
		}, retaskStateUnknown},
		{"another session working in the instance", func(t *testing.T, f *cleanupFixture) {
			f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: "eeeeeeee", SessionID: "eeeeeeee-0000-4000-8000-000000000005", Cwd: f.inst})
		}, cleanupInstanceShared},
		{"a short id another session has too", func(t *testing.T, f *cleanupFixture) {
			f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: tgtAlpha.handle, SessionID: "eeeeeeee-0000-4000-8000-000000000005"})
		}, stopShortIDShared},
		{"a session listed under another short id", func(t *testing.T, f *cleanupFixture) {
			f.rows = []removalpass.ClaudeSessionRow{{ID: "ffffffff", SessionID: tgtAlpha.sessionID}}
		}, retaskStateUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			gateLog := cleanupGate(t, f.root, "")
			tc.setup(t, f)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, _ := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			if tc.word == cleanupSessionRunning && !strings.Contains(wr.Detail, "niwa stop") {
				t.Errorf("detail %q doesn't point at niwa stop", wr.Detail)
			}
			if strings.Contains(wr.Detail, "unparseable row") {
				t.Errorf("detail %q carries the listing's own error", wr.Detail)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
			if f.procCalls != 1 {
				t.Errorf("processes listed %d times, want once", f.procCalls)
			}
			assertGateNotAsked(t, readBlockers(t, out), gateLog)
		})
	}
}

// A running session whose job directory is writable by group keeps the
// instance as session-running: the job directory's mode is no reason to
// answer anything else, and nothing about it is asked or changed.
func TestCleanupLiveSessionInAGroupWritableJobDirectoryIsSessionRunning(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
	if err := os.Chmod(jobDir, 0o775); err != nil {
		t.Fatal(err)
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, _ := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupSessionRunning)
	if strings.Contains(wr.Detail, "chmod") || strings.Contains(wr.Detail, "writable by group") {
		t.Errorf("the refusal talks about the job directory's mode: %q", wr.Detail)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
	if info, serr := os.Lstat(jobDir); serr != nil || info.Mode().Perm() != 0o775 {
		t.Errorf("the job directory's mode changed: %v (%v)", info, serr)
	}
}

// A running session's refusal suggests a stop that names the workspace root
// when cleanup was given --workspace, quoted for a shell, and one without it
// otherwise.
func TestCleanupSessionRunningHintNamesTheWorkspace(t *testing.T) {
	t.Run("with --workspace", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupSessionRunning)
		want := "niwa stop --workspace " + shellword.Token(f.root) + " " + tgtAlpha.sessionID
		if !strings.Contains(wr.Detail, want) || !strings.Contains(doc.Detail, want) {
			t.Errorf("detail %q (document %q), want it to suggest %q", wr.Detail, doc.Detail, want)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})
	t.Run("from inside the workspace", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
		chdir(t, f.root)

		out, _, err := runCleanupCommand(t, "--json", tgtAlpha.sessionID)
		wr, _ := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupSessionRunning)
		if !strings.Contains(wr.Detail, "niwa stop "+tgtAlpha.sessionID) || strings.Contains(wr.Detail, "--workspace") {
			t.Errorf("detail %q, want it to suggest niwa stop %s with no --workspace", wr.Detail, tgtAlpha.sessionID)
		}
	})
}

// A short id Claude Code lists for another session too refuses
// short-id-shared, the word stop gives, and claude rm never runs.
func TestCleanupRefusesASharedShortID(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: tgtAlpha.handle, SessionID: tgtBeta.sessionID})

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, stopShortIDShared)
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// Another session record naming the instance whose session id fails the
// check is never quoted: both texts say "another session". The record names
// an agent niwa doesn't know, so its state can't be read and it refuses.
func TestCleanupInstanceSharedLeavesAnUncheckedSessionIDOut(t *testing.T) {
	const badSID = "BAD-SHARED-SID-SENTINEL"
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	writeRawMapping(t, f.root, "zz-malformed", workspace.SessionMapping{
		SessionID:    badSID,
		InstanceName: tgtAlpha.instanceName,
		InstancePath: f.inst,
		Agent:        "no-such-agent",
	})

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	if strings.Contains(out, badSID) || strings.Contains(wr.Error(), badSID) {
		t.Errorf("the refusal quotes the unchecked session id %q: %s / %s", badSID, out, wr.Error())
	}
	if !strings.HasPrefix(wr.Detail, "niwa can't read the state of another session") || !strings.HasPrefix(doc.Detail, "niwa can't read the state of another session") {
		t.Errorf("detail %q (document %q), want it to say another session", wr.Detail, doc.Detail)
	}
	if wr.Detail != "" && (strings.Contains(wr.Detail, "unpushed") || strings.Contains(wr.Detail, "--force") || strings.Contains(wr.Detail, "discard")) {
		t.Errorf("could-not-check detail %q names held work", wr.Detail)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// A session of an agent that keeps its records is read through reap's
// sessionlist.State: one whose records can't be read refuses state-unknown.
func TestCleanupReadsAnActivityAgentThroughReapsRule(t *testing.T) {
	f := newCleanupFixture(t)
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID:    tgtDelta.sessionID,
		InstanceName: tgtDelta.instanceName,
		InstancePath: filepath.Join(f.root, tgtDelta.instanceName),
		Agent:        string(agent.AgentCodex),
		Handle:       tgtDelta.handle,
	}); err != nil {
		t.Fatal(err)
	}
	makeCleanupInstance(t, filepath.Join(f.root, tgtDelta.instanceName))

	out, _, err := f.run(t, "--json", tgtDelta.sessionID)
	assertCleanupRefused(t, out, err, tgtDelta.sessionID, retaskStateUnknown)
	assertCleanupKeptAll(t, f, tgtDelta)
	if f.procCalls != 1 {
		t.Errorf("processes listed %d times, want once", f.procCalls)
	}
}

// Each of the four refusals that guard the removal leaves everything in
// place: the instance directory, the session record and the agent entry,
// with claude rm never called.
func TestCleanupRefusesEveryCheckBeforeRemovingAnything(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture)
		word  string
	}{
		{"session-running", func(t *testing.T, f *cleanupFixture) {
			f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
		}, cleanupSessionRunning},
		{"instance-shared", func(t *testing.T, f *cleanupFixture) {
			beta := tgtBeta
			beta.instanceName = tgtAlpha.instanceName
			tgtSeed(t, f.root, beta)
			f.job(t, beta.sessionID, stopJob(beta.sessionID, stopJobIdle))
		}, cleanupInstanceShared},
		{"instance-in-use", func(t *testing.T, f *cleanupFixture) {
			f.procs = func(int) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: f.inst}}}
			}
		}, cleanupInstanceInUse},
		{"removal-gate", func(t *testing.T, f *cleanupFixture) {
			cleanupGate(t, f.root, removalpass.RemoveStepDestroy)
		}, cleanupRemovalGate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			tc.setup(t, f)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			assertCleanupKeptAll(t, f, tgtAlpha)
			if _, err := os.Stat(f.inst); err != nil {
				t.Errorf("the instance directory is gone: %v", err)
			}
		})
	}
}

// A gate that refuses only the destroy step refuses cleanup too, with its
// stated reason, cut and cleaned; it is asked with the instance's path and
// the session's id.
func TestCleanupAsksTheGateWithTheDestroyStep(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	gateLog := cleanupGate(t, f.root, removalpass.RemoveStepDestroy)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
	if !strings.Contains(wr.Detail, "held by the workspace policy") || !strings.Contains(doc.Detail, "held by the workspace policy") {
		t.Errorf("detail %q doesn't carry the gate's reason", wr.Detail)
	}
	want := fmt.Sprintf("%s %s %s\n", removalpass.RemoveStepDestroy, f.inst, tgtAlpha.sessionID)
	if got := readCleanupLog(t, gateLog); got != want {
		t.Errorf("gate log = %q, want %q", got, want)
	}
	// The one listing is the one before the gate, which decides what the gate
	// hears; the second, after the worktrees' recheck, is never reached.
	if f.procCalls != 1 {
		t.Errorf("processes listed %d times; want once, before the gate refused", f.procCalls)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// The gate's stated reason is scrubbed before either text quotes it: a
// credential-shaped string in it is masked, and the rest of the reason stays.
func TestCleanupScrubsTheGateReason(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	token := "ghp_" + strings.Repeat("A1b2", 9)
	command := fmt.Sprintf(`if [ "$NIWA_REMOVE_STEP" = %s ]; then echo 'held for %s'; exit 3; fi`, removalpass.RemoveStepDestroy, token)
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", command))

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
	for _, text := range []string{wr.Detail, doc.Detail} {
		if !strings.Contains(text, "held for") {
			t.Errorf("detail %q doesn't carry the gate's reason", text)
		}
		if strings.Contains(text, token) {
			t.Errorf("detail %q quotes the credential-shaped string", text)
		}
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// Another record naming the instance whose session is gone doesn't refuse
// the cleanup and isn't removed by it; the gate is told its id too.
func TestCleanupLeavesAGoneSharingSessionAlone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	beta := tgtBeta
	beta.instanceName = tgtAlpha.instanceName
	tgtSeed(t, f.root, beta)
	gateLog := cleanupGate(t, f.root, "")

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, beta.sessionID); err != nil {
		t.Errorf("the gone session's record was removed: %v", err)
	}
	if got := readCleanupLog(t, gateLog); !strings.Contains(got, tgtAlpha.sessionID) || !strings.Contains(got, beta.sessionID) {
		t.Errorf("gate log %q doesn't name both sessions", got)
	}
}

// cleanupCloneInto clones a fresh repository, pushed to a local remote, into
// inst/app and returns the clone. Local-path remotes are admitted on the
// scan's git calls.
func cleanupCloneInto(t *testing.T, inst string) string {
	t.Helper()
	fileRemoteRemovalEnv(t)
	remote := filepath.Join(canonicalTempDir(t), "app.git")
	passGit(t, inst, "init", "-q", "--bare", "-b", "main", remote)
	src := filepath.Join(canonicalTempDir(t), "seed")
	passGit(t, inst, "init", "-q", "-b", "main", src)
	writeTestFile(t, filepath.Join(src, "README"), "hi\n")
	passGit(t, src, "add", "README")
	passGit(t, src, "commit", "-q", "-m", "init")
	passGit(t, src, "push", "-q", remote, "main")
	clone := filepath.Join(inst, "app")
	passGit(t, inst, "clone", "-q", "file://"+remote, clone)
	// The removal rule that cleanup runs next to its scan recognizes the
	// clone's remote as the repository's own once the workspace declares it.
	declareRepoURL(t, filepath.Dir(inst), "app", "file://"+remote)
	return clone
}

// Work that isn't pushed refuses unpushed-work with the losses listed and
// nothing removed; --discard-unpushed removes the instance and lists them in
// the result.
func TestCleanupRefusesUnpushedWorkUnlessDiscarded(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	writeTestFile(t, filepath.Join(clone, "notes.txt"), "not committed\n")

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if !cleanupHasLoss(doc.Losses, "app", string(workspace.LossUntracked)) {
		t.Errorf("refusal losses = %+v, want an untracked loss in app", doc.Losses)
	}
	if doc.Records != nil {
		t.Errorf("refusal records = %+v, want none", doc.Records)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
	if _, err := os.Stat(filepath.Join(clone, "notes.txt")); err != nil {
		t.Fatalf("the unpushed work is gone after a refusal: %v", err)
	}

	out, _, err = f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup --discard-unpushed: %v", err)
	}
	res := decodeCleanupDoc(t, out)
	if !cleanupHasLoss(res.Losses, "app", string(workspace.LossUntracked)) {
		t.Errorf("result losses = %+v, want an untracked loss in app", res.Losses)
	}
	if got := cleanupOutcomes(res.Records)[cleanupRecordInstance]; got != cleanupRemoved {
		t.Errorf("instance outcome = %q, want removed", got)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
}

// cleanupRefusalLosses is the losses err's refusal document would list,
// failing the test when err isn't a cleanup refusal.
func cleanupRefusalLosses(t *testing.T, err error) []clidoc.Loss {
	t.Helper()
	var cr *cleanupRefusal
	if !errors.As(err, &cr) {
		t.Fatalf("error = %v (%T), want a cleanup refusal", err, err)
	}
	return cr.losses
}

// assertHumanTextListsLosses checks the refusal's human text, what niwa
// prints on standard error, starts with its one-line document detail and
// then holds one line per loss in verb's words, in order, and nothing else.
func assertHumanTextListsLosses(t *testing.T, err error, verb string, losses []clidoc.Loss) {
	t.Helper()
	if len(losses) == 0 {
		t.Fatal("the refusal carries no losses to list")
	}
	wr := tgtRefusal(t, err)
	lines := strings.Split(wr.Detail, "\n")
	if lines[0] != wr.DocDetail {
		t.Errorf("human text starts %q, want the document detail %q", lines[0], wr.DocDetail)
	}
	if len(lines) != len(losses)+1 {
		t.Fatalf("human text %q has %d lines, want the sentence and %d loss lines", wr.Detail, len(lines), len(losses))
	}
	for i, l := range losses {
		if want := cleanupWorkLine(verb, l); lines[i+1] != want {
			t.Errorf("loss line %d = %q, want %q", i, lines[i+1], want)
		}
	}
	if !strings.Contains(err.Error(), "\n"+cleanupWorkLine(verb, losses[0])) {
		t.Errorf("error text %q doesn't list the first loss", err.Error())
	}
}

// Without --json the unpushed-work refusal is destroy's: a line for each
// check that kept the instance, then the work the scan found under "destroy
// counted:". Under --json the document's detail is the sentence alone, and
// losses lists the scan's findings and then the held ones.
func TestCleanupUnpushedWorkRefusalListsTheWork(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	writeTestFile(t, filepath.Join(clone, "notes.txt"), "not committed\n")
	writeTestFile(t, filepath.Join(clone, "more.txt"), "not committed either\n")
	writeTestFile(t, filepath.Join(clone, "README"), "changed\n")

	out, _, err := f.run(t, tgtAlpha.sessionID)
	if out != "" {
		t.Errorf("standard output = %q, want nothing without --json", out)
	}
	var he *handRefusalError
	if !errors.As(err, &he) {
		t.Fatalf("error = %v (%T), want the hand refusal", err, err)
	}
	if he.RefusalReason() != cleanupUnpushedWork {
		t.Fatalf("refusal %q, want %s", he.RefusalReason(), cleanupUnpushedWork)
	}
	losses := he.RefusalLosses()
	if !cleanupHasLoss(losses, "app", string(workspace.LossUntracked)) || !cleanupHasLoss(losses, "app", string(workspace.LossWorkingTreeDirty)) {
		t.Fatalf("losses = %+v, want untracked and dirty work in app", losses)
	}
	for _, want := range []string{"repository check: app: untracked files: more.txt, notes.txt", "destroy counted:", "app: 1 modified or staged file: README"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal text lacks %q:\n%s", want, err.Error())
		}
	}
	if strings.Contains(err.Error(), cleanupVerbDiscarded) {
		t.Errorf("refusal text says the work was discarded:\n%s", err.Error())
	}
	assertCleanupKeptAll(t, f, tgtAlpha)

	out, _, err = f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if doc.Detail != he.RefusalDetail() || strings.Contains(doc.Detail, "\n") {
		t.Errorf("document detail = %q, want the sentence %q", doc.Detail, he.RefusalDetail())
	}
	if !reflect.DeepEqual(doc.Losses, losses) {
		t.Errorf("document losses = %+v, want %+v", doc.Losses, losses)
	}
}

// A repository whose name can't be printed safely gives losses with no repo,
// never a guessed one, and the human line then names no repository.
func TestCleanupLossesLeaveOutAnUnprintableRepoName(t *testing.T) {
	scan := workspace.InstanceScan{Repos: []workspace.RepoScan{
		{Name: "app", Losses: []workspace.Loss{{Kind: workspace.LossUntracked, Detail: "1 untracked"}}},
		{Name: "bad\x1b[2Jname", Losses: []workspace.Loss{{Kind: workspace.LossUntracked, Detail: "2 untracked"}}, Skipped: "unreadable"},
	}}
	losses := cleanupLosses(scan)
	if len(losses) != 3 {
		t.Fatalf("losses = %+v, want three", losses)
	}
	if losses[0].Repo != "app" {
		t.Errorf("loss in app has repo %q", losses[0].Repo)
	}
	for _, l := range losses[1:] {
		if l.Repo != "" {
			t.Errorf("loss %+v names a repo, want it left out", l)
		}
	}
	b, err := json.Marshal(losses[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"repo"`) {
		t.Errorf("loss document %s carries a repo member", b)
	}
	if got, want := cleanupLossLine(losses[1]), "niwa: discarded untracked work: 2 untracked"; got != want {
		t.Errorf("human line %q, want %q", got, want)
	}
	if got, want := cleanupLossLine(losses[0]), "niwa: discarded untracked work in app: 1 untracked"; got != want {
		t.Errorf("human line %q, want %q", got, want)
	}
}

// A linked worktree with changes the instance scan didn't report is dirty
// work for its changed files and untracked work for its untracked ones, each
// detail listing them, not a scan-error; a kind the instance scan already
// reported for that worktree isn't repeated; one the walk couldn't read stays
// a scan-error.
func TestCleanupWorktreeLossesNameTheChanges(t *testing.T) {
	findings := []workspace.RepoScan{
		{Name: "wt", Skipped: "the worktree has changes: changed README, untracked notes.txt"},
		{Name: "wt2", Skipped: "the worktree has changes: changed README, untracked notes.txt"},
		{Name: "locked", Skipped: "a worktree niwa won't remove on its own (locked); it goes with the instance directory"},
		// The scan already reported this one unreadable, so no second
		// scan-error is added for it.
		{Name: "unread", Skipped: "the worktree's status can't be read (exit 128); it goes with the instance directory"},
		// kept was read as a repository of its own too, and its untracked
		// file is already listed under its name.
		{Name: "kept", Skipped: "the worktree has changes: untracked notes.txt"},
	}
	listed := map[string][]string{
		"wt":   {"changed README", "untracked notes.txt"},
		"wt2":  {"changed README", "untracked notes.txt"},
		"kept": {"untracked notes.txt"},
	}
	scan := workspace.InstanceScan{Repos: []workspace.RepoScan{
		{Name: "app", Losses: []workspace.Loss{
			{Kind: workspace.LossUntracked, Detail: "1 untracked", Path: "wt2"},
			{Kind: workspace.LossScanError, Detail: "git status failed", Path: "unread"},
		}},
		{Name: "kept", Losses: []workspace.Loss{{Kind: workspace.LossUntracked, Detail: "1 untracked"}}},
	}}
	losses := cleanupWorktreeLosses(scan, findings, listed)
	want := []clidoc.Loss{
		{Repo: "wt", Kind: string(workspace.LossWorkingTreeDirty), Detail: "the worktree has changes: changed README"},
		{Repo: "wt", Kind: string(workspace.LossUntracked), Detail: "the worktree has untracked files: notes.txt"},
		{Repo: "wt2", Kind: string(workspace.LossWorkingTreeDirty), Detail: "the worktree has changes: changed README"},
		{Repo: "locked", Kind: string(workspace.LossScanError), Detail: removalpass.CleanupScanErrorDetail},
	}
	if len(losses) != len(want) {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
	for i := range want {
		if !reflect.DeepEqual(losses[i], want[i]) {
			t.Errorf("loss %d = %+v, want %+v", i, losses[i], want[i])
		}
	}
}

// A changed file and a new one left in a linked worktree inside the instance
// refuse unpushed-work with exactly one dirty loss and one untracked loss,
// both naming the worktree, none naming the clean primary repository, and
// nothing is removed.
func TestCleanupRefusesADirtyLinkedWorktree(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	scanFileRemotes(t)
	app, wt := workspaceWorktreeInstance(t, f.root, tgtAlpha.instanceName, "wt")
	writeTestFile(t, filepath.Join(wt, "notes.txt"), "not committed\n")
	writeTestFile(t, filepath.Join(wt, "README"), "changed\n")
	// A stash belongs to the repository both working trees share, so it is
	// listed once, under the repository, however the walk reaches the trees.
	writeTestFile(t, filepath.Join(app, "stashed.txt"), "stashed\n")
	passGit(t, app, "stash", "push", "-q", "-u", "-m", "kept")

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	// The refusal's held losses are the rule's keeps; this test is about
	// what the scan finds.
	doc.Losses = scanLossesOnly(doc.Losses)
	want := map[string]string{
		string(workspace.LossWorkingTreeDirty): "wt",
		string(workspace.LossUntracked):        "wt",
		string(workspace.LossStash):            "app",
	}
	if len(doc.Losses) != len(want) {
		t.Fatalf("losses = %+v, want one dirty and one untracked loss in wt and one stash in app", doc.Losses)
	}
	for _, l := range doc.Losses {
		if repo, ok := want[l.Kind]; !ok || l.Repo != repo {
			t.Errorf("loss %+v, want a dirty or untracked loss in wt or a stash in app", l)
		}
		delete(want, l.Kind)
	}
	if _, err := os.Lstat(filepath.Join(wt, "notes.txt")); err != nil {
		t.Errorf("the worktree lost its file: %v", err)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// A loss the scan found in a linked worktree inside the instance names the
// worktree, a branch or stash loss with no path names the repository, and an
// external-wt loss keeps the repository and says where the worktree is.
func TestCleanupLossesNameTheWorktree(t *testing.T) {
	scan := workspace.InstanceScan{Repos: []workspace.RepoScan{{Name: "app", Losses: []workspace.Loss{
		{Kind: workspace.LossUntracked, Detail: "1 untracked", Path: "wt"},
		{Kind: workspace.LossStash, Detail: "1 stash entry"},
		{Kind: workspace.LossExternalWorktree, Detail: "linked worktree outside instance", Path: "/elsewhere/wt"},
		// A worktree path that can't be printed leaves repo out; it isn't
		// filled with the repository's name, whose own tree may be clean.
		{Kind: workspace.LossWorkingTreeDirty, Detail: "1 modified", Path: "w\x1bt"},
		// A second worktree whose path can't be printed, with the same change:
		// both entries carry no repo and look alike, and both stay, since
		// nothing shows they are the same work.
		{Kind: workspace.LossWorkingTreeDirty, Detail: "1 modified", Path: "w\x1bt2"},
	}}, {Name: "wt", Losses: []workspace.Loss{
		// wt read as a repository of its own as well: the same work again is
		// listed once.
		{Kind: workspace.LossUntracked, Detail: "1 untracked"},
	}}}}
	want := []clidoc.Loss{
		{Repo: "wt", Kind: string(workspace.LossUntracked), Detail: "1 untracked"},
		{Repo: "app", Kind: string(workspace.LossStash), Detail: "1 stash entry"},
		{Repo: "app", Kind: string(workspace.LossExternalWorktree), Detail: "linked worktree outside instance: /elsewhere/wt"},
		{Kind: string(workspace.LossWorkingTreeDirty), Detail: "1 modified"},
		{Kind: string(workspace.LossWorkingTreeDirty), Detail: "1 modified"},
	}
	losses := cleanupLosses(scan)
	if len(losses) != len(want) {
		t.Fatalf("losses = %+v, want %+v", losses, want)
	}
	for i := range want {
		if !reflect.DeepEqual(losses[i], want[i]) {
			t.Errorf("loss %d = %+v, want %+v", i, losses[i], want[i])
		}
	}
}

// removalpass.CleanupScanWalk drops a linked worktree's own entry only when the scan
// reads it through its repository, and keeps it in every other case.
func TestCleanupScanWalkReadsAWorktreeOnce(t *testing.T) {
	instance := filepath.Join(canonicalTempDir(t), "inst")
	app := filepath.Join(instance, "app")
	wt := filepath.Join(instance, "wt")
	other := filepath.Join(instance, "other")
	passGit(t, filepath.Dir(instance), "init", "-q", "-b", "main", app)
	writeTestFile(t, filepath.Join(app, "README"), "hi\n")
	passGit(t, app, "add", "README")
	passGit(t, app, "commit", "-q", "-m", "init")
	passGit(t, app, "worktree", "add", "-q", wt, "-b", "wt-branch")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	found := removal.FindWorktrees(context.Background(), instance)
	if len(found) != 1 || found[0].Rel != "wt" {
		t.Fatalf("found = %+v, want the one worktree wt", found)
	}

	names := func(repos []workspace.WalkedRepository) []string {
		var out []string
		for _, r := range repos {
			out = append(out, r.Name)
		}
		return out
	}
	run := func(repos ...workspace.WalkedRepository) []string {
		walk := func(context.Context, string) []workspace.WalkedRepository { return repos }
		return names(removalpass.CleanupScanWalk(walk, found)(context.Background(), instance))
	}
	appRepo := workspace.WalkedRepository{Name: "app", WorkTree: app}
	wtRepo := workspace.WalkedRepository{Name: "wt", WorkTree: wt}
	// An unrelated repository walked with a work tree doesn't stand in for
	// the worktree's own.
	unrelated := filepath.Join(instance, "unrelated")
	passGit(t, filepath.Dir(instance), "init", "-q", "-b", "main", unrelated)
	unrelatedRepo := workspace.WalkedRepository{Name: "unrelated", WorkTree: unrelated}

	for _, c := range []struct {
		name  string
		repos []workspace.WalkedRepository
		want  []string
	}{
		{"read through its repository", []workspace.WalkedRepository{appRepo, wtRepo}, []string{"app"}},
		{"repository kept with a reason", []workspace.WalkedRepository{{Name: "app", Reason: "kept"}, wtRepo}, []string{"app", "wt"}},
		{"repository not walked", []workspace.WalkedRepository{wtRepo}, []string{"wt"}},
		{"only an unrelated repository walked", []workspace.WalkedRepository{unrelatedRepo, wtRepo}, []string{"unrelated", "wt"}},
		{"another tree under the worktree's name", []workspace.WalkedRepository{appRepo, {Name: "wt", WorkTree: other}}, []string{"app", "wt"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := run(c.repos...); strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("walk = %q, want %q", got, c.want)
			}
		})
	}

	// An admin directory that no longer names the worktree back (a worktree
	// moved by hand) keeps the entry: the repository's worktree list would
	// give the scan the old path.
	writeTestFile(t, filepath.Join(found[0].AdminDir, "gitdir"), filepath.Join(other, ".git")+"\n")
	if got := run(appRepo, wtRepo); strings.Join(got, ",") != "app,wt" {
		t.Errorf("walk with a stale admin directory = %q, want app and wt", got)
	}
}

// removalpass.CleanupGitDir follows a .git file to the git directory it names.
func TestCleanupGitDirFollowsAGitFile(t *testing.T) {
	dir := canonicalTempDir(t)
	gitDir := filepath.Join(dir, "real.git")
	tree := filepath.Join(dir, "tree")
	for _, d := range []string{gitDir, tree} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(tree, ".git"), "gitdir: ../real.git\n")
	got, ok := removalpass.CleanupGitDir(tree)
	want, err := os.Stat(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !os.SameFile(got, want) {
		t.Errorf("cleanupGitDir = %v, %v; want the directory the .git file names", got, ok)
	}
	writeTestFile(t, filepath.Join(tree, ".git"), "not a git file\n")
	if _, ok := removalpass.CleanupGitDir(tree); ok {
		t.Error("cleanupGitDir followed a .git file without the gitdir prefix")
	}

	// The file is read through removal's reader, which never follows a link:
	// a .git that links to a valid git file elsewhere is refused.
	elsewhere := filepath.Join(dir, "elsewhere.git")
	writeTestFile(t, elsewhere, "gitdir: "+gitDir+"\n")
	if err := os.Remove(filepath.Join(tree, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(tree, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, ok := removalpass.CleanupGitDir(tree); ok {
		t.Error("cleanupGitDir followed a .git file through a link")
	}
}

// cleanupHasLoss reports whether losses holds one of kind in repo.
func cleanupHasLoss(losses []clidoc.Loss, repo, kind string) bool {
	for _, l := range losses {
		if l.Repo == repo && l.Kind == kind {
			return true
		}
	}
	return false
}

// --discard-unpushed lets go of unpushed work only: the gate, a live process
// and a running session still refuse.
func TestCleanupDiscardUnpushedBypassesNoOtherCheck(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture)
		word  string
	}{
		{"the gate", func(t *testing.T, f *cleanupFixture) {
			cleanupGate(t, f.root, removalpass.RemoveStepDestroy)
		}, cleanupRemovalGate},
		{"a live process", func(t *testing.T, f *cleanupFixture) {
			f.procs = func(int) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: filepath.Join(f.inst, ".niwa")}}}
			}
		}, cleanupInstanceInUse},
		{"a running session", func(t *testing.T, f *cleanupFixture) {
			f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
		}, cleanupSessionRunning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			tc.setup(t, f)

			out, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			if doc.Request["discard_unpushed"] != "true" {
				t.Errorf("request = %v, want discard_unpushed true", doc.Request)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// A failure at each removal step stops there and refuses cleanup-incomplete:
// that record failed, the ones before it with their outcome and the ones
// after it not attempted. The order is the agent entry, then the instance,
// then the session record. A failed claude rm leaves the
// instance and the session record in place; a failed instance removal after
// claude rm removed the entry marks the instance failed and keeps the session
// record for a later reap. Neither claude's output nor its error reaches the
// refusal.
func TestCleanupStopsAtAFailedRemovalStep(t *testing.T) {
	cases := []struct {
		name         string
		setup        func(t *testing.T, f *cleanupFixture)
		want         map[string]string
		instanceGone bool
		rmRuns       int
	}{
		{"the agent entry", func(t *testing.T, f *cleanupFixture) {
			f.rmErr = errors.New("rm failed with a secret")
		}, map[string]string{
			cleanupRecordAgentEntry: cleanupFailed,
			cleanupRecordInstance:   cleanupNotAttempted,
			cleanupRecordSession:    cleanupNotAttempted,
		}, false, 1},
		{"the instance", failInstanceRemovalAtThirdListing, map[string]string{
			cleanupRecordAgentEntry: cleanupRemoved,
			cleanupRecordInstance:   cleanupFailed,
			cleanupRecordSession:    cleanupNotAttempted,
		}, false, 1},
		{"the session record", func(t *testing.T, f *cleanupFixture) {
			appendOnReapConfig(t, f.root, `command = "echo on-reap said this; exit 1"`)
		}, map[string]string{
			cleanupRecordInstance:   cleanupRemoved,
			cleanupRecordAgentEntry: cleanupRemoved,
			cleanupRecordSession:    cleanupFailed,
		}, true, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			tc.setup(t, f)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			got := cleanupOutcomes(doc.Records)
			for name, outcome := range tc.want {
				if got[name] != outcome {
					t.Errorf("record %s = %q, want %q (records %+v)", name, got[name], outcome, doc.Records)
				}
			}
			for _, name := range []string{cleanupRecordLaunch, cleanupRecordLineage, cleanupRecordAuthority, cleanupRecordTranscript} {
				if got[name] != cleanupKept {
					t.Errorf("record %s = %q, want kept", name, got[name])
				}
			}
			for _, leak := range []string{"claude rm printed this", "secret", "on-reap said this"} {
				if strings.Contains(out, leak) || strings.Contains(err.Error(), leak) || strings.Contains(wr.Detail, leak) {
					t.Errorf("the refusal carries %q: %s", leak, out)
				}
			}
			if len(f.rms) != tc.rmRuns || (tc.rmRuns > 0 && f.rms[0] != tgtAlpha.handle) {
				t.Errorf("claude rm ran for %v, want %d runs for %s", f.rms, tc.rmRuns, tgtAlpha.handle)
			}
			_, statErr := os.Lstat(f.inst)
			if gone := errors.Is(statErr, fs.ErrNotExist); gone != tc.instanceGone {
				t.Errorf("instance directory gone = %v, want %v", gone, tc.instanceGone)
			}
			if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
				t.Errorf("the session record is gone after a failed cleanup: %v", err)
			}
			if doc.Losses != nil {
				t.Errorf("refusal losses = %+v, want none without --discard-unpushed", doc.Losses)
			}
		})
	}
}

// failInstanceRemovalAtThirdListing makes the instance stop being one at
// the process listing the re-read after the flip makes, before claude rm, so
// its removal fails.
func failInstanceRemovalAtThirdListing(t *testing.T, f *cleanupFixture) {
	f.procs = func(n int) *removal.Listing {
		if n == 3 {
			if err := os.Remove(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
				t.Error(err)
			}
			// With the marker gone an instance holding nothing else reads as
			// a half-removed leftover, which the removal finishes; a folder
			// beside .niwa/ keeps it an instance whose marker is lost. It is
			// empty, so the last look for new work, which follows, lets it by.
			if err := os.Mkdir(filepath.Join(f.inst, "stray"), 0o755); err != nil {
				t.Error(err)
			}
		}
		return &removal.Listing{}
	}
}

// Under --discard-unpushed, a removal step that fails once the removal of
// the worktrees and the instance directory has started refuses
// cleanup-incomplete with the scanned losses: the work may already be gone,
// and no other document names it.
func TestCleanupIncompleteListsTheDiscardedWork(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture)
		want  map[string]string
	}{
		{"the instance removal fails", failInstanceRemovalAtThirdListing, map[string]string{
			cleanupRecordAgentEntry: cleanupRemoved,
			cleanupRecordInstance:   cleanupFailed,
			cleanupRecordSession:    cleanupNotAttempted,
		}},
		{"the session record fails", func(t *testing.T, f *cleanupFixture) {
			appendOnReapConfig(t, f.root, `command = "exit 1"`)
		}, map[string]string{
			cleanupRecordAgentEntry: cleanupRemoved,
			cleanupRecordInstance:   cleanupRemoved,
			cleanupRecordSession:    cleanupFailed,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			clone := cleanupCloneInto(t, f.inst)
			writeTestFile(t, filepath.Join(clone, "notes.txt"), "not committed\n")
			tc.setup(t, f)

			out, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			if !cleanupHasLoss(doc.Losses, "app", string(workspace.LossUntracked)) {
				t.Errorf("refusal losses = %+v, want an untracked loss in app", doc.Losses)
			}
			// The document's detail is the one-line sentence; the losses
			// are in their own member, not repeated in it.
			if doc.Detail != wr.DocDetail || strings.Contains(doc.Detail, "niwa: ") {
				t.Errorf("document detail = %q, want the sentence %q with no loss lines", doc.Detail, wr.DocDetail)
			}
			got := cleanupOutcomes(doc.Records)
			for name, outcome := range tc.want {
				if got[name] != outcome {
					t.Errorf("record %s = %q, want %q (records %+v)", name, got[name], outcome, doc.Records)
				}
			}
		})
	}
}

// Without --json, a cleanup-incomplete refusal under --discard-unpushed lists
// the work the scan found, one line each after its sentence: discarded once
// the instance is removed, possibly discarded when its removal failed.
func TestCleanupIncompleteNamesTheDiscardedWorkWithoutJSON(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *cleanupFixture)
		verb  string
	}{
		{"the session record fails", func(t *testing.T, f *cleanupFixture) {
			appendOnReapConfig(t, f.root, `command = "exit 1"`)
		}, cleanupVerbDiscarded},
		{"the instance removal fails", failInstanceRemovalAtThirdListing, cleanupVerbMaybeGone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			clone := cleanupCloneInto(t, f.inst)
			writeTestFile(t, filepath.Join(clone, "notes.txt"), "not committed\n")
			tc.setup(t, f)

			out, _, err := f.run(t, "--discard-unpushed", tgtAlpha.sessionID)
			if out != "" {
				t.Errorf("standard output = %q, want nothing without --json", out)
			}
			if wr := tgtRefusal(t, err); wr.State != cleanupIncomplete {
				t.Fatalf("refusal %q, want %s", wr.State, cleanupIncomplete)
			}
			losses := cleanupRefusalLosses(t, err)
			if !cleanupHasLoss(losses, "app", string(workspace.LossUntracked)) {
				t.Fatalf("losses = %+v, want an untracked loss in app", losses)
			}
			assertHumanTextListsLosses(t, err, tc.verb, losses)
		})
	}
}

// Without --discard-unpushed a cleanup-incomplete refusal lists no work: the
// human text is its sentence alone.
func TestCleanupIncompleteWithoutDiscardListsNoWork(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.rmErr = errors.New("rm failed")

	_, _, err := f.run(t, tgtAlpha.sessionID)
	wr := tgtRefusal(t, err)
	if wr.State != cleanupIncomplete {
		t.Fatalf("refusal %q, want %s", wr.State, cleanupIncomplete)
	}
	if wr.Detail != wr.DocDetail || strings.Contains(wr.Detail, "\n") {
		t.Errorf("human text %q, want the one-line sentence %q", wr.Detail, wr.DocDetail)
	}
	if losses := cleanupRefusalLosses(t, err); len(losses) != 0 {
		t.Errorf("losses = %+v, want none", losses)
	}
}

// A claude rm that fails comes before any other removal, so under
// --discard-unpushed the refusal names no work as discarded: the instance,
// its work and the session record are all still there.
func TestCleanupFailedClaudeRmDiscardsNothing(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	notes := filepath.Join(clone, "notes.txt")
	writeTestFile(t, notes, "not committed\n")
	f.rmErr = errors.New("rm failed")

	out, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	if doc.Losses != nil {
		t.Errorf("refusal losses = %+v, want none before the instance's removal started", doc.Losses)
	}
	got := cleanupOutcomes(doc.Records)
	for name, outcome := range map[string]string{
		cleanupRecordAgentEntry: cleanupFailed,
		cleanupRecordInstance:   cleanupNotAttempted,
		cleanupRecordSession:    cleanupNotAttempted,
	} {
		if got[name] != outcome {
			t.Errorf("record %s = %q, want %q (records %+v)", name, got[name], outcome, doc.Records)
		}
	}
	if _, err := os.Lstat(notes); err != nil {
		t.Errorf("the unpushed work is gone after a failed claude rm: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
		t.Errorf("the session record is gone after a failed claude rm: %v", err)
	}

	_, _, err = f.run(t, "--discard-unpushed", tgtAlpha.sessionID)
	if losses := cleanupRefusalLosses(t, err); len(losses) != 0 {
		t.Errorf("human refusal losses = %+v, want none", losses)
	}
	if wr := tgtRefusal(t, err); wr.Detail != wr.DocDetail {
		t.Errorf("human text %q, want the sentence %q alone", wr.Detail, wr.DocDetail)
	}
}

// A session that reads running again by the time claude rm runs is refused
// by the guarded claude rm itself, which lists the sessions right before the
// call, and since claude rm is the first removal, nothing is destroyed: the
// instance, its work, the agent's job record and the session record stay.
// The fixture's checks all pass on a stopped row; the row turns running at
// the second process listing, the last listing of the checks.
func TestCleanupRefusesARunningRowAtClaudeRm(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	notes := filepath.Join(clone, "notes.txt")
	writeTestFile(t, notes, "not committed\n")

	// The real guarded claude rm, so its own listing decides. It refuses
	// the running row before it vets anything or runs claude. Its error is
	// kept, because the refusal document's record names only that claude rm
	// didn't remove the entry, not why.
	var guardErrs []error
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		out, err := removalpass.RealRemoveClaudeSession(ctx, id)
		guardErrs = append(guardErrs, err)
		return out, err
	}
	// A claude that logs every call, so the refusal can't come from a
	// missing claude, and a vet or an rm that ran would show here.
	claudeLog := recordingClaudeEnv(t)
	turned, listedAfter := false, 0
	list := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if turned {
			listedAfter++
		}
		return list(ctx)
	}
	f.procs = func(n int) *removal.Listing {
		if n == 2 {
			f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
			turned = true
		}
		return &removal.Listing{}
	}

	out, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	if listedAfter != 1 {
		t.Fatalf("the sessions were listed %d times after the row turned running, want once, by the guard", listedAfter)
	}
	// The guard lists the sessions before it vets the job directory, and
	// vets it before it runs claude rm: a refusal at the listing leaves the
	// fake claude uncalled, with no vet and no rm behind it.
	if calls := readClaudeCallLog(t, claudeLog); len(calls) != 0 {
		t.Fatalf("claude was called %q; the guard should have refused the running row before any vet or rm", calls)
	}
	if doc.Reason != cleanupIncomplete {
		t.Errorf("refusal reason = %q, want %q", doc.Reason, cleanupIncomplete)
	}
	// Why it refused: the guard's own listing found the row running. That
	// refusal returns before the vet, so no vet ran either.
	if len(guardErrs) != 1 || guardErrs[0] == nil || !strings.HasSuffix(guardErrs[0].Error(), " is still running right before its removal") {
		t.Fatalf("the guard returned %v, want one refusal of the running row at its listing", guardErrs)
	}
	got := cleanupOutcomes(doc.Records)
	for name, outcome := range map[string]string{
		cleanupRecordAgentEntry: cleanupFailed,
		cleanupRecordInstance:   cleanupNotAttempted,
		cleanupRecordSession:    cleanupNotAttempted,
	} {
		if got[name] != outcome {
			t.Errorf("record %s = %q, want %q (records %+v)", name, got[name], outcome, doc.Records)
		}
	}
	if doc.Losses != nil {
		t.Errorf("refusal losses = %+v, want none: nothing was removed", doc.Losses)
	}
	if _, err := os.Lstat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Errorf("the instance is gone after the guard refused: %v", err)
	}
	if _, err := os.Lstat(notes); err != nil {
		t.Errorf("the unpushed work is gone after the guard refused: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.jobs, tgtAlpha.sessionID[:8], "state.json")); err != nil {
		t.Errorf("the agent's job record is gone after the guard refused: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
		t.Errorf("the session record is gone after the guard refused: %v", err)
	}
}

// recordingClaudeEnv points removalpass.NewClaudeEnvFunc at an environment whose only
// claude is a script that logs each call's arguments, one line per call, and
// exits 0. It returns the log's path; the log doesn't exist until a call.
func recordingClaudeEnv(t *testing.T) string {
	t.Helper()
	dir := canonicalTempDir(t)
	log := filepath.Join(canonicalTempDir(t), "claude-calls.log")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\nexit 0\n", log)
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	saved := removalpass.NewClaudeEnvFunc
	t.Cleanup(func() { removalpass.NewClaudeEnvFunc = saved })
	removalpass.NewClaudeEnvFunc = func(root, home, _ string) *removal.Env {
		return removal.NewClaudeEnv(root, home, dir)
	}
	return log
}

// readClaudeCallLog returns the calls recordingClaudeEnv's claude logged,
// none when it was never called.
func readClaudeCallLog(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("reading the claude call log: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// An agent entry already gone keeps its outcome when a later removal step
// fails: the refusal reports it already-gone, not not-attempted.
func TestCleanupIncompleteReportsAnAgentEntryAlreadyGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.rows = nil
	if err := os.RemoveAll(filepath.Join(f.jobs, tgtAlpha.sessionID[:8])); err != nil {
		t.Fatal(err)
	}
	failInstanceRemovalAtThirdListing(t, f)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	got := cleanupOutcomes(doc.Records)
	want := map[string]string{
		cleanupRecordAgentEntry: cleanupAlreadyGone,
		cleanupRecordInstance:   cleanupFailed,
		cleanupRecordSession:    cleanupNotAttempted,
	}
	for name, outcome := range want {
		if got[name] != outcome {
			t.Errorf("record %s = %q, want %q (records %+v)", name, got[name], outcome, doc.Records)
		}
	}
	if len(f.rms) != 0 {
		t.Errorf("claude rm ran for %v", f.rms)
	}
}

// The second process listing runs before the first removal and refuses with
// the first listing's words: a process that shows up in the instance refuses
// instance-in-use, a listing that can't be read state-unknown. Either way the
// agent entry, the instance and the session record stay, and claude rm never
// runs.
func TestCleanupRefusesAtTheSecondListingBeforeRemovingAnything(t *testing.T) {
	cases := []struct {
		name   string
		second func(f *cleanupFixture) *removal.Listing
		word   string
	}{
		{"a process in the instance", func(f *cleanupFixture) *removal.Listing {
			return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: f.inst}}}
		}, cleanupInstanceInUse},
		{"a listing that can't be read", func(*cleanupFixture) *removal.Listing {
			return &removal.Listing{Err: errors.New("ps failed")}
		}, retaskStateUnknown},
		{"no listing at all", func(*cleanupFixture) *removal.Listing {
			return nil
		}, retaskStateUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			f.procs = func(n int) *removal.Listing {
				if n == 1 {
					return &removal.Listing{}
				}
				return tc.second(f)
			}

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, tc.word)
			if doc.Records != nil {
				t.Errorf("refusal records = %+v, want none: nothing was removed", doc.Records)
			}
			if f.procCalls != 2 {
				t.Errorf("processes listed %d times, want 2", f.procCalls)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// A worktree whose recheck fails (here a fresh status git can't take, after
// the scan's) refuses state-unknown before the first removal: the agent
// entry, the instance, the worktree and the session record stay, claude rm
// never runs and the second process listing is never taken.
func TestCleanupRefusesAWorktreeRecheckBeforeRemovingAnything(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	scanFileRemotes(t)
	clone, wt := workspaceWorktreeInstance(t, f.root, tgtAlpha.instanceName, "wt")
	// The removal rule cleanup runs next to its scan admits only a remote
	// URL the workspace declares for the repository.
	remote := strings.TrimSpace(passGitOut(t, clone, "config", "--get", "remote.origin.url"))
	passGit(t, clone, "remote", "set-url", "origin", "file://"+remote)
	declareRepoURL(t, f.root, "app", "file://"+remote)
	fileRemoteRemovalEnv(t)
	// The worktree's second porcelain status, the recheck's fresh one after
	// the scan's, first breaks the repository's configuration, so it fails.
	breakConfigGitWrapperOn(t, "wt", filepath.Join(clone, ".git", "config"), 3)
	var removed []string
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = recordingRemover{asked: &removed}
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	if doc.Records != nil {
		t.Errorf("refusal records = %+v, want none: nothing was removed", doc.Records)
	}
	if f.procCalls != 1 {
		t.Errorf("processes listed %d times, want only the first listing", f.procCalls)
	}
	if len(removed) != 0 {
		t.Errorf("worktrees removed %q, want none", removed)
	}
	if _, err := os.Lstat(filepath.Join(wt, "README")); err != nil {
		t.Errorf("the worktree lost its files: %v", err)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// The job-directory vet claude rm makes runs among the checks, through the
// real vet, after both process listings and before the first removal: a job
// directory holding a symbolic link refuses state-unknown with the link
// named, and the instance, the agent entry, its job directory and the
// session record all stay, with no worktree removal and no claude rm.
func TestCleanupVetsTheJobDirectoryBeforeRemovingAnything(t *testing.T) {
	f := newCleanupFixture(t)
	cleanupVetFunc = removalpass.VetBeforeRemoval
	f.seed(t, tgtAlpha)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if jobs, err := removal.ResolveJobsRoot(os.LookupEnv, home); err != nil || jobs != f.jobs {
		t.Fatalf("jobs root %q (%v), want the fixture's job store %s", jobs, err, f.jobs)
	}
	jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
	link := filepath.Join(jobDir, "link")
	if err := os.Symlink(canonicalTempDir(t), link); err != nil {
		t.Fatal(err)
	}
	var removed []string
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = recordingRemover{asked: &removed}
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	if !names(wr.Detail, link) || !names(doc.Detail, link) {
		t.Errorf("detail %q doesn't name %s", wr.Detail, link)
	}
	if doc.Records != nil {
		t.Errorf("refusal records = %+v, want none: nothing was removed", doc.Records)
	}
	if f.procCalls != 2 {
		t.Errorf("processes listed %d times, want both listings before the vet", f.procCalls)
	}
	if len(removed) != 0 {
		t.Errorf("worktrees removed %q, want none", removed)
	}
	if _, err := os.Stat(filepath.Join(jobDir, "state.json")); err != nil {
		t.Errorf("the job directory was touched: %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the link was touched: %v", err)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// The vet runs only when claude rm is to remove the agent's entry, on the
// short id the session record holds; a failing vet refuses state-unknown
// with nothing removed.
func TestCleanupVetsOnlyTheEntryClaudeRmRemoves(t *testing.T) {
	t.Run("a listed entry", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		f.vetErr = errors.New("the job directory of Claude session aaaaaaaa failed its check")

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
		if len(f.vets) != 1 || f.vets[0] != tgtAlpha.handle {
			t.Errorf("vetted %v, want once for %s", f.vets, tgtAlpha.handle)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})

	// With the entry already gone there is nothing for claude rm to act on,
	// so nothing is vetted and the cleanup goes ahead.
	t.Run("an entry already gone", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		f.rows = nil
		f.vetErr = errors.New("the vet ran")
		if err := os.RemoveAll(filepath.Join(f.jobs, tgtAlpha.sessionID[:8])); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		if len(f.vets) != 0 {
			t.Errorf("vetted %v for an entry already gone", f.vets)
		}
	})
}

// A stopped session's instance directory, session record and agent entry
// are all removed; claude rm runs once, with the short id the record holds
// and never the target as given, while the instance is still there and
// before the session record goes. The launch record is kept.
func TestCleanupRemovesAStoppedSession(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
		t.Fatalf("no session record before the run: %v", err)
	}
	f.rmHook = func() {
		if _, err := os.Lstat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
			t.Errorf("claude rm ran after the instance was removed: %v", err)
		}
		if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
			t.Errorf("claude rm ran after the session record was removed: %v", err)
		}
	}

	out, _, err := f.run(t, "--json", tgtAlpha.instanceName)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	doc := decodeCleanupDoc(t, out)

	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the session record is still there: %v", err)
	}
	if len(f.rms) != 1 || f.rms[0] != tgtAlpha.handle {
		t.Errorf("claude rm ran for %v, want once for %s", f.rms, tgtAlpha.handle)
	}
	if _, err := os.Stat(filepath.Join(workspace.LaunchDir(f.root), tgtAlpha.dispatchID+".json")); err != nil {
		t.Errorf("the launch record is gone: %v", err)
	}

	got := cleanupOutcomes(doc.Records)
	want := map[string]string{
		cleanupRecordAgentEntry: cleanupRemoved,
		cleanupRecordInstance:   cleanupRemoved,
		cleanupRecordSession:    cleanupRemoved,
		cleanupRecordLaunch:     cleanupKept,
		cleanupRecordLineage:    cleanupKept,
		cleanupRecordAuthority:  cleanupKept,
		cleanupRecordTranscript: cleanupKept,
	}
	if len(doc.Records) != len(want) {
		t.Errorf("records = %+v, want %d of them", doc.Records, len(want))
	}
	for name, outcome := range want {
		if got[name] != outcome {
			t.Errorf("record %s = %q, want %q", name, got[name], outcome)
		}
	}
	for _, r := range doc.Records {
		if r.Outcome == cleanupKept && r.Reason == "" {
			t.Errorf("kept record %s has no reason", r.Name)
		}
	}
	if len(doc.Losses) != 0 {
		t.Errorf("losses = %+v, want none", doc.Losses)
	}

	allowed := map[string]bool{}
	for _, k := range []string{"dispatch_id", "session_id", "short_id", "session_name", "instance_name", "instance_path", "workspace_root", "agent"} {
		allowed[k] = true
	}
	for k := range doc.Session {
		if !allowed[k] {
			t.Errorf("session carries %q, outside the identity allow-list", k)
		}
	}
	if doc.Session["session_id"] != tgtAlpha.sessionID || doc.Session["short_id"] != tgtAlpha.handle || doc.Session["instance_path"] != f.inst {
		t.Errorf("session = %v", doc.Session)
	}
}

// Without --json the result is one line on standard output.
func TestCleanupPrintsAHumanLine(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)

	out, _, err := f.run(t, tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if !strings.HasPrefix(out, "niwa: cleaned up session "+tgtAlpha.sessionID+": ") || strings.Count(out, "\n") != 1 {
		t.Errorf("output = %q", out)
	}
}

// A session Claude Code no longer lists, with no job record left, reports
// its agent entry already-gone without running claude rm, and still has its
// instance directory and session record removed.
func TestCleanupReportsAnAgentEntryAlreadyGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.rows = nil
	if err := os.RemoveAll(filepath.Join(f.jobs, tgtAlpha.sessionID[:8])); err != nil {
		t.Fatal(err)
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)
	if got[cleanupRecordAgentEntry] != cleanupAlreadyGone || got[cleanupRecordInstance] != cleanupRemoved || got[cleanupRecordSession] != cleanupRemoved {
		t.Errorf("records = %v", got)
	}
	if len(f.rms) != 0 {
		t.Errorf("claude rm ran for %v", f.rms)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the session record is still there: %v", err)
	}
}

// With nothing left but the session record, cleanup settles it and exits 0.
func TestCleanupOfASessionWithNothingElseLeft(t *testing.T) {
	f := newCleanupFixture(t)
	tgtSeed(t, f.root, tgtAlpha)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	got := cleanupOutcomes(decodeCleanupDoc(t, out).Records)
	if got[cleanupRecordAgentEntry] != cleanupAlreadyGone || got[cleanupRecordInstance] != cleanupAlreadyGone || got[cleanupRecordSession] != cleanupRemoved {
		t.Errorf("records = %v", got)
	}
	if f.procCalls != 0 || len(f.rms) != 0 {
		t.Errorf("listed processes %d times and ran claude rm for %v with no instance", f.procCalls, f.rms)
	}
}

// A link inside the instance to a directory outside it is removed as a link:
// its target survives.
func TestCleanupLeavesALinksTargetAlone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	outside := canonicalTempDir(t)
	writeTestFile(t, filepath.Join(outside, "keep.txt"), "kept\n")
	if err := os.Symlink(outside, filepath.Join(f.inst, "outside-link")); err != nil {
		t.Fatal(err)
	}

	// The link is a file outside every repository, which the removal rule
	// keeps the instance for; --discard-unpushed lets it go.
	if _, _, err := f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Errorf("the link's target was removed: %v", err)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
}

// Values from the launch record's environment and settings document never
// appear in a result, a refusal, a human line or standard error.
func TestCleanupNeverPrintsLaunchRecordValues(t *testing.T) {
	const envMark, settingsMark = "sentinel-env-5d1e", "sentinel-settings-8b7c"
	f := newCleanupFixture(t)
	alpha := tgtAlpha
	alpha.withLaunch = false
	f.seed(t, alpha)
	if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID:   tgtAlpha.dispatchID,
		SessionID:    tgtAlpha.sessionID,
		Agent:        string(agent.AgentClaude),
		InstanceName: tgtAlpha.instanceName,
		SessionName:  tgtAlpha.sessionName,
		Settings:     `{"env":{"CLEANUP_TEST_SETTING":"` + settingsMark + `"}}`,
		Env:          map[string]string{"CLEANUP_TEST_MARK": envMark},
		WrittenAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	var seen []string
	collect := func(out, errOut string, err error) {
		seen = append(seen, out, errOut)
		if err != nil {
			seen = append(seen, err.Error())
			var wr *workerRefusal
			if errors.As(err, &wr) {
				seen = append(seen, wr.Detail)
			}
		}
	}

	f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	collect(f.run(t, "--json", tgtAlpha.sessionID))
	collect(f.run(t, tgtAlpha.sessionID))

	f.rows = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	f.procs = func(int) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: f.inst}}}
	}
	collect(f.run(t, "--json", tgtAlpha.sessionID))

	f.procs = nil
	collect(f.run(t, "--json", tgtAlpha.sessionID))

	for _, s := range seen {
		for _, mark := range []string{envMark, settingsMark} {
			if strings.Contains(s, mark) {
				t.Errorf("output carries the launch record's value %q: %s", mark, s)
			}
		}
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the last run didn't clean up: %v", err)
	}
}

// cleanupNiwaWorktree clones a pushed repository into inst/app and adds a
// clean linked worktree of it at inst/.niwa/worktrees/<name>, where niwa's
// WorktreeCreate hook makes one, on a branch pushed with its upstream set. It
// returns the worktree's path.
func cleanupNiwaWorktree(t *testing.T, inst, name string) string {
	t.Helper()
	clone := filepath.Join(inst, "app")
	if _, err := os.Lstat(clone); errors.Is(err, fs.ErrNotExist) {
		clone = cleanupCloneInto(t, inst)
	}
	parent := filepath.Join(inst, ".niwa", "worktrees")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(parent, name)
	passGit(t, clone, "worktree", "add", "-q", wt, "-b", name+"-branch", "main")
	passGit(t, clone, "push", "-q", "-u", "origin", name+"-branch")
	return wt
}

// measuredClaudeRm makes the fixture's claude rm follow Claude Code's
// measured rule: it keeps the session's entry (fails) while any of the
// worktree paths originals exists, and removes it once they are all gone. It
// never looks anywhere else. rmHook still runs first, inside the call.
func measuredClaudeRm(f *cleanupFixture, originals ...string) {
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		f.rms = append(f.rms, id)
		if f.rmHook != nil {
			f.rmHook()
		}
		for _, p := range originals {
			if _, err := os.Lstat(p); err == nil {
				return "", fmt.Errorf("claude rm kept session %s: its worktree %s still exists", id, p)
			}
		}
		return "", nil
	}
}

// A finished worker whose clean, pushed niwa worktree still exists at
// <instance>/.niwa/worktrees/<repo>-<id> is cleaned up in one run: claude rm,
// which keeps an entry while the worktree path exists, removes it, and the
// agent entry, the instance and the session record are all removed.
func TestCleanupRemovesAWorkerWhoseNiwaWorktreeStillExists(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	measuredClaudeRm(f, wt)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			t.Fatalf("cleanup refused %s: %s", wr.State, wr.Detail)
		}
		t.Fatalf("cleanup: %v", err)
	}
	doc := decodeCleanupDoc(t, out)
	got := cleanupOutcomes(doc.Records)
	for _, name := range []string{cleanupRecordAgentEntry, cleanupRecordInstance, cleanupRecordSession} {
		if got[name] != cleanupRemoved {
			t.Errorf("record %s = %q, want removed (records %+v)", name, got[name], doc.Records)
		}
	}
	if len(f.rms) != 1 || f.rms[0] != tgtAlpha.handle {
		t.Errorf("claude rm ran for %v, want once for %s", f.rms, tgtAlpha.handle)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the session record is still there: %v", err)
	}
}

// cleanupAsideJournal is the instance's journal path.
func cleanupAsideJournal(f *cleanupFixture) string {
	return filepath.Join(f.inst, ".niwa", asideJournalName)
}

// readCleanupAsideJournal decodes the instance's journal, failing the test
// when it can't be read.
func readCleanupAsideJournal(t *testing.T, f *cleanupFixture) []asidePair {
	t.Helper()
	data, err := os.ReadFile(cleanupAsideJournal(f))
	if err != nil {
		t.Fatalf("read the journal: %v", err)
	}
	var j asideJournal
	if err := json.Unmarshal(data, &j); err != nil {
		t.Fatalf("decode the journal %q: %v", data, err)
	}
	if j.Version != asideJournalVersion {
		t.Errorf("journal version = %d, want %d", j.Version, asideJournalVersion)
	}
	return j.Pairs
}

// assertNoCleanupAsideJournal checks the instance holds no journal.
func assertNoCleanupAsideJournal(t *testing.T, f *cleanupFixture) {
	t.Helper()
	if _, err := os.Lstat(cleanupAsideJournal(f)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a journal is in the instance: %v", err)
	}
}

// assertCleanupPath checks something is at p, or nothing when want is false.
func assertCleanupPath(t *testing.T, p string, want bool) {
	t.Helper()
	_, err := os.Lstat(p)
	switch {
	case want && err != nil:
		t.Errorf("%s isn't there: %v", p, err)
	case !want && !errors.Is(err, fs.ErrNotExist):
		t.Errorf("%s is there, want it gone (%v)", p, err)
	}
}

// countCleanupAsideRenames counts the moves aside and back cleanup makes,
// passing each to the real rename.
func countCleanupAsideRenames(t *testing.T) *int {
	t.Helper()
	n := 0
	prev := asideRenameFunc
	asideRenameFunc = func(fromDir int, from string, toDir int, to string) error {
		n++
		return prev(fromDir, from, toDir, to)
	}
	t.Cleanup(func() { asideRenameFunc = prev })
	return &n
}

// assertCleanupRefusalMembers checks out's refusal document carries only the
// members a cleanup-incomplete refusal carried before worktrees were moved
// aside, and those in also.
func assertCleanupRefusalMembers(t *testing.T, out string, also ...string) {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	allowed := map[string]bool{"schema": true, "command": true, "request": true, "reason": true, "detail": true, "losses": true, "records": true, "removal_answer": true}
	for _, k := range also {
		allowed[k] = true
	}
	for k := range raw {
		if !allowed[k] {
			t.Errorf("refusal document carries member %q", k)
		}
	}
}

// Inside claude rm, the worktree's original path is gone, its moved-aside
// path is in the same parent directory, and the journal, already written
// before the first rename, lists both paths.
func TestCleanupMovesTheWorktreeAsideForClaudeRm(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	measuredClaudeRm(f, wt)
	aside := wt + asideSuffix

	renames := 0
	prev := asideRenameFunc
	asideRenameFunc = func(fromDir int, from string, toDir int, to string) error {
		if renames == 0 {
			if _, err := os.Lstat(cleanupAsideJournal(f)); err != nil {
				t.Errorf("the journal isn't on disk before the first rename: %v", err)
			}
		}
		renames++
		return prev(fromDir, from, toDir, to)
	}
	t.Cleanup(func() { asideRenameFunc = prev })

	inside := false
	f.rmHook = func() {
		inside = true
		assertCleanupPath(t, wt, false)
		assertCleanupPath(t, aside, true)
		pairs := readCleanupAsideJournal(t, f)
		if len(pairs) != 1 || pairs[0] != (asidePair{Original: wt, Aside: aside}) {
			t.Errorf("journal pairs = %+v, want %s -> %s", pairs, wt, aside)
		}
	}

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if !inside {
		t.Fatal("claude rm never ran")
	}
	if renames != 2 {
		t.Errorf("renames = %d, want one aside and one back", renames)
	}
}

// With two linked worktrees both original paths are gone inside claude rm
// and the journal lists both pairs; a successful run removes both with the
// instance.
func TestCleanupMovesEveryWorktreeAside(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	one := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	two := cleanupNiwaWorktree(t, f.inst, "app-3c4d")
	measuredClaudeRm(f, one, two)
	f.rmHook = func() {
		assertCleanupPath(t, one, false)
		assertCleanupPath(t, two, false)
		pairs := readCleanupAsideJournal(t, f)
		want := []asidePair{{Original: one, Aside: one + asideSuffix}, {Original: two, Aside: two + asideSuffix}}
		if len(pairs) != 2 || pairs[0] != want[0] || pairs[1] != want[1] {
			t.Errorf("journal pairs = %+v, want %+v", pairs, want)
		}
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if got := cleanupOutcomes(decodeCleanupDoc(t, out).Records); got[cleanupRecordInstance] != cleanupRemoved {
		t.Errorf("records = %v", got)
	}
	assertCleanupPath(t, f.inst, false)
}

// Work in a linked worktree that isn't committed, or is committed and not
// pushed, refuses unpushed-work before anything moves: claude rm never runs,
// no journal is written, and the worktree, the instance and the session
// record stay where they are.
func TestCleanupMovesNothingForUnpushedWork(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(t *testing.T, wt string)
	}{
		{"uncommitted", func(t *testing.T, wt string) {
			writeTestFile(t, filepath.Join(wt, "README"), "changed\n")
		}},
		{"unpushed", func(t *testing.T, wt string) {
			writeTestFile(t, filepath.Join(wt, "more.txt"), "committed\n")
			passGit(t, wt, "add", "more.txt")
			passGit(t, wt, "commit", "-q", "-m", "not pushed")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
			measuredClaudeRm(f, wt)
			renames := countCleanupAsideRenames(t)
			tc.make(t, wt)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertNoCleanupAsideJournal(t, f)
			assertCleanupPath(t, wt, true)
			if *renames != 0 {
				t.Errorf("renames = %d, want none", *renames)
			}
		})
	}
}

// A before-removal gate that refuses refuses as it always has: claude rm
// never runs, nothing moves and no journal is written.
func TestCleanupMovesNothingWhenTheGateRefuses(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	measuredClaudeRm(f, wt)
	renames := countCleanupAsideRenames(t)
	cleanupGate(t, f.root, removalpass.RemoveStepDestroy)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
	assertCleanupKeptAll(t, f, tgtAlpha)
	assertNoCleanupAsideJournal(t, f)
	assertCleanupPath(t, wt, true)
	if *renames != 0 {
		t.Errorf("renames = %d, want none", *renames)
	}
}

// A worktree cleanup leaves to go with the instance directory (here a
// locked one, under --discard-unpushed) stays at its original path inside
// claude rm, while the one cleanup removes itself is moved aside.
func TestCleanupLeavesAWorktreeThatGoesWithTheInstanceInPlace(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	locked := cleanupNiwaWorktree(t, f.inst, "app-5e6f")
	passGit(t, filepath.Join(f.inst, "app"), "worktree", "lock", locked)
	measuredClaudeRm(f, wt)
	inside := false
	f.rmHook = func() {
		inside = true
		assertCleanupPath(t, locked, true)
		assertCleanupPath(t, locked+asideSuffix, false)
		assertCleanupPath(t, wt, false)
		if pairs := readCleanupAsideJournal(t, f); len(pairs) != 1 || pairs[0].Original != wt {
			t.Errorf("journal pairs = %+v, want only %s", pairs, wt)
		}
	}

	if _, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if !inside {
		t.Fatal("claude rm never ran")
	}
	assertCleanupPath(t, f.inst, false)
}

// With the agent entry already gone, or the instance directory gone, nothing
// moves aside and no journal is written.
func TestCleanupMovesNothingWithoutAnEntryOrAnInstance(t *testing.T) {
	t.Run("entry already gone", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		cleanupNiwaWorktree(t, f.inst, "app-1a2b")
		f.rows = nil
		if err := os.RemoveAll(filepath.Join(f.jobs, tgtAlpha.sessionID[:8])); err != nil {
			t.Fatal(err)
		}
		renames := countCleanupAsideRenames(t)
		if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		if *renames != 0 {
			t.Errorf("renames = %d, want none", *renames)
		}
	})
	t.Run("instance gone", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		if err := os.RemoveAll(f.inst); err != nil {
			t.Fatal(err)
		}
		renames := countCleanupAsideRenames(t)
		if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		if *renames != 0 {
			t.Errorf("renames = %d, want none", *renames)
		}
		if len(f.rms) != 1 {
			t.Errorf("claude rm ran for %v, want once", f.rms)
		}
	})
}

// A claude rm that always keeps the entry refuses cleanup-incomplete with
// nothing removed: the worktree is back at its original path with its files
// as they were, no journal is left, and the detail says the worktrees are
// back in place and names claude rm <short id> and niwa cleanup.
func TestCleanupPutsTheWorktreeBackWhenClaudeRmFails(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	f.rmErr = errors.New("rm failed")

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	assertCleanupRefusalMembers(t, out)
	assertCleanupFailedAtTheEntry(t, doc)
	assertCleanupWorktreeBack(t, f, wt)
	for _, want := range []string{"back in place", "niwa cleanup " + tgtAlpha.handle} {
		if !strings.Contains(wr.Detail, want) || !strings.Contains(doc.Detail, want) {
			t.Errorf("detail %q doesn't say %q", doc.Detail, want)
		}
	}
}

// assertCleanupFailedAtTheEntry checks the refusal's records: the agent
// entry failed, the instance and the session record not attempted.
func assertCleanupFailedAtTheEntry(t *testing.T, doc clidoc.Refusal) {
	t.Helper()
	got := cleanupOutcomes(doc.Records)
	for name, outcome := range map[string]string{
		cleanupRecordAgentEntry: cleanupFailed,
		cleanupRecordInstance:   cleanupNotAttempted,
		cleanupRecordSession:    cleanupNotAttempted,
	} {
		if got[name] != outcome {
			t.Errorf("record %s = %q, want %q (records %+v)", name, got[name], outcome, doc.Records)
		}
	}
}

// assertCleanupWorktreeBack checks wt is back at its original path with its
// README as the clone made it, nothing is at its moved-aside path, no
// journal is left, and the instance and the session record stay.
func assertCleanupWorktreeBack(t *testing.T, f *cleanupFixture, wt string) {
	t.Helper()
	if data, err := os.ReadFile(filepath.Join(wt, "README")); err != nil || string(data) != "hi\n" {
		t.Errorf("the worktree's README = %q, %v; want it back unchanged", data, err)
	}
	assertCleanupPath(t, wt+asideSuffix, false)
	assertNoCleanupAsideJournal(t, f)
	assertCleanupPath(t, filepath.Join(f.inst, ".niwa", "instance.json"), true)
	if _, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID); err != nil {
		t.Errorf("the session record is gone: %v", err)
	}
}

// A claude rm that cancels the run's context and returns a time-limit error
// ends as an always-failing one does: every worktree back, no journal, the
// same refusal.
func TestCleanupPutsTheWorktreeBackAfterAClaudeRmTimeLimit(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) {
		cancel()
		return "", fmt.Errorf("claude rm didn't finish in time: %w", context.DeadlineExceeded)
	}

	cmd := newCleanupCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{"--workspace", f.root, "--json", tgtAlpha.sessionID})
	err := cmd.ExecuteContext(ctx)

	wr, doc := assertCleanupRefused(t, out.String(), err, tgtAlpha.sessionID, cleanupIncomplete)
	assertCleanupFailedAtTheEntry(t, doc)
	assertCleanupWorktreeBack(t, f, wt)
	for _, want := range []string{"back in place", "niwa cleanup " + tgtAlpha.handle} {
		if !strings.Contains(wr.Detail, want) {
			t.Errorf("detail %q doesn't say %q", wr.Detail, want)
		}
	}
}

// A claude rm that removes the entry and then leaves a file at the
// worktree's original path refuses cleanup-incomplete with the entry
// removed, the instance failed and the session record not attempted. The
// instance, the moved-aside worktree and the journal all stay, and the detail
// names both paths.
func TestCleanupNamesAWorktreeItCantPutBack(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	f.rmHook = func() { writeTestFile(t, wt, "in the way\n") }

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	assertCleanupRefusalMembers(t, out)
	got := cleanupOutcomes(doc.Records)
	for name, outcome := range map[string]string{
		cleanupRecordAgentEntry: cleanupRemoved,
		cleanupRecordInstance:   cleanupFailed,
		cleanupRecordSession:    cleanupNotAttempted,
	} {
		if got[name] != outcome {
			t.Errorf("record %s = %q, want %q (records %+v)", name, got[name], outcome, doc.Records)
		}
	}
	assertCleanupPath(t, filepath.Join(f.inst, ".niwa", "instance.json"), true)
	assertCleanupPath(t, wt+asideSuffix, true)
	if pairs := readCleanupAsideJournal(t, f); len(pairs) != 1 || pairs[0].Original != wt {
		t.Errorf("journal pairs = %+v, want %s", pairs, wt)
	}
	for _, p := range []string{wt + asideSuffix, wt} {
		if !strings.Contains(wr.Detail, asideShow(p)) {
			t.Errorf("detail %q doesn't name %s", wr.Detail, p)
		}
	}
}

// With two worktrees and a claude rm that blocks only the first one's
// original path, the second is back, the journal lists only the first pair
// and the detail names its two paths, whether claude rm removed the entry or
// kept it.
func TestCleanupPutsBackEveryWorktreeItCan(t *testing.T) {
	for _, tc := range []struct {
		name            string
		rmErr           error
		entry, instance string
	}{
		{"entry removed", nil, cleanupRemoved, cleanupFailed},
		{"entry kept", errors.New("rm failed"), cleanupFailed, cleanupNotAttempted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			one := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
			two := cleanupNiwaWorktree(t, f.inst, "app-3c4d")
			f.rmErr = tc.rmErr
			f.rmHook = func() { writeTestFile(t, one, "in the way\n") }

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			got := cleanupOutcomes(doc.Records)
			if got[cleanupRecordAgentEntry] != tc.entry || got[cleanupRecordInstance] != tc.instance || got[cleanupRecordSession] != cleanupNotAttempted {
				t.Errorf("records = %v", got)
			}
			assertCleanupPath(t, filepath.Join(two, "README"), true)
			assertCleanupPath(t, two+asideSuffix, false)
			if pairs := readCleanupAsideJournal(t, f); len(pairs) != 1 || pairs[0] != (asidePair{Original: one, Aside: one + asideSuffix}) {
				t.Errorf("journal pairs = %+v, want only %s", pairs, one)
			}
			for _, p := range []string{one + asideSuffix, one} {
				if !strings.Contains(wr.Detail, asideShow(p)) {
					t.Errorf("detail %q doesn't name %s", wr.Detail, p)
				}
			}
		})
	}
}

// A journal that can't be written refuses with nothing removed and nothing
// moved, and claude rm never runs. A move that fails part way puts back the
// worktrees already moved, and claude rm never runs either.
func TestCleanupRefusesAMoveThatFails(t *testing.T) {
	t.Run("journal", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("a directory's mode doesn't stop root writing in it")
		}
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
		niwaDir := filepath.Join(f.inst, ".niwa")
		if err := os.Chmod(niwaDir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(niwaDir, 0o755) })

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
		assertCleanupNothingAttempted(t, doc)
		assertCleanupKeptAll(t, f, tgtAlpha)
		assertCleanupPath(t, filepath.Join(wt, "README"), true)
		if !strings.Contains(wr.Detail, "nothing was removed") {
			t.Errorf("detail %q doesn't say nothing was removed", wr.Detail)
		}
	})
	t.Run("part way", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		one := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
		two := cleanupNiwaWorktree(t, f.inst, "app-3c4d")
		calls := 0
		prev := asideRenameFunc
		asideRenameFunc = func(fromDir int, from string, toDir int, to string) error {
			calls++
			if calls == 2 {
				return &fs.PathError{Op: "rename", Path: from, Err: errors.New("injected")}
			}
			return prev(fromDir, from, toDir, to)
		}
		t.Cleanup(func() { asideRenameFunc = prev })

		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
		assertCleanupNothingAttempted(t, doc)
		assertCleanupKeptAll(t, f, tgtAlpha)
		for _, wt := range []string{one, two} {
			assertCleanupPath(t, filepath.Join(wt, "README"), true)
			assertCleanupPath(t, wt+asideSuffix, false)
		}
		assertNoCleanupAsideJournal(t, f)
		if !strings.Contains(wr.Detail, "nothing was removed") {
			t.Errorf("detail %q doesn't say nothing was removed", wr.Detail)
		}
	})
}

// scanLossesOnly is losses without the ones of kind held.
func scanLossesOnly(losses []clidoc.Loss) []clidoc.Loss {
	var out []clidoc.Loss
	for _, l := range losses {
		if l.Kind != string(workspace.LossHeld) {
			out = append(out, l)
		}
	}
	return out
}

// assertCleanupNothingAttempted checks the refusal's records: the agent
// entry, the instance and the session record all not attempted.
func assertCleanupNothingAttempted(t *testing.T, doc clidoc.Refusal) {
	t.Helper()
	got := cleanupOutcomes(doc.Records)
	for _, name := range []string{cleanupRecordAgentEntry, cleanupRecordInstance, cleanupRecordSession} {
		if got[name] != cleanupNotAttempted {
			t.Errorf("record %s = %q, want not-attempted (records %+v)", name, got[name], doc.Records)
		}
	}
}

// A regular file, or a symbolic link, already at <original>.cleanup-aside
// sends the worktree to <original>.cleanup-aside-2, and what was there is
// unchanged after the run.
func TestCleanupNeverReplacesWhatIsAtTheAsideName(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
			taken := wt + asideSuffix
			target := filepath.Join(t.TempDir(), "elsewhere")
			if kind == "file" {
				writeTestFile(t, taken, "someone else's\n")
			} else if err := os.Symlink(target, taken); err != nil {
				t.Fatal(err)
			}
			f.rmErr = errors.New("rm failed")
			f.rmHook = func() {
				assertCleanupPath(t, wt+asideSuffix+"-2", true)
				assertCleanupPath(t, wt, false)
			}

			// What sits at the aside name is a file outside every
			// repository, which the rule keeps the instance for.
			out, _, err := f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			assertCleanupPath(t, filepath.Join(wt, "README"), true)
			if kind == "file" {
				if data, err := os.ReadFile(taken); err != nil || string(data) != "someone else's\n" {
					t.Errorf("the file at the aside name = %q, %v", data, err)
				}
			} else if got, err := os.Readlink(taken); err != nil || got != target {
				t.Errorf("the link at the aside name = %q, %v; want %s", got, err, target)
			}
		})
	}
}

// seedCleanupAside leaves the instance as a run that stopped between the
// move and the restore would: each worktree in moved renamed to its
// moved-aside path and a journal listing pairs.
func seedCleanupAside(t *testing.T, f *cleanupFixture, moved []string, pairs []asidePair) {
	t.Helper()
	for _, wt := range moved {
		if err := os.Rename(wt, wt+asideSuffix); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal(asideJournal{Version: asideJournalVersion, Pairs: pairs})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, cleanupAsideJournal(f), string(data))
}

// A journal and a moved-aside worktree whose original path is free, left by
// a run that stopped part way, are put back before any check runs: the
// worktree is at its original path by the first process listing, the
// journal is removed, and the cleanup succeeds.
func TestCleanupRecoversAWorktreeAPreviousRunLeftAside(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	measuredClaudeRm(f, wt)
	seedCleanupAside(t, f, []string{wt}, []asidePair{{Original: wt, Aside: wt + asideSuffix}})
	f.procs = func(n int) *removal.Listing {
		if n == 1 {
			assertCleanupPath(t, filepath.Join(wt, "README"), true)
			assertNoCleanupAsideJournal(t, f)
		}
		return &removal.Listing{}
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if got := cleanupOutcomes(decodeCleanupDoc(t, out).Records); got[cleanupRecordInstance] != cleanupRemoved {
		t.Errorf("records = %v", got)
	}
	assertCleanupPath(t, f.inst, false)
}

// A journal's pair is put back before the gate is asked, so a gate that
// refuses leaves the worktree at its original path and the refusal is the
// gate's.
func TestCleanupRecoversBeforeTheGate(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	seedCleanupAside(t, f, []string{wt}, []asidePair{{Original: wt, Aside: wt + asideSuffix}})
	cleanupGate(t, f.root, removalpass.RemoveStepDestroy)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
	assertCleanupPath(t, filepath.Join(wt, "README"), true)
	assertCleanupPath(t, wt+asideSuffix, false)
	assertNoCleanupAsideJournal(t, f)
}

// A journal whose pair is already back is removed and the cleanup succeeds.
func TestCleanupRemovesAJournalWhosePairsAreBack(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	measuredClaudeRm(f, wt)
	seedCleanupAside(t, f, nil, []asidePair{{Original: wt, Aside: wt + asideSuffix}})

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	assertCleanupPath(t, f.inst, false)
}

// A journal pair whose original path is taken, or whose two paths are both
// absent, refuses cleanup-incomplete before claude rm with nothing removed;
// the journal stays, listing only the pairs not back, and the detail names
// both paths of each. A pair in the same journal that can be put back is.
func TestCleanupRefusesAJournalPairItCantPutBack(t *testing.T) {
	for _, tc := range []string{"taken", "missing"} {
		t.Run(tc, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			stuck := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
			good := cleanupNiwaWorktree(t, f.inst, "app-3c4d")
			bad := asidePair{Original: stuck, Aside: stuck + asideSuffix}
			moved := []string{good}
			if tc == "taken" {
				// Both paths exist: a copy at the moved-aside path.
				if err := os.Mkdir(bad.Aside, 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				// Both paths absent: the pair names a worktree that isn't there.
				bad = asidePair{Original: stuck + "-gone", Aside: stuck + "-gone" + asideSuffix}
			}
			seedCleanupAside(t, f, moved, []asidePair{bad, {Original: good, Aside: good + asideSuffix}})

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			// It comes before every check, so the document names them.
			assertCleanupRefusalMembers(t, out, "blockers", "not_checked")
			assertCleanupNothingAttempted(t, doc)
			assertCleanupKeptAll(t, f, tgtAlpha)
			if pairs := readCleanupAsideJournal(t, f); len(pairs) != 1 || pairs[0] != bad {
				t.Errorf("journal pairs = %+v, want only %+v", pairs, bad)
			}
			for _, p := range []string{bad.Original, bad.Aside} {
				if !strings.Contains(wr.Detail, asideShow(p)) {
					t.Errorf("detail %q doesn't name %s", wr.Detail, p)
				}
			}
			assertCleanupPath(t, filepath.Join(good, "README"), true)
			assertCleanupPath(t, good+asideSuffix, false)
		})
	}
}

// A journal that doesn't parse, or names a path outside the instance, a path
// with .., or a path through a symbolic link, refuses cleanup-incomplete,
// moves nothing, removes nothing, and names only the journal.
func TestCleanupRefusesAJournalItWontTrust(t *testing.T) {
	for _, tc := range []struct {
		name    string
		journal func(f *cleanupFixture, wt string) string
	}{
		{"unparseable", func(*cleanupFixture, string) string { return "{not json" }},
		{"outside", func(*cleanupFixture, string) string {
			out := filepath.Join(canonicalTempDir(t), "wt")
			return fmt.Sprintf(`{"version":1,"pairs":[{"original":%q,"aside":%q}]}`, out, out+asideSuffix)
		}},
		{"dot-dot", func(f *cleanupFixture, wt string) string {
			p := filepath.Join(f.inst, ".niwa", "worktrees") + "/../worktrees/app-1a2b"
			return fmt.Sprintf(`{"version":1,"pairs":[{"original":%q,"aside":%q}]}`, p, p+asideSuffix)
		}},
		{"symlink", func(f *cleanupFixture, wt string) string {
			link := filepath.Join(f.inst, ".niwa", "link")
			if err := os.Symlink(filepath.Join(f.inst, ".niwa", "worktrees"), link); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(link, "app-1a2b")
			return fmt.Sprintf(`{"version":1,"pairs":[{"original":%q,"aside":%q}]}`, p, p+asideSuffix)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
			if err := os.Rename(wt, wt+asideSuffix); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, cleanupAsideJournal(f), tc.journal(f, wt))

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			assertCleanupNothingAttempted(t, doc)
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertCleanupPath(t, wt+asideSuffix, true)
			assertCleanupPath(t, wt, false)
			if !strings.Contains(wr.Detail, asideShow(cleanupAsideJournal(f))) {
				t.Errorf("detail %q doesn't name the journal", wr.Detail)
			}
			if strings.Contains(wr.Detail, "app-1a2b") {
				t.Errorf("detail %q names a path from the journal", wr.Detail)
			}
		})
	}
}

// A moved-aside directory under .niwa/worktrees that no journal pair lists,
// with no journal at all or with one that lists something else, refuses
// cleanup-incomplete naming it, and nothing moves or is removed.
func TestCleanupRefusesAnUnlistedAsideEntry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		suffix string
		other  bool
	}{
		{"no journal", asideSuffix, false},
		{"numbered, no journal", asideSuffix + "-3", false},
		{"journal lists another", asideSuffix, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
			entry := wt + tc.suffix
			if err := os.Rename(wt, entry); err != nil {
				t.Fatal(err)
			}
			if tc.other {
				other := filepath.Join(f.inst, ".niwa", "worktrees", "app-9z9z")
				seedCleanupAside(t, f, nil, []asidePair{{Original: other, Aside: other + asideSuffix}})
			}

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
			assertCleanupNothingAttempted(t, doc)
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertCleanupPath(t, entry, true)
			if !strings.Contains(wr.Detail, asideShow(entry)) {
				t.Errorf("detail %q doesn't name %s", wr.Detail, entry)
			}
		})
	}
}

// The success output is as it was before worktrees were moved aside: the
// human line and the document carry the same words and members.
func TestCleanupSuccessOutputIsUnchangedByTheMoveAside(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	measuredClaudeRm(f, wt)

	out, _, err := f.run(t, tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	want := "niwa: cleaned up session " + tgtAlpha.sessionID + ": agent entry removed, instance removed, session record removed; the launch record, lineage, authority copy and transcript are kept\n"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}
