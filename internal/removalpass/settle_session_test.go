package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/testutil/ownargs"
	"github.com/tsukumogami/niwa/internal/watch"
)

const settlePID = 424242

// standInEnv makes this test binary wait for its input to end and do nothing
// else, so that a test can start a real process with any command line.
const standInEnv = "NIWA_TEST_STAND_IN"

func init() {
	if os.Getenv(standInEnv) != "" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
}

// startAs starts a process with the command line argv and returns its number once
// the process shows that command line.
func startAs(t *testing.T, argv []string) int {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	cmd := &exec.Cmd{Path: exe, Args: argv, Env: append(os.Environ(), standInEnv+"=1")}
	stdin, err := cmd.StdinPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })
	ownargs.Wait(t, cmd)
	return cmd.Process.Pid
}

// settled is SettleSession's reason alone.
func settled(ctx context.Context, q SettleQuestion) KeepWhy {
	why, _ := SettleSession(ctx, q)
	return why
}

var settleStart = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// settleFixture is an open pair with nobody holding either session, and a
// stand-in for the process listing: procs is what each look finds, by its
// number from zero, and owned says whether settlePID is the session's.
type settleFixture struct {
	*openPair
	jobDir string
	procs  func(look int) []removal.Process
	owned  removal.Ownership
	looks  int
}

func newSettleFixture(t *testing.T) *settleFixture {
	t.Helper()
	p := newOpenPair(t, "held")
	p.holder.End()
	s := &settleFixture{openPair: p, jobDir: filepath.Join(p.jobsDir(), heldSession[:8]), owned: removal.OwnedBySession}
	ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { // the held fixture restores it
		s.looks++
		if s.procs == nil {
			return &removal.Listing{}
		}
		return &removal.Listing{Procs: s.procs(s.looks - 1)}
	}
	prevOwns, prevWait, prevPoll := SessionOwnsProcessFunc, settleWait, settlePoll
	t.Cleanup(func() { SessionOwnsProcessFunc, settleWait, settlePoll = prevOwns, prevWait, prevPoll })
	// Long enough that a busy machine doesn't end a wait early.
	settleWait, settlePoll = time.Minute, 5*time.Millisecond
	SessionOwnsProcessFunc = func(_ removal.Process, ids []string) (removal.Ownership, string) {
		if len(ids) != 1 || ids[0] != heldSession {
			t.Errorf("asked whether a process is of %v", ids)
		}
		return s.owned, "its environment holds no Claude Code session id"
	}
	return s
}

// shortWait is for a process that stays past the limit.
func shortWait() { settleWait = 60 * time.Millisecond }

func (s *settleFixture) question() SettleQuestion {
	q := SettleQuestion{Open: s.ask(s.kept), JobDir: s.jobDir}
	q.Open.Sessions = []OpenSession{{ID: heldSession, ShortID: heldSession[:8]}}
	return q
}

// always is a process every look finds.
func always(p removal.Process) func(int) []removal.Process {
	return func(int) []removal.Process { return []removal.Process{p} }
}

func (s *settleFixture) in(dir string) removal.Process {
	return removal.Process{PID: settlePID, Start: settleStart, Cwd: dir}
}

func TestSettleSession_WaitsForTheSessionsOwn(t *testing.T) {
	for _, place := range []string{"the instance", "job directory"} {
		t.Run(place, func(t *testing.T) {
			s := newSettleFixture(t)
			dir := s.kept
			if place == "job directory" {
				dir = s.jobDir
			}
			for name, p := range map[string]removal.Process{
				"works in it":       s.in(dir),
				"has a file open":   {PID: settlePID, Start: settleStart, Cwd: "/", Files: []string{filepath.Join(dir, "log")}},
				"works in a folder": s.in(filepath.Join(dir, "sub")),
			} {
				settleWait, s.looks = time.Minute, 0
				s.procs = func(look int) []removal.Process {
					if look < 3 {
						return []removal.Process{p}
					}
					return nil
				}
				wantFree(t, settled(t.Context(), s.question()))
				if s.looks != 4 {
					t.Errorf("%s: %d looks, want 4", name, s.looks)
				}
				shortWait()
				s.procs = always(p)
				wantHeld(t, settled(t.Context(), s.question()), fmt.Sprintf("process %d", settlePID), place, "wait for it to end, or end it")
			}
		})
	}
}

