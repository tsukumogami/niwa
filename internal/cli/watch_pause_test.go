package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Pause and resume over whole passes: a paused pass polls and prunes but
// stages and continues nothing, recording what it would have done in the
// pause file; resume reports from that file and the staged records alone.

func runPauseCmd(t *testing.T, resume bool) (string, error) {
	t.Helper()
	cmd, out, _ := newWatchCharCmd()
	run := runWatchPause
	if resume {
		run = runWatchResume
	}
	err := run(cmd, nil)
	return out.String(), err
}

func mustPause(t *testing.T) {
	t.Helper()
	if out, err := runPauseCmd(t, false); err != nil || !strings.Contains(out, "staging paused since ") {
		t.Fatalf("pause: %v\n%s", err, out)
	}
}

func mustResume(t *testing.T) string {
	t.Helper()
	out, err := runPauseCmd(t, true)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	return out
}

// pausedLine returns the paused line out prints, or "".
func pausedLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "niwa watch: staging paused since ") {
			return line
		}
	}
	return ""
}

func TestRunWatchOnce_PausedPassStagesNothingAndCountsWaiting(t *testing.T) {
	e, _ := newStagedPassEnv(t, []stagedPassPR{
		{number: 1, createdAt: passT0},
		{number: 2, createdAt: passT1},
	})
	chdir(t, e.root)
	mustPause(t)
	p, err := watch.LoadPause(watchPassHome(t), e.root)
	if err != nil || p == nil {
		t.Fatalf("pause file: %+v, %v", p, err)
	}

	for i := 0; i < 3; i++ {
		out := e.pass(t)
		want := "niwa watch: staging paused since " + p.Since + ": 2 waiting"
		if got := pausedLine(out); got != want {
			t.Fatalf("pass %d: paused line %q, want %q\n%s", i+1, got, want, out)
		}
		if strings.Contains(out, "nothing to stage") {
			t.Errorf("pass %d printed nothing to stage while paused", i+1)
		}
	}
	if got := e.stagedNumbers(t); len(got) != 0 || e.launches != 0 || e.provisions != 0 {
		t.Fatalf("paused passes staged %v (launches %d, provisions %d)", got, e.launches, e.provisions)
	}
	if got := e.handledNumbers(t); len(got) != 0 {
		t.Fatalf("paused passes recorded %v handled", got)
	}
	st, err := watch.LoadPassStatus(watchPassHome(t), e.root)
	if err != nil || st == nil || st.Outcome != watch.OutcomeOK || st.Staged != 0 {
		t.Fatalf("outcome record %+v, %v", st, err)
	}

	out := mustResume(t)
	if !strings.Contains(out, "2 arrived while paused (2 new, 0 updates to staged reviews)") {
		t.Fatalf("resume:\n%s", out)
	}
	if p, _ := watch.LoadPause(watchPassHome(t), e.root); p != nil {
		t.Fatal("resume left the pause file")
	}
	e.pass(t)
	if got := e.stagedNumbers(t); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("after resume staged %v, want [1 2]", got)
	}
}

// The per-pass bound of three caps what a pass stages, not what a paused pass
// counts.
func TestRunWatchOnce_PausedPassCountsPastThePerPassBound(t *testing.T) {
	var prs []stagedPassPR
	for n := 1; n <= 5; n++ {
		prs = append(prs, stagedPassPR{number: n, createdAt: passT0})
	}
	e, _ := newStagedPassEnv(t, prs)
	chdir(t, e.root)
	mustPause(t)
	if got := pausedLine(e.pass(t)); !strings.HasSuffix(got, ": 5 waiting") {
		t.Fatalf("paused line %q, want 5 waiting", got)
	}
}

func TestRunWatchOnce_PausedPassDropsAClosedPR(t *testing.T) {
	prs := []stagedPassPR{{number: 1, createdAt: passT0}, {number: 2, createdAt: passT1}}
	e, g := newStagedPassEnv(t, prs)
	chdir(t, e.root)
	mustPause(t)
	e.pass(t)
	g.set(prs[:1]) // #2 closed, or stopped requesting the review
	if got := pausedLine(e.pass(t)); !strings.HasSuffix(got, ": 1 waiting") {
		t.Fatalf("paused line %q, want 1 waiting", got)
	}
	if out := mustResume(t); !strings.Contains(out, "1 arrived while paused (1 new, 0 updates to staged reviews)") {
		t.Fatalf("resume:\n%s", out)
	}
}

