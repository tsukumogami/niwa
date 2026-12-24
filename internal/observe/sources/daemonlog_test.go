package sources

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// capturedDaemonLog is a daemon log in the runner's own line shapes, one job
// per path through the fold. The ids are the eight-hex job ids the listing's
// rows carry.
var capturedDaemonLog = []string{
	`[2026-11-30T10:00:00.000Z] [bg] bg spare spawned host pid=81818`,
	// a1: claimed, then killed (the daemon tearing down any job's process).
	`[2026-11-30T10:00:01.000Z] [bg] bg claimed-spare a1a1a1a1 (shell)`,
	`[2026-11-30T10:05:00.000Z] [bg] bg settled a1a1a1a1 (killed)`,
	// a2: claimed and settled done.
	`[2026-11-30T10:00:02.000Z] [bg] bg claimed-spare a2a2a2a2 (fleet)`,
	`[2026-11-30T10:06:00.000Z] [bg] bg settled a2a2a2a2 (done)`,
	// a3: settled done, then retired as housekeeping, which leaves the
	// settle standing.
	`[2026-11-30T10:00:03.000Z] [bg] bg claimed-spare a3a3a3a3 (shell)`,
	`[2026-11-30T10:07:00.000Z] [bg] bg settled a3a3a3a3 (done)`,
	`[2026-11-30T11:07:00.000Z] [bg] bg retire a3a3a3a3: settled, idle 60m`,
	// a4: retired at an idle prompt, then settled done.
	`[2026-11-30T10:00:04.000Z] [bg] bg claimed-spare a4a4a4a4 (shell)`,
	`[2026-11-30T11:08:00.000Z] [bg] bg retire a4a4a4a4: idle-prompt, idle 61m [low memory]`,
	`[2026-11-30T11:08:01.000Z] [bg] bg settled a4a4a4a4 (done)`,
	// a5: crashed.
	`[2026-11-30T10:00:05.000Z] [bg] bg spawned a5a5a5a5 (shell)`,
	`[2026-11-30T10:09:00.000Z] [bg] bg settled a5a5a5a5 (crashed): SIGKILL (137) before init — cli_error`,
	// a6: retired, not settled yet.
	`[2026-11-30T11:10:00.000Z] [bg] bg retire a6a6a6a6: stale-spare, idle 60m`,
	// a7: killed, then claimed again (resumed).
	`[2026-11-30T10:11:00.000Z] [bg] bg settled a7a7a7a7 (killed)`,
	`[2026-11-30T10:12:00.000Z] [bg] bg claimed-spare a7a7a7a7 (respawn)`,
	// a8: a settle reason nobody knows.
	`[2026-11-30T10:13:00.000Z] [bg] bg settled a8a8a8a8 (vanished)`,
	// a9: a settle with no reason at all.
	`[2026-11-30T10:14:00.000Z] [bg] bg settled a9a9a9a9`,
	// b1: a job nobody watches.
	`[2026-11-30T10:15:00.000Z] [bg] bg settled b1b1b1b1 (killed)`,
	`[2026-11-30T10:16:00.000Z] [bg] bg orphan-spare reap: 1`,
	`[2026-11-30T10:17:00.000Z] [bg] bg adopt: adopted=0 respawned=0 dead=1`,
}

