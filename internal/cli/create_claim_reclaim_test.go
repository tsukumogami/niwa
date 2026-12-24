package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// deadPID returns the PID of a process that has exited and been reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("running true: %v", err)
	}
	return cmd.ProcessState.Pid()
}

// thisHost is the host name markers written by this process carry.
func thisHost(t *testing.T) string {
	t.Helper()
	host, err := claimHostname()
	if err != nil || host == "" {
		t.Skipf("the host name can't be read (%v)", err)
	}
	return host
}

// thisStart is this process's recorded start time.
func thisStart(t *testing.T) int64 {
	t.Helper()
	start, err := claimPIDStartTime(os.Getpid())
	if err != nil || start == 0 {
		t.Skipf("this process's start time can't be read (%v)", err)
	}
	return start
}

// writeMarker makes dir and writes a claim marker into it.
func writeMarker(t *testing.T, dir string, m claimMarker) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, workspace.InstanceClaimMarker), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A claim made by a create that is still running survives every other
// create's reclaim pass, even when those creates run at the same moment and
// are reclaiming dead claims beside it. Nobody shares a directory.
func TestClaimInstanceName_LiveClaimerSurvivesRacingReclaimers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := thisHost(t)
	root := t.TempDir()

	// A create in another process claims ws and keeps running.
	_, live := startClaimHelper(t, root)
	if live != "ws" {
		t.Fatalf("the live helper claimed %q, want ws", live)
	}
	liveDir := filepath.Join(root, live)
	liveMarker, err := os.ReadFile(filepath.Join(liveDir, workspace.InstanceClaimMarker))
	if err != nil {
		t.Fatalf("the live claim has no marker: %v", err)
	}

	const creates = 16
	for round := 0; round < 10; round++ {
		// Two dead claims for the racing creates to reclaim.
		for _, name := range []string{"ws-2", "ws-4"} {
			writeMarker(t, filepath.Join(root, name), claimMarker{PID: deadPID(t), StartTime: 1, Host: host})
		}

		start := make(chan struct{})
		names := make([]string, creates)
		errs := make([]error, creates)
		var wg sync.WaitGroup
		for i := 0; i < creates; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				names[i], _, errs[i] = claimInstanceName("ws", "", "-", root)
			}(i)
		}
		close(start)
		wg.Wait()

		seen := map[string]int{}
		for i, name := range names {
			if errs[i] != nil {
				t.Fatalf("round %d: claim %d: %v", round, i, errs[i])
			}
			if name == live {
				t.Fatalf("round %d: claim %d took the live claim %s", round, i, live)
			}
			if j, dup := seen[name]; dup {
				t.Fatalf("round %d: claims %d and %d both got %q", round, j, i, name)
			}
			seen[name] = i
		}
		got, err := os.ReadFile(filepath.Join(liveDir, workspace.InstanceClaimMarker))
		if err != nil || !bytes.Equal(got, liveMarker) {
			t.Fatalf("round %d: the live claim's marker changed or went (%v)", round, err)
		}
		// Every claim made this round is still in place: no racing reclaim
		// removed a claim whose create was running.
		for name := range seen {
			m, ok := readClaimMarker(filepath.Join(root, name, workspace.InstanceClaimMarker))
			if !ok || m.PID != os.Getpid() {
				t.Fatalf("round %d: the claim on %s lost its marker (%+v)", round, name, m)
			}
		}
		// The dead claims were each reclaimed or reused: none is left as it was.
		for _, name := range []string{"ws-2", "ws-4"} {
			if _, taken := seen[name]; taken {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
				t.Fatalf("round %d: the dead claim %s is still there (%v)", round, name, err)
			}
		}
		for name := range seen {
			if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Only a marker-only directory whose claimer is proven dead is removed;
// everything else is left exactly as it is.
func TestReclaimDeadClaims_RemovesOnlyProvenDeadClaims(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := thisHost(t)
	start := thisStart(t)
	pid := os.Getpid()
	dead := deadPID(t)

	cases := []struct {
		name    string
		setup   func(t *testing.T, dir string)
		removed bool
	}{
		{"a dead claimer", func(t *testing.T, dir string) {
			writeMarker(t, dir, claimMarker{PID: dead, StartTime: 1, Host: host})
		}, true},
		{"a reused PID", func(t *testing.T, dir string) {
			writeMarker(t, dir, claimMarker{PID: pid, StartTime: start + 1, Host: host})
		}, true},
		{"a live claimer", func(t *testing.T, dir string) {
			writeMarker(t, dir, claimMarker{PID: pid, StartTime: start, Host: host})
		}, false},
		{"no marker", func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a marker and another file", func(t *testing.T, dir string) {
			writeMarker(t, dir, claimMarker{PID: dead, StartTime: 1, Host: host})
			if err := os.WriteFile(filepath.Join(dir, ".gitignore"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a marker that doesn't parse", func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, workspace.InstanceClaimMarker), []byte("{"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a marker that is a symlink", func(t *testing.T, dir string) {
			target := filepath.Join(t.TempDir(), "marker")
			data, _ := json.Marshal(claimMarker{PID: dead, StartTime: 1, Host: host})
			if err := os.WriteFile(target, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, workspace.InstanceClaimMarker)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"another host's marker", func(t *testing.T, dir string) {
			writeMarker(t, dir, claimMarker{PID: dead, StartTime: 1, Host: host + "-other"})
		}, false},
		{"a marker with no start time", func(t *testing.T, dir string) {
			writeMarker(t, dir, claimMarker{PID: dead, StartTime: 0, Host: host})
		}, false},
		{"a marker with no PID", func(t *testing.T, dir string) {
			writeMarker(t, dir, claimMarker{PID: 0, StartTime: 1, Host: host})
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "ws-3")
			tc.setup(t, dir)
			reclaimDeadClaims("ws", root)
			_, err := os.Lstat(dir)
			if tc.removed && !os.IsNotExist(err) {
				t.Fatalf("the directory is still there (%v), want it removed", err)
			}
			if !tc.removed && err != nil {
				t.Fatalf("the directory went (%v), want it left", err)
			}
		})
	}
}

// Only the workspace's own numbered names are looked at: another workspace's
// instance, a --name instance and a lookalike are never removed, even with a
// dead claimer's marker in them.
func TestReclaimDeadClaims_LooksOnlyAtNumberedNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := thisHost(t)
	root := t.TempDir()
	for _, name := range []string{"other", "other-2", "ws+feature", "ws-x", "ws-", "ws-2a", "wsx-2"} {
		writeMarker(t, filepath.Join(root, name), claimMarker{PID: deadPID(t), StartTime: 1, Host: host})
	}
	writeMarker(t, filepath.Join(root, "ws-12"), claimMarker{PID: deadPID(t), StartTime: 1, Host: host})
	reclaimDeadClaims("ws", root)
	if _, err := os.Stat(filepath.Join(root, "ws-12")); !os.IsNotExist(err) {
		t.Fatalf("ws-12 is still there (%v), want it reclaimed", err)
	}
	for _, name := range []string{"other", "other-2", "ws+feature", "ws-x", "ws-", "ws-2a", "wsx-2"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("%s went (%v), want it left", name, err)
		}
	}
}

