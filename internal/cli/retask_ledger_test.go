package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests of the session-state ledger: every prompt niwa puts into an
// existing transcript is recorded before it is sent, and the activity read
// never counts the turn it claims as a person's.

// ledgerDeliverer is a fake deliverer: it records the ledger as it stood
// when Deliver was called, then either fails or hands over to the real wake,
// which the stub answers.
type ledgerDeliverer struct {
	root, sessionID string
	fail            error
	calls           *int
	seen            *[]workspace.LedgerEntry
	real            deliverer
}

func (d ledgerDeliverer) Accepts(s workerState, kind string) bool { return d.real.Accepts(s, kind) }

func (d ledgerDeliverer) Deliver(ctx context.Context, s workerSnapshot, prompt string, out io.Writer) error {
	*d.calls++
	if st, err := workspace.ReadSessionState(d.root, d.sessionID); err == nil {
		*d.seen = st.Ledger
	}
	if d.fail != nil {
		return d.fail
	}
	return d.real.Deliver(ctx, s, prompt, out)
}

// installLedgerDeliverer puts a ledgerDeliverer in place of the agent's.
func installLedgerDeliverer(t *testing.T, rf *retaskFixture, fail error) (*int, *[]workspace.LedgerEntry) {
	t.Helper()
	calls := 0
	var seen []workspace.LedgerEntry
	prev := retaskDelivererFor
	retaskDelivererFor = func(spec agentplan.LaunchSpec) deliverer {
		return ledgerDeliverer{root: rf.root, sessionID: resumeTestSessionID, fail: fail, calls: &calls, seen: &seen, real: prev(spec)}
	}
	t.Cleanup(func() { retaskDelivererFor = prev })
	return &calls, &seen
}

