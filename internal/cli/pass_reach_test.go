package cli

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// slowFirstEvaluation makes the first unit the pass evaluates take until its
// context ends, as a clone whose checks start hundreds of git processes does
// on a busy host, and every later unit evaluate as usual. It returns the name
// of the unit that was slow, once the pass has run.
func slowFirstEvaluation(t *testing.T) *atomic.Value {
	t.Helper()
	var slow atomic.Value
	var taken atomic.Bool
	prev := removalpass.EvaluateFunc
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		if taken.CompareAndSwap(false, true) {
			slow.Store(u.Name)
			<-ctx.Done()
			return removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{{
				Name: removal.CheckRepository, Class: removal.KeepCouldNotCheck, Evidence: ctx.Err().Error(),
			}}}
		}
		return prev(ctx, u, p)
	}
	t.Cleanup(func() { removalpass.EvaluateFunc = prev })
	return &slow
}

// addEmptyInstances adds n instances no session mapping names and that hold
// nothing, so each is quick to judge.
func (f passFixture) addEmptyInstances(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		makeReapInstance(t, f.root, fmt.Sprintf("test-ws-empty-%d", i))
	}
}

// A pass over many units whose first unit's checks take longer than the
// deadline still judges the units after it: one slow unit doesn't leave every
// other unit unreached (tsukumogami/niwa#1541).
func TestPassVerdictOnlyJudgesUnitsAfterASlowFirstUnit(t *testing.T) {
	f := newPassFixture(t)
	f.addEmptyInstances(t, 4)
	slow := slowFirstEvaluation(t)
	prev := removalpass.PassDeadline
	removalpass.PassDeadline = 3 * time.Second
	t.Cleanup(func() { removalpass.PassDeadline = prev })

	res := runVerdictPass(t, f, "")
	if len(res.Verdicts) != 5 {
		t.Fatalf("verdicts %+v; want all five units listed", res.Verdicts)
	}
	slowName, _ := slow.Load().(string)
	var unreached []string
	for _, v := range res.Verdicts {
		if v.Name == slowName {
			if v.Reached && v.Verdict.Kind == removal.Reap {
				t.Errorf("the slow unit %s was answered removable", v.Name)
			}
			continue
		}
		if !v.Reached {
			unreached = append(unreached, v.Name)
		}
	}
	if len(unreached) == len(res.Verdicts)-1 {
		t.Errorf("after the slow unit %s, every unit was not reached: %v; want the pass to judge the units after it", slowName, unreached)
	}
}

// slowFirstVerdict makes the first unit the pass evaluates wait until its
// context ends and then answer v, and every later unit evaluate as usual.
// It returns the slow unit's name once the pass has run.
func slowFirstVerdict(t *testing.T, v removal.Verdict) *atomic.Value {
	t.Helper()
	var slow atomic.Value
	var taken atomic.Bool
	prev := removalpass.EvaluateFunc
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		if taken.CompareAndSwap(false, true) {
			slow.Store(u.Name)
			<-ctx.Done()
			return v
		}
		return prev(ctx, u, p)
	}
	t.Cleanup(func() { removalpass.EvaluateFunc = prev })
	return &slow
}

// An acting pass whose first unit runs past its budget goes on to judge the
// next unit, and never acts on the slow one, even when its evaluation, cut
// short, came back removable.
func TestPassActingKeepsASlowUnitAndJudgesTheNext(t *testing.T) {
	f := newPassFixture(t)
	f.addKeptUnit(t, "test-ws-kept", "unpushed-work")
	slow := slowFirstVerdict(t, removal.Verdict{Kind: removal.Reap})
	prev := removalpass.PassDeadline
	removalpass.PassDeadline = 8 * time.Second
	t.Cleanup(func() { removalpass.PassDeadline = prev })

	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	slowName, _ := slow.Load().(string)
	if slowName == "" {
		t.Fatal("no unit was evaluated")
	}
	for _, d := range *f.destroyed {
		if filepath.Base(d) == slowName {
			t.Fatalf("the slow unit %s was removed though its time ran out", slowName)
		}
	}
	var sawOther bool
	for _, o := range res.Outcomes {
		if o.Name == slowName {
			if o.Reach != removalpass.ReachCut {
				t.Errorf("slow unit outcome %+v; want it cut short", o)
			}
			continue
		}
		sawOther = true
		if o.Reach == removalpass.ReachCut || o.Reach == removalpass.ReachNone {
			t.Errorf("unit %s after the slow one was not judged: %+v", o.Name, o)
		}
	}
	if !sawOther {
		t.Fatalf("outcomes %+v; want the unit after the slow one", res.Outcomes)
	}
}

