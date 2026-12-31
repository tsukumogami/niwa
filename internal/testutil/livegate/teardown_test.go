package livegate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/testutil/ownargs"
)

// fakeTB stands in for the testing.TB a gate body gets, so a body can fail
// or panic without failing the test that drives it. Cleanups run when the
// body ends, last registered first, after a pass, a failure or a panic, as
// the testing package runs them.
type fakeTB struct {
	testing.TB
	deadline time.Time

	mu       sync.Mutex
	cleanups []func()
	errs     []string
	panicked any
}

func (f *fakeTB) Helper() {}
func (f *fakeTB) Cleanup(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, fn)
}
func (f *fakeTB) Error(args ...any) { f.record(fmt.Sprint(args...)) }
func (f *fakeTB) Errorf(format string, args ...any) {
	f.record(fmt.Sprintf(format, args...))
}
func (f *fakeTB) Fatal(args ...any) { f.record(fmt.Sprint(args...)); runtime.Goexit() }
func (f *fakeTB) Fatalf(format string, args ...any) {
	f.record(fmt.Sprintf(format, args...))
	runtime.Goexit()
}
func (f *fakeTB) Deadline() (time.Time, bool) { return f.deadline, !f.deadline.IsZero() }
func (f *fakeTB) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs = append(f.errs, s)
}
func (f *fakeTB) failures() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.errs, "\n")
}

// runBody runs body under a fakeTB and returns once its cleanups have run.
func runBody(t *testing.T, deadline time.Time, body func(tb testing.TB)) *fakeTB {
	f := &fakeTB{TB: t, deadline: deadline}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			f.panicked = recover()
			for i := len(f.cleanups) - 1; i >= 0; i-- {
				f.cleanups[i]()
			}
		}()
		body(f)
	}()
	<-done
	return f
}

// TestTeardownStartBodies drives Start with fake components through a body
// that passes, one that fails and one that panics. Each time the components
// stop in reverse registration order after the AddFirst steps, the process
// environment matches its snapshot, and the temp root is gone.
func TestTeardownStartBodies(t *testing.T) {
	for _, body := range []string{"pass", "fail", "panic"} {
		t.Run(body, func(t *testing.T) {
			tmp := shortDir(t)
			t.Setenv("TMPDIR", tmp)
			t.Setenv("ANTHROPIC_API_KEY", "sk-developer")
			before := Snapshot()
			var mu sync.Mutex
			var order []string
			stopped := func(name string) func() error {
				return func() error { mu.Lock(); order = append(order, name); mu.Unlock(); return nil }
			}
			var root string
			f := runBody(t, time.Now().Add(10*time.Minute), func(tb testing.TB) {
				r := Start(tb, Options{Binaries: []string{"sh"}})
				root = r.Root.Path
				r.Teardown.Add("stand-in a", stopped("a"))
				r.Teardown.Add("listener b", stopped("b"))
				r.Teardown.AddFirst("supervisor", stopped("supervisor"))
				r.Teardown.Add("helper c", stopped("c"))
				switch body {
				case "fail":
					tb.Fatalf("the body failed")
				case "panic":
					panic("the body panicked")
				}
			})
			if got := strings.Join(order, ","); got != "supervisor,c,b,a" {
				t.Errorf("components stopped in order %s, want supervisor,c,b,a", got)
			}
			if body == "panic" && f.panicked == nil {
				t.Error("the panic wasn't seen")
			}
			if fails := f.failures(); (body == "fail") != strings.Contains(fails, "the body failed") || strings.Contains(fails, "teardown step") {
				t.Errorf("failures = %q", fails)
			}
			if root == "" {
				t.Fatal("Start never returned a root")
			}
			if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("root %s still exists (%v)", root, err)
			}
			if strings.Join(Snapshot(), "\n") != strings.Join(before, "\n") {
				t.Error("the process environment doesn't match its pre-run snapshot")
			}
		})
	}
}

