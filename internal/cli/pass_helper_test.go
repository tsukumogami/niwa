package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// liveHelper is a real process started in the instance for the pass tests:
// sleep, the test's child, watched so a test can tell whether anything
// ended it.
type liveHelper struct {
	cmd   *exec.Cmd
	ended chan struct{}
}

func startLiveHelper(t *testing.T, dir string) liveHelper {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the pass's real listing is read from /proc here")
	}
	cmd := exec.Command("sleep", "60")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep: ", err)
	}
	h := liveHelper{cmd: cmd, ended: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(h.ended) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-h.ended })
	return h
}

func (h liveHelper) pid() int { return h.cmd.Process.Pid }

// register writes the helper's pid record through the ledger, as niwa
// helper writes it, with its start time shifted by skew (zero for the
// process's own).
func (h liveHelper) register(t *testing.T, ledger removal.LedgerStore, inst string, skew time.Duration) {
	t.Helper()
	info, err := removal.NewProcessEnv("", t.TempDir()).ReadProcess(context.Background(), h.pid())
	if err != nil {
		t.Fatal(err)
	}
	if err := removal.WritePidRecord(ledger, inst, removal.PidRecord{
		PID: h.pid(), Started: info.Start.Add(skew), Command: info.Command, Purpose: "test helper", WrittenAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

// stillRunning asserts nothing ended the helper: niwa never signals one.
func (h liveHelper) stillRunning(t *testing.T) {
	t.Helper()
	select {
	case <-h.ended:
		t.Fatalf("helper %d ended during the pass: %v", h.pid(), h.cmd.ProcessState)
	case <-time.After(200 * time.Millisecond):
	}
}

// A registered helper alive in a stopped, marked unit the rule otherwise
// passes doesn't keep it: the unit is reaped and the helper keeps running,
// never sent a signal.
func TestPassHelper_ARegisteredHelperDoesNotKeepAStoppedUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	h := startLiveHelper(t, filepath.Join(f.inst, "tools"))
	h.register(t, f.ledger(), f.inst, 0)
	realProcessListing(t)

	res := f.run(t)
	if res.Reaped != 1 || len(*f.removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit reaped with its helper alive\nstderr:\n%s", res.Reaped, *f.removed, f.stderr.String())
	}
	if o := f.outcome(t, res); o.Kind != removalpass.OutcomeReapedOnMark {
		t.Fatalf("outcome %+v; want reaped on its mark", o)
	}
	h.stillRunning(t)
}

// The same process with no record keeps the unit through liveness.
func TestPassHelper_AnUnregisteredProcessKeepsAStoppedUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	h := startLiveHelper(t, filepath.Join(f.inst, "tools"))
	realProcessListing(t)

	res := f.run(t)
	f.kept(t, res, "a live process has its working directory in the instance: pid "+strconv.Itoa(h.pid()))
	h.stillRunning(t)
}

// A record written by hand, with no ledger entry, releases nothing.
func TestPassHelper_AHandWrittenRecordKeepsTheUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	h := startLiveHelper(t, filepath.Join(f.inst, "tools"))
	info, err := removal.NewProcessEnv("", t.TempDir()).ReadProcess(context.Background(), h.pid())
	if err != nil {
		t.Fatal(err)
	}
	body := `{"schema":"niwa.pid/v1","pid":` + strconv.Itoa(h.pid()) + `,"started":"` + info.Start.Format(time.RFC3339Nano) +
		`","command":"sleep","purpose":"hand","written_at":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"}`
	writeTestFile(t, filepath.Join(f.inst, ".niwa", "pids", strconv.Itoa(h.pid())+".json"), body)
	realProcessListing(t)

	res := f.run(t)
	f.kept(t, res, "a live process has its working directory in the instance: pid "+strconv.Itoa(h.pid()))
}

// A record whose start time isn't the live process's (its pid reused)
// releases nothing.
func TestPassHelper_AReusedPidKeepsTheUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	h := startLiveHelper(t, filepath.Join(f.inst, "tools"))
	h.register(t, f.ledger(), f.inst, -time.Minute)
	realProcessListing(t)

	res := f.run(t)
	f.kept(t, res, "a live process has its working directory in the instance: pid "+strconv.Itoa(h.pid()))
}

// lateHelperListing sets the pass's listings up for a helper that shows up
// after the pass's first listing: the first listing is taken before start
// runs, so the process isn't in it. hide names the listings, counted from
// one, that miss the process anyway, as a listing taken a moment too early
// would.
func lateHelperListing(t *testing.T, start func(), hide map[int]bool) *int {
	t.Helper()
	calls := 0
	var pid int
	prev := removalpass.ListProcessesFunc
	removalpass.ListProcessesFunc = func(ctx context.Context, env *removal.Env) *removal.Listing {
		calls++
		l := env.ListProcesses(ctx)
		if calls == 1 {
			start()
		}
		if hide[calls] && l.Err == nil {
			var kept []removal.Process
			for _, p := range l.Procs {
				if p.PID != pid {
					kept = append(kept, p)
				}
			}
			l.Procs = kept
		}
		return l
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
	return &pid
}

// A helper that starts after the pass's first listing is new in the
// re-read's listing and in the tombstone's. Registered, it is the unit's own
// helper at both and doesn't keep the unit; unregistered, it keeps it, at
// the re-read or, when the re-read's listing missed it, on the tombstone.
func TestPassHelper_TheReReadAndTheTombstoneApplyTheRecords(t *testing.T) {
	for name, tc := range map[string]struct {
		register bool
		hide     map[int]bool
		reaped   bool
		want     string
	}{
		"registered, seen at the re-read":           {register: true, reaped: true},
		"registered, first seen on the tombstone":   {register: true, hide: map[int]bool{2: true}, reaped: true},
		"unregistered, seen at the re-read":         {want: "changed during the pass: process "},
		"unregistered, first seen on the tombstone": {hide: map[int]bool{2: true}, want: "changed during the pass: process "},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPassFixture(t)
			home := lockTestHome(t)
			// The ledger matches an instance by its creation time.
			st, err := workspace.LoadState(f.inst)
			if err != nil {
				t.Fatal(err)
			}
			st.Created = time.Now().Add(-time.Hour).UTC()
			if err := workspace.SaveState(f.inst, st); err != nil {
				t.Fatal(err)
			}
			removed := realRemoval(t)
			var h liveHelper
			var pidp *int
			pidp = lateHelperListing(t, func() {
				h = startLiveHelper(t, filepath.Join(f.inst, "tools"))
				*pidp = h.pid()
				if tc.register {
					h.register(t, removal.NewLedgerStore(home, f.root), f.inst, 0)
				}
			}, tc.hide)

			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			if h.cmd == nil {
				t.Fatal("the pass took no listing")
			}
			if tc.reaped {
				if res.Reaped != 1 || len(*removed) != 1 {
					t.Fatalf("reaped %d, removed %v; want the unit reaped\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
				}
				h.stillRunning(t)
				return
			}
			if res.Reaped != 0 || len(*removed) != 0 {
				t.Fatalf("reaped %d, removed %v; want the unit kept\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
			}
			if !strings.Contains(f.stderr.String(), tc.want+strconv.Itoa(h.pid())) {
				t.Fatalf("no keep naming process %d:\n%s", h.pid(), f.stderr.String())
			}
			if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
				t.Fatalf("the instance isn't back at its own path: %v", err)
			}
		})
	}
}
