package observe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// Made-up transcript lines in the shape the runner writes an error in a
// reply's place: one carries the limit in both of its places, one only in
// quotaLimits, and one is a failed request.
const (
	errUserLine      = `{"type":"user","message":{"role":"user","content":"do it"}}`
	errLimitBoth     = `{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","apiErrorParams":{"rate_limit_info":{"resetsAt":1790000000,"rateLimitType":"seven_day"}},"quotaLimits":{"resetsAt":1790000000,"rateLimitType":"seven_day"},"message":{"role":"assistant","stop_reason":"stop_sequence","content":[{"type":"text","text":"do not repeat me"}]}}`
	errLimitQuota    = `{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","quotaLimits":{"resetsAt":1790003600,"rateLimitType":"five_hour"},"message":{"role":"assistant","stop_reason":"stop_sequence"}}`
	errServerRequest = `{"type":"assistant","isApiErrorMessage":true,"error":"server_error","timestamp":"2026-09-20T10:00:00.250Z","message":{"role":"assistant","stop_reason":"stop_sequence"}}`
	errCleanReply    = `{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn"}}`
)

// errorPass runs one pass over sessA with a live process in status, whose
// job holds no question, and whose transcript holds lines. It returns the
// session's line.
func errorPass(t *testing.T, status string, lines ...string) map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.jsonl")
	data := ""
	for _, l := range lines {
		data += l + "\n"
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	home := testHome(t, sessA)
	rows := []runner.Row{{ID: sessA[:8], SessionID: sessA, PID: 11, Status: status, State: "blocked"}}
	w, _ := classWatcher(t, home, rows, nil, Config{JobsDir: idleJobs(t), Transcript: func(Marker) string { return path }})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return lastReading(t, home, sessA)
}

// TestLiveIdleSessionOnAnErrorIsRecordedAsStopped records a live idle session
// by the error its last turn ended on, under a reason of its own, with the
// limit's type and reset time from either shape of the line and the kind of
// a failed request. A turn that came after the error, or a session at work,
// keeps the class it had.
func TestLiveIdleSessionOnAnErrorIsRecordedAsStopped(t *testing.T) {
	for name, tc := range map[string]struct {
		status        string
		lines         []string
		class, reason string
		sources       map[string]any
	}{
		"limit in both places": {"idle", []string{errUserLine, errLimitBoth}, "stopped by a usage limit", "idle-rate-limit-line",
			map[string]any{"turnEnd": "rate-limit", "limitType": "seven_day", "limitResets": "2026-09-21T14:13:20Z", "ask": "none", "pid": 11.0}},
		"limit in quotaLimits alone": {"idle", []string{errUserLine, errLimitQuota}, "stopped by a usage limit", "idle-rate-limit-line",
			map[string]any{"turnEnd": "rate-limit", "limitType": "five_hour", "limitResets": "2026-09-21T15:13:20Z"}},
		"failed request": {"idle", []string{errUserLine, errServerRequest}, "stopped by a failed request", "idle-request-error-line",
			map[string]any{"turnEnd": "request-error", "errorKind": "server_error", "errorAt": "2026-09-20T10:00:00.25Z", "limitType": nil, "limitResets": nil}},
		"a turn after the error": {"idle", []string{errLimitBoth, errUserLine, errCleanReply}, "turn ended waiting on someone, idle", "idle-not-asked",
			map[string]any{"turnEnd": nil, "limitType": nil}},
		"busy on a limit": {"busy", []string{errUserLine, errLimitBoth}, "working", "busy-live-pid",
			map[string]any{"turnEnd": "rate-limit", "limitType": "seven_day", "limitResets": "2026-09-21T14:13:20Z"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := errorPass(t, tc.status, tc.lines...)
			if l["class"] != tc.class || l["reason"] != tc.reason {
				t.Fatalf("recorded %v / %v, want %q / %q", l["class"], l["reason"], tc.class, tc.reason)
			}
			src := l["sources"].(map[string]any)
			for k, want := range tc.sources {
				if src[k] != want {
					t.Errorf("sources.%s = %v, want %v", k, src[k], want)
				}
			}
		})
	}
}

