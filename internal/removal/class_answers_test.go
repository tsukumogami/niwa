package removal

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// evaluateBare runs Evaluate on a bare unit after plant has set it up.
func evaluateBare(t *testing.T, plant func(u *Unit, p *Policy)) Verdict {
	t.Helper()
	u, p := bareUnit(t)
	plant(&u, &p)
	var v Verdict
	finishesWithin(t, 20*time.Second, func() { v = Evaluate(context.Background(), u, p) })
	return v
}

func TestHoldMarkerKeepsAsHeld(t *testing.T) {
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		writeFile(t, filepath.Join(u.InstancePath, DispatchRetainMarker), "their reason")
	})
	held, failed := ChecksHeldFailed(v.Checks)
	if v.Kind != Keep || !held || failed {
		t.Fatalf("verdict %s %+v; want held only", v.Kind, v.Checks)
	}
}

func TestUnreadableMarkerStillHolds(t *testing.T) {
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		mkfifo(t, filepath.Join(u.InstancePath, DispatchRetainMarker))
	})
	hold := checksNamed(v, CheckHold)
	if v.Kind != Keep || len(hold) == 0 {
		t.Fatalf("verdict %s %+v; want the hold check", v.Kind, v.Checks)
	}
	// The marker is there, so it holds the instance whatever its reason.
	if held, failed := ChecksHeldFailed(hold); !held || failed {
		t.Fatalf("hold %+v; a marker that exists holds", hold)
	}
}

func TestHoldBehindASymlinkedNiwaKeepsAsHeld(t *testing.T) {
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		target := t.TempDir()
		symlink(t, target, filepath.Join(u.InstancePath, niwaDirName))
	})
	hold := checksNamed(v, CheckHold)
	if v.Kind != Keep || len(hold) == 0 {
		t.Fatalf("verdict %s %+v; want the hold check", v.Kind, v.Checks)
	}
	if held, failed := ChecksHeldFailed(hold); !held || failed {
		t.Fatalf("hold %+v; a link is found, so want held only", hold)
	}
}

func TestUnreadableInstanceStateKeepsAsCouldNotCheck(t *testing.T) {
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		mkfifo(t, filepath.Join(u.InstancePath, ".niwa", "instance.json"))
	})
	out := checksNamed(v, CheckOutside)
	if len(out) == 0 {
		t.Fatalf("verdict %s %+v; want the outside check", v.Kind, v.Checks)
	}
	if held, failed := ChecksHeldFailed(out); held || !failed {
		t.Fatalf("checks %+v; want could-not-check only", out)
	}
}

func TestStoppedWalkKeepsAsCouldNotCheck(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every directory")
	}
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		dir := filepath.Join(u.InstancePath, "tools", "sealed")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	})
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	if _, failed := ChecksHeldFailed(v.Checks); !failed {
		t.Fatalf("checks %+v; want a check that couldn't run", v.Checks)
	}
}

func TestLiveSessionKeepsAsHeld(t *testing.T) {
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		u.Liveness, u.LivenessReason = LivenessLive, "its session is running"
	})
	live := checksNamed(v, CheckLiveness)
	if v.Kind != Keep || len(live) == 0 {
		t.Fatalf("verdict %s %+v; want the liveness check", v.Kind, v.Checks)
	}
	if held, failed := ChecksHeldFailed(live); !held || failed {
		t.Fatalf("checks %+v; want held only", live)
	}
}

func TestUnreadableSessionKeepsAsCouldNotCheck(t *testing.T) {
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		u.Liveness, u.LivenessReason = LivenessUnreadable, "its session could not be read"
	})
	live := checksNamed(v, CheckLiveness)
	if len(live) == 0 {
		t.Fatalf("verdict %s %+v; want the liveness check", v.Kind, v.Checks)
	}
	if held, failed := ChecksHeldFailed(live); held || !failed {
		t.Fatalf("checks %+v; want could-not-check only", live)
	}
}

func TestChecksHeldFailedReadsUnsetAsHeld(t *testing.T) {
	held, failed := ChecksHeldFailed([]Check{{Name: CheckHold}})
	if !held || failed {
		t.Fatalf("held=%v failed=%v; an unset class reads as held", held, failed)
	}
}
