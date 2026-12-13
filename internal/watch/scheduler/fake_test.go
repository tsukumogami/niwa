package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner records every command and answers from handler. A command no
// handler answers fails the test: no test reaches a real scheduler.
type fakeRunner struct {
	t       *testing.T
	mu      sync.Mutex
	calls   []Command
	started []Command
	handler func(c Command) (Result, error)
	onStart func(c Command) error
}

func (f *fakeRunner) Run(_ context.Context, c Command) (Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	if f.handler == nil {
		f.t.Fatalf("unexpected command %s", c.String())
	}
	return f.handler(c)
}

func (f *fakeRunner) Start(_ context.Context, c Command) error {
	f.mu.Lock()
	f.started = append(f.started, c)
	f.mu.Unlock()
	if f.onStart != nil {
		return f.onStart(c)
	}
	return nil
}

func (f *fakeRunner) lines() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, c.String())
	}
	return out
}

// fakeCrontab is a crontab held in memory, answering `crontab -l` and
// `crontab -`.
type fakeCrontab struct {
	content  string
	exists   bool
	listFail bool
	writes   int
}

func (c *fakeCrontab) handle(cmd Command) (Result, error) {
	if cmd.Name != "crontab" {
		return Result{}, fmt.Errorf("fake crontab got %s", cmd.String())
	}
	switch strings.Join(cmd.Args, " ") {
	case "-l":
		if c.listFail {
			return Result{ExitCode: 1, Stderr: []byte("crontab: can't open your crontab file\n")}, nil
		}
		if !c.exists {
			return Result{ExitCode: 1, Stderr: []byte("no crontab for tester\n")}, nil
		}
		return Result{Stdout: []byte(c.content)}, nil
	case "-":
		c.content, c.exists = string(cmd.Stdin), true
		c.writes++
		return Result{}, nil
	}
	return Result{}, fmt.Errorf("fake crontab got %s", cmd.String())
}

// fakeClock advances only when Sleep is called.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time        { return c.now }
func (c *fakeClock) Sleep(d time.Duration) { c.now = c.now.Add(d) }

const testKey = "w-0123456789abcdef0123456789abcdef"

func testSpec(t *testing.T) Spec {
	t.Helper()
	home := t.TempDir()
	return Spec{
		ID:       "myws-01234567",
		Key:      testKey,
		Home:     home,
		Root:     "/work/my ws",
		NiwaPath: "/usr/local/bin/niwa",
		Interval: 5 * time.Minute,
		Env: []EnvVar{
			{Name: "PATH", Value: "/usr/local/bin:/usr/bin"},
			{Name: "LANG", Value: "C.UTF-8"},
		},
		User: "tester",
	}
}

// guardRealBinaries fails a test that would reach a real scheduler binary
// through ExecRunner: the PATH holds only stubs that fail the test.
func guardRealBinaries(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "reached")
	for _, name := range []string{"systemctl", "crontab", "launchctl"} {
		script := "#!/bin/sh\necho " + name + " >> '" + marker + "'\nexit 99\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Cleanup(func() {
		if data, err := os.ReadFile(marker); err == nil {
			t.Errorf("a test reached a real scheduler binary: %s", strings.TrimSpace(string(data)))
		}
	})
}
