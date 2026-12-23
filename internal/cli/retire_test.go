package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removal/removaltest"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// retireFixture is the marked pass fixture registered as a workspace, with
// the guard's environment cleared, the one-unit jobs root pointed at the
// fixture's, and no terminal to ask on.
type retireFixture struct {
	markedPass
}

func newRetireFixture(t *testing.T, withRecord bool) retireFixture {
	t.Helper()
	f := retireFixture{markedPass: newMarkedPass(t, 0, withRecord)}
	probeRegistry(t, probeEntry("ws", f.root))
	t.Setenv("NIWA_DISPATCH_ID", "")
	t.Setenv("NIWA_REAP_KEY", "")

	prevJobs, prevTTY, prevCode := oneUnitJobsRoot, openTerminalFunc, confirmCodeFunc
	prevCwd, prevPPID, prevProcs := guardGetwd, guardParentPID, removalpass.ListProcessesFunc
	prevPlace, prevInstances, prevReadProc, prevLock := retirePlace, guardInstances, guardReadProc, instancelock.TryFunc
	t.Cleanup(func() {
		oneUnitJobsRoot, openTerminalFunc, confirmCodeFunc = prevJobs, prevTTY, prevCode
		guardGetwd, guardParentPID, removalpass.ListProcessesFunc = prevCwd, prevPPID, prevProcs
		retirePlace, guardInstances, guardReadProc, instancelock.TryFunc = prevPlace, prevInstances, prevReadProc, prevLock
	})
	// The guard never reads a real process: a process the listing leaves out
	// can't be read unless a test says otherwise.
	guardReadProc = func(pid int) (callerplace.ProcInfo, error) {
		return callerplace.ProcInfo{}, fmt.Errorf("process %d isn't in this test", pid)
	}
	// A person at a terminal unless a test places the caller otherwise.
	retirePlace = func(string) attribution.Attribution { return testPerson }
	oneUnitJobsRoot = func() (string, error) { return f.jobsDir, nil }
	openTerminalFunc = func() (io.ReadWriteCloser, error) { return nil, errors.New("no terminal in a test") }
	confirmCodeFunc = func() (string, error) { return "abcd2345", nil }
	guardGetwd = func() (string, error) { return filepath.Dir(f.root), nil }
	guardParentPID = func() int { return 0 }
	return f
}

// run runs niwa retire with args against the fixture's workspace.
func (f retireFixture) run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := newRetireCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(append([]string{"--workspace", f.root}, args...))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// refusal runs retire with --json and args, and returns the refusal
// document it printed; it fails the test unless retire refused.
func (f retireFixture) refusal(t *testing.T, args ...string) (clidoc.Refusal, error) {
	t.Helper()
	out, _, err := f.run(t, append([]string{"--json"}, args...)...)
	if err == nil {
		t.Fatalf("retire succeeded; want a refusal\n%s", out)
	}
	var doc clidoc.Refusal
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q isn't a refusal document: %v", out, jerr)
	}
	if doc.Schema != clidoc.KindRefusal || doc.Command != verbRetire {
		t.Fatalf("document %+v; want a retire refusal", doc)
	}
	return doc, err
}

// unmarked asserts no mark was written and nothing was removed.
func (f retireFixture) unmarked(t *testing.T) {
	t.Helper()
	if st := f.mark(); st.Kind != removal.MarkNone {
		t.Errorf("mark = %s %q; want none written", st.Kind, st.Reason)
	}
	if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Errorf("removed %v, claude rm %v; want nothing removed", *f.removed, f.fake.removed)
	}
	if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Errorf("the instance isn't at its own path: %v", err)
	}
}

