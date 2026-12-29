package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa dispatch and niwa authority change take a caller as the person's
// unless they detect an agent session behind it. These tests have a small
// program call them with no terminal (testdata/callerprogram): on its own,
// where the act is the person's, and from an agent session's environment,
// where it is that session's.
//
// The program starts this test binary, which runs one helper below. The
// helper reads its caller for real: its own environment, the processes above
// it and its terminal.

// callerStopEnv tells a helper the process its ancestor walk ends at: the
// test that started the program, so an agent session the suite itself runs in
// isn't found above it.
const callerStopEnv = "NIWA_TEST_CALLER_STOP"

// callerProgram builds the program and returns its path.
func callerProgram(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "callerprogram")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/callerprogram").CombinedOutput(); err != nil {
		t.Fatalf("building the caller program: %v\n%s", err, out)
	}
	return bin
}

// callerEnv is this process's environment without what an agent session sets,
// and with extra.
func callerEnv(helper string, extra ...string) []string {
	names, _ := agentMarks()
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return names[name]
	})
	env = append(env, callerBindingHelperEnv+"="+helper, callerStopEnv+"="+strconv.Itoa(os.Getpid()))
	return append(env, extra...)
}

// runFromProgram has the program run helper with no terminal and fails with
// the helper's output when it fails.
func runFromProgram(t *testing.T, helper string, extra ...string) {
	t.Helper()
	cmd := exec.Command(callerProgram(t), "run", os.Args[0], "-test.run=^"+helper+"$", "-test.count=1", "-test.v")
	cmd.Env = callerEnv(helper, extra...)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: "+helper) {
		t.Errorf("%s from a program with no terminal: %v\n%s", helper, err, out)
	}
}