func TestSettleSession_AnotherProcessKeepsAtOnce(t *testing.T) {
	s := newSettleFixture(t)
	s.owned = removal.NotOwned
	for _, dir := range []string{s.kept, s.jobDir} {
		s.looks, s.procs = 0, always(s.in(dir))
		wantHeld(t, settled(t.Context(), s.question()), fmt.Sprintf("process %d works in", settlePID), "holds no Claude Code session id")
		if s.looks != 1 {
			t.Errorf("%d looks, want one", s.looks)
		}
	}
	// A file open in the instance alone doesn't count, as in the removal rule.
	// In the job directory it does, as in the check before claude rm.
	p := s.in("/")
	p.Files = []string{filepath.Join(s.kept, "log")}
	s.procs = always(p)
	wantFree(t, settled(t.Context(), s.question()))
	p.Files = []string{filepath.Join(s.jobDir, "log")}
	s.procs = always(p)
	wantHeld(t, settled(t.Context(), s.question()), fmt.Sprintf("process %d uses its session's job directory", settlePID))
	q := s.question()
	q.JobDir = ""
	wantFree(t, settled(t.Context(), q))
	// The program that has the session open is named rather than its process.
	s.looks, s.procs = 0, always(s.in(s.kept))
	s.open(t, "held", heldSession)
	wantHeld(t, settled(t.Context(), s.question()), sessionhold.ReasonOpenElsewhere+": quit pid ")
	if s.looks != 1 {
		t.Errorf("%d looks, want one", s.looks)
	}
}

func TestSettleSession_AProcessThatExitedKeepsNothing(t *testing.T) {
	s := newSettleFixture(t)
	s.owned, s.procs = removal.ProcessGone, always(s.in(s.kept))
	q := s.question()
	wantFree(t, settled(t.Context(), q))
	q.Until = time.Now().Add(-time.Hour)
	wantFree(t, settled(t.Context(), q))
}

// A process can read as gone each time it starts another program. Every such
// look gets a second one.
func TestSettleSession_EveryGoneReadGetsASecondLook(t *testing.T) {
	s := newSettleFixture(t)
	s.procs = func(look int) []removal.Process {
		s.owned = removal.OwnedBySession
		if look%2 == 0 {
			s.owned = removal.ProcessGone
		}
		if look == 4 {
			return nil
		}
		return []removal.Process{s.in(s.kept)}
	}
	wantFree(t, settled(t.Context(), s.question()))
	if s.looks != 5 {
		t.Errorf("%d looks, want 5", s.looks)
	}
}

// The worker counts as the session's only by its number and its start time.
func TestSettleSession_TheWorkerByNumberAndStart(t *testing.T) {
	for name, tc := range map[string]struct {
		own    []removal.Process
		waited bool
	}{
		"both match":      {[]removal.Process{{PID: settlePID, Start: settleStart}}, true},
		"another start":   {[]removal.Process{{PID: settlePID, Start: settleStart.Add(time.Second)}}, false},
		"no start":        {[]removal.Process{{PID: settlePID}}, false},
		"no number":       {[]removal.Process{{Start: settleStart}}, false},
		"nothing written": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSettleFixture(t)
			s.owned = removal.NotOwned
			s.procs = func(look int) []removal.Process {
				if look < 2 {
					return []removal.Process{s.in(s.kept)}
				}
				return nil
			}
			q := s.question()
			q.Own = tc.own
			why := settled(t.Context(), q)
			if tc.waited {
				wantFree(t, why)
			} else {
				wantHeld(t, why, "isn't known to be its session's")
			}
		})
	}
	// Two times that are both unknown aren't the same time.
	s := newSettleFixture(t)
	s.owned = removal.NotOwned
	s.procs = always(removal.Process{PID: settlePID, Cwd: s.kept})
	q := s.question()
	q.Own = []removal.Process{{PID: settlePID}}
	wantHeld(t, settled(t.Context(), q), "isn't known to be its session's")
}

