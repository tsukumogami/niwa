package cli

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// lowerIdleGraceFloor lets a test set NIWA_REAP_IDLE_GRACE below the 24-hour
// floor and have it used, so the idle rule can be watched acting without
// waiting a day. The environment can't reach the floor; only test code can.
// The floor and the warning's writer and once are restored on cleanup, and the
// warning goes nowhere meanwhile.
func lowerIdleGraceFloor(t *testing.T, floor time.Duration) {
	t.Helper()
	prevFloor := sessionlist.ReapIdleGraceFloor
	sessionlist.ReapIdleGraceFloor = floor
	t.Cleanup(func() { sessionlist.ReapIdleGraceFloor = prevFloor })
	captureIdleGraceWarning(t, io.Discard)
}

// captureIdleGraceWarning sends the below-floor warning to w and gives the test
// its own once, so a warning an earlier test printed doesn't hide this one's.
func captureIdleGraceWarning(t *testing.T, w io.Writer) {
	t.Helper()
	prev := idleGraceWarning
	idleGraceWarning = &sessionlist.GraceWarning{Out: w}
	t.Cleanup(func() { idleGraceWarning = prev })
}

// TestReapIdleGrace_Floor pins what each kind of value resolves to: a value
// below the floor is raised to it with a warning, one at or above it is used as
// given, and one that won't parse or isn't positive is the default with no
// warning.
func TestReapIdleGrace_Floor(t *testing.T) {
	if sessionlist.ReapIdleGraceFloor != sessionlist.DefaultReapIdleGrace {
		t.Fatalf("ReapIdleGraceFloor = %s, want the %s default", sessionlist.ReapIdleGraceFloor, sessionlist.DefaultReapIdleGrace)
	}
	warning := func(given string) string {
		return "niwa: warning: NIWA_REAP_IDLE_GRACE=" + given + " is below the 24h0m0s floor; using 24h0m0s\n"
	}
	for _, tc := range []struct {
		env  string
		want time.Duration
		warn string
	}{
		{"1s", 24 * time.Hour, warning("1s")},
		{"1h", 24 * time.Hour, warning("1h")},
		{"90m", 24 * time.Hour, warning("90m")},
		{" 23h59m59s ", 24 * time.Hour, warning("23h59m59s")},
		{"24h", 24 * time.Hour, ""},
		{"1440m", 24 * time.Hour, ""},
		{"25h", 25 * time.Hour, ""},
		{"72h", 72 * time.Hour, ""},
		{"", sessionlist.DefaultReapIdleGrace, ""},
		{"   ", sessionlist.DefaultReapIdleGrace, ""},
		{"soon", sessionlist.DefaultReapIdleGrace, ""},
		{"24", sessionlist.DefaultReapIdleGrace, ""},
		{"0", sessionlist.DefaultReapIdleGrace, ""},
		{"0s", sessionlist.DefaultReapIdleGrace, ""},
		{"-1h", sessionlist.DefaultReapIdleGrace, ""},
		{"-48h", sessionlist.DefaultReapIdleGrace, ""},
	} {
		t.Run(tc.env, func(t *testing.T) {
			var out bytes.Buffer
			captureIdleGraceWarning(t, &out)
			t.Setenv("NIWA_REAP_IDLE_GRACE", tc.env)
			if got := sessionlist.ReapIdleGrace(idleGraceWarning); got != tc.want {
				t.Errorf("NIWA_REAP_IDLE_GRACE=%q gave %s, want %s", tc.env, got, tc.want)
			}
			if out.String() != tc.warn {
				t.Errorf("NIWA_REAP_IDLE_GRACE=%q printed %q, want %q", tc.env, out.String(), tc.warn)
			}
		})
	}
}

// TestReapIdleGrace_WarnsOncePerProcess checks that a process reading the grace
// many times, as a reap does once for each instance it judges, prints the
// warning once.
func TestReapIdleGrace_WarnsOncePerProcess(t *testing.T) {
	var out bytes.Buffer
	captureIdleGraceWarning(t, &out)
	t.Setenv("NIWA_REAP_IDLE_GRACE", "1h")
	for i := 0; i < 5; i++ {
		if got := sessionlist.ReapIdleGrace(idleGraceWarning); got != 24*time.Hour {
			t.Fatalf("read %d gave %s, want 24h0m0s", i, got)
		}
	}
	t.Setenv("NIWA_REAP_IDLE_GRACE", "2h")
	sessionlist.ReapIdleGrace(idleGraceWarning)
	want := "niwa: warning: NIWA_REAP_IDLE_GRACE=1h is below the 24h0m0s floor; using 24h0m0s\n"
	if out.String() != want {
		t.Errorf("printed %q, want exactly one line %q", out.String(), want)
	}
}