// Pruning keeps running while paused: a staged review whose PR closed and
// whose session ended is discarded.
func TestRunWatchOnce_PausedPassStillPrunes(t *testing.T) {
	prs := []stagedPassPR{{number: 1, createdAt: passT0}}
	e, g := newStagedPassEnv(t, prs)
	chdir(t, e.root)
	e.captureLaunches()
	e.pass(t)
	if got := e.stagedNumbers(t); !slices.Equal(got, []int{1}) {
		t.Fatalf("staged %v", got)
	}
	mustPause(t)
	g.set(nil)
	e.endSession(t, 1)
	e.pass(t)
	if got := e.stagedNumbers(t); len(got) != 0 {
		t.Fatalf("paused pass kept %v; prune should still run", got)
	}
}

func TestRunWatchOnce_ResumeHonorsTheStagedCap(t *testing.T) {
	e, g := newStagedPassEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"),
		"[global]\nwatch_sandbox = \"required\"\nwatch_max_staged = 2\n")
	chdir(t, e.root)
	e.pass(t) // #1 staged and live
	mustPause(t)
	var prs []stagedPassPR
	for n := 1; n <= 5; n++ {
		prs = append(prs, stagedPassPR{number: n, createdAt: passT1})
	}
	g.set(prs)
	if got := pausedLine(e.pass(t)); !strings.HasSuffix(got, ": 4 waiting") {
		t.Fatalf("paused line %q, want 4 waiting", got)
	}
	if out := mustResume(t); !strings.Contains(out, "4 arrived while paused (4 new, 0 updates to staged reviews)") {
		t.Fatalf("resume:\n%s", out)
	}
	out := e.pass(t)
	if got := stagedInPass(out); len(got) != 1 {
		t.Fatalf("after resume the pass staged %v, want exactly 1\n%s", got, out)
	}
}

func TestRunWatchOnce_UnreadablePauseFileFailsThePass(t *testing.T) {
	e, _ := newStagedPassEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	chdir(t, e.root)
	mustPause(t)
	path := watch.PausePath(watchPassHome(t), e.root)
	writeTestFile(t, path, "{torn")
	cmd, out, _ := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("pass err %v; want one naming %s\n%s", err, path, out.String())
	}
	if got := e.stagedNumbers(t); len(got) != 0 || e.launches != 0 {
		t.Fatalf("staged %v with an unreadable pause file", got)
	}

	// Resume clears it and says the count is unknown.
	if out := mustResume(t); !strings.Contains(out, "unknown") {
		t.Fatalf("resume:\n%s", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("resume left the unreadable pause file")
	}
}

// A staged review whose PR moved to a new head while paused is not continued;
// resume counts it as an update, and the next pass continues it.
func TestRunWatchOnce_PausedPassDoesNotContinue(t *testing.T) {
	p := newWatchPassFixture(t, nil)
	before := p.loadRecord(t)
	mustPause(t)
	p.setHead(watchCharHeadSHA)
	out, err := p.pass(t)
	if err != nil {
		t.Fatalf("paused pass: %v\n%s", err, out)
	}
	if got := pausedLine(out); !strings.HasSuffix(got, ": 1 waiting") {
		t.Fatalf("paused line %q\n%s", got, out)
	}
	if stops, wakes := p.counts(t); stops != 0 || wakes != 0 {
		t.Fatalf("paused pass stopped %d and woke %d sessions", stops, wakes)
	}
	if got := p.loadRecord(t); got.DispatchedSHA != before.DispatchedSHA {
		t.Fatalf("paused pass moved the record to %q", got.DispatchedSHA)
	}
	if out := mustResume(t); !strings.Contains(out, "1 arrived while paused (0 new, 1 updates to staged reviews)") {
		t.Fatalf("resume:\n%s", out)
	}
	out, err = p.pass(t)
	p.assertDelivered(t, out, err, 1, watchCharHeadSHA)
}