// notOver writes a unit record saying the over command answered not over.
func (f retireFixture) notOver(t *testing.T) {
	t.Helper()
	if err := removal.WriteUnit(f.ledger(), f.inst, removal.UnitRecord{
		State:  removal.UnitNotOver,
		Answer: removal.UnitAnswerNotOver,
		Reason: "tests still failing",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// fakeTerminal is a terminal whose person types typed.
type fakeTerminal struct {
	in    *strings.Reader
	shown bytes.Buffer
}

func (f *fakeTerminal) Read(p []byte) (int, error)  { return f.in.Read(p) }
func (f *fakeTerminal) Write(p []byte) (int, error) { return f.shown.Write(p) }
func (f *fakeTerminal) Close() error                { return nil }

func withTerminal(typed string) *fakeTerminal {
	tty := &fakeTerminal{in: strings.NewReader(typed)}
	openTerminalFunc = func() (io.ReadWriteCloser, error) { return tty, nil }
	return tty
}

func TestRetire_RemovesAStoppedMarkedUnit(t *testing.T) {
	f := newRetireFixture(t, true)
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v\nstderr:\n%s", err, f.stderr.String())
	}
	if want := "niwa: retired test-ws-pass and removed it\n"; out != want {
		t.Fatalf("output %q; want %q", out, want)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the instance is still there: %v", err)
	}
	if len(f.fake.removed) != 1 || f.fake.removed[0] != passSessionID[:8] {
		t.Fatalf("claude rm calls %q; want one for %s", f.fake.removed, passSessionID[:8])
	}
	if _, err := workspace.ReadLaunchRecordStrict(f.root, markedDispatchID); err != nil {
		t.Errorf("the launch record didn't survive: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err == nil {
		t.Error("the mapping survived the removal")
	}
	if f.overAsked() != 0 {
		t.Errorf("the over command ran %d times; retire never asks it", f.overAsked())
	}
}

// The session id names the unit as well as its instance name does.
func TestRetire_TakesTheSessionIDAsTarget(t *testing.T) {
	f := newRetireFixture(t, true)
	out, _, err := f.run(t, passSessionID)
	if err != nil || !strings.Contains(out, "and removed it") {
		t.Fatalf("retire = %v, output %q; want the unit removed", err, out)
	}
}

func TestRetire_AUnitWithNoLaunchRecordIsKeptWithItsMark(t *testing.T) {
	f := newRetireFixture(t, false)
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if !strings.HasPrefix(out, "niwa: retired test-ws-pass (marked by a person); kept by records: ") || !strings.Contains(out, removal.EvidenceNoLaunchRecord) {
		t.Fatalf("output %q; want the records check and %q", out, removal.EvidenceNoLaunchRecord)
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Errorf("mark = %s %q; want it valid for the next pass", st.Kind, st.Reason)
	}
	if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Errorf("removed %v, claude rm %v; want the unit kept", *f.removed, f.fake.removed)
	}
	u := removal.ReadUnit(f.ledger(), f.inst)
	if u.Kind != removal.UnitValid || u.Record.State != removal.UnitRetired {
		t.Errorf("unit record %+v; want it retired", u)
	}
}

func TestRetire_AnUnpushedCommitKeepsItAndNamesThePaths(t *testing.T) {
	f := newRetireFixture(t, true)
	f.commitUnpushed(t, "never-pushed")
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if !strings.HasPrefix(out, "niwa: retired test-ws-pass (marked by a person); kept by repository: ") || !strings.Contains(out, "tools/app") {
		t.Fatalf("output %q; want the repository check naming tools/app", out)
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Errorf("mark = %s %q; want it valid", st.Kind, st.Reason)
	}
}

// The gate is asked with step retire; its refusal is a disagreement recorded
// against the mark, which stands.
func TestRetire_AGateRefusalIsADisagreement(t *testing.T) {
	f := newRetireFixture(t, true)
	gateLog := filepath.Join(t.TempDir(), "gate.log")
	f.appendConfig(t, fmt.Sprintf("\n[session.before_remove]\ncommand = %q\n",
		fmt.Sprintf(`echo "$NIWA_REMOVE_STEP" >> '%s'; echo not today; exit 1`, gateLog)))
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if !strings.HasPrefix(out, "niwa: retired test-ws-pass (marked by a person); kept by a disagreement: before_remove refused: ") {
		t.Fatalf("output %q; want the disagreement line", out)
	}
	if b, _ := os.ReadFile(gateLog); strings.TrimSpace(string(b)) != removeStepRetire {
		t.Errorf("the gate was asked with step %q; want %q", strings.TrimSpace(string(b)), removeStepRetire)
	}
	st := f.mark()
	if st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want it valid", st.Kind, st.Reason)
	}
	if d := st.Disagreement(); d == nil || d.Step != removalpass.MarkStepGate {
		t.Fatalf("disagreement %+v; want one for %s", d, removalpass.MarkStepGate)
	}
}

func TestRetire_JSONReportsARemoval(t *testing.T) {
	f := newRetireFixture(t, true)
	out, _, err := f.run(t, "--json", "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if doc["schema"] != clidoc.KindRetire || doc["removed"] != true {
		t.Fatalf("document %v; want a retire document with removed true", doc)
	}
	if keeps, ok := doc["kept_by"].([]any); !ok || len(keeps) != 0 {
		t.Errorf("kept_by = %#v; want an empty list, never null", doc["kept_by"])
	}
	s, _ := doc["session"].(map[string]any)
	if s["session_id"] != passSessionID || s["instance_name"] != "test-ws-pass" {
		t.Errorf("session %v; want the retired session", s)
	}
}

func TestRetire_JSONReportsAKeep(t *testing.T) {
	f := newRetireFixture(t, false)
	out, _, err := f.run(t, "--json", "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	var doc retireDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if doc.Removed || len(doc.KeptBy) == 0 || doc.KeptBy[0].Check != string(removal.CheckRecords) || doc.KeptBy[0].Evidence != removal.EvidenceNoLaunchRecord {
		t.Fatalf("document %+v; want it kept by the records check", doc)
	}
	if doc.KeptBy[0].Paths == nil {
		t.Error("a check's paths are null; want a list")
	}
}

// The NIWA_REAP_KEY refusal stays: an on-reap command has no reason to
// retire, whoever the caller is.
func TestRetire_RefusesFromAReapsOnReapCommand(t *testing.T) {
	f := newRetireFixture(t, true)
	t.Setenv("NIWA_REAP_KEY", "set")
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonInsideInstance || !strings.Contains(doc.Detail, "NIWA_REAP_KEY") {
		t.Fatalf("refusal %+v; want inside-instance naming NIWA_REAP_KEY", doc)
	}
	f.unmarked(t)
}

// NIWA_DISPATCH_ID no longer decides anything: who may retire is the
// placement's job, and a person placed as one retires as before.
func TestRetire_NIWADispatchIDAloneIsNoReasonToRefuse(t *testing.T) {
	f := newRetireFixture(t, true)
	t.Setenv("NIWA_DISPATCH_ID", "set")
	if out, _, err := f.run(t, "test-ws-pass"); err != nil || !strings.Contains(out, "and removed it") {
		t.Fatalf("retire = %v, output %q; want the unit removed", err, out)
	}
}

func TestRetire_RefusesFromAWorkingDirectoryInsideTheTarget(t *testing.T) {
	f := newRetireFixture(t, true)
	guardGetwd = func() (string, error) { return filepath.Join(f.inst, "tools", "app"), nil }
	_, _, err := f.run(t, "test-ws-pass")
	if err == nil || err.Error() != "niwa: cannot retire test-ws-pass from inside it; run it from a shell outside that instance (the working directory is inside instance test-ws-pass)" {
		t.Fatalf("retire = %v; want the inside-instance refusal", err)
	}
	f.unmarked(t)
}

func TestRetire_RefusesUnderAProcessInsideAnInstance(t *testing.T) {
	f := newRetireFixture(t, true)
	guardParentPID = func() int { return 700 }
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{
			{PID: 700, PPID: 701, Cwd: "/"},
			{PID: 701, PPID: 1, Cwd: filepath.Join(f.inst, "tools")},
		}}
	}
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonInsideInstance || !strings.Contains(doc.Detail, "a process this command runs under") {
		t.Fatalf("refusal %+v; want inside-instance for the ancestor", doc)
	}
	f.unmarked(t)
}

