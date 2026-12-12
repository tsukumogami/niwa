package watch

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

func TestPassLockPath(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	want := filepath.Join(home, ".niwa", "locks", hostdir.WorkspaceKey(root)+".lock")
	if got := PassLockPath(home, root); got != want {
		t.Errorf("PassLockPath = %q, want %q", got, want)
	}
	if !strings.HasPrefix(filepath.Base(want), "w-") {
		t.Errorf("lock name %q should start with w-", filepath.Base(want))
	}
}

func TestPassLockHolder(t *testing.T) {
	started := time.Date(2026, 12, 7, 10, 2, 11, 0, time.FixedZone("x", 3600))
	got := PassLockHolder(4121, started)
	want := "niwa watch --once (pid 4121, started 2026-12-07T09:02:11Z)"
	if got != want {
		t.Errorf("PassLockHolder = %q, want %q", got, want)
	}
	back, ok := HolderStarted(got)
	if !ok || !back.Equal(started) {
		t.Errorf("HolderStarted(%q) = %v, %v; want %v", got, back, ok, started)
	}
}

func TestHolderStarted_NotAPassHolder(t *testing.T) {
	for _, h := range []string{"", "another niwa command", "niwa apply (pid 3)", "niwa watch --once (pid 1, started yesterday)"} {
		if _, ok := HolderStarted(h); ok {
			t.Errorf("HolderStarted(%q) reported a start time", h)
		}
	}
}

// TestTakePassLock_HeldNamesHolder takes the lock twice: the second take is
// refused without waiting, wraps ErrLockHeld, and HolderFromLockError gives
// back the first taker's holder line.
func TestTakePassLock_HeldNamesHolder(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	started := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	release, err := TakePassLock(home, root, 11, started)
	if err != nil {
		t.Fatalf("first take: %v", err)
	}
	_, err = TakePassLock(home, root, 12, started.Add(time.Minute))
	if !errors.Is(err, filelock.ErrLockHeld) {
		t.Fatalf("second take: want ErrLockHeld, got %v", err)
	}
	if got, want := HolderFromLockError(err), PassLockHolder(11, started); got != want {
		t.Errorf("HolderFromLockError = %q, want %q", got, want)
	}
	release()
	release2, err := TakePassLock(home, root, 13, started)
	if err != nil {
		t.Fatalf("take after release: %v", err)
	}
	release2()
}

func TestHolderFromLockError_OtherErrors(t *testing.T) {
	if got := HolderFromLockError(nil); got != "" {
		t.Errorf("nil error gave %q", got)
	}
	if got := HolderFromLockError(errors.New("lock is held by x")); got != "" {
		t.Errorf("an error not wrapping ErrLockHeld gave %q", got)
	}
}

func TestHungThreshold(t *testing.T) {
	cases := []struct {
		interval, want time.Duration
	}{
		{0, time.Hour},
		{10 * time.Minute, time.Hour},
		{30 * time.Minute, time.Hour},
		{45 * time.Minute, 90 * time.Minute},
		{2 * time.Hour, 4 * time.Hour},
	}
	for _, tc := range cases {
		if got := HungThreshold(tc.interval); got != tc.want {
			t.Errorf("HungThreshold(%s) = %s, want %s", tc.interval, got, tc.want)
		}
	}
}

func TestFormatHeld(t *testing.T) {
	cases := map[time.Duration]string{
		3*time.Hour + 12*time.Minute + 40*time.Second: "3h12m",
		time.Hour + 30*time.Second:                    "1h0m",
		45 * time.Minute:                              "45m",
		-time.Second:                                  "0m",
	}
	for d, want := range cases {
		if got := FormatHeld(d); got != want {
			t.Errorf("FormatHeld(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestSkipLine(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 14, 11, 0, time.UTC)
	fresh := PassLockHolder(4121, now.Add(-10*time.Minute))
	line, warn := SkipLine(fresh, now, HungThreshold(0))
	if warn {
		t.Error("a holder under the threshold must not warn")
	}
	if want := "niwa watch: another pass is running in this workspace (" + fresh + "); skipped"; line != want {
		t.Errorf("skip line = %q, want %q", line, want)
	}

	hung := PassLockHolder(4121, now.Add(-(3*time.Hour + 12*time.Minute)))
	line, warn = SkipLine(hung, now, HungThreshold(0))
	if !warn {
		t.Error("a holder past the threshold must warn")
	}
	if want := "niwa watch: warning: a pass has held this workspace for 3h12m (" + hung + "); skipped"; line != want {
		t.Errorf("warning line = %q, want %q", line, want)
	}

	// A longer interval raises the threshold past the same holder.
	if _, warn := SkipLine(hung, now, HungThreshold(2*time.Hour)); warn {
		t.Error("a holder under a two-interval threshold must not warn")
	}

	// A holder whose start can't be read is never called hung.
	if _, warn := SkipLine("another niwa command", now, HungThreshold(0)); warn {
		t.Error("an unreadable holder must not warn")
	}
}

// TestHolderFromLockError_PinsFilelockWording pins the exact text filelock
// gives a held lock, which HolderFromLockError cuts the holder out of: a
// reword in filelock fails here rather than turning every skip line's holder
// into an empty string.
func TestHolderFromLockError_PinsFilelockWording(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	started := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	release, err := TakePassLock(home, root, 21, started)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = TakePassLock(home, root, 22, started)
	if err == nil {
		t.Fatal("second take succeeded")
	}
	if want := "lock is held by " + PassLockHolder(21, started); err.Error() != want {
		t.Errorf("filelock's held-lock error reads %q, want %q", err.Error(), want)
	}
}