func writeDaemonLog(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "daemon.log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// readDaemonEvents is ReadDaemonJobs with each job's event alone.
func readDaemonEvents(path string, jobs map[string]bool) (map[string]DaemonEvent, error) {
	got, err := ReadDaemonJobs(path, jobs)
	if err != nil {
		return nil, err
	}
	out := map[string]DaemonEvent{}
	for id, j := range got {
		out[id] = j.Event
	}
	return out, nil
}

// TestReadDaemonJobsKeepsTheLastClaim gives each job the time of its last
// claim or spawn, kept past a settle, and no time when that line's doesn't
// parse.
func TestReadDaemonJobsKeepsTheLastClaim(t *testing.T) {
	got, err := ReadDaemonJobs(writeDaemonLog(t,
		`[2026-11-30T10:00:00.000Z] [bg] bg claimed-spare a1a1a1a1 (shell)`,
		`[2026-11-30T11:00:00.500Z] [bg] bg spawned a1a1a1a1 (shell)`,
		`[2026-11-30T12:00:00.000Z] [bg] bg settled a1a1a1a1 (killed)`,
		`[2026-11-30T10:00:00.000Z] [bg] bg spawned a2a2a2a2 (shell)`,
		`[not a time] [bg] bg spawned a2a2a2a2 (shell)`,
		`[2026-11-30T12:00:00.000Z] [bg] bg settled a3a3a3a3 (done)`,
	), jobSet("a1a1a1a1", "a2a2a2a2", "a3a3a3a3"))
	if err != nil {
		t.Fatal(err)
	}
	settled := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	want := map[string]DaemonJob{
		"a1a1a1a1": {Event: DaemonKilled, Claimed: time.Date(2026, 11, 30, 11, 0, 0, 500e6, time.UTC), SettledAt: settled, OpenEnd: DaemonKilled},
		"a2a2a2a2": {Event: DaemonRunning},
		"a3a3a3a3": {Event: DaemonDone, SettledAt: settled, OpenEnd: DaemonDone},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadDaemonJobs = %+v, want %+v", got, want)
	}
}

// TestReadDaemonJobsKeepsAnEndThatCouldBeAStop keeps a kill, an unknown settle
// and a done with no retirement before it when a later settle or retire line
// overwrites them, a kill before the others, until the job is claimed or
// spawned again.
func TestReadDaemonJobsKeepsAnEndThatCouldBeAStop(t *testing.T) {
	const (
		claim   = `[2026-11-30T10:00:00.000Z] [bg] bg claimed-spare a1a1a1a1 (shell)`
		kill    = `[2026-11-30T10:01:00.000Z] [bg] bg settled a1a1a1a1 (killed)`
		done    = `[2026-11-30T10:02:00.000Z] [bg] bg settled a1a1a1a1 (done)`
		crash   = `[2026-11-30T10:02:00.000Z] [bg] bg settled a1a1a1a1 (crashed): SIGKILL (137)`
		retire  = `[2026-11-30T10:02:00.000Z] [bg] bg retire a1a1a1a1: idle-prompt, idle 61m`
		last    = `[2026-11-30T10:03:00.000Z] [bg] bg settled a1a1a1a1 (done)`
		again   = `[2026-11-30T10:04:00.000Z] [bg] bg spawned a1a1a1a1 (respawn)`
		noClock = `[not a time] [bg] bg settled a1a1a1a1 (done)`
		odd     = `[2026-11-30T10:01:00.000Z] [bg] bg settled a1a1a1a1 (vanished)`
		tidied  = `[2026-11-30T10:03:00.000Z] [bg] bg retire a1a1a1a1: settled, idle 60m`
	)
	at := func(minute int) time.Time { return time.Date(2026, 11, 30, 10, minute, 0, 0, time.UTC) }
	for name, tc := range map[string]struct {
		lines []string
		want  DaemonJob
	}{
		"killed then done":               {[]string{claim, kill, done}, DaemonJob{DaemonDone, at(0), at(2), DaemonKilled}},
		"killed then crashed":            {[]string{claim, kill, crash}, DaemonJob{DaemonCrashed, at(0), at(2), DaemonKilled}},
		"killed, retired, then done":     {[]string{claim, kill, retire, last}, DaemonJob{DaemonRetired, at(0), at(3), DaemonKilled}},
		"killed with no claim read":      {[]string{kill, done}, DaemonJob{DaemonDone, time.Time{}, at(2), DaemonKilled}},
		"killed, then started again":     {[]string{claim, kill, again}, DaemonJob{DaemonRunning, at(4), at(1), DaemonNone}},
		"never killed":                   {[]string{claim, crash}, DaemonJob{DaemonCrashed, at(0), at(2), DaemonNone}},
		"a settle whose time is junk":    {[]string{claim, done, noClock}, DaemonJob{DaemonDone, at(0), time.Time{}, DaemonDone}},
		"unknown, then crashed":          {[]string{claim, odd, crash}, DaemonJob{DaemonCrashed, at(0), at(2), DaemonUnknownSettle}},
		"unknown, retired, then done":    {[]string{claim, odd, retire, last}, DaemonJob{DaemonRetired, at(0), at(3), DaemonUnknownSettle}},
		"done, retired, then done":       {[]string{claim, done, retire, last}, DaemonJob{DaemonRetired, at(0), at(3), DaemonDone}},
		"unknown, then killed":           {[]string{claim, odd, kill}, DaemonJob{DaemonKilled, at(0), at(1), DaemonKilled}},
		"unknown, then started again":    {[]string{claim, odd, again}, DaemonJob{DaemonRunning, at(4), at(1), DaemonNone}},
		"retired, then done":             {[]string{claim, retire, last}, DaemonJob{DaemonRetired, at(0), at(3), DaemonNone}},
		"crashed, then crashed":          {[]string{claim, crash, crash}, DaemonJob{DaemonCrashed, at(0), at(2), DaemonNone}},
		"crashed, then tidied away":      {[]string{claim, crash, tidied}, DaemonJob{DaemonCrashed, at(0), at(2), DaemonNone}},
		"an unknown end, then tidied up": {[]string{claim, odd, tidied}, DaemonJob{DaemonUnknownSettle, at(0), at(1), DaemonUnknownSettle}},
	} {
		got, err := ReadDaemonJobs(writeDaemonLog(t, tc.lines...), jobSet("a1a1a1a1"))
		if err != nil {
			t.Fatal(err)
		}
		if got["a1a1a1a1"] != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got["a1a1a1a1"], tc.want)
		}
	}
}