// TestAnUnknownErrorKeepsTheClassAndNamesItsKind leaves a live idle session
// on an error of a kind the watcher doesn't know in the class it had, with
// the runner's word for the error on the line.
func TestAnUnknownErrorKeepsTheClassAndNamesItsKind(t *testing.T) {
	l := errorPass(t, "idle", errUserLine, `{"type":"assistant","isApiErrorMessage":true,"error":"model_not_found","message":{"role":"assistant"}}`)
	src := l["sources"].(map[string]any)
	if l["reason"] != ReasonIdleNotAsked || src["turnEnd"] != "unknown-error" || src["errorKind"] != "model_not_found" {
		t.Fatalf("line = %v", l)
	}
}

// TestErrorLinesPutNoTextOnTheRecord keeps an error line's message out of the
// record.
func TestErrorLinesPutNoTextOnTheRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(errLimitBoth+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := testHome(t, sessA)
	rows := []runner.Row{{ID: sessA[:8], SessionID: sessA, PID: 11, Status: "idle", State: "blocked"}}
	w, _ := classWatcher(t, home, rows, nil, Config{JobsDir: idleJobs(t), Transcript: func(Marker) string { return path }})
	runPasses(t, w, 1)
	if text := recordText(t, home); strings.Contains(text, "do not repeat me") || !strings.Contains(text, "seven_day") {
		t.Fatalf("record = %s", text)
	}
}

var (
	rebootSeen = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	rebootAt   = rebootSeen.Add(30 * time.Minute)
)

// rebootRig is a home whose record a first watcher wrote before the machine
// started again at rebootAt, and the passes a second watcher makes after it.
type rebootRig struct {
	t      *testing.T
	home   string
	daemon string
	boot   func() (time.Time, error)
	// ids is CurrentID's answer for sessA, when set.
	ids *CurrentIDs
	// w is the last pass's watcher.
	w *Watcher
}