// TestTeardownStepCapStillRemovesRoot shows a step that never returns is
// reported by name after the cap, the later steps still run, and the root
// is still removed. Only the hanging step gets the short cap. The step that
// removes the root is slowed past it, as a busy runner can slow it, and
// still has to finish.
func TestTeardownStepCapStillRemovesRoot(t *testing.T) {
	const short = 200 * time.Millisecond
	old := StepCap
	defer func() { StepCap = old }()
	t.Setenv("TMPDIR", shortDir(t))
	var root string
	after, slowed := false, false
	f := runBody(t, time.Now().Add(10*time.Minute), func(tb testing.TB) {
		r := Start(tb, Options{Binaries: []string{"sh"}})
		root = r.Root.Path
		for i, s := range r.Teardown.steps {
			if s.name == "remove the temp root" {
				slowed = true
				r.Teardown.steps[i].fn = func() error { time.Sleep(short + 300*time.Millisecond); return s.fn() }
			}
		}
		r.Teardown.Add("runs after the hang", func() error { after = true; return nil })
		// Every step above was registered under the usual cap.
		StepCap = short
		r.Teardown.Add("never returns", func() error { select {} })
	})
	if !slowed {
		t.Error(`no step is named "remove the temp root", so none was slowed`)
	}
	if !strings.Contains(f.failures(), `teardown step "never returns" didn't finish within 200ms`) {
		t.Errorf("failures = %q", f.failures())
	}
	if !after {
		t.Errorf("teardown stopped at the hung step; it reported:\n%s", f.failures())
	}
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("root %s still exists (%v); teardown reported:\n%s", root, err, f.failures())
	}
}

// TestTeardownConcurrentRunWaits shows a second Run waits for the first to
// finish, so the signal hook never exits while t.Cleanup is mid-teardown.
func TestTeardownConcurrentRunWaits(t *testing.T) {
	td := &Teardown{}
	release := make(chan struct{})
	td.Add("slow", func() error { <-release; return nil })
	go td.Run()
	for !func() bool { td.mu.Lock(); defer td.mu.Unlock(); return td.ran }() {
		time.Sleep(time.Millisecond)
	}
	second := make(chan struct{})
	go func() { td.Run(); close(second) }()
	select {
	case <-second:
		t.Fatal("the second Run returned while the first was still running")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("the second Run never returned")
	}
}

// TestTeardownStopsSupervisorFirst shows the supervisor stop runs the
// client's stop command with only the root's environment, before any
// leftover process is signalled or the root is removed.
func TestTeardownStopsSupervisorFirst(t *testing.T) {
	t.Setenv("TMPDIR", shortDir(t))
	t.Setenv("ANTHROPIC_API_KEY", "sk-developer")
	t.Setenv("CLAUDE_CONFIG_DIR", "/developer/claude")
	log := filepath.Join(shortDir(t), "stop.log")
	var r *Run
	var sleeper *exec.Cmd
	outer := t
	t.Run("run", func(t *testing.T) {
		r = Start(t, Options{Binaries: []string{"sh"}})
		// Reaped by the outer test, so its own cleanup can't stop it first.
		sleeper = startSleeper(outer, r.Root.Path, "1")
		script := fmt.Sprintf("#!/bin/sh\n{ echo \"args=$*\"; env; [ -d %q ] && echo root=present; kill -0 %d && echo sleeper=running; } > %q\n",
			r.Root.Path, sleeper.Process.Pid, log)
		if err := os.WriteFile(filepath.Join(r.Root.Bin(), "claude"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	})
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the stop command never ran: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"args=daemon stop --any",
		"CLAUDE_CONFIG_DIR=" + r.Root.Config() + "\n",
		"CLAUDE_CODE_TMPDIR=" + r.Root.ClaudeTmp() + "\n",
		"root=present", "sleeper=running",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the stop command's record lacks %q", want)
		}
	}
	if strings.Contains(got, "sk-developer") || strings.Contains(got, "/developer/claude") {
		t.Error("the stop command saw the developer's environment")
	}
	if !exited(sleeper, 15*time.Second) {
		t.Error("teardown left the sleeping process under the root running")
	}
}

