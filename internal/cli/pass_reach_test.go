package cli

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// slowFirstEvaluation makes the first unit the pass evaluates take until its
// context ends, as a clone whose checks start hundreds of git processes does
// on a busy host, and every later unit evaluate as usual. It returns the name
// of the unit that was slow, once the pass has run.
func slowFirstEvaluation(t *testing.T) *atomic.Value {
	t.Helper()
	var slow atomic.Value
	var taken atomic.Bool
	prev := evaluateFunc
	evaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		if taken.CompareAndSwap(false, true) {
			slow.Store(u.Name)
			<-ctx.Done()
			return removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{{
				Name: removal.CheckRepository, Class: removal.KeepCouldNotCheck, Evidence: ctx.Err().Error(),
			}}}
		}
		return prev(ctx, u, p)
	}
	t.Cleanup(func() { evaluateFunc = prev })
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
	prev := passDeadline
	passDeadline = 3 * time.Second
	t.Cleanup(func() { passDeadline = prev })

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