// The not-under-target check fails closed: when niwa can't enumerate the
// instances or read the process listing, it can't tell, and retire refuses.
func TestRetire_TheGuardRefusesWhenItCantTell(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func()
		want  string
	}{
		{"an unreadable listing", func() {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Err: errors.New("no listing")}
			}
		}, "the process listing can't be read: no listing"},
		{"no listing at all", func() {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return nil }
		}, "the process listing can't be read"},
		{"instances that can't be enumerated", func() {
			guardInstances = func(string) ([]string, error) { return nil, errors.New("no instances") }
		}, "the workspace's instances can't be enumerated: no instances"},
		{"an unreadable working directory", func() {
			guardGetwd = func() (string, error) { return "", errors.New("no cwd") }
		}, "the working directory can't be read: no cwd"},
		{"an ancestor missing from the listing", func() {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 701, Cwd: "/"}}}
			}
		}, "process 701, which this command runs under, can't be read"},
		{"a missing ancestor this user may read", func() {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 701, Cwd: "/"}}}
			}
			guardReadProc = func(int) (callerplace.ProcInfo, error) { return callerplace.ProcInfo{PPid: 1}, nil }
		}, "the process listing has no working directory for process 701"},
		{"an ancestor with no working directory", func() {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 700, PPID: 1}}}
			}
			guardReadProc = func(int) (callerplace.ProcInfo, error) { return callerplace.ProcInfo{PPid: 1}, nil }
		}, "the process listing has no working directory for process 700"},
		{"a tree deeper than the cap", func() {
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				var procs []removal.Process
				for pid := 700; pid < 700+maxGuardAncestors+1; pid++ {
					procs = append(procs, removal.Process{PID: pid, PPID: pid + 1, Cwd: "/"})
				}
				return &removal.Listing{Procs: procs}
			}
		}, fmt.Sprintf("the process tree is deeper than %d levels", maxGuardAncestors)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			guardParentPID = func() int { return 700 }
			tc.setup()
			doc, _ := f.refusal(t, "test-ws-pass")
			if doc.Reason != retaskStateUnknown || !strings.Contains(doc.Detail, tc.want) {
				t.Fatalf("refusal %+v; want state-unknown saying %q", doc, tc.want)
			}
			f.unmarked(t)
		})
	}
}

