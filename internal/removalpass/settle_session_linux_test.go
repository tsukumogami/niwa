package removalpass

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// A command line reads empty for a moment while a process starts, and for good
// once it has ended and nobody has waited for it. A terminal that shows none
// isn't known to be the session's, so the instance stays.
func TestSettleSession_ACommandLineThatReadsEmpty(t *testing.T) {
	exe, err := os.Executable()
	must(t, err)
	cmd := &exec.Cmd{Path: exe, Args: []string{"claude", "attach", heldSession[:8]}, Env: append(os.Environ(), standInEnv+"=1")}
	must(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Wait() })
	stat := fmt.Sprintf("/proc/%d/stat", cmd.Process.Pid)
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		b, err := os.ReadFile(stat)
		must(t, err)
		if strings.Contains(string(b), ") Z ") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the test's own process never ended: %s", b)
		}
	}
	s := newSettleFixture(t)
	s.owned, s.procs = removal.NotOwned, always(removal.Process{PID: cmd.Process.Pid, Start: settleStart, Cwd: s.kept})
	wantHeld(t, settled(t.Context(), s.question()), "isn't known to be its session's")
	if s.looks != 1 {
		t.Errorf("%d looks, want one", s.looks)
	}
}