func TestWatchPause_TwiceAndResumeWhenNotPaused(t *testing.T) {
	e, _ := newStagedPassEnv(t, nil)
	chdir(t, e.root)
	path := watch.PausePath(watchPassHome(t), e.root)

	out, err := runPauseCmd(t, true)
	if err != nil || !strings.Contains(out, "not paused") {
		t.Fatalf("resume when not paused: %v\n%s", err, out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("resume when not paused wrote a pause file")
	}

	mustPause(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err = runPauseCmd(t, false)
	if err != nil || !strings.Contains(out, "already paused") {
		t.Fatalf("second pause: %v\n%s", err, out)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatalf("second pause changed the file:\n%s\n%s", before, after)
	}
}

func TestWatchPause_LockHeldPastTheWait(t *testing.T) {
	e, _ := newStagedPassEnv(t, nil)
	chdir(t, e.root)
	prev := scheduleLockWait
	scheduleLockWait = time.Nanosecond
	t.Cleanup(func() { scheduleLockWait = prev })
	path := watch.PausePath(watchPassHome(t), e.root)

	release, err := watch.TakePassLock(watchPassHome(t), e.root, 4121, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runPauseCmd(t, false)
	if err == nil || !strings.Contains(err.Error(), "pid 4121") || !strings.Contains(err.Error(), "not paused") {
		t.Fatalf("pause under a held lock: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("pause under a held lock paused the workspace")
	}
	release()

	mustPause(t)
	release, err = watch.TakePassLock(watchPassHome(t), e.root, 4121, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = runPauseCmd(t, true)
	if err == nil || !strings.Contains(err.Error(), "pid 4121") || !strings.Contains(err.Error(), "still paused") {
		t.Fatalf("resume under a held lock: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("resume under a held lock removed the pause file")
	}
}

// homeSnapshot reads every file under home except the pause file and the
// lock directory, which pause and resume own.
func homeSnapshot(t *testing.T, home, pausePath string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	locks := filepath.Join(home, ".niwa", "locks")
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p == locks {
				return filepath.SkipDir
			}
			return nil
		}
		if p == pausePath {
			return nil
		}
		data, _ := os.ReadFile(p)
		snap[p] = string(data)
		return nil
	})
	return snap
}

// Pause and resume touch nothing an installed schedule owns, and status
// shows the pause from local files with no network.
func TestWatchPause_LeavesTheScheduleAloneAndStatusShowsIt(t *testing.T) {
	for _, driver := range []string{"cron", "systemd"} {
		t.Run(driver, func(t *testing.T) {
			e := newScheduleTestEnv(t)
			if driver == "cron" {
				e.fake.crontab, e.fake.hasCron = "MAILTO=me\n", true
			} else {
				e.fake.systemd = true
			}
			if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
				t.Fatal(err)
			}
			// Nothing answers on the GitHub endpoint.
			t.Setenv("NIWA_GITHUB_API_URL", "http://127.0.0.1:1")
			pausePath := watch.PausePath(e.home, e.root)
			before := homeSnapshot(t, e.home, pausePath)
			cronBefore := e.fake.crontab
			callsBefore := len(e.fake.calls)

			mustPause(t)
			p, err := watch.LoadPause(e.home, e.root)
			if err != nil || p == nil {
				t.Fatal(err)
			}
			p.Waiting = map[string]watch.WaitingItem{
				"github|acme/widget#1": {Kind: watch.WaitingNew, LastSeen: p.Since},
				"github|acme/widget#2": {Kind: watch.WaitingNew, LastSeen: p.Since},
			}
			if err := watch.SavePause(e.home, e.root, *p); err != nil {
				t.Fatal(err)
			}

			scheduleStatusJSON = true
			out, _, err := runSchedule(t, runScheduleStatus)
			if err != nil {
				t.Fatal(err)
			}
			var doc clidoc.WatchScheduleStatus
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if doc.Pause == nil || !doc.Pause.Paused || doc.Pause.Since != p.Since || doc.Pause.Waiting != 2 {
				t.Fatalf("status pause %+v\n%s", doc.Pause, out)
			}
			scheduleStatusJSON = false
			out, _, _ = runSchedule(t, runScheduleStatus)
			if !strings.Contains(out, "Staging paused since "+p.Since+", 2 waiting") {
				t.Fatalf("status text:\n%s", out)
			}

			mustResume(t)
			scheduleStatusJSON = true
			out, _, _ = runSchedule(t, runScheduleStatus)
			if strings.Contains(out, `"pause"`) {
				t.Fatalf("status after resume still shows a pause:\n%s", out)
			}
			scheduleStatusJSON = false
			if out, _, _ = runSchedule(t, runScheduleStatus); strings.Contains(out, "Staging paused") {
				t.Fatalf("status text after resume:\n%s", out)
			}

			after := homeSnapshot(t, e.home, pausePath)
			if len(before) != len(after) {
				t.Fatalf("files under HOME changed: %d before, %d after", len(before), len(after))
			}
			for k, v := range before {
				if after[k] != v {
					t.Errorf("%s changed across pause and resume", k)
				}
			}
			if e.fake.crontab != cronBefore {
				t.Errorf("crontab changed: %q", e.fake.crontab)
			}
			for _, c := range e.fake.calls[callsBefore:] {
				// Status reads the scheduler; nothing may write to it.
				if c == "crontab -l" || strings.Contains(c, " is-") || strings.Contains(c, " show") || strings.Contains(c, " list") {
					continue
				}
				t.Errorf("pause, resume or status ran %s", c)
			}
		})
	}
}

// Status with no schedule installed still shows the pause.
func TestScheduleStatus_ShowsPauseWithNoSchedule(t *testing.T) {
	e := newScheduleTestEnv(t)
	mustPause(t)
	out, _, err := runSchedule(t, runScheduleStatus)
	if err != nil || !strings.Contains(out, "Staging paused since ") || !strings.Contains(out, ", 0 waiting") || !strings.Contains(out, "No schedule is installed") {
		t.Fatalf("status: %v\n%s", err, out)
	}
	_ = e
}