// A process withheld from this user (another user's, or one the kernel
// withholds, like sshd's session process) is absent from the listing. The
// walk reads past it to its parent, so a person over ssh isn't refused and
// an ancestor above it inside the target still is.
func TestRetire_TheGuardWalksPastAWithheldAncestor(t *testing.T) {
	withheld := func(pid int) (callerplace.ProcInfo, error) {
		if pid != 701 {
			return callerplace.ProcInfo{}, fmt.Errorf("process %d isn't in this test", pid)
		}
		return callerplace.ProcInfo{PPid: 702, Withheld: true}, nil
	}
	t.Run("to the top", func(t *testing.T) {
		f := newRetireFixture(t, true)
		guardParentPID = func() int { return 700 }
		guardReadProc = withheld
		removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
			return &removal.Listing{Procs: []removal.Process{
				{PID: 700, PPID: 701, Cwd: "/"},
				{PID: 702, PPID: 1, Cwd: "/"},
			}}
		}
		if out, _, err := f.run(t, "test-ws-pass"); err != nil || !strings.Contains(out, "and removed it") {
			t.Fatalf("retire = %v, output %q; want the unit removed", err, out)
		}
	})
	t.Run("to an ancestor inside the target", func(t *testing.T) {
		f := newRetireFixture(t, true)
		guardParentPID = func() int { return 700 }
		guardReadProc = withheld
		removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
			return &removal.Listing{Procs: []removal.Process{
				{PID: 700, PPID: 701, Cwd: "/"},
				{PID: 702, PPID: 1, Cwd: f.inst},
			}}
		}
		doc, _ := f.refusal(t, "test-ws-pass")
		if doc.Reason != clidoc.ReasonInsideInstance {
			t.Fatalf("refusal %+v; want inside-instance for the ancestor above the withheld one", doc)
		}
		f.unmarked(t)
	})
}

// A parent loop in the listing ends the walk at the pid it has seen, clear.
func TestRetire_TheGuardEndsCleanAtASeenPID(t *testing.T) {
	f := newRetireFixture(t, true)
	guardParentPID = func() int { return 700 }
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{
			{PID: 700, PPID: 701, Cwd: "/"},
			{PID: 701, PPID: 700, Cwd: "/"},
		}}
	}
	if out, _, err := f.run(t, "test-ws-pass"); err != nil || !strings.Contains(out, "and removed it") {
		t.Fatalf("retire = %v, output %q; want the unit removed", err, out)
	}
}

// The not-under-target check runs with the instance lock held.
func TestRetire_TheGuardRunsUnderTheInstanceLock(t *testing.T) {
	f := newRetireFixture(t, true)
	held := false
	lock := instancelock.TryFunc
	instancelock.TryFunc = func(instancePath, holder string) (func(), error) {
		release, err := lock(instancePath, holder)
		if err != nil {
			return nil, err
		}
		held = true
		return func() {
			held = false
			if release != nil {
				release()
			}
		}, nil
	}
	checked := false
	guardGetwd = func() (string, error) {
		if !held {
			t.Error("the guard read the working directory before the instance lock was taken")
		}
		checked = true
		return filepath.Dir(f.root), nil
	}
	if _, _, err := f.run(t, "test-ws-pass"); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if !checked {
		t.Fatal("the guard never ran")
	}
}

