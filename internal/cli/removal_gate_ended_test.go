package cli

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ---- NIWA_REMOVE_SESSIONS_ENDED ----
//
// The removal gate is told "1" by a reap whose every mapped session reads
// gone, and by a retire, cleanup or destroy whose every mapped session reads
// stopped or gone with no process left in the instance (asked_removal_test.go
// has those three). Every other step, and every other reading, tells it an
// empty value. Each test here runs real one-line shell commands as the gate in a scratch workspace
// and records only the values the tests set.

// endedGate declares a gate under root that records the
// NIWA_REMOVE_SESSIONS_ENDED it sees ("unset" when absent), one line per
// run, and exits with exit. It returns the record's path.
func endedGate(t *testing.T, root string, exit int) string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "ended.log")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q",
		fmt.Sprintf(`printf '[%%s]\n' "${NIWA_REMOVE_SESSIONS_ENDED-unset}" >> '%s'; exit %d`, log, exit)))
	return log
}

// endedRuns is each value endedGate recorded, nil when the gate never ran.
func endedRuns(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// forgeEnded sets NIWA_REMOVE_SESSIONS_ENDED=1 in niwa's own environment, as
// a session trying to forge the answer would, and returns a shell fragment
// that appends the value the gate sees to a scratch record. At the test's end
// every recorded value must be empty: the steps that use it never tell the
// gate the sessions ended, and the forged value never reaches it.
func forgeEnded(t *testing.T) string {
	t.Helper()
	t.Setenv(config.BeforeRemoveSessionsEndedEnv, "1")
	log := filepath.Join(t.TempDir(), "forged-ended.log")
	t.Cleanup(func() {
		for _, v := range endedRuns(t, log) {
			if v != "[]" {
				t.Errorf("the gate saw NIWA_REMOVE_SESSIONS_ENDED=%s; this step must always pass it empty", v)
			}
		}
	})
	return fmt.Sprintf(`printf '[%%s]\n' "${NIWA_REMOVE_SESSIONS_ENDED-unset}" >> '%s'; `, log)
}

func TestSessionsEnded(t *testing.T) {
	ids := []string{reapDeadSessionID}
	cases := []struct {
		name     string
		liveness removal.Liveness
		ids      []string
		byName   bool
		want     bool
	}{
		{"gone with a mapped session", removal.LivenessGone, ids, false, true},
		{"gone with two mapped sessions", removal.LivenessGone, []string{reapDeadSessionID, reapLiveSessionID}, false, true},
		{"gone with no mapped session", removal.LivenessGone, nil, false, false},
		{"stopped on its mark, taken by the automatic reap", removal.LivenessStopped, ids, false, false},
		{"live", removal.LivenessLive, ids, false, false},
		{"unreadable", removal.LivenessUnreadable, ids, false, false},
		{"unknown", removal.LivenessUnknown, ids, false, false},
		{"by name, gone", removal.LivenessGone, ids, true, true},
		{"by name, stopped", removal.LivenessStopped, ids, true, true},
		{"by name, stopped with no mapped session", removal.LivenessStopped, nil, true, false},
		{"by name, live", removal.LivenessLive, ids, true, false},
		{"by name, unreadable", removal.LivenessUnreadable, ids, true, false},
		{"by name, unknown", removal.LivenessUnknown, ids, true, false},
	}
	for _, c := range cases {
		if got := removalpass.SessionsEnded(c.liveness, c.ids, c.byName); got != c.want {
			t.Errorf("%s: sessionsEnded = %v, want %v", c.name, got, c.want)
		}
	}
}

// The reap tells the gate 1 for an instance whose one mapping came from the
// SessionStart hook, not dispatch, and whose session reads gone on all three
// facts.
func TestRemovalGateEnded_ReapOfAGoneHookSessionSaysOne(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	log := endedGate(t, f.root, 1)
	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := endedRuns(t, log); len(got) != 1 || got[0] != "[1]" {
		t.Fatalf("the gate saw %q; want one run with 1\nstderr:\n%s", got, f.stderr.String())
	}
}

// A session record the reap can't parse changes nothing for the instances the
// intact records name: withholding the value for it is for a removal somebody
// asked for by name.
func TestRemovalGateEnded_ReapWithADamagedRecordStillSaysOne(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	writeTestFile(t, filepath.Join(workspace.SessionsDir(f.root), resumedRunID+".json"), `{"session_id":`)
	log := endedGate(t, f.root, 1)
	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := endedRuns(t, log); len(got) != 1 || got[0] != "[1]" {
		t.Fatalf("the gate saw %q; want one run with 1\nstderr:\n%s", got, f.stderr.String())
	}
}

// Two sessions map to the instance and one is live, or one's state can't be
// read: the rule keeps the instance before the gate, which records nothing,
// even with the value forged in niwa's own environment.
func TestRemovalGateEnded_ALiveOrUnreadableSecondSessionNeverReachesTheGate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f passFixture)
	}{
		{"one live", func(t *testing.T, f passFixture) {
			mapEphemeral(t, f.root, reapLiveSessionID, f.inst, true)
			writeJobEntry(t, f.jobsDir, reapLiveSessionID)
		}},
		{"one unreadable", func(t *testing.T, f passFixture) {
			writeTestMapping(t, f.root, reapLiveSessionID, f.inst, "codex")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPassFixture(t)
			lockTestHome(t)
			t.Setenv(config.BeforeRemoveSessionsEndedEnv, "1")
			tc.setup(t, f)
			log := endedGate(t, f.root, 0)
			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			if res.Reaped != 0 || len(*f.destroyed) != 0 {
				t.Fatalf("reaped %d, destroyed %v; want the instance kept", res.Reaped, *f.destroyed)
			}
			if got := endedRuns(t, log); got != nil {
				t.Errorf("the gate ran (%q); the rule keeps the instance first", got)
			}
		})
	}
}