// TestDeadlineStartRefusesUnderThreeMinutes shows a test deadline two
// minutes out fails as inconclusive before any root, listener or child
// process exists, and one well past three minutes runs.
func TestDeadlineStartRefusesUnderThreeMinutes(t *testing.T) {
	tmp := shortDir(t)
	t.Setenv("TMPDIR", tmp)
	started := false
	f := runBody(t, time.Now().Add(2*time.Minute), func(tb testing.TB) {
		Start(tb, Options{Binaries: []string{"sh"}})
		started = true
	})
	if started || !strings.Contains(f.failures(), "inconclusive: under 3 minutes left") {
		t.Fatalf("Start with 2 minutes left: started=%v failures=%q", started, f.failures())
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Fatalf("Start created %d entries before refusing", len(entries))
	}
	f = runBody(t, time.Now().Add(3*time.Minute+5*time.Second), func(tb testing.TB) {
		r := Start(tb, Options{Binaries: []string{"sh"}})
		if want := r.Deadline; time.Until(want) > time.Minute+10*time.Second || time.Until(want) < time.Minute {
			tb.Errorf("internal deadline %s from now, want the test deadline minus 2 minutes", time.Until(want))
		}
	})
	if f.failures() != "" {
		t.Fatalf("Start with just over 3 minutes left: %s", f.failures())
	}
}

// TestDeadlineCutsOffStalledProbe shows a probe and a helper that stall are
// cut off at an internal deadline a few seconds out, and teardown finishes
// well before the outer test deadline.
func TestDeadlineCutsOffStalledProbe(t *testing.T) {
	t.Setenv("TMPDIR", shortDir(t))
	outer := time.Now().Add(10 * time.Minute)
	begin := time.Now()
	var v Verdict
	var helperTook time.Duration
	f := runBody(t, outer, func(tb testing.TB) {
		r := Start(tb, Options{Binaries: []string{"sh"}})
		r.Deadline = time.Now().Add(2 * time.Second)
		h := time.Now()
		_, _ = r.helper(sleepVar, "1", "")
		helperTook = time.Since(h)
		r.Deadline = time.Now().Add(2 * time.Second)
		probe := NewProbeToken()
		r.StandIn.Script(probe, Call{Channel: WebFetch, Tool: "WebFetch"})
		v = r.Probe(context.Background(), WebFetch, probe, func() Observed { return Observed{Detail: "0 accepts"} })
	})
	took := time.Since(begin)
	if helperTook > 10*time.Second {
		t.Errorf("a stalled helper ran %s past a 2-second internal deadline", helperTook)
	}
	if v.Outcome != Inconclusive || !strings.Contains(v.Reason, "internal deadline") {
		t.Errorf("verdict %s, want inconclusive at the internal deadline", v)
	}
	if took > 30*time.Second || time.Now().After(outer) {
		t.Errorf("probe and teardown took %s", took)
	}
	if f.failures() != "" {
		t.Errorf("failures = %q", f.failures())
	}
}

// startSleeper starts the test binary as a sleeping process whose command
// line names root, returns once it shows that command line, and reaps it when it
// exits.
func startSleeper(t *testing.T, root, mode string, extraEnv ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, root)
	cmd.Env = append(append(os.Environ(), sleepVar+"="+mode), extraEnv...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	sleepers.Store(cmd, done)
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	ownargs.Wait(t, cmd)
	return cmd
}

var sleepers sync.Map

// exited reports whether a sleeper started by startSleeper ended within d.
func exited(cmd *exec.Cmd, d time.Duration) bool {
	v, ok := sleepers.Load(cmd)
	if !ok {
		return false
	}
	select {
	case <-v.(chan struct{}):
		return true
	case <-time.After(d):
		return false
	}
}