func newRebootRig(t *testing.T, claimed time.Time) *rebootRig {
	t.Helper()
	r := &rebootRig{t: t, home: testHome(t, sessA), daemon: filepath.Join(t.TempDir(), "daemon.log")}
	r.boot = func() (time.Time, error) { return rebootAt, nil }
	line := "[" + claimed.Format("2006-01-02T15:04:05.000Z") + "] [bg] bg claimed-spare " + sessA[:8] + " (shell)\n"
	if err := os.WriteFile(r.daemon, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

// pass is one pass at at by a watcher of its own over row, and what it read of
// row's session.
func (r *rebootRig) pass(at time.Time, row runner.Row) Reading {
	r.t.Helper()
	path := filepath.Join(r.t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(errUserLine+"\n"+errCleanReply+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	w := NewWatcher(Config{
		Home: r.home, Reader: &fakeReader{listing: runner.Listing{Rows: []runner.Row{row}}}, PID: 77,
		Now: func() time.Time { return at }, JobsDir: idleJobs(r.t), DaemonLog: r.daemon, BootTime: r.boot,
		Transcript: func(Marker) string { return path },
		Trees: func(_ context.Context, queries []TreeQuery) map[string]TreeReading {
			out := map[string]TreeReading{}
			for _, q := range queries {
				out[q.Session] = TreeReading{Tree: TreeQuiet, Process: ProcessGone}
			}
			return out
		},
	}, "v")
	if r.ids != nil {
		w.cfg.CurrentID = func(Marker) CurrentIDs { return *r.ids }
	}
	r.w = w
	runPasses(r.t, w, 1)
	return w.last[row.SessionID]
}

var (
	rebootLive = runner.Row{ID: sessA[:8], SessionID: sessA, PID: 11, Status: "idle", State: "blocked"}
	rebootDead = runner.Row{ID: sessA[:8], SessionID: sessA, State: "done"}
)

// TestARebootIsToldFromADeathAlone records a session a reboot stopped as
// process died, by its own reason, pass after pass and across a watcher
// restart, and only on all of the evidence: a claim from before the machine
// started, a record that last showed the session live before then, and a boot
// time that could be read. A session that died alone keeps the reading it had.
func TestARebootIsToldFromADeathAlone(t *testing.T) {
	after := rebootAt.Add(2 * time.Minute)
	claimed := rebootSeen.Add(-time.Hour)
	want := func(t *testing.T, got Reading, class Class, reason string) {
		t.Helper()
		if got.Class != class || got.Reason != reason || got.Sources.Rebooted != (reason == ReasonStoppedByReboot) {
			t.Fatalf("reading = %+v, want %q / %q", got, class, reason)
		}
	}
	t.Run("live before the reboot", func(t *testing.T) {
		r := newRebootRig(t, claimed)
		r.pass(rebootSeen, rebootLive)
		want(t, r.pass(after, rebootDead), ClassProcessDied, ReasonStoppedByReboot)
		want(t, r.pass(after.Add(time.Hour), rebootDead), ClassProcessDied, ReasonStoppedByReboot)
	})
	t.Run("claimed again since", func(t *testing.T) {
		r := newRebootRig(t, rebootAt.Add(time.Minute))
		r.pass(rebootSeen, rebootLive)
		want(t, r.pass(after, rebootDead), ClassCantTell, ReasonDaemonRunning)
	})
	t.Run("already dead before the reboot", func(t *testing.T) {
		r := newRebootRig(t, claimed)
		r.pass(rebootSeen, rebootLive)
		r.pass(rebootSeen.Add(2*time.Minute), rebootDead)
		want(t, r.pass(after, rebootDead), ClassCantTell, ReasonDaemonRunning)
	})
	t.Run("never recorded", func(t *testing.T) {
		r := newRebootRig(t, claimed)
		want(t, r.pass(after, rebootDead), ClassCantTell, ReasonDaemonRunning)
	})
	t.Run("live only after the reboot", func(t *testing.T) {
		r := newRebootRig(t, claimed)
		r.pass(rebootAt.Add(time.Minute), rebootLive)
		want(t, r.pass(after, rebootDead), ClassCantTell, ReasonDaemonRunning)
	})
	t.Run("boot time unreadable", func(t *testing.T) {
		r := newRebootRig(t, claimed)
		r.pass(rebootSeen, rebootLive)
		r.boot = func() (time.Time, error) { return time.Time{}, errors.New("no boot time") }
		want(t, r.pass(after, rebootDead), ClassCantTell, ReasonDaemonRunning)
	})
}

// TestARebootIsReadOnThePassThatMovesASession has a session's id change, both
// ways one does, after the observer's last pass before a reboot. The pass that
// moves it reads that the session was live before the reboot, though no line
// names its new id yet, and so do the passes after it. A watcher that ended
// between the move and its line leaves the same to the next one.
func TestARebootIsReadOnThePassThatMovesASession(t *testing.T) {
	after := rebootAt.Add(2 * time.Minute)
	dead := rebootDead
	dead.SessionID = sessB
	want := func(t *testing.T, got Reading) {
		t.Helper()
		if got.Class != ClassProcessDied || got.Reason != ReasonStoppedByReboot {
			t.Fatalf("reading = %+v, want %q / %q", got, ClassProcessDied, ReasonStoppedByReboot)
		}
	}
	for name, ids := range map[string]CurrentIDs{"continued by the runner": continued, "resumed by niwa": resumed} {
		t.Run(name, func(t *testing.T) {
			r := newRebootRig(t, rebootSeen.Add(-time.Hour))
			r.pass(rebootSeen, rebootLive)
			r.ids = &ids
			want(t, r.pass(after, dead))
			if err := r.w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			want(t, r.w.last[sessB])
			want(t, r.pass(after.Add(time.Hour), dead))
		})
		t.Run(name+", moved by a watcher that wrote no line", func(t *testing.T) {
			r := newRebootRig(t, rebootSeen.Add(-time.Hour))
			r.pass(rebootSeen, rebootLive)
			r.ids = &ids
			dir := hostdir.ObserverWatchedDir(r.home)
			moved := testMarker(sessB)
			moved.PreviousID = sessA
			if err := WriteMarker(dir, moved.withRecorded(ids.Recorded)); err != nil {
				t.Fatal(err)
			}
			if err := RemoveMarker(dir, sessA); err != nil {
				t.Fatal(err)
			}
			want(t, r.pass(after, dead))
		})
	}
}

// TestWhatRanBeforeARebootIsCarriedForEveryMovedSession has another session be
// the one the record is read for. It is read once, so what it says of a
// session moved by that pass has to go to the new id then.
func TestWhatRanBeforeARebootIsCarriedForEveryMovedSession(t *testing.T) {
	r := newRebootRig(t, rebootSeen.Add(-time.Hour))
	r.pass(rebootSeen, rebootLive)
	moved := testMarker(sessB)
	moved.PreviousID = sessA
	if r.w.rebooted(sessC, rebootSeen.Add(-time.Hour), []Marker{moved, testMarker(sessC)}) {
		t.Fatal("a session the record doesn't name was live before the reboot")
	}
	if want := map[string]bool{sessB: true}; !reflect.DeepEqual(r.w.liveAtBoot, want) {
		t.Fatalf("live before the reboot = %v, want %v", r.w.liveAtBoot, want)
	}
}

// TestAnUnreadableListingDoesntHideWhatRanBeforeAReboot passes over a
// listing-unreadable line when it reads what was live before the start.
func TestAnUnreadableListingDoesntHideWhatRanBeforeAReboot(t *testing.T) {
	liveLine := sline(sessA, "2026-12-01T09:00:00Z", ClassTurnEndedIdle, ReasonIdleNotAsked, true)
	liveLine.session.Sources = Sources{PID: 11, Status: "idle"}
	lines := []recordLine{liveLine, sline(sessA, "2026-12-01T09:02:00Z", ClassCantTell, ReasonListingUnreadable, true)}
	if got := liveBefore(lines, rebootAt); !got[sessA] {
		t.Fatalf("liveBefore = %v", got)
	}
}

// withoutErrors is snap as the watcher read it before it looked for an error
// on a live row or for a reboot.
func withoutErrors(snap Snapshot) Snapshot {
	if len(snap.Rows) == 1 && live(snap.Rows[0]) {
		snap.TurnEnd, snap.TurnError = sources.TurnEndUnread, sources.TurnError{}
	}
	snap.Rebooted = false
	return snap
}

// TestErrorsAndRebootsAreDecidedAsBefore holds the class the decision path,
// the orphan path and the alerts read (DecidedClass) to the class each
// session got without the new facts, for every case of the classifier's
// table with every error end and with a reboot, and holds the
// waiting-on-a-person flag to what it was. So nothing is woken, moved,
// alerted or cleared because of them.
func TestErrorsAndRebootsAreDecidedAsBefore(t *testing.T) {
	changed := 0
	for name, tc := range classifyCases {
		for _, end := range []sources.TurnEnd{tc.snap.TurnEnd, sources.TurnEndRateLimit, sources.TurnEndRequestError, sources.TurnEndUnknownError} {
			for _, ask := range []sources.Ask{tc.snap.Ask, sources.AskNone, sources.AskAsked, sources.AskNoEntry, sources.AskUnreadable} {
				for _, rebooted := range []bool{false, true} {
					snap := tc.snap
					snap.TurnEnd, snap.Ask, snap.Rebooted = end, ask, rebooted
					got, before := Classify(snap), Classify(withoutErrors(snap))
					if DecidedClass(got) != before.Class || got.WaitingOnPerson != before.WaitingOnPerson {
						t.Fatalf("%s, turn end %q, ask %q, rebooted %v: decided as %q, was %q", name, end, ask, rebooted, DecidedClass(got), before.Class)
					}
					if got.Class != before.Class {
						changed++
					}
				}
			}
		}
	}
	if changed == 0 {
		t.Fatal("no case changed class, so this proved nothing")
	}
}

// TestAnIdleWorkerOnALimitIsAnOrphanAsBefore writes the orphan path's lines
// for an idle worker whose turn ended on a usage limit as it does for one
// that ended cleanly. The decision about its stall, which carries a cause, is
// a line of its own.
func TestAnIdleWorkerOnALimitIsAnOrphanAsBefore(t *testing.T) {
	words := func(last string) string {
		path := filepath.Join(t.TempDir(), "t.jsonl")
		if err := os.WriteFile(path, []byte(errUserLine+"\n"+last+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		home := testHome(t, sessA)
		f := &orphanFacts{
			parent: ParentFacts{OK: true, SessionID: parentA, Presence: PresenceAbsent},
			owner:  &OwnerAnswer{Answer: OwnerOrphaned, Identities: []string{parentA + "/d1"}},
		}
		w := orphanWatcher(t, home, idleJobs(t), idleReader(), f, orphanStart, func(c *Config) {
			c.Transcript = func(Marker) string { return path }
		})
		passes(t, w, 15)
		orphan, _ := splitStopLines(decisionLines(t, home, sessA))
		return strings.Join(lineWords(orphan), ",")
	}
	clean, limit := words(errCleanReply), words(errLimitBoth)
	if clean == "" || limit != clean {
		t.Fatalf("lines on a limit = %q, after a clean turn %q", limit, clean)
	}
}

// TestAPendingWakeIsLeftAloneOverAReboot leaves the dialog's kept state of a
// session a reboot stopped exactly as it was, as a can't tell pass does, and
// writes no line about it. What the stop's own decision keeps is apart.
func TestAPendingWakeIsLeftAloneOverAReboot(t *testing.T) {
	r := newRebootRig(t, rebootSeen.Add(-time.Hour))
	r.pass(rebootSeen, rebootLive)
	st := UnstickState{Schema: UnstickSchema, Attempts: 1, PendingWake: &PendingWake{StoppedAt: rebootSeen, Class: ClassPermissionPrompt}, Updated: rebootSeen}
	if err := WriteUnstickState(r.home, sessA, st); err != nil {
		t.Fatal(err)
	}
	before, err := ReadUnstickState(r.home, sessA)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.pass(rebootAt.Add(2*time.Minute), rebootDead); got.Reason != ReasonStoppedByReboot {
		t.Fatalf("reading = %+v", got)
	}
	if after := dialogState(t, r.home, sessA); !reflect.DeepEqual(after, before) {
		t.Fatalf("state = %+v, want %+v", after, before)
	}
	if dialog, _ := splitStopLines(decisionLines(t, r.home, sessA)); len(dialog) != 0 {
		t.Fatalf("decision lines = %v", dialog)
	}
}

// TestScoreBeforeAndAfterErrorsAndReboots scores the same ten made-up stops
// with the classes they got before errors on live sessions and reboots were
// read, and with the ones they get now. The stops are the same and so is the
// score's definition. Seven change class. Three were idle, which the score
// doesn't count, so they move nothing; the other four were can't tell, so the
// can't tell share falls from 5 in 10 to 1 in 10. All of that fall is
// reclassing: no stop is newly seen, and none goes away.
func TestScoreBeforeAndAfterErrorsAndReboots(t *testing.T) {
	idle := func(ask sources.Ask, end sources.TurnEnd) Snapshot {
		return Snapshot{Session: sessA, Rows: one(row(4242, "idle", "blocked")), Ask: ask, TurnEnd: end}
	}
	dead := func(state string, rebooted bool) Snapshot {
		return Snapshot{Session: sessA, Rows: one(row(0, "", state)), Tree: quiet, TurnEnd: sources.TurnEndNotClean, Daemon: sources.DaemonRunning, Rebooted: rebooted}
	}
	stops := []Snapshot{
		idle(sources.AskNone, sources.TurnEndClean),
		idle(sources.AskNone, sources.TurnEndRateLimit),
		idle(sources.AskNone, sources.TurnEndRateLimit),
		idle(sources.AskNone, sources.TurnEndRequestError),
		idle(sources.AskNoEntry, sources.TurnEndRateLimit),
		dead("done", true),
		dead("failed", true),
		dead("blocked", true),
		dead("done", false),
		{Session: sessA, Rows: one(row(0, "", "done")), Tree: quiet, TurnEnd: sources.TurnEndClean},
	}
	score := func(read func(Snapshot) Snapshot) Summary {
		var lines []recordLine
		at := rebootSeen
		for _, s := range stops {
			for _, r := range []Reading{Classify(Snapshot{Session: sessA, Rows: one(row(4242, "busy", "working"))}), Classify(read(s))} {
				at = at.Add(2 * time.Minute)
				l := sessionLine(at, sessA, "/ws", "/ws/i", r)
				lines = append(lines, recordLine{session: &l})
			}
		}
		return summarize(stopsOf(lines), nil, nil)
	}
	before, after := score(withoutErrors), score(func(s Snapshot) Snapshot { return s })
	changed := 0
	for _, s := range stops {
		if Classify(s).Class != Classify(withoutErrors(s)).Class {
			changed++
		}
	}
	t.Logf("stops %d, class changed on %d; can't tell %s before, %s after", after.Stops, changed, share(before.CantTell, before.Stops), share(after.CantTell, after.Stops))
	if before.Stops != 10 || after.Stops != 10 || changed != 7 {
		t.Fatalf("stops %d then %d, %d changed class", before.Stops, after.Stops, changed)
	}
	if before.CantTell != 5 || after.CantTell != 1 || before.Corrected != after.Corrected {
		t.Fatalf("can't tell %d then %d", before.CantTell, after.CantTell)
	}
	if conditionHolds(t, before, condCantTell) || !conditionHolds(t, after, condCantTell) {
		t.Fatalf("the can't tell condition: %+v then %+v", before.Conditions, after.Conditions)
	}
}

// TestARelaunchAfterARebootIsReadAsBefore reads the runner's relaunch note on
// a session the pass before recorded as stopped by a reboot, as it did when
// that pass read can't tell. Skipping it would hand the decision path the
// session's new class one pass early, and so start a dialog's wait early.
func TestARelaunchAfterARebootIsReadAsBefore(t *testing.T) {
	r := newDiedRig(t)
	r.pass(busyPID(100))
	// The watcher went down with the machine; this one starts after it.
	cfg := r.w.cfg
	boot := time.Now().Add(time.Hour)
	cfg.BootTime = func() (time.Time, error) { return boot, nil }
	cfg.Now = func() time.Time { return boot.Add(time.Hour) }
	r.w = NewWatcher(cfg, "v")
	r.answers[sessA] = TreeReading{Tree: TreeQuiet}
	dead := deadRow
	dead.State = "done"
	wantDied(t, "after the reboot", r.pass(dead), ClassProcessDied, ReasonStoppedByReboot)
	// A size from an earlier pass, which the note is looked for past.
	r.w.sizes[sessA] = 1
	r.relaunch()
	r.work()
	wantDied(t, "relaunched", r.pass(busyPID(200)), ClassProcessDied, ReasonRunnerRelaunched)
}