func jobSet(ids ...string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func TestReadDaemonJobs(t *testing.T) {
	path := writeDaemonLog(t, capturedDaemonLog...)
	got, err := readDaemonEvents(path, jobSet("a1a1a1a1", "a2a2a2a2", "a3a3a3a3", "a4a4a4a4", "a5a5a5a5", "a6a6a6a6", "a7a7a7a7", "a8a8a8a8", "a9a9a9a9", "c0c0c0c0"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]DaemonEvent{
		"a1a1a1a1": DaemonKilled,
		"a2a2a2a2": DaemonDone,
		"a3a3a3a3": DaemonDone,
		"a4a4a4a4": DaemonRetired,
		"a5a5a5a5": DaemonCrashed,
		"a6a6a6a6": DaemonRetiring,
		"a7a7a7a7": DaemonRunning,
		"a8a8a8a8": DaemonUnknownSettle,
		"a9a9a9a9": DaemonUnknownSettle,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readDaemonEvents =\n %v\nwant\n %v", got, want)
	}
}

// TestReadDaemonJobsKeepsOnlyWatchedJobs holds the reader to the jobs it
// was asked about: a job nobody watches leaves nothing in the result.
func TestReadDaemonJobsKeepsOnlyWatchedJobs(t *testing.T) {
	got, err := readDaemonEvents(writeDaemonLog(t, capturedDaemonLog...), jobSet("a1a1a1a1"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]DaemonEvent{"a1a1a1a1": DaemonKilled}; !reflect.DeepEqual(got, want) {
		t.Fatalf("readDaemonEvents = %v, want %v", got, want)
	}
	got, err = readDaemonEvents(writeDaemonLog(t, capturedDaemonLog...), nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("no jobs asked about: %v, %v", got, err)
	}
}

// TestReadDaemonJobsPassesOverOddLines skips a line too long to be the
// runner's, a line the tail cuts in half, and a line naming the job inside
// another line's text.
func TestReadDaemonJobsPassesOverOddLines(t *testing.T) {
	long := `[2026-11-30T10:20:00.000Z] [bg] bg settled a1a1a1a1 (crashed): ` + strings.Repeat("x", daemonLineMax)
	quoted := `[2026-11-30T10:21:00.000Z] [bg] bg spawned c1c1c1c1 (shell) settled a1a1a1a1 (crashed)`
	got, err := readDaemonEvents(writeDaemonLog(t, `[2026-11-30T10:19:00.000Z] [bg] bg settled a1a1a1a1 (killed)`, long, quoted), jobSet("a1a1a1a1"))
	if err != nil {
		t.Fatal(err)
	}
	if got["a1a1a1a1"] != DaemonKilled {
		t.Fatalf("odd lines changed the event: %v", got)
	}

	// The settle the tail cuts in half is dropped: only the whole lines
	// after it count.
	lines := []string{strings.Repeat("y", DaemonLogBytes), `[2026-11-30T10:22:00.000Z] [bg] bg settled a2a2a2a2 (done)`}
	got, err = readDaemonEvents(writeDaemonLog(t, `[2026-11-30T10:18:00.000Z] [bg] bg settled a1a1a1a1 (killed)`, lines[0], lines[1]), jobSet("a1a1a1a1", "a2a2a2a2"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]DaemonEvent{"a2a2a2a2": DaemonDone}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a settle before the tail counted: %v", got)
	}
}

func TestReadDaemonJobsWithNoLog(t *testing.T) {
	got, err := readDaemonEvents(filepath.Join(t.TempDir(), "daemon.log"), jobSet("a1a1a1a1"))
	if err != nil || len(got) != 0 {
		t.Fatalf("a missing log: %v, %v; want no events and no error", got, err)
	}
}

func TestReadDaemonJobsRefuses(t *testing.T) {
	dir := t.TempDir()
	log := writeDaemonLog(t, capturedDaemonLog...)
	link := filepath.Join(dir, "link.log")
	if err := os.Symlink(log, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo.log")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "a-dir.log")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"relative path": "daemon.log",
		"unclean path":  filepath.Dir(log) + "/./daemon.log",
		"a symlink":     link,
		"a FIFO":        fifo,
		"a directory":   sub,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := readDaemonEvents(path, jobSet("a1a1a1a1")); err == nil {
				t.Fatalf("readDaemonEvents = %v, nil; want an error", got)
			}
		})
	}
}
