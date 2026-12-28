package removal

import (
	"testing"
	"time"
)

// The activity keeps go by the facts apart from an agent's own turns, and
// nothing else does: a mark is still voided by those turns, and a keep record's
// hold still ends after them.
func TestSessionActivityApartFromAnAgentsTurns(t *testing.T) {
	recent := keepNow.Add(-time.Hour)
	base := SessionFacts{ID: "01a50000-0000-7000-8000-0000000000p1", UnattributedActivity: recent}
	apart := func(f ActivityFacts) SessionFacts {
		s := base
		s.Apart = &f
		return s
	}
	for name, c := range map[string]struct {
		s    SessionFacts
		keep int
	}{
		"not known":              {base, 1},
		"nothing apart":          {apart(ActivityFacts{}), 0},
		"a person's turn":        {apart(ActivityFacts{Activity: recent}), 1},
		"an unattributed turn":   {apart(ActivityFacts{UnattributedActivity: recent}), 1},
		"an entry not counted":   {apart(ActivityFacts{UncountedActivity: recent}), 1},
		"a turn that can't tell": {apart(ActivityFacts{UnattributedUnreadable: true}), 1},
		"a person's old turn":    {apart(ActivityFacts{Activity: keepNow.Add(-ActivityWindow - time.Second)}), 0},
	} {
		t.Run(name, func(t *testing.T) {
			if keeps := SessionKeeps([]SessionFacts{c.s}, keepNow); len(keeps) != c.keep {
				t.Errorf("keeps %+v, want %d", keeps, c.keep)
			}
			if !c.s.LatestActivity().Equal(recent) || !c.s.LatestTurn().Equal(recent) {
				t.Errorf("latest activity %v, turn %v; want %v for both", c.s.LatestActivity(), c.s.LatestTurn(), recent)
			}
		})
	}
	waiting := apart(ActivityFacts{})
	waiting.Wait = SessionWait{Present: true, Reason: "needs a token", SetAt: recent}
	if keeps := SessionKeeps([]SessionFacts{waiting}, keepNow); len(keeps) != 1 {
		t.Errorf("keeps %+v, want the wait record's alone", keeps)
	}
}