// Only `claude attach` with the session's own short id is an attached terminal.
// Its command line is read from a real process and never shown.
func TestSettleSession_AnAttachedTerminal(t *testing.T) {
	short := heldSession[:8]
	for name, tc := range map[string]struct {
		argv     []string
		attached bool
	}{
		"attached":          {[]string{"claude", "attach", short}, true},
		"another session":   {[]string{"claude", "attach", otherSession[:8]}, false},
		"a word in between": {[]string{"claude", "--debug", "attach", short}, false},
		"another program":   {[]string{"other", "attach", short}, false},
		"words in a prompt": {[]string{"claude", "-p", "claude attach " + short}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSettleFixture(t)
			s.owned = removal.NotOwned
			pid := startAs(t, tc.argv)
			p := removal.Process{PID: pid, Start: settleStart, Cwd: s.kept}
			s.procs = func(look int) []removal.Process {
				if look < 2 {
					return []removal.Process{p}
				}
				return nil
			}
			q := s.question()
			why := settled(t.Context(), q)
			if tc.attached {
				wantFree(t, why)
				if s.looks != 3 {
					t.Errorf("%d looks, want 3: it wasn't waited for", s.looks)
				}
				// Still there once the limit is past.
				s.looks, s.procs = 0, always(p)
				q.Until = time.Now().Add(-time.Minute)
				why = settled(t.Context(), q)
				wantHeld(t, why, fmt.Sprintf("process %d", pid), "a terminal attached to its session", "close the terminal")
				if s.looks != 1 {
					t.Errorf("%d looks past the limit, want one", s.looks)
				}
			} else {
				wantHeld(t, why, "isn't known to be its session's")
				if s.looks != 1 {
					t.Errorf("%d looks, want one", s.looks)
				}
			}
			if strings.Contains(why.Reason, "attach "+short) {
				t.Errorf("the reason shows the command line: %s", why.Reason)
			}
		})
	}
	t.Run("a command line that can't be read", func(t *testing.T) {
		s := newSettleFixture(t)
		s.owned, s.procs = removal.NotOwned, always(removal.Process{PID: 1 << 30, Start: settleStart, Cwd: s.kept})
		wantHeld(t, settled(t.Context(), s.question()), "isn't known to be its session's")
	})
	// As a process's does for a moment while it starts, and for good once it has
	// ended and nobody has waited for it.
	t.Run("a command line that reads empty", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("reads /proc")
		}
		exe, err := os.Executable()
		must(t, err)
		cmd := &exec.Cmd{Path: exe, Args: []string{"claude", "attach", short}, Env: append(os.Environ(), standInEnv+"=1")}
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
	})
}

func TestSettleSession_ARegisteredHelper(t *testing.T) {
	s := newSettleFixture(t)
	s.owned = removal.NotOwned
	must(t, removal.WritePidRecord(removal.NewLedgerStore(os.Getenv("HOME"), s.root), s.kept, removal.PidRecord{
		PID: settlePID, Started: settleStart, Command: "server", Purpose: "test helper", WrittenAt: settleStart,
	}))
	s.procs = always(s.in(s.jobDir))
	wantFree(t, settled(t.Context(), s.question()))
	s.procs = always(s.in(s.kept))
	wantHeld(t, settled(t.Context(), s.question()), "isn't known to be its session's")
}

// The rule is asked once the processes are gone, and who has the session open
// after that, from records read then.
func TestSettleSession_AsksTheRuleThenWhoHasItOpen(t *testing.T) {
	s := newSettleFixture(t)
	s.procs = func(look int) []removal.Process {
		if look < 2 {
			return []removal.Process{s.in(s.kept)}
		}
		return nil
	}
	q := s.question()
	q.Open.Records = NewOpenRecords(s.root, s.jobsDir())
	wantFree(t, OpenHold(q.Open)) // the records are read, with nobody in them
	q.Judge = func() KeepWhy {
		if s.looks != 3 {
			t.Errorf("the rule was asked after %d looks, want 3", s.looks)
		}
		s.open(t, "held", heldSession)
		return KeepWhy{}
	}
	wantHeld(t, settled(t.Context(), q), sessionhold.ReasonOpenElsewhere)

	q.Judge = func() KeepWhy { return HeldWhy("unpushed work") }
	if why := settled(t.Context(), q); why != HeldWhy("unpushed work") {
		t.Errorf("the rule's reason came back as %+v", why)
	}
}

// A limit that is past still looks once, at the processes and at who has the
// session open, and is no reason to keep.
func TestSettleSession_PastItsLimitItLooksOnce(t *testing.T) {
	s := newSettleFixture(t)
	settlePoll = time.Hour
	q := s.question()
	q.Until = time.Now().Add(-time.Minute)
	wantFree(t, settled(t.Context(), q))
	s.procs, s.looks = always(s.in(s.kept)), 0
	wantHeld(t, settled(t.Context(), q), fmt.Sprintf("process %d", settlePID))
	if s.looks != 1 {
		t.Errorf("%d looks, want one", s.looks)
	}
	s.procs = nil
	s.open(t, "held", heldSession)
	wantHeld(t, settled(t.Context(), q), sessionhold.ReasonOpenElsewhere)
}