// niwa reap --verdict-only's pass has no shared deadline: a slow unit runs
// out of its own time, named by the check that ran out, and every other unit
// is judged, each handed on as soon as it is.
func TestPassVerdictOnlyWithoutAPassDeadlineJudgesEveryUnit(t *testing.T) {
	f := newPassFixture(t)
	f.addEmptyInstances(t, 4)
	slow := slowFirstVerdict(t, removal.Verdict{Kind: removal.Reap, OutOfTime: removal.CheckRepository})
	prevPass, prevUnit := removalpass.PassDeadline, removalpass.VerdictUnitDeadline
	removalpass.PassDeadline, removalpass.VerdictUnitDeadline = 2*time.Second, 3*time.Second
	t.Cleanup(func() { removalpass.PassDeadline, removalpass.VerdictUnitDeadline = prevPass, prevUnit })

	var streamed []string
	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(),
		NoPassDeadline: true, OnVerdict: func(v removalpass.UnitVerdict) { streamed = append(streamed, v.Name) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Verdicts) != 5 || len(streamed) != 5 {
		t.Fatalf("verdicts %+v, streamed %v; want all five units, each handed on", res.Verdicts, streamed)
	}
	slowName, _ := slow.Load().(string)
	for i, v := range res.Verdicts {
		if streamed[i] != v.Name {
			t.Errorf("streamed %v; want the order of the verdicts", streamed)
		}
		if v.Name == slowName {
			if v.Reached || v.OutOfTime != string(removal.CheckRepository) {
				t.Errorf("slow unit %+v; want not reached, naming the repository check", v)
			}
			var out bytes.Buffer
			printVerdictsText(&out, []removalpass.UnitVerdict{v})
			if want := slowName + ": not finished: the repository check timed out: the checks of this instance have 3s together\n"; out.String() != want {
				t.Errorf("text %q; want %q", out.String(), want)
			}
			continue
		}
		if !v.Reached {
			t.Errorf("unit %s not reached; a pass with no shared deadline judges every unit", v.Name)
		}
	}
}

// A unit whose scan never finishes is kept and names the scan, though the
// rule beside it finished and found nothing to keep.
func TestPassVerdictOnlyKeepsAUnitWhoseScanWasCutThoughItsRuleFinished(t *testing.T) {
	f := newPassFixture(t)
	var rule atomic.Value
	prevEval, prevScan, prevUnit := removalpass.EvaluateFunc, removalpass.ExtraScanOptions, removalpass.VerdictUnitDeadline
	// The unit's time ends as soon as the rule has answered.
	ctx, endUnit := context.WithCancel(context.Background())
	t.Cleanup(endUnit)
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		v := prevEval(ctx, u, p)
		if ctx.Err() == nil {
			rule.Store(v.Kind)
		}
		endUnit()
		return v
	}
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithGitCommand(func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			<-ctx.Done()
			return plainScanGit(ctx, dir, env, args...)
		}),
	}
	// Only a scan that keeps the rule from starting waits this long.
	removalpass.VerdictUnitDeadline = 20 * time.Second
	t.Cleanup(func() {
		removalpass.EvaluateFunc, removalpass.ExtraScanOptions, removalpass.VerdictUnitDeadline = prevEval, prevScan, prevUnit
	})

	res, err := runPass(ctx, f.root, removalpass.PassVerdictOnly,
		removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), NoPassDeadline: true})
	if err != nil {
		t.Fatal(err)
	}
	if kind, _ := rule.Load().(removal.Kind); kind != removal.Reap {
		t.Fatalf("the rule answered %v before the unit's time ended; the test needs it to find nothing to keep", rule.Load())
	}
	u := verdictByName(t, res.Verdicts, "test-ws-pass")
	if u.Reached || u.OutOfTime != string(removal.CheckScan) {
		t.Errorf("reached %t, out of time in %q; want not reached, naming the scan", u.Reached, u.OutOfTime)
	}
	if u.Verdict.Kind != removal.Keep {
		t.Errorf("a unit whose scan didn't finish was answered %v; want a keep", u.Verdict.Kind)
	}
}

// With the scan beside the rule, one pass still keeps an instance whose
// clone holds an unpushed commit, on an item from each of the two, and
// answers removable for one like it that holds nothing.
func TestPassVerdictOnlyKeepsOnWhatTheScanAndTheRuleEachFind(t *testing.T) {
	f := newPassFixture(t)
	f.addKeptUnit(t, "test-ws-kept", "unpushed-work")
	scanWaitsForTheRule(t)

	vs := runVerdictPass(t, f, "").Verdicts
	kept := verdictByName(t, vs, "test-ws-kept")
	if !kept.Reached || kept.Verdict.Kind != removal.Keep {
		t.Fatalf("the instance with an unpushed commit: reached %t, %v (%s); want a keep", kept.Reached, kept.Verdict.Kind, describeItems(kept.Verdict.Checks))
	}
	for _, name := range []removal.CheckName{removal.CheckScan, removal.CheckRepository} {
		if items := checksNamed(kept.Verdict, name); len(items) == 0 || !items[0].Held() {
			t.Errorf("no held %s item in %s", name, describeItems(kept.Verdict.Checks))
		}
	}
	clean := verdictByName(t, vs, "test-ws-pass")
	if !clean.Reached || clean.Verdict.Kind != removal.Reap {
		t.Errorf("the instance holding nothing: reached %t, %v (%s); want removable", clean.Reached, clean.Verdict.Kind, describeItems(clean.Verdict.Checks))
	}
}