// The age backstop takes only instances no mapping names, so it tells the
// gate an empty value, with the value forged in niwa's own environment, and
// the gate's environment holds only its allow-list.
func TestRemovalGateEnded_TheBackstopSaysEmpty(t *testing.T) {
	root := setupHookWorkspace(t, true)
	now := time.Now()
	inst := makeReapInstance(t, root, dispInstOld)
	writeDispatchMarkerAt(t, inst, now.Add(-2*removalpass.DispatchBackstopTTL))
	stubDestroyAll(t)
	captureReapStderr(t)
	t.Setenv(config.BeforeRemoveSessionsEndedEnv, "1")
	t.Setenv("UNRELATED_MARK", "unrelated-fake")
	envOut := filepath.Join(t.TempDir(), "env.txt")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q", fmt.Sprintf(`env > '%s'; exit 1`, envOut)))

	if _, err := reapBackstop(root, t.TempDir(), now); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(envOut)
	if err != nil {
		t.Fatalf("the backstop never asked the gate: %v", err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		got[k] = v
	}
	if v, ok := got[config.BeforeRemoveSessionsEndedEnv]; !ok || v != "" {
		t.Errorf("NIWA_REMOVE_SESSIONS_ENDED = %q (set %v), want present and empty", v, ok)
	}
	for _, name := range []string{"PATH", "HOME", "NIWA_REMOVE_PATH", "NIWA_REMOVE_STEP", "NIWA_SESSION_IDS", "NIWA_VERSION", config.BeforeRemoveSessionsEndedEnv, "PWD", "SHLVL", "_", "OLDPWD"} {
		delete(got, name)
	}
	if len(got) != 0 {
		t.Errorf("unexpected variables reached the command: %v", got)
	}
}

// A reap makes the same process listings and session reads whether the gate
// is declared, and told the sessions ended, or not declared at all: the bit
// is derived from what the pass already read.
func TestRemovalGateEnded_AddsNoReads(t *testing.T) {
	count := func(declare bool) (listings, facts int) {
		f := newPassFixture(t)
		lockTestHome(t)
		var log string
		if declare {
			log = endedGate(t, f.root, 0)
		}
		prevList, prevFacts := removalpass.ListProcessesFunc, removalpass.UnitSessionFactsFunc
		t.Cleanup(func() { removalpass.ListProcessesFunc, removalpass.UnitSessionFactsFunc = prevList, prevFacts })
		removalpass.ListProcessesFunc = func(ctx context.Context, env *removal.Env) *removal.Listing {
			listings++
			return prevList(ctx, env)
		}
		removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
			facts++
			return prevFacts(ctx, root, inst, jobsDir, now, warn)
		}
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if res.Reaped != 1 {
			t.Fatalf("reaped %d; want the unit reaped\nstderr:\n%s", res.Reaped, f.stderr.String())
		}
		removalpass.ListProcessesFunc, removalpass.UnitSessionFactsFunc = prevList, prevFacts
		if declare {
			if got := endedRuns(t, log); len(got) != 1 || got[0] != "[1]" {
				t.Fatalf("the gate saw %q; want one run with 1", got)
			}
		}
		return listings, facts
	}
	plainList, plainFacts := count(false)
	gatedList, gatedFacts := count(true)
	if plainList != gatedList || plainFacts != gatedFacts {
		t.Errorf("listings %d -> %d, session reads %d -> %d; want the same with the gate told",
			plainList, gatedList, plainFacts, gatedFacts)
	}
	if plainList == 0 || plainFacts == 0 {
		t.Errorf("listings %d, session reads %d; the counters saw nothing", plainList, plainFacts)
	}
}