func TestSettleSession_CannotTell(t *testing.T) {
	s := newSettleFixture(t)
	q := s.question()
	q.Judge = func() KeepWhy {
		t.Error("the rule was asked")
		return KeepWhy{}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	wantUntold(t, settled(ended, q), "cut short")

	// It ends during the wait.
	settleWait, settlePoll = time.Hour, time.Hour
	s.procs = always(s.in(s.kept))
	during, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	wantUntold(t, settled(during, q), "cut short")

	for _, l := range []*removal.Listing{nil, {Err: errors.New("lsof failed")}} {
		ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return l }
		wantUntold(t, settled(t.Context(), q), "could not be listed")
	}

	// It ends while the rule is asked.
	ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
	late, cancel := context.WithCancel(t.Context())
	q.Judge = func() KeepWhy { cancel(); return KeepWhy{} }
	wantUntold(t, settled(late, q), "cut short")
}

// The answer says apart whether a program that has the session open, or may have,
// is what keeps the folders. A look cut short once the rule was asked isn't that.
func TestSettleSession_SaysWhetherAProgramIsWhy(t *testing.T) {
	s := newSettleFixture(t)
	ask := func(ctx context.Context, q SettleQuestion, wantKept, wantOpen bool) {
		t.Helper()
		if why, open := SettleSession(ctx, q); (why.Reason != "") != wantKept || open != wantOpen {
			t.Errorf("kept for %q, a program %v; want kept %v, a program %v", why.Reason, open, wantKept, wantOpen)
		}
	}
	q := s.question()
	ask(t.Context(), q, false, false)
	late, cancel := context.WithCancel(t.Context())
	q.Judge = func() KeepWhy { cancel(); return KeepWhy{} }
	ask(late, q, true, false)
	q.Judge = func() KeepWhy { return HeldWhy("unpushed work") }
	ask(t.Context(), q, true, false)
	q.Judge = nil
	shortWait()
	s.procs = always(s.in(s.kept))
	ask(t.Context(), q, true, false)

	// That niwa can't tell counts once no process is left.
	s.open(t, "can't tell", heldSession)
	ask(t.Context(), q, true, false)
	s.procs = nil
	ask(t.Context(), q, true, true)
	must(t, os.RemoveAll(s.sessionsDir()))
	must(t, os.Mkdir(s.sessionsDir(), 0o700))
	ask(t.Context(), q, false, false)

	s.procs = always(s.in(s.kept))
	s.open(t, "held", heldSession)
	ask(t.Context(), q, true, true)
	s.procs = nil
	ask(t.Context(), q, true, true)
}

// Only the one record is excused, and only while it holds no session id.
func TestOpenHold_AnExcusedRecordWithoutItsSession(t *testing.T) {
	f := newHeldFixture(t)
	stage := func(rec watch.StagedRecord) {
		rec.InstancePath = f.instance
		must(t, watch.SaveStagedRecord(f.root, rec))
	}
	const handle = "review_a-0a1b2c3d"
	stage(watch.StagedRecord{Handle: handle})
	q := f.ask(f.instance)
	wantUntold(t, OpenHold(q), handle)
	q.Unnamed = handle
	wantFree(t, OpenHold(q))

	stage(watch.StagedRecord{Handle: handle, SessionID: "not an id"})
	wantUntold(t, OpenHold(q), handle)
	stage(watch.StagedRecord{Handle: handle, Kind: watch.RecordKindDocument, Launched: true})
	wantUntold(t, OpenHold(q), handle)

	stage(watch.StagedRecord{Handle: handle})
	const second = "review_b-0a1b2c3d"
	stage(watch.StagedRecord{Handle: second})
	wantUntold(t, OpenHold(q), second)
	// A second session of the folder is asked about, and a damaged record may
	// name one.
	stage(watch.StagedRecord{Handle: second, SessionID: heldSession})
	wantFree(t, OpenHold(q))
	holder := f.open(t, "held", heldSession)
	wantHeld(t, OpenHold(q), sessionhold.ReasonOpenElsewhere, heldSession)
	holder.End()
	must(t, os.WriteFile(filepath.Join(filepath.Dir(stagedPath(t, f.root)), second+".json"), []byte("{"), 0o600))
	wantUntold(t, OpenHold(q), second)
}

// The second id a session runs under is known only while its job entry is there.
func TestOpenRecords_KnownAs(t *testing.T) {
	p := newOpenPair(t, "held")
	s := OpenSession{ID: heldSession, ShortID: heldSession[:8]}
	if got := NewOpenRecords(p.root, p.jobsDir()).KnownAs(s); len(got) != 1 || got[0] != s {
		t.Errorf("known as %v", got)
	}
	p.jobEntry(t, heldSession, p.kept, runningSession)
	got := NewOpenRecords(p.root, p.jobsDir()).KnownAs(s)
	if len(got) != 2 || got[0] != s || got[1] != (OpenSession{ID: runningSession, ShortID: s.ShortID}) {
		t.Errorf("known as %v", got)
	}
}