// ledgerOf reads the session's ledger; a session with no state file has none.
func ledgerOf(t *testing.T, root, sessionID string) []workspace.LedgerEntry {
	t.Helper()
	st, err := workspace.ReadSessionState(root, sessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return st.Ledger
}

// holdStateLock takes the session's state lock for the rest of the test.
func holdStateLock(t *testing.T, root, sessionID string) {
	t.Helper()
	dir := workspace.SessionStateDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(filepath.Join(dir, sessionID+".lock"), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
}

func ledgerWatchView(rf *retaskFixture) workerView {
	spec, _ := agentplan.For(agent.AgentClaude).LaunchSpec()
	return workerView{
		SessionID:    resumeTestSessionID,
		ShortID:      retaskTestShort,
		InstancePath: rf.instancePath(),
		Staged:       &watch.StagedRecord{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath()},
		Root:         rf.root,
		Spec:         spec,
	}
}

// writeLabelledTranscript replaces the worker's transcript with an opening
// turn an hour before at, then a human-labelled turn at each offset from at.
func writeLabelledTranscript(t *testing.T, rf *retaskFixture, at time.Time, offsets ...time.Duration) {
	t.Helper()
	content := transcriptTurn(at.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt")
	for _, d := range offsets {
		content += transcriptTurn(at.Add(d).Format(time.RFC3339Nano), "human", "a turn")
	}
	p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func ledgerFacts(t *testing.T, root string) clidoc.Activity {
	t.Helper()
	out, _, err := runSessionsCommand(t, resumeTestSessionID, "--workspace", root, "--json")
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if strings.Contains(out, retaskTestPrompt) {
		t.Errorf("the facts document holds the prompt's text: %s", out)
	}
	doc := struct {
		Activity clidoc.Activity `json:"activity"`
	}{}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Activity
}

// runResumeJSON runs niwa resume --json with args.
func runResumeJSON(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.Flags().Bool(resumeJSONFlag, true, "")
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())
	runErr := runResume(cmd, args)
	return outBuf.String(), errBuf.String(), runErr
}

// A retask records its wake before it is sent, and the turn the wake adds
// never reads as a person's: the session whose only typed turn is the
// dispatch prompt still reads none. A person's turn 5 minutes later reads at;
// a second turn 20 seconds after the wake's turn is ambiguous.
func TestRetaskLedgerClaimsTheWakesTurn(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	calls, seen := installLedgerDeliverer(t, rf, nil)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	if *calls != 1 {
		t.Fatalf("Deliver called %d times, want 1", *calls)
	}
	ledger := ledgerOf(t, rf.root, resumeTestSessionID)
	if len(ledger) != 1 || ledger[0].Kind != workspace.LedgerKindRetask {
		t.Fatalf("ledger = %+v, want one retask entry", ledger)
	}
	if len(*seen) != 1 || (*seen)[0] != ledger[0] {
		t.Errorf("the ledger when Deliver ran = %+v, want the entry already there", *seen)
	}
	raw, err := os.ReadFile(filepath.Join(workspace.SessionStateDir(rf.root), resumeTestSessionID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), retaskTestPrompt) {
		t.Errorf("the state file holds the prompt's text: %s", raw)
	}

	// The facts read looks the workspace up in the registry; the retask is
	// done, so pointing the configuration at a registry now changes nothing
	// it read.
	probeRegistry(t, probeEntry("rs", rf.root))
	// The read ignores turns dated ahead of it, so the wake is moved an hour
	// back to leave room for a person's turn after its window.
	wake := ledger[0].At.Add(-time.Hour)
	if _, err := workspace.UpdateSessionState(context.Background(), rf.root, resumeTestSessionID, "test", func(st *workspace.SessionState) error {
		st.Ledger[0].At = wake
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeLabelledTranscript(t, rf, wake, 3*time.Second)
	if got := ledgerFacts(t, rf.root); got != (clidoc.Activity{State: clidoc.ActivityNone}) {
		t.Errorf("after the wake's turn, activity = %+v, want none", got)
	}

	writeLabelledTranscript(t, rf, wake, 3*time.Second, 5*time.Minute)
	want := clidoc.Activity{State: clidoc.ActivityAt, At: wake.Add(5 * time.Minute).UTC().Format(time.RFC3339)}
	if got := ledgerFacts(t, rf.root); got != want {
		t.Errorf("with a person's turn 5 minutes later, activity = %+v, want %+v", got, want)
	}

	writeLabelledTranscript(t, rf, wake, 3*time.Second, 23*time.Second)
	want = clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAmbiguousClaim}
	if got := ledgerFacts(t, rf.root); got != want {
		t.Errorf("with two turns in the wake's window, activity = %+v, want %+v", got, want)
	}
}

// A wake refused before Deliver leaves no entry, whether PreWake fails or the
// final re-read refuses. A Deliver that fails keeps its entry.
func TestRetaskLedgerOnlyForADelivery(t *testing.T) {
	t.Run("PreWake fails", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		calls, _ := installLedgerDeliverer(t, rf, nil)
		stop := errors.New("prewake refused")
		_, err := retaskCore(context.Background(), ledgerWatchView(rf), retaskCaller{
			Kind:    retaskCallerWatch,
			Prompt:  retaskTestPrompt,
			PreWake: func(context.Context, workerSnapshot) error { return stop },
		})
		if !errors.Is(err, stop) {
			t.Fatalf("core = %v, want the PreWake error", err)
		}
		if *calls != 0 || ledgerOf(t, rf.root, resumeTestSessionID) != nil {
			t.Errorf("Deliver ran %d times, ledger %+v; want neither", *calls, ledgerOf(t, rf.root, resumeTestSessionID))
		}
	})

	t.Run("the final re-read refuses", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		calls, _ := installLedgerDeliverer(t, rf, nil)
		_, err := retaskCore(context.Background(), ledgerWatchView(rf), retaskCaller{
			Kind:   retaskCallerWatch,
			Prompt: retaskTestPrompt,
			PreWake: func(context.Context, workerSnapshot) error {
				addStray(t, rf, rf.instancePath())
				return nil
			},
		})
		assertRefusal(t, err, resumeTestSessionID, retaskStraySession)
		if *calls != 0 || ledgerOf(t, rf.root, resumeTestSessionID) != nil {
			t.Errorf("Deliver ran %d times, ledger %+v; want neither", *calls, ledgerOf(t, rf.root, resumeTestSessionID))
		}
	})

	t.Run("Deliver fails", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		calls, _ := installLedgerDeliverer(t, rf, errors.New("wake failed"))
		_, _, _ = rf.run(t, resumeTestInstance, retaskTestPrompt)
		if *calls != 1 {
			t.Fatalf("Deliver called %d times, want 1", *calls)
		}
		if l := ledgerOf(t, rf.root, resumeTestSessionID); len(l) != 1 || l[0].Kind != workspace.LedgerKindRetask {
			t.Errorf("ledger = %+v, want the entry kept", l)
		}
	})
}

// A watch continuation goes through the same core and writes its own kind.
func TestRetaskLedgerWatchContinuation(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	res, err := retaskCore(context.Background(), ledgerWatchView(rf), retaskCaller{Kind: retaskCallerWatch, Prompt: retaskTestPrompt})
	if err != nil || res.Outcome != retaskDelivered {
		t.Fatalf("core = %+v, %v; want delivered", res, err)
	}
	if l := ledgerOf(t, rf.root, resumeTestSessionID); len(l) != 1 || l[0].Kind != workspace.LedgerKindWatchContinue {
		t.Errorf("ledger = %+v, want one watch-continue entry", l)
	}
}

// A state lock held past the timeout refuses the retask with concurrency:
// nothing is delivered and the ledger is left as it was.
func TestRetaskLedgerBusyLock(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	calls, _ := installLedgerDeliverer(t, rf, nil)
	holdStateLock(t, rf.root, resumeTestSessionID)
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertRefusal(t, err, resumeTestInstance, retaskConcurrency)
	if *calls != 0 {
		t.Errorf("Deliver ran %d times under a held state lock", *calls)
	}
	if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
		t.Errorf("a wake ran under a held state lock")
	}
	if _, err := os.Stat(filepath.Join(workspace.SessionStateDir(rf.root), resumeTestSessionID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the ledger was written under a held state lock (%v)", err)
	}
}

// A state file holding an observe entry, the session observer's wake, claims
// a turn like any other entry.
func TestSessionFactsObserveEntryClaims(t *testing.T) {
	f := newModeFixture(t, "auto")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	f.writeTranscript(t, transcriptTurn(at.Add(-time.Hour).Format(time.RFC3339Nano), "human", "go")+
		transcriptTurn(at.Add(2*time.Second).Format(time.RFC3339Nano), "human", "observer prompt"))
	if err := os.MkdirAll(workspace.SessionStateDir(f.root), 0o700); err != nil {
		t.Fatal(err)
	}
	doc := `{"schema":"niwa.session-state/v1","session_id":"` + modeTestSession + `","ledger":[{"at":"` + at.Format(time.RFC3339) + `","kind":"observe"}]}`
	if err := os.WriteFile(filepath.Join(workspace.SessionStateDir(f.root), modeTestSession+".json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _ := f.facts(t, modeTestSession)
	if got.Activity != (clidoc.Activity{State: clidoc.ActivityNone}) {
		t.Errorf("activity = %+v, want none: the observe entry claims the turn", got.Activity)
	}
}

// A state file that can't be read hides which turns were niwa's: a turn that
// would read as a person's reads ambiguous-claim.
func TestSessionFactsUnreadableLedger(t *testing.T) {
	f := newModeFixture(t, "auto")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	f.writeTranscript(t, transcriptTurn(at.Add(-time.Hour).Format(time.RFC3339Nano), "human", "go")+
		transcriptTurn(at.Format(time.RFC3339Nano), "human", "a turn"))
	if err := os.MkdirAll(workspace.SessionStateDir(f.root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.SessionStateDir(f.root), modeTestSession+".json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _ := f.facts(t, modeTestSession)
	want := clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAmbiguousClaim, UnattributedReason: clidoc.ActivityReasonAmbiguousClaim}
	if got.Activity != want {
		t.Errorf("activity = %+v, want %+v", got.Activity, want)
	}
}

// A resume with a prompt records it before the launch; one without records
// nothing. The relaunch carries NIWA_SESSION_STATE_DIR even for a record
// written before dispatch set it, without any refusal.
func TestResumeLedger(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)

	var launchedEnv []string
	var ledgerAtLaunch []workspace.LedgerEntry
	prevLaunch := resumeLaunchFunc
	resumeLaunchFunc = func(ctx context.Context, bin string, args []string, dir string, env []string) error {
		launchedEnv = env
		ledgerAtLaunch = ledgerOf(t, f.root, resumeTestSessionID)
		return prevLaunch(ctx, bin, args, dir, env)
	}
	t.Cleanup(func() { resumeLaunchFunc = prevLaunch })

	if _, stderr, err := runResumeCmd(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if l := ledgerOf(t, f.root, resumeTestSessionID); l != nil {
		t.Errorf("a resume with no prompt wrote %+v", l)
	}
	if want := config.SessionStateDirEnv + "=" + workspace.SessionStateDir(f.root); !slices.Contains(launchedEnv, want) {
		t.Errorf("the relaunch's environment lacks %s", want)
	}

	if _, stderr, err := runResumeCmd(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("resume with a prompt: %v\nstderr:\n%s", err, stderr)
	}
	l := ledgerOf(t, f.root, resumeTestSessionID)
	if len(l) != 1 || l[0].Kind != workspace.LedgerKindResume {
		t.Fatalf("ledger = %+v, want one resume entry", l)
	}
	if len(ledgerAtLaunch) != 1 {
		t.Errorf("the ledger at launch = %+v, want the entry already there", ledgerAtLaunch)
	}
}

// A state lock held past the timeout refuses a prompted resume with
// concurrency: nothing is launched and the ledger is left as it was.
func TestResumeLedgerBusyLock(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	holdStateLock(t, f.root, resumeTestSessionID)

	cmdOut, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("resume succeeded under a held state lock")
	}
	if !strings.Contains(cmdOut, `"reason":"concurrency"`) {
		t.Errorf("refusal document = %s, want reason concurrency", cmdOut)
	}
	if calls := f.calls(t); len(calls) != 0 {
		t.Errorf("the agent was launched under a held state lock: %q", calls)
	}
	if _, err := os.Stat(filepath.Join(workspace.SessionStateDir(f.root), resumeTestSessionID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the ledger was written under a held state lock (%v)", err)
	}
}

// A dispatch's launch carries NIWA_SESSION_STATE_DIR in both halves and
// records it; an inherited value never reaches a launch.
func TestDispatchSessionStateDirEnv(t *testing.T) {
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, func(t *testing.T) {
		t.Setenv(config.SessionStateDirEnv, "/elsewhere/.niwa-launch/session-state")
	})
	rec, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
	if err != nil {
		t.Fatal(err)
	}
	want := workspace.SessionStateDir(got.root)
	if rec.Env[config.SessionStateDirEnv] != want {
		t.Errorf("recorded %s = %q, want %q", config.SessionStateDirEnv, rec.Env[config.SessionStateDirEnv], want)
	}
	if !strings.Contains(rec.Settings, `"`+config.SessionStateDirEnv+`":"`+want+`"`) {
		t.Errorf("the settings env lacks %s=%s: %s", config.SessionStateDirEnv, want, rec.Settings)
	}

	proc, env := launchplan.ShapeEnv([]string{config.SessionStateDirEnv + "=/elsewhere"}, launchplan.EnvShape{})
	if slices.ContainsFunc(proc, func(kv string) bool { return strings.HasPrefix(kv, config.SessionStateDirEnv+"=") }) || env.Len() != 0 {
		t.Errorf("an inherited %s survived a launch without one: %q", config.SessionStateDirEnv, proc)
	}
	proc, _ = launchplan.ShapeEnv(nil, launchplan.EnvShape{SessionStateDir: "relative/dir"})
	if len(proc) != 0 {
		t.Errorf("a relative directory was set: %q", proc)
	}
}

// A record holding a NIWA_SESSION_STATE_DIR without the shape dispatch gives
// it is refused before anything runs.
func TestResumeRefusesAPlantedSessionStateDir(t *testing.T) {
	f := newResumeFixture(t, "")
	rec := f.record()
	rec.Env[config.SessionStateDirEnv] = "/tmp/elsewhere"
	f.writeRecord(t, rec)
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	if _, _, err := runResumeCmd(t, resumeTestInstance); err == nil || !strings.Contains(err.Error(), config.SessionStateDirEnv) {
		t.Errorf("resume = %v, want a refusal naming %s", err, config.SessionStateDirEnv)
	}
	if calls := f.calls(t); len(calls) != 0 {
		t.Errorf("the agent was launched: %q", calls)
	}
}