// A dead claim whose instance lock another command holds is left for a later
// create.
func TestReclaimDeadClaims_LeavesADirectoryWhoseLockIsHeld(t *testing.T) {
	host := thisHost(t)
	root := t.TempDir()
	dir := filepath.Join(root, "ws")
	writeMarker(t, dir, claimMarker{PID: deadPID(t), StartTime: 1, Host: host})
	prev := instancelock.TryFunc
	instancelock.TryFunc = func(string, string) (func(), error) {
		return nil, fmt.Errorf("%w by niwa destroy", workspace.ErrLockHeld)
	}
	t.Cleanup(func() { instancelock.TryFunc = prev })

	reclaimDeadClaims("ws", root)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the directory went (%v), want it left while its lock is held", err)
	}
}

// Death is proven only by a missing process or a different start time; a
// permission refusal with no readable start time proves nothing.
func TestClaimerProvenDead(t *testing.T) {
	prevSignal, prevStart := claimProcessSignal, claimPIDStartTime
	t.Cleanup(func() { claimProcessSignal, claimPIDStartTime = prevSignal, prevStart })

	cases := []struct {
		name   string
		signal error
		start  int64
		serr   error
		want   bool
	}{
		{"no such process", syscall.ESRCH, 0, errors.New("gone"), true},
		{"process done", os.ErrProcessDone, 0, errors.New("gone"), true},
		{"alive, same start", nil, 7, nil, false},
		{"alive, other start", nil, 8, nil, true},
		{"alive, start unreadable", nil, 0, errors.New("unreadable"), false},
		{"permission refused, start unreadable", syscall.EPERM, 0, errors.New("unreadable"), false},
		{"permission refused, same start", syscall.EPERM, 7, nil, false},
		{"permission refused, other start", syscall.EPERM, 8, nil, true},
		{"unknown error, start unreadable", errors.New("odd"), 0, errors.New("unreadable"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			claimProcessSignal = func(int) error { return tc.signal }
			claimPIDStartTime = func(int) (int64, error) { return tc.start, tc.serr }
			if got := claimerProvenDead(4242, 7); got != tc.want {
				t.Fatalf("claimerProvenDead = %v, want %v", got, tc.want)
			}
		})
	}
}

// A claim writes a marker naming this process, which reads as a live claim.
func TestClaimInstanceName_WritesAMarkerNamingThisProcess(t *testing.T) {
	host := thisHost(t)
	start := thisStart(t)
	root := t.TempDir()
	name, _, err := claimInstanceName("ws", "", "-", root)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := readClaimMarker(filepath.Join(root, name, workspace.InstanceClaimMarker))
	if !ok {
		t.Fatal("the claim has no readable marker")
	}
	if m.PID != os.Getpid() || m.StartTime != start || m.Host != host {
		t.Fatalf("marker = %+v, want this process (pid %d, start %d, host %q)", m, os.Getpid(), start, host)
	}
	if isDeadClaim(filepath.Join(root, name)) {
		t.Fatal("this process's own claim reads as dead")
	}
}