// The automatic reap of a unit on its mark, whose session is stopped rather
// than gone, tells the gate an empty value: nobody named the unit, and the
// session can still be resumed.
func TestRemovalGateEnded_AReapOfAStoppedSessionSaysEmpty(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	t.Setenv(config.BeforeRemoveSessionsEndedEnv, "1")
	log := endedGate(t, f.root, 1)
	// The first pass marks the unit over, and a pass on the mark asks the
	// gate.
	for range 2 {
		if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	got := endedRuns(t, log)
	if len(got) == 0 {
		t.Fatalf("the gate never ran\nstderr:\n%s", f.stderr.String())
	}
	for _, v := range got {
		if v != "[]" {
			t.Errorf("the gate saw %s; want an empty value", v)
		}
	}
	if len(*f.removed) != 0 {
		t.Errorf("removed %v; want the instance kept", *f.removed)
	}
}

// Retire of a unit on its mark, whose session is stopped rather than gone,
// tells the gate 1: somebody named the unit to remove.
func TestRemovalGateEnded_RetireOfAStoppedSessionSaysOne(t *testing.T) {
	f := newRetireFixture(t, true)
	log := endedGate(t, f.root, 1)
	if _, _, err := f.run(t, "test-ws-pass"); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if got := endedRuns(t, log); len(got) != 1 || got[0] != "[1]" {
		t.Fatalf("the gate saw %q; want one run with 1", got)
	}
}

// Retire of a unit whose one session reads gone on all three facts tells the
// gate 1.
func TestRemovalGateEnded_RetireOfAGoneSessionSaysOne(t *testing.T) {
	f := newRetireFixture(t, true)
	// The session is gone: no job entry, no record of it in the home, and
	// Claude Code lists nothing.
	if err := os.RemoveAll(filepath.Join(f.jobsDir, passSessionID[:8])); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(f.home, ".claude", "jobs", passSessionID[:8])); err != nil {
		t.Fatal(err)
	}
	f.fake.rows = nil
	log := endedGate(t, f.root, 1)
	out, errOut, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v\n%s%s", err, out, errOut)
	}
	if got := endedRuns(t, log); len(got) != 1 || got[0] != "[1]" {
		t.Fatalf("the gate saw %q; want one run with 1\n%s%s", got, out, errOut)
	}
}

// A working session's retire is refused before the gate, naming the session,
// and the gate records nothing, with the value forged in niwa's own
// environment and the name listed nowhere.
func TestRemovalGateEnded_ALiveSessionIsRefusedBeforeTheGate(t *testing.T) {
	f := newRetireFixture(t, true)
	t.Setenv(config.BeforeRemoveSessionsEndedEnv, "1")
	log := endedGate(t, f.root, 0)
	writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "state.json"),
		fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","tempo":"active"}`, passSessionID))
	_, _, err := f.run(t, "test-ws-pass")
	if err == nil || !strings.Contains(err.Error(), passSessionID) {
		t.Fatalf("retire = %v; want a refusal naming %s", err, passSessionID)
	}
	if got := endedRuns(t, log); got != nil {
		t.Errorf("the gate ran (%q); a working session is refused before it", got)
	}
	if len(*f.removed) != 0 {
		t.Errorf("removed %v; want nothing", *f.removed)
	}
}

// Only reap, retire, cleanup and destroy may tell the gate the sessions
// ended. This pins the call sites: outside the gate's own file, CheckEnded and
// askEnded are called from actReap, cleanupInstance and removalpass.PreflightKept alone;
// TellsEnded is set only where reap and retire build their steps, and ByName,
// which lets a stopped session count, only where retire does. Every other step
// reaches the gate through Check or Ask, which pass it empty.
func TestRemovalGateEnded_OnlyTheFourRemovalsCanSayOne(t *testing.T) {
	fset := token.NewFileSet()
	files := commandSources(t)
	var enders, tellers, named []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "CheckEnded" || sel.Sel.Name == "askEnded") {
						if name != "../removalpass/removal_gate.go" {
							enders = append(enders, name+":"+fn.Name.Name)
						}
					}
				case *ast.KeyValueExpr:
					if k, ok := x.Key.(*ast.Ident); ok && k.Name == "TellsEnded" {
						tellers = append(tellers, name+":"+fn.Name.Name)
					}
					if k, ok := x.Key.(*ast.Ident); ok && k.Name == "ByName" {
						named = append(named, name+":"+fn.Name.Name)
					}
				}
				return true
			})
		}
	}
	if want := []string{"cleanup.go:cleanupInstance", "../removalpass/destroy_preflight.go:PreflightKept", "../removalpass/pass_act.go:actReap"}; strings.Join(enders, " ") != strings.Join(want, " ") {
		t.Errorf("checkEnded/askEnded called from %v; want %v", enders, want)
	}
	if want := []string{"pass_marked.go:reapOneUnit"}; strings.Join(named, " ") != strings.Join(want, " ") {
		t.Errorf("byName set in %v; want retire's reapOneUnit alone", named)
	}
	if want := []string{"pass_marked.go:reapOneUnit", "../removalpass/pass.go:Run"}; strings.Join(tellers, " ") != strings.Join(want, " ") {
		t.Errorf("tellsEnded set in %v; want reap's pass and retire's reapOneUnit alone", tellers)
	}
}
