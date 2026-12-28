package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hangingListing puts a stand-in codex on PATH whose listing starts a helper
// process, set up by the shell commands in helper, and waits for it. The helper
// ends by itself after 20 seconds, and the listing with it, so no test signals
// either by its process id. The listing writes both ids to the returned file
// once the helper is set up.
func hangingListing(t *testing.T, helper string) (pids string) {
	t.Helper()
	pids = filepath.Join(canonicalTempDir(t), "pids")
	fakeProbeAgent(t, "codex", `( `+helper+`; : > '`+pids+`.ready'; exec sleep 20 ) &
tries=0
while [ ! -e '`+pids+`.ready' ]; do
	tries=$((tries + 1))
	[ "$tries" -lt 400 ] || exit 1
	sleep 0.05
done
echo "$$ $!" > '`+pids+`.tmp'
mv '`+pids+`.tmp' '`+pids+`'
wait
`)
	return pids
}

// onceListing calls stop as soon as the stand-in listing that writes to pids,
// and its helper, are running, and never if they aren't within 20 seconds. The
// returned channel gives the time of the call, or is closed without one.
func onceListing(pids string, stop func()) <-chan time.Time {
	stopped := make(chan time.Time, 1)
	go func() {
		defer close(stopped)
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(pids); err == nil {
				stopped <- time.Now()
				stop()
				return
			}
		}
	}()
	return stopped
}

// requireListingGone fails the test when the listing that wrote pids, or its
// helper, is still running now that niwa has gone on.
func requireListingGone(t *testing.T, pids string) {
	t.Helper()
	data, err := os.ReadFile(pids)
	if err != nil {
		t.Fatalf("the stand-in listing and its helper weren't both running before the stop: %v", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		t.Fatalf("the stand-in listing wrote %q, want two process ids", data)
	}
	for i, who := range []string{"listing", "listing's helper"} {
		pid, err := strconv.Atoi(fields[i])
		if err != nil {
			t.Fatal(err)
		}
		if isRunning(t, pid) {
			t.Errorf("the %s (%d) keeps running after niwa went on", who, pid)
		}
	}
}

// A listing stopped by its time limit is over only once its helper is, though
// the helper ignores SIGTERM and holds none of the listing's output. The error
// is the time limit's.
func TestListAgentMCPServers_TimeLimitStopsAHelperThatIgnoresTerm(t *testing.T) {
	pids := hangingListing(t, helperIgnoresTerm)
	prev := mcpProbeTimeout
	// Long enough for the stand-in and its helper to be set up on a busy machine.
	mcpProbeTimeout = 5 * time.Second
	t.Cleanup(func() { mcpProbeTimeout = prev })

	_, err := listAgentMCPServers(context.Background(), probeSpec(t), t.TempDir(), os.Environ())
	requireListingGone(t, pids)
	if want := "codex mcp list --json did not finish within 5s"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// A listing whose processes end on SIGTERM is over at once, well before a
// SIGKILL is due.
func TestListAgentMCPServers_NormalStopIsQuick(t *testing.T) {
	pids := hangingListing(t, helperEndsOnTerm)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := onceListing(pids, cancel)

	_, err := listAgentMCPServers(ctx, probeSpec(t), t.TempDir(), os.Environ())
	ended := time.Now()
	requireListingGone(t, pids)
	if err == nil {
		t.Error("a stopped listing gave no error")
	}
	if took := ended.Sub(<-stopped); took >= time.Second {
		t.Errorf("the stop took %s, want less than the second before a SIGKILL", took)
	}
}

// A signal while dispatch waits for the listing stops the listing, its helper
// included, and ends the dispatch as any signal before the launch does: by that
// signal, with the instance removed and nothing launched, and not as a listing
// that failed.
func TestDispatch_SignalDuringMCPListing_StopsItAndRollsBack(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		name string
	}{
		{syscall.SIGTERM, "SIGTERM"},
		{syscall.SIGINT, "SIGINT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			plainTerminalEnv(t)
			_, f := authorityWorkspace(t, twoServerWorkspace, "")
			useCodex(t)
			approveBoth(t)
			// For the CODEX_HOME and the real listing it sets up; its codex is
			// behind the next one on PATH.
			fakeCodexListing(t, "[]")
			pids := hangingListing(t, helperIgnoresTerm)
			// The grace period as it is, but recorded rather than ending the
			// test binary.
			graceOver := stubInterruptExit(t, dispatchInterruptGrace)
			dispatchMCPServers = []string{"s1", "s2"}
			// The handler is registered for as long as the listing runs.
			stopped := onceListing(pids, func() { _ = syscall.Kill(os.Getpid(), tc.sig) })

			_, stderr, err := runDispatchCmd(t, "do a thing")
			requireListingGone(t, pids)
			if _, ok := <-stopped; !ok {
				t.Fatal("no signal was sent")
			}
			var die *dispatchInterruptedError
			if !errors.As(err, &die) {
				t.Fatalf("err = %v, want a *dispatchInterruptedError\n%s", err, stderr)
			}
			if die.sig != tc.sig {
				t.Errorf("signal = %v, want %v", die.sig, tc.sig)
			}
			if want := "niwa: error: dispatch interrupted by " + tc.name + " before its worker was launched; " + instanceRemovedClause; err.Error() != want {
				t.Errorf("err = %q, want %q", err, want)
			}
			if f.launchCalled != 0 {
				t.Errorf("launch called %d times after a signal, want 0", f.launchCalled)
			}
			if f.destroyCalled != 1 || f.destroyedPath != f.instancePath {
				t.Errorf("destroy called %d times on %q, want once on %q", f.destroyCalled, f.destroyedPath, f.instancePath)
			}
			select {
			case <-graceOver:
				t.Error("stopping the listing took longer than a signalled dispatch has")
			default:
			}
		})
	}
}
