package removal

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// handHolding is one thing a hand removal must keep an instance for, built on
// a checked-out fixture, with the check that names it.
type handHolding struct {
	name  string
	check CheckName
	plant func(t *testing.T, f fixture, p *Policy)
}

func handHoldings() []handHolding {
	return []handHolding{
		{"a local tag", CheckRepository, func(t *testing.T, f fixture, _ *Policy) {
			gitRun(t, f.clone, "tag", "v1")
		}},
		{"a unique ignored file", CheckRepository, func(t *testing.T, f fixture, p *Policy) {
			writeFile(t, filepath.Join(f.clone, ".gitignore"), ".env\n")
			gitRun(t, f.clone, "add", ".gitignore")
			gitRun(t, f.clone, "commit", "-q", "-m", "ignore")
			gitRun(t, f.clone, "push", "-q", "origin", "HEAD")
			writeFile(t, filepath.Join(f.clone, ".env"), "A=1\n")
			p.IgnoredUnique = true
		}},
		{"an outside file", CheckOutside, func(t *testing.T, f fixture, _ *Policy) {
			writeFile(t, filepath.Join(f.instance, "results.csv"), "1,2\n")
		}},
		{"a skip-worktree edit", CheckRepository, func(t *testing.T, f fixture, _ *Policy) {
			gitRun(t, f.clone, "update-index", "--skip-worktree", "README")
			writeFile(t, filepath.Join(f.clone, "README"), "edited\n")
		}},
	}
}

// For each holding the hand verdict names the same checks, with the same
// evidence and paths, as Evaluate does for the same unit once its session is
// gone: both run the same functions.
func TestEvaluateHandGivesEvaluatesEvidence(t *testing.T) {
	for _, h := range handHoldings() {
		t.Run(h.name, func(t *testing.T) {
			f := checkedOut(t)
			p := f.policy(t)
			h.plant(t, f, &p)

			hand := EvaluateHand(context.Background(), f.unit(), p)
			full := Evaluate(context.Background(), f.unit(), p)
			if hand.Kind != Keep || len(hand.Checks) == 0 {
				t.Fatalf("hand verdict %s %+v; want keep", hand.Kind, hand.Checks)
			}
			named := false
			for _, c := range hand.Checks {
				if c.Name == h.check {
					named = true
				}
			}
			if !named {
				t.Fatalf("hand checks %+v; want the %s check", hand.Checks, h.check)
			}
			if !reflect.DeepEqual(hand.Checks, full.Checks) {
				t.Fatalf("hand checks %+v\nEvaluate's checks %+v; want the same", hand.Checks, full.Checks)
			}
			if !reflect.DeepEqual(hand.Paths, full.Paths) {
				t.Fatalf("hand paths %+v\nEvaluate's paths %+v", hand.Paths, full.Paths)
			}
		})
	}
}

// EvaluateHand never reads the session's liveness: a unit Evaluate keeps for
// a live, unreadable or unknown session, with no process listing at all, is
// reaped by the hand verdict when it holds nothing, and a holding is named
// without a liveness check ahead of it.
func TestEvaluateHandNeverConsultsLiveness(t *testing.T) {
	for _, l := range []Liveness{LivenessLive, LivenessUnreadable, LivenessUnknown, LivenessStopped} {
		f := checkedOut(t)
		p := f.policy(t)
		p.Processes = nil
		u := f.unit()
		u.Liveness, u.LivenessReason = l, "its session could not be read"

		if v := Evaluate(context.Background(), u, p); v.Kind != Keep {
			t.Fatalf("liveness %d: Evaluate gave %s; the fixture needs a unit it keeps", l, v.Kind)
		}
		if v := EvaluateHand(context.Background(), u, p); v.Kind != Reap || len(v.Checks) != 0 {
			t.Errorf("liveness %d: hand verdict %s %+v; want reap", l, v.Kind, v.Checks)
		}

		gitRun(t, f.clone, "tag", "v1")
		v := EvaluateHand(context.Background(), u, p)
		for _, c := range v.Checks {
			if c.Name == CheckLiveness || strings.Contains(c.Evidence, "session") {
				t.Errorf("liveness %d: hand check %+v reads the session", l, c)
			}
		}
		if first, ok := v.First(); !ok || first.Name != CheckRepository {
			t.Errorf("liveness %d: hand checks %+v; want the repository check first", l, v.Checks)
		}
	}
}

// A configuration the rule can't read keeps a unit through the hand entry
// point as it does through Evaluate: ignored files count as unique.
func TestEvaluateHandKeepsOnAWorkspaceConfigurationError(t *testing.T) {
	f := checkedOut(t)
	writeFile(t, filepath.Join(f.clone, ".gitignore"), ".env\n")
	gitRun(t, f.clone, "add", ".gitignore")
	gitRun(t, f.clone, "commit", "-q", "-m", "ignore")
	gitRun(t, f.clone, "push", "-q", "origin", "HEAD")
	writeFile(t, filepath.Join(f.clone, ".env"), "A=1\n")
	p := f.policy(t)
	p.ConfigError = context.Canceled
	v := EvaluateHand(context.Background(), f.unit(), p)
	if v.Kind != Keep {
		t.Fatalf("hand verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	full := Evaluate(context.Background(), f.unit(), p)
	if !reflect.DeepEqual(v.Checks, full.Checks) {
		t.Fatalf("hand checks %+v; Evaluate's %+v", v.Checks, full.Checks)
	}
}