func TestRetire_RefusesAnInstanceNoDispatchMade(t *testing.T) {
	f := newRetireFixture(t, true)
	mapEphemeral(t, f.root, passSessionID, f.inst, false)
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonNotDispatched {
		t.Fatalf("refusal %+v; want not-dispatched", doc)
	}
	f.unmarked(t)
}

func TestRetire_RefusesAGoneInstance(t *testing.T) {
	f := newRetireFixture(t, true)
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != retaskInstanceGone {
		t.Fatalf("refusal %+v; want instance-gone", doc)
	}
}

func TestRetire_AHeldLockRefusesAndWritesNoMark(t *testing.T) {
	f := newRetireFixture(t, true)
	holdRealInstanceLock(t, f.home, f.inst, "niwa reap (pid 4242)")
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != retaskConcurrency || !strings.Contains(doc.Detail, "try again") {
		t.Fatalf("refusal %+v; want concurrency saying to try again", doc)
	}
	f.unmarked(t)
}

func TestRetire_AWorkingSessionRefusesAndPointsAtStop(t *testing.T) {
	f := newRetireFixture(t, true)
	writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "state.json"),
		fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","tempo":"active"}`, passSessionID))
	_, _, err := f.run(t, "test-ws-pass")
	want := "niwa: cannot retire test-ws-pass: its session is working; stop it first with niwa stop --workspace "
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), passSessionID) {
		t.Fatalf("retire = %v; want %q...", err, want)
	}
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != cleanupSessionRunning {
		t.Fatalf("refusal %+v; want session-running", doc)
	}
	f.unmarked(t)
}

func TestRetire_ANotOverAnswerRefusesWithoutTheOverride(t *testing.T) {
	f := newRetireFixture(t, true)
	f.notOver(t)
	_, _, err := f.run(t, "test-ws-pass")
	want := "niwa: cannot retire test-ws-pass: its over command answered not over (tests still failing); pass --override-not-over to retire it anyway"
	if err == nil || err.Error() != want {
		t.Fatalf("retire = %v; want %q", err, want)
	}
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonNotOver {
		t.Fatalf("refusal %+v; want not-over", doc)
	}
	f.unmarked(t)
}

func TestRetire_TheOverrideNeedsATerminal(t *testing.T) {
	f := newRetireFixture(t, true)
	f.notOver(t)
	doc, err := f.refusal(t, "--override-not-over", "test-ws-pass")
	if doc.Reason != clidoc.ReasonNoTerminal || err.Error() != "niwa: cannot override for test-ws-pass: no controlling terminal" {
		t.Fatalf("refusal %+v (%v); want no-terminal", doc, err)
	}
	if doc.Request["override_not_over"] != "true" || doc.Request["target"] != "test-ws-pass" || doc.Request["workspace"] != f.root {
		t.Errorf("request %v; want target, workspace and override_not_over", doc.Request)
	}
	f.unmarked(t)
}

func TestRetire_AWrongCodeRefuses(t *testing.T) {
	f := newRetireFixture(t, true)
	f.notOver(t)
	withTerminal("abcd2346\n")
	doc, _ := f.refusal(t, "--override-not-over", "test-ws-pass")
	if doc.Reason != clidoc.ReasonNotConfirmed {
		t.Fatalf("refusal %+v; want not-confirmed", doc)
	}
	f.unmarked(t)
}

func TestRetire_TheTypedCodeOverridesANotOverAnswer(t *testing.T) {
	f := newRetireFixture(t, true)
	f.notOver(t)
	tty := withTerminal("abcd2345\n")
	out, _, err := f.run(t, "--override-not-over", "test-ws-pass")
	if err != nil || out != "niwa: retired test-ws-pass and removed it\n" {
		t.Fatalf("retire = %v, output %q; want the unit removed", err, out)
	}
	shown := tty.shown.String()
	for _, want := range []string{"tests still failing", "type abcd2345 to retire test-ws-pass although its over command answered not over: "} {
		if !strings.Contains(shown, want) {
			t.Errorf("the terminal showed %q; want %q", shown, want)
		}
	}
}