// reapActivityInstance writes an ephemeral instance with a mapped session of the
// activity-record agent, last worked in age ago, and reaps the workspace.
func reapActivityInstance(t *testing.T, name string, age time.Duration) (int, []string) {
	t.Helper()
	ag, records := activityAgent(t)

	root := setupHookWorkspace(t, true)
	now := time.Now()
	home := t.TempDir()
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })

	inst := makeReapInstance(t, root, name)
	writeActivityRecord(t, records, home, inst, now.Add(-age))
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:    activitySessionID,
		InstanceName: filepath.Base(inst),
		InstancePath: inst,
		Ephemeral:    true,
		Agent:        string(ag),
	}); err != nil {
		t.Fatal(err)
	}

	destroyed := stubDestroyAll(t)
	n, err := reapWorkspace(root, emptyJobsRoot(t), now)
	if err != nil {
		t.Fatalf("reapWorkspace: %v", err)
	}
	return n, *destroyed
}

// TestReapIdleGrace_ShortValueKeepsAnHourOldSession checks the floor where it
// matters: a session set to a one-second grace, last worked in an hour ago, is
// still inside the 24-hour floor and keeps its instance.
func TestReapIdleGrace_ShortValueKeepsAnHourOldSession(t *testing.T) {
	var out bytes.Buffer
	captureIdleGraceWarning(t, &out)
	t.Setenv("NIWA_REAP_IDLE_GRACE", "1s")

	n, destroyed := reapActivityInstance(t, "test-ws-grace-floor", time.Hour)
	if n != 0 || len(destroyed) != 0 {
		t.Fatalf("reaped %d (%v), want 0: a 1s grace is raised to the 24h floor", n, destroyed)
	}
	if !strings.Contains(out.String(), "NIWA_REAP_IDLE_GRACE=1s is below the 24h0m0s floor") {
		t.Errorf("no floor warning printed; got %q", out.String())
	}
}

// TestReapIdleGrace_LongValueKeepsATwoDayOldSession checks a value above the
// floor is used as given: with a 72-hour grace, a session last worked in 48
// hours ago keeps its instance.
func TestReapIdleGrace_LongValueKeepsATwoDayOldSession(t *testing.T) {
	var out bytes.Buffer
	captureIdleGraceWarning(t, &out)
	t.Setenv("NIWA_REAP_IDLE_GRACE", "72h")

	n, destroyed := reapActivityInstance(t, "test-ws-grace-long", 48*time.Hour)
	if n != 0 || len(destroyed) != 0 {
		t.Fatalf("reaped %d (%v), want 0: the session is inside a 72h grace", n, destroyed)
	}
	if out.Len() != 0 {
		t.Errorf("printed %q for a value above the floor, want nothing", out.String())
	}
}

// TestReapIdleGrace_ShortValueKeepsAnHourOldHookWorktree checks the sweep of
// hook-made worktrees reads the floored grace too: a worktree an hour old
// whose transcript is gone stays under a one-second setting.
func TestReapIdleGrace_ShortValueKeepsAnHourOldHookWorktree(t *testing.T) {
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	defer resetSessionCreateFlags(t)
	captureIdleGraceWarning(t, io.Discard)
	t.Setenv("NIWA_REAP_IDLE_GRACE", "1s")

	jobs := scratchJobsDir(t)
	st := createAgentWorktree(t, f, testAgentID, filepath.Join(t.TempDir(), otherSessionID+".jsonl"))
	backdate(t, f, st, time.Hour)

	var stderr bytes.Buffer
	if n := sweepHookWorktreesIn(f.root, []string{f.root}, jobs, time.Now(), &stderr); n != 0 {
		t.Errorf("removed %d, want 0: a 1s grace is raised to the 24h floor\nstderr:\n%s", n, stderr.String())
	}
	assertKept(t, f, st)
}