// runInBackground is runFromProgram for a program whose starter has ended by
// the time it runs the helper.
func runInBackground(t *testing.T, helper string, extra ...string) {
	t.Helper()
	status := filepath.Join(t.TempDir(), "status")
	cmd := exec.Command(callerProgram(t), "background", status, os.Args[0], "-test.run=^"+helper+"$", "-test.count=1", "-test.v")
	cmd.Env = callerEnv(helper, extra...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("starting the program: %v\n%s", err, out)
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		out, err := os.ReadFile(status)
		if err == nil {
			if !strings.HasSuffix(string(out), "\nstatus 0\n") || !strings.Contains(string(out), "--- PASS: "+helper) {
				t.Errorf("%s from a background program:\n%s", helper, out)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the background program wrote no status: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// asCallerHelper skips unless the program started this helper, and makes the
// helper read its caller for real.
func asCallerHelper(t *testing.T, name string) {
	t.Helper()
	if os.Getenv(callerBindingHelperEnv) != name {
		t.Skip("run only by the caller program")
	}
	stop, err := strconv.Atoi(os.Getenv(callerStopEnv))
	if err != nil {
		t.Fatal(err)
	}
	callerplace.StopAncestryAt(stop)
	if callerplace.Terminal() {
		t.Fatal("the program gave its command a terminal")
	}
	callerHasTerminal = callerplace.Terminal
	realChangeCaller()
	watchCaller = findCaller
}

// personDispatch is one dispatch from the workspace root that names an
// authority, a level, a role and the pass-on right, on a machine whose
// setting gives a permission mode. It returns the record without its dispatch
// id, the mode the worker launched in and its launch record.
func personDispatch(t *testing.T) (authority.Record, string, workspace.LaunchRecord) {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
	dispatchGrants, dispatchRoles = []string{"merge-pr"}, []string{"coordinator"}
	dispatchLevel, dispatchLevelSet = "supervised", true
	dispatchPassOn = []string{"close-issue"}
	var pass []string
	captureLaunchPassthrough(f, &pass)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	rec := readRecord(t, f)
	launch, err := workspace.ReadLaunchRecord(root, rec.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = ""
	return rec, argvMode(t, pass), launch
}

func TestCallerProgram_LaunchesAsThePerson(t *testing.T) {
	runFromProgram(t, "TestCallerProgramHelper_Launch")
}

// TestCallerProgramHelper_Launch: the worker holds what the same dispatch
// gives it from a terminal, and has no parent session.
func TestCallerProgramHelper_Launch(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_Launch")
	var fromTerminal, got string
	var wantMode, mode string
	var launch workspace.LaunchRecord
	t.Run("from a terminal", func(t *testing.T) {
		callerHasTerminal = func() bool { return true }
		defer func() { callerHasTerminal = callerplace.Terminal }()
		rec, m, _ := personDispatch(t)
		fromTerminal, wantMode = recordText(t, rec), m
	})
	t.Run("with no terminal", func(t *testing.T) {
		rec, m, l := personDispatch(t)
		got, mode, launch = recordText(t, rec), m, l
		if len(rec.Grant) != 3 || rec.Level != authority.Supervised || len(rec.PassOn) != 1 || rec.ParentSessionSource != lineage.SourceNone {
			t.Errorf("grant %v, level %s, pass-on %v, parent session %q", rec.Grant, rec.Level, rec.PassOn, rec.ParentSessionSource)
		}
	})
	if got != fromTerminal {
		t.Errorf("record:\n%s\nfrom a terminal:\n%s", got, fromTerminal)
	}
	if mode != wantMode || mode != "bypassPermissions" {
		t.Errorf("permission mode %q, from a terminal %q", mode, wantMode)
	}
	wantPersonsAct(t, launch, "no controlling terminal", "asked by callerprogram")
}

// recordTimes matches the times a record holds, such as a grant's since.
var recordTimes = regexp.MustCompile(`"\d{4}-\d\d-\d\dT[^"]*Z"`)

// recordText is rec as niwa writes it, under one dispatch id and with its
// times evened out, since the dispatches it compares run one after the other.
func recordText(t *testing.T, rec authority.Record) string {
	t.Helper()
	rec.DispatchID = parentDispatchID
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return recordTimes.ReplaceAllString(string(b), `"time"`)
}

// wantPersonsAct checks the launch record says the launch is a person's and
// that its evidence holds every one of parts.
func wantPersonsAct(t *testing.T, launch workspace.LaunchRecord, parts ...string) {
	t.Helper()
	a := launch.Attribution
	if a == nil || !a.IsPerson() {
		t.Errorf("attribution = %+v, want a person's", a)
		return
	}
	requireAll(t, a.Evidence, parts...)
}

func TestCallerProgram_CallsTheLibraryAsThePerson(t *testing.T) {
	runFromProgram(t, "TestCallerProgramHelper_Library")
	runInBackground(t, "TestCallerProgramHelper_Library")
}

func TestCallerProgramHelper_Library(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_Library")
	libraryTakesItAs(t, true)
}

func TestCallerProgram_ChangesAGrantAsThePerson(t *testing.T) {
	runFromProgram(t, "TestCallerProgramHelper_Change")
}

// TestCallerProgramHelper_Change: a running session's grant is narrowed, then
// widened, and each time the session's own copy holds the new grant.
func TestCallerProgramHelper_Change(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_Change")
	f := newChangeFixture(t)
	for _, tc := range []struct{ flag, name, held string }{
		{"--remove", "merge-pr", ""},
		{"--add", "close-issue", "close-issue"},
		{"--add-pass-on", "merge-pr", "close-issue"},
	} {
		if _, stderr, err := runChangeCommand(t, "--session", modeTestSession, tc.flag, tc.name, "-w", f.root); err != nil {
			t.Fatalf("%s %s: %v\n%s", tc.flag, tc.name, err, stderr)
		}
		rec, found, err := workspace.ReadAuthorityRecord(f.instance)
		if err != nil || !found {
			t.Fatalf("the session's copy: %v, %v", found, err)
		}
		var held []string
		for _, g := range rec.Grant {
			held = append(held, string(g.Authority))
		}
		if strings.Join(held, " ") != tc.held {
			t.Errorf("after %s %s the session holds %v, want %q", tc.flag, tc.name, held, tc.held)
		}
		by := rec.Change.History[len(rec.Change.History)-1].By
		if by.Kind != authority.ActorPerson || by.Via != authority.ViaNoTerminal {
			t.Errorf("by = %+v, want a person with no terminal", by)
		}
		requireAll(t, by.Evidence, "no controlling terminal", "asked by callerprogram")
	}
}

// The same program from inside an agent session, started directly and left
// running in the background after its starter ended.
func TestCallerProgram_FromASessionIsTheSessions(t *testing.T) {
	for _, helper := range []string{"TestCallerProgramHelper_SessionLaunch", "TestCallerProgramHelper_SessionChange", "TestCallerProgramHelper_SessionLibrary"} {
		runFromProgram(t, helper, config.CallerKeyEnv+"="+callerTestKey, "CLAUDECODE=1")
		runInBackground(t, helper, config.CallerKeyEnv+"="+callerTestKey, "CLAUDECODE=1")
	}
}

// TestCallerProgramHelper_SessionLaunch: the session gives what it holds and
// no more, is the launched session's parent, and its permission mode limits
// the worker's.
func TestCallerProgramHelper_SessionLaunch(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_SessionLaunch")
	launch := func(t *testing.T, grant string) (string, *dispatchFakes, string, error) {
		resetParentFrom(t)
		root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
		inst := installedInstance(t, root, "test-ws-caller", "")
		writeShowRecord(t, inst, showRecord(parentDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
		keyedMapping(t, root, callerSessionID, inst, callerTestKey)
		recordLaunchMode(t, root, parentDispatchID, "acceptEdits")
		dispatchGrants = []string{grant}
		var pass []string
		captureLaunchPassthrough(f, &pass)
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err != nil {
			return "", f, stderr, err
		}
		return argvMode(t, pass), f, stderr, nil
	}
	t.Run("one it holds", func(t *testing.T) {
		mode, f, stderr, err := launch(t, "merge-pr")
		if err != nil {
			t.Fatalf("dispatch: %v\n%s", err, stderr)
		}
		rec := readRecord(t, f)
		if rec.ParentSessionID != callerSessionID || len(rec.Grant) != 1 || mode != "acceptEdits" {
			t.Errorf("parent %q, grant %v, mode %q; want the session, merge-pr and acceptEdits", rec.ParentSessionID, rec.Grant, mode)
		}
	})
	t.Run("one it doesn't", func(t *testing.T) {
		_, f, _, err := launch(t, "close-issue")
		if err == nil || f.provisionCalled != 0 {
			t.Errorf("err %v, provisioned %d; want a refusal before anything exists", err, f.provisionCalled)
		}
	})
}

// TestCallerProgramHelper_SessionChange: a session can't change its own grant.
func TestCallerProgramHelper_SessionChange(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_SessionChange")
	f := newChangeFixture(t)
	keyedMappingFor(t, f, callerTestKey)
	cp0, inst0 := f.recordFiles(t)
	_, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	if err == nil || !strings.Contains(err.Error(), "self-change") {
		t.Errorf("err = %v, want self-change", err)
	}
	if cp, inst := f.recordFiles(t); cp != cp0 || inst != inst0 {
		t.Error("the refused change wrote the record")
	}
}

// TestCallerProgramHelper_SessionLibrary: the library refuses the session.
func TestCallerProgramHelper_SessionLibrary(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_SessionLibrary")
	libraryTakesItAs(t, false)
}

// keyedMappingFor gives the change fixture's session a caller key.
func keyedMappingFor(t *testing.T, f *changeFixture, key string) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	m.CallerKeySHA256 = callerplace.KeyHash(key)
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
}

// realChangeCaller makes niwa authority change read its caller for real.
func realChangeCaller() { authorityChangeCaller = findCaller }

// A job with no terminal and no agent session above it runs a pass, by hand
// and as a schedule does, and discards what the pass staged.
func TestCallerProgram_RunsAWatchPass(t *testing.T) {
	runFromProgram(t, "TestCallerProgramHelper_Watch")
}

func TestCallerProgramHelper_Watch(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_Watch")
	t.Run("--once and discard", func(t *testing.T) {
		d := newDiscardEnv(t, threeStagedPRs()) // runs a pass
		if d.launches != 3 {
			t.Errorf("the pass launched %d reviews, want 3", d.launches)
		}
		if out, err := runDiscard(t, "github", true, ""); err != nil || len(d.stagedNumbers(t)) != 0 {
			t.Errorf("discard: %v, still staged %v\n%s", err, d.stagedNumbers(t), out)
		}
	})
	t.Run("--once --scheduled", func(t *testing.T) {
		e := newSchedEnv(t, "")
		e.save(t)
		stdout, stderr, err := e.pass()
		if err != nil {
			t.Fatalf("scheduled pass: %v\n%s", err, stderr)
		}
		assertReviewStaged(t, stdout, 7)
	})
}

// The same program from inside an agent session gets neither.
func TestCallerProgram_FromASessionRunsNoWatchPass(t *testing.T) {
	runFromProgram(t, "TestCallerProgramHelper_SessionWatch", "CLAUDECODE=1")
	runInBackground(t, "TestCallerProgramHelper_SessionWatch", "CLAUDECODE=1")
}

func TestCallerProgramHelper_SessionWatch(t *testing.T) {
	asCallerHelper(t, "TestCallerProgramHelper_SessionWatch")
	e := newCapPassEnv(t, 1, "")
	cmd, _, _ := newWatchCharCmd()
	wantPersonOnly(t, runWatchOnce(cmd, nil))
	_, err := runDiscard(t, "github", true, "")
	wantPersonOnly(t, err)
	if e.launches != 0 || e.provisions != 0 {
		t.Errorf("the refused pass made %d instances and %d launches", e.provisions, e.launches)
	}
}