// With no not-over answer the override flag asks nothing.
func TestRetire_TheOverrideAsksNothingWithoutANotOverAnswer(t *testing.T) {
	f := newRetireFixture(t, true)
	if _, _, err := f.run(t, "--override-not-over", "test-ws-pass"); err != nil {
		t.Fatalf("retire: %v", err)
	}
}

func TestRetire_UsageErrors(t *testing.T) {
	f := newRetireFixture(t, true)
	for _, args := range [][]string{{}, {"a", "b"}, {""}, {"-x"}} {
		doc, err := f.refusal(t, args...)
		var ur *usageRefusal
		if doc.Reason != clidoc.ReasonUsage || !errors.As(err, &ur) {
			t.Errorf("args %q: refusal %+v (%T); want usage", args, doc, err)
		}
	}
}

func TestRetire_AnUnknownTargetRefuses(t *testing.T) {
	f := newRetireFixture(t, true)
	doc, _ := f.refusal(t, "no-such-instance")
	if doc.Reason != "unknown-target" {
		t.Fatalf("refusal %+v; want unknown-target", doc)
	}
}

func TestConfirmOnTerminal_EndOfInputIsNotAYes(t *testing.T) {
	prevTTY, prevCode := openTerminalFunc, confirmCodeFunc
	t.Cleanup(func() { openTerminalFunc, confirmCodeFunc = prevTTY, prevCode })
	confirmCodeFunc = func() (string, error) { return "abcd2345", nil }
	withTerminal("abcd")
	if err := confirmOnTerminal("", "go on"); !errors.Is(err, errNotConfirmed) {
		t.Fatalf("confirm = %v; want not confirmed", err)
	}
	withTerminal("  abcd2345  \nmore")
	if err := confirmOnTerminal("", "go on"); err != nil {
		t.Fatalf("confirm = %v; want the code accepted", err)
	}
}

func TestNewConfirmCode(t *testing.T) {
	a, err := newConfirmCode()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newConfirmCode()
	if len(a) != confirmCodeLen || a == b {
		t.Fatalf("codes %q and %q; want two different %d-character codes", a, b, confirmCodeLen)
	}
	for _, r := range a {
		if !strings.ContainsRune(confirmAlphabet, r) {
			t.Fatalf("code %q holds %q, outside the alphabet", a, r)
		}
	}
}

// An instance holding a clone whose .git is stored in another letter case
// can't have its branches read, so retire writes no mark, removes nothing and
// ends no session, and says what to do next.
func TestRetire_AGitEntryInAnotherCaseRefusesAndWritesNoMark(t *testing.T) {
	f := newRetireFixture(t, true)
	log := f.onReapLogged(t, 0)
	removaltest.RespellGit(t, filepath.Join(f.inst, "tools", "app"))

	_, _, err := f.run(t, "test-ws-pass")
	want := `niwa: error: cannot retire "test-ws-pass": ` + "it holds a git entry not spelled .git: tools/app/.GIT; no mark was written. " +
		"Rename it to .git, or remove it if it isn't a repository, then run niwa retire again: " +
		"renaming alone doesn't retire the instance, and once renamed the clone is checked like any other"
	if err == nil || err.Error() != want {
		t.Errorf("retire = %v; want %q", err, want)
	}
	f.unmarked(t)
	if got := readLog(t, log); got != "" {
		t.Errorf("the on-reap command ran: %q; want the session left alone", got)
	}
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err != nil {
		t.Errorf("the mapping is gone: %v", err)
	}
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonFailed || !strings.Contains(doc.Detail, "tools/app/.GIT") {
		t.Errorf("refusal %+v; want failed, naming the entry", doc)
	}
	f.unmarked(t)

	// Renamed, it is retired like any other once retire runs again.
	if err := os.Rename(filepath.Join(f.inst, "tools", "app", ".GIT"), filepath.Join(f.inst, "tools", "app", ".git")); err != nil {
		t.Fatal(err)
	}
	if out, _, err := f.run(t, "test-ws-pass"); err != nil || !strings.Contains(out, "and removed it") {
		t.Fatalf("retire after the rename = %v, output %q; want the unit removed", err, out)
	}
}
