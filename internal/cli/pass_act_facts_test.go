package cli

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// raceSession is the pass fixture's session, whose unit the pass removes.
const raceSession = passSessionID

// mapRaceSession marks the fixture's mapping as one niwa dispatch wrote, so
// removalpass.UnitSessionFacts reads its session's facts.
func mapRaceSession(t *testing.T, f passFixture) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(f.root, raceSession)
	if err != nil {
		t.Fatal(err)
	}
	m.Origin = workspace.MappingOriginDispatch
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
}

// onSecondFactsRead runs fn just before the pass's second read of the unit's
// facts, the re-read before removal, then reads them with the real reader.
// The fixture's Claude session has no job entry, which is what lets the pass
// remove its unit, and which the reader also reads as deleted, so its facts
// would never keep. A Codex session, never read as deleted, is the real case;
// here the read's Deleted flag is cleared so the facts it read count. It
// counts the reads.
func onSecondFactsRead(t *testing.T, fn func()) *int {
	t.Helper()
	calls := 0
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
		calls++
		if calls == 2 && fn != nil {
			fn()
		}
		facts, ok := prev(ctx, root, inst, jobsDir, now, warn)
		for i := range facts {
			facts[i].Deleted = false
		}
		return facts, ok
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
	return &calls
}

// With no fact set at any read, the unit is removed: the control for the race
// tests below.
func TestPassAct_ReReadsFactsAndRemovesAUnitStillWithoutThem(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	mapRaceSession(t, f)
	calls := onSecondFactsRead(t, nil)
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit removed\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
	}
	if *calls != 2 {
		t.Fatalf("the facts were read %d times; want once to judge and once more before removal", *calls)
	}
}

// A wait record set after the rule's read, while the gate runs, is seen by
// the re-read before removal, and the unit is kept with its hold line.
func TestPassAct_AWaitSetBeforeTheReReadKeepsTheUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	mapRaceSession(t, f)
	onSecondFactsRead(t, func() {
		if _, err := workspace.WriteHold(f.root, raceSession, "needs the release token"); err != nil {
			t.Fatal(err)
		}
	})
	keptAtActing(t, f, "held by session "+raceSession+": waiting on a person: \"needs the release token\"")
}

// A mode set after the rule's read keeps the unit the same way.
func TestPassAct_AModeSetBeforeTheReReadKeepsTheUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	mapRaceSession(t, f)
	onSecondFactsRead(t, func() {
		if _, err := workspace.UpdateSessionState(context.Background(), f.root, raceSession, "test", func(st *workspace.SessionState) error {
			st.Mode = &workspace.ModeFact{Value: "interactive", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside, SetAt: time.Now().UTC().Truncate(time.Second)}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	keptAtActing(t, f, "held by session "+raceSession+": mode interactive, set by person")
}

// A re-read of the facts cut short keeps the unit rather than remove it on
// part of its facts.
func TestPassAct_AFactsReReadCutShortKeepsTheUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	calls := 0
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
		calls++
		if calls == 2 {
			return nil, false
		}
		return prev(ctx, root, inst, jobsDir, now, warn)
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
	keptAtActing(t, f, "its sessions' facts could not be read")
}

// In an acting pass, a unit whose first facts read is cut short is counted
// as not reached.
func TestPassAct_AFactsReadCutShortCountsAsUnreached(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	prev := removalpass.UnitSessionFactsFunc
	removalpass.UnitSessionFactsFunc = func(context.Context, string, string, string, time.Time, io.Writer) ([]removal.SessionFacts, bool) {
		return nil, false
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(*removed) != 0 {
		t.Fatalf("reaped %d, removed %v; want the unit left", res.Reaped, *removed)
	}
	if res.Unreached != 1 {
		t.Fatalf("unreached %d; want 1\nstderr:\n%s", res.Unreached, f.stderr.String())
	}
	if strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass") {
		t.Fatalf("a cut-short read printed a kept line:\n%s", f.stderr.String())
	}
}
