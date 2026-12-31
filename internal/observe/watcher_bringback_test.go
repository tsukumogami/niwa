package observe

import (
	"context"
	"errors"
	"fmt"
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

// The tests in this file run whole passes over a session that stopped or
// stalled and read the decision lines and the kept state they leave.

// splitStopLines parts lines into the dialog's and the idle worker's, and
// those about a stop or a stall, which carry a cause.
func splitStopLines(lines []map[string]any) (other, stops []map[string]any) {
	for _, l := range lines {
		if l["cause"] == nil {
			other = append(other, l)
		} else {
			stops = append(stops, l)
		}
	}
	return other, stops
}

// dialogState is session's kept state without the bring-back's part.
func dialogState(t *testing.T, home, session string) UnstickState {
	t.Helper()
	st, err := ReadUnstickState(home, session)
	if err != nil {
		t.Fatal(err)
	}
	st.BringBack = nil
	return st
}

var (
	limitAt     = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	limitResets = limitAt.Add(3 * time.Hour)
	claimedAt   = limitAt.Add(-2 * time.Hour)
)

// limitLine is a usage-limit error written at at that resets at resets. A
// zero resets leaves the reset time and the type out.
func limitLine(at, resets time.Time, limitType string) string {
	info := ""
	if !resets.IsZero() {
		info = fmt.Sprintf(`,"quotaLimits":{"resetsAt":%d,"rateLimitType":%q}`, resets.Unix(), limitType)
	}
	return fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","timestamp":%q%s,"message":{"role":"assistant","stop_reason":"stop_sequence"}}`, at.Format(time.RFC3339Nano), info)
}

func daemonLine(at time.Time, rest string) string {
	return "[" + at.UTC().Format("2006-01-02T15:04:05.000Z") + "] [bg] bg " + rest + "\n"
}

// stopRig is a home watching sessA, an auto session, and everything a pass
// over it reads. The defaults are a session that hit a five-hour limit at
// limitAt and whose process then crashed, with nothing that keeps it down.
type stopRig struct {
	t          *testing.T
	home       string
	now        time.Time
	reader     *fakeReader
	transcript string
	daemon     string
	jobs       string
	facts      SessionFacts
	stop       StopFacts
	holder     func(Marker) Holder
	// boot is when the machine started, zero for one whose start can't be
	// read. mode is the workspace's mode command, nil for none.
	boot time.Time
	mode func(finalSay bool, now time.Time) ModeAnswer
	w    *Watcher
}

var stopRow = runner.Row{ID: sessA[:8], SessionID: sessA, State: "failed"}

func newStopRig(t *testing.T) *stopRig {
	t.Helper()
	dir := t.TempDir()
	r := &stopRig{
		t: t, home: testHome(t, sessA), now: limitAt.Add(10 * time.Minute),
		reader:     &fakeReader{listing: runner.Listing{Rows: []runner.Row{stopRow}}},
		transcript: filepath.Join(dir, "t.jsonl"), daemon: filepath.Join(dir, "daemon.log"),
		jobs:  filepath.Join(dir, "jobs"),
		facts: readFacts(), stop: StopFacts{StopNote: NoteFact{Kind: NoteNone}, Over: OverNo, WakeRecord: WakeFact{Known: true}},
	}
	r.job(`"inFlight":{"queued":0}`)
	r.write(r.transcript, errUserLine+"\n"+limitLine(limitAt, limitResets, "five_hour")+"\n")
	r.log("claimed-spare "+sessA[:8]+" (shell)", "settled "+sessA[:8]+" (crashed): exit 1")
	r.restart()
	return r
}

func (r *stopRig) write(path, text string) {
	r.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// log makes the daemon log hold lines about the job, the first at claimedAt
// and each a minute after the one before.
func (r *stopRig) log(lines ...string) {
	r.t.Helper()
	text := ""
	for i, l := range lines {
		text += daemonLine(claimedAt.Add(time.Duration(i)*time.Minute), l)
	}
	r.write(r.daemon, text)
}

// job makes sessA's job state hold fields, the JSON members after its session
// id. The rig's first one says nobody is asked anything and nothing is queued.
func (r *stopRig) job(fields string) {
	r.t.Helper()
	dir := filepath.Join(r.jobs, sessA[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	if fields != "" {
		fields = "," + fields
	}
	r.write(filepath.Join(dir, "state.json"), `{"sessionId":"`+sessA+`"`+fields+`}`)
}

func (r *stopRig) rows(rows ...runner.Row) { r.reader.listing.Rows = rows }

// restart puts a new watcher over the same home.
func (r *stopRig) restart() {
	r.w = NewWatcher(Config{
		Home: r.home, Reader: r.reader, PID: 77, Now: func() time.Time { return r.now },
		JobsDir: r.jobs, DaemonLog: r.daemon,
		Transcript: func(Marker) string { return r.transcript },
		Trees: func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: TreeQuiet, Process: ProcessGone}}
		},
		BootTime: func() (time.Time, error) {
			if r.boot.IsZero() {
				return time.Time{}, errors.New("no boot time")
			}
			return r.boot, nil
		},
		BringBackMode: func(_ Marker, finalSay bool, now time.Time) ModeAnswer {
			if r.mode == nil {
				return ModeAnswer{}
			}
			return r.mode(finalSay, now)
		},
		Facts:     func(Marker, time.Time) SessionFacts { return r.facts },
		StopFacts: func(Marker, time.Time) StopFacts { return r.stop },
		Holder: func(m Marker) Holder {
			if r.holder == nil {
				return HolderUnreadable
			}
			return r.holder(m)
		},
	}, "v")
}

// at runs one pass at at.
func (r *stopRig) at(at time.Time) {
	r.t.Helper()
	r.now = at
	if err := r.w.Pass(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

// words are the stop lines so far, each as cause/decision/reason.
func (r *stopRig) words() []string {
	r.t.Helper()
	_, stops := splitStopLines(decisionLines(r.t, r.home, sessA))
	var out []string
	for _, l := range stops {
		out = append(out, l["cause"].(string)+"/"+l["decision"].(string)+"/"+l["reason"].(string))
	}
	return out
}

func (r *stopRig) want(words ...string) {
	r.t.Helper()
	if got := r.words(); !reflect.DeepEqual(got, words) {
		r.t.Fatalf("stop lines = %v, want %v", got, words)
	}
}

func (r *stopRig) last() map[string]any {
	r.t.Helper()
	_, stops := splitStopLines(decisionLines(r.t, r.home, sessA))
	if len(stops) == 0 {
		r.t.Fatal("no stop line")
	}
	return stops[len(stops)-1]
}

func (r *stopRig) kept() BringBackState {
	r.t.Helper()
	st, err := ReadUnstickState(r.home, sessA)
	if err != nil || st.BringBack == nil {
		r.t.Fatalf("bring-back state = %+v, %v", st.BringBack, err)
	}
	return *st.BringBack
}

const beforeReset = "usage-limit/leave/before-reset"

// With no BringBackMode no command is asked about a stop, so a due one whose
// workspace has a mode command isn't recorded would-act. A stop another row
// keeps down keeps that row's reason.
func TestAStopNobodyAskedAboutIsNotDue(t *testing.T) {
	verdict := AnswerVerdict{Leave: true, Reason: WhyModeNotAsked}
	r := newStopRig(t)
	r.holder = func(Marker) Holder { return HolderNone }
	r.w.cfg.BringBackMode = nil
	r.w.cfg.Unasked = func(_ Marker, modeOnly bool) AnswerVerdict {
		if !modeOnly {
			t.Error("asked about commands that aren't asked about a stop")
		}
		return verdict
	}
	due := limitResets.Add(ResetGrace)
	r.at(limitAt.Add(10 * time.Minute))
	r.at(due)
	r.want(beforeReset, "usage-limit/leave/mode-not-asked")

	verdict = AnswerVerdict{Leave: true, Reason: WhyAnswersConfigUnreadable, Detail: "no such table"}
	r.at(due.Add(2 * time.Minute))
	if l := r.last(); l["decision"] != "cant-tell" || l["reason"] != "answers-config-unreadable" || l["detail"] != "no such table" {
		t.Errorf("an unreadable configuration gave %v", l)
	}

	verdict = AnswerVerdict{}
	r.at(due.Add(4 * time.Minute))
	if l := r.last(); l["decision"] != "would-act" {
		t.Errorf("no command gave %v", l)
	}
}

// TestAUsageLimitWaitsForItsReset walks one session from its limit past its
// reset: the wait, the grace, and then what the holder read says. A pass that
// finds nothing new writes nothing, a restarted watcher's included.
func TestAUsageLimitWaitsForItsReset(t *testing.T) {
	due := limitResets.Add(ResetGrace)
	for name, tc := range map[string]struct {
		holder func(Marker) Holder
		end    string
	}{
		"nothing reads the holder": {nil, "usage-limit/cant-tell/holder-unreadable"},
		"nobody holds it":          {func(Marker) Holder { return HolderNone }, "usage-limit/would-act/usage-limit"},
		"another program does":     {func(Marker) Holder { return HolderHeld }, "usage-limit/leave/held-elsewhere"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			r.holder = tc.holder
			r.at(limitAt.Add(10 * time.Minute))
			r.want(beforeReset)
			l := r.last()
			if l["resets"] != limitResets.Format(time.RFC3339) || l["limit_type"] != "five_hour" || l["class"] != string(ClassProcessDied) || l["settle"] != nil {
				t.Fatalf("line = %v", l)
			}
			r.at(limitAt.Add(12 * time.Minute))
			r.restart()
			r.at(limitResets.Add(time.Minute))
			r.at(due.Add(-time.Second))
			r.want(beforeReset)
			r.at(due)
			r.want(beforeReset, tc.end)
			r.at(due.Add(2 * time.Minute))
			r.restart()
			r.at(due.Add(4 * time.Minute))
			r.want(beforeReset, tc.end)
			if got := r.kept().FirstSeen; !got.Equal(limitAt.Add(10 * time.Minute)) {
				t.Fatalf("first seen %v", got)
			}
		})
	}
}

// TestALimitFirstSeenAfterItsResetIsDueAtOnce counts the wait from the reset
// and not from the pass that first saw the session.
func TestALimitFirstSeenAfterItsResetIsDueAtOnce(t *testing.T) {
	r := newStopRig(t)
	r.holder = func(Marker) Holder { return HolderNone }
	r.at(limitResets.Add(10 * time.Minute))
	r.want("usage-limit/would-act/usage-limit")
}

// TestAStalledSessionIsDecidedLikeAStoppedOne decides a live idle session on
// a limit the same way, and the runner's settle says nothing about it.
func TestAStalledSessionIsDecidedLikeAStoppedOne(t *testing.T) {
	r := newStopRig(t)
	r.rows(runner.Row{ID: sessA[:8], SessionID: sessA, PID: 11, Status: "idle", State: "blocked"})
	r.at(limitAt.Add(10 * time.Minute))
	r.want(beforeReset)
	if l := r.kept().LastLive; l == nil || l.What != LiveStalled {
		t.Fatalf("last live = %+v", l)
	}
}

// TestASessionListedTwiceIsNeverDue lists a stopped session that is also open
// in another program, which shows as two rows with one id. niwa can't tell
// which to believe, so whatever the order of the rows, and even past the
// reset with nobody known to hold it, the session is can't tell and never one
// to bring back. When the second row goes, the cause is read again.
func TestASessionListedTwiceIsNeverDue(t *testing.T) {
	open := runner.Row{SessionID: sessA, PID: 4242, Status: "idle"}
	const cantTell = "cause-unknown/cant-tell/cause-unknown"
	for name, rows := range map[string][]runner.Row{
		"the stopped row first": {stopRow, open},
		"the live row first":    {open, stopRow},
		"two stopped rows":      {stopRow, stopRow},
		"two live rows":         {open, open},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			asked := 0
			r.holder = func(Marker) Holder { asked++; return HolderNone }
			due := limitResets.Add(time.Hour)
			r.at(due)
			r.want("usage-limit/would-act/usage-limit")
			asked = 0
			r.rows(rows...)
			r.at(due.Add(2 * time.Minute))
			r.at(due.Add(4 * time.Minute))
			r.restart()
			r.at(due.Add(6 * time.Minute))
			r.want("usage-limit/would-act/usage-limit", cantTell)
			if asked != 0 {
				t.Fatalf("asked who holds it %d times", asked)
			}
			r.rows(stopRow)
			r.at(due.Add(8 * time.Minute))
			r.want("usage-limit/would-act/usage-limit", cantTell, "usage-limit/would-act/usage-limit")
		})
	}
	t.Run("a niwa stop still stands", func(t *testing.T) {
		r := newStopRig(t)
		r.stop.StopNote.Kind = NoteStanding
		r.rows(stopRow, open)
		r.at(limitResets.Add(time.Hour))
		r.want("stopped-on-purpose/leave/stopped-on-purpose")
	})
}

// TestAStopNobodyCanRuleOutStaysDown reads every listing and daemon log that
// leaves room for somebody's own stop as can't tell, before the reset and long
// past it, with the runner's word on the line, though the transcript ends on
// a usage limit.
func TestAStopNobodyCanRuleOutStaysDown(t *testing.T) {
	const (
		claim = "claimed-spare aaaaaaaa (shell)"
		kill  = "settled aaaaaaaa (killed)"
		done  = "settled aaaaaaaa (done)"
		crash = "settled aaaaaaaa (crashed): exit 1"
		rest  = "retire aaaaaaaa: idle-prompt, idle 61m"
		odd   = "settled aaaaaaaa (vanished)"
		tidy  = "retire aaaaaaaa: settled, idle 60m"
	)
	if sessA[:8] != "aaaaaaaa" {
		t.Fatalf("the log lines name another job than %s", sessA)
	}
	for name, tc := range map[string]struct {
		state  string
		log    []string
		settle string
	}{
		"the runner's own stop":              {"stopped", []string{claim, kill}, "killed"},
		"killed, listed done":                {"done", []string{claim, kill}, "killed"},
		"done with no retirement":            {"done", []string{claim, done}, "done"},
		"a settle nobody knows":              {"done", []string{claim, "settled aaaaaaaa (vanished)"}, "unknown-settle"},
		"killed, then retired and done":      {"done", []string{claim, kill, rest, done}, "killed"},
		"killed, then crashed":               {"failed", []string{claim, kill, crash}, "killed"},
		"unknown, then retired and done":     {"done", []string{claim, odd, rest, done}, "unknown-settle"},
		"unknown, then crashed":              {"failed", []string{claim, odd, crash}, "unknown-settle"},
		"done, then retired and done":        {"done", []string{claim, done, rest, done}, "done"},
		"done, then crashed":                 {"failed", []string{claim, done, crash}, "done"},
		"unknown, killed, then crashed":      {"failed", []string{claim, odd, kill, crash}, "killed"},
		"killed, done, then crashed":         {"failed", []string{claim, kill, done, crash}, "killed"},
		"no line for the job":                {"failed", []string{"claimed-spare bbbbbbbb (shell)"}, "none"},
		"crashed, listed stopped":            {"stopped", []string{claim, crash}, "crashed"},
		"retired then done, listed stopped":  {"stopped", []string{claim, rest, done}, "retired"},
		"never settled, listed stopped":      {"stopped", []string{claim}, "running"},
		"retired and not settled yet":        {"done", []string{claim, rest}, "retiring"},
		"crashed, its start not in the log":  {"failed", []string{crash}, "crashed"},
		"retired, its start not in the log":  {"done", []string{rest, done}, "retired"},
		"a daemon log that can't be read":    {"failed", nil, "unreadable"},
		"unreadable, and the listing agrees": {"stopped", nil, "unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			r.holder = func(Marker) Holder { return HolderNone }
			row := stopRow
			row.State = tc.state
			r.rows(row)
			if tc.log == nil {
				if err := os.Remove(r.daemon); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(r.daemon, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				r.log(tc.log...)
			}
			r.at(limitAt.Add(10 * time.Minute))
			r.restart()
			r.at(limitResets.Add(48 * time.Hour))
			r.want("cause-unknown/cant-tell/stop-not-ruled-out")
			if l := r.last(); l["settle"] != tc.settle || l["resets"] != nil {
				t.Fatalf("line = %v, want settle %q", l, tc.settle)
			}
		})
	}
	t.Run("a kill that has left the part of the log read", func(t *testing.T) {
		r := newStopRig(t)
		r.holder = func(Marker) Holder { return HolderNone }
		other := daemonLine(claimedAt, "claimed-spare bbbbbbbb (shell)")
		r.write(r.daemon, daemonLine(claimedAt, claim)+daemonLine(claimedAt, kill)+
			strings.Repeat(other, sources.DaemonLogBytes/len(other)+1)+
			daemonLine(claimedAt.Add(time.Hour), rest)+daemonLine(claimedAt.Add(time.Hour), done))
		row := stopRow
		row.State = "done"
		r.rows(row)
		r.at(limitResets.Add(48 * time.Hour))
		r.want("cause-unknown/cant-tell/stop-not-ruled-out")
	})
	for name, log := range map[string][]string{
		"a kill before the last start doesn't count":              {claim, kill, claim, crash},
		"an unknown settle before the last start doesn't count":   {claim, odd, claim, crash},
		"a done before the last start doesn't count":              {claim, done, claim, crash},
		"a crash after a crash is still ruled out":                {claim, crash, crash},
		"a crash the runner then tidied away is still ruled out":  {claim, crash, tidy},
		"a retirement the runner tidied away is still ruled out":  {claim, rest, done, tidy},
		"a done before a start and a retirement after it is over": {claim, done, claim, rest, done},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			r.log(log...)
			r.at(limitAt.Add(10 * time.Minute))
			r.want(beforeReset)
			if l := r.last(); l["settle"] != nil {
				t.Fatalf("line = %v, want no settle word", l)
			}
		})
	}
}

// TestAStopNoteOutranksTheLimit reads each thing a stop note can say about a
// session down on a usage limit, pass after pass and past the reset.
func TestAStopNoteOutranksTheLimit(t *testing.T) {
	due := "usage-limit/would-act/usage-limit"
	for name, tc := range map[string]struct {
		note NoteFact
		want string
	}{
		"a niwa stop":                      {NoteFact{Kind: NoteStanding}, "stopped-on-purpose/leave/stopped-on-purpose"},
		"a niwa stop with an unnamed turn": {NoteFact{Kind: NoteReleaseUnknown}, "stopped-on-purpose/cant-tell/release-unknown"},
		"a note that can't be read":        {NoteFact{}, "cause-unknown/cant-tell/stop-note-unreadable"},
		"a retask's own stop":              {NoteFact{Kind: NoteRetask, WrittenAt: limitAt}, "retask-stopped/leave/retask-stopped"},
		"an observer's own stop":           {NoteFact{Kind: NoteRetask, WrittenAt: limitAt, ByObserver: true}, "retask-stopped/leave/retask-stopped"},
		"no note":                          {NoteFact{Kind: NoteNone}, due},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			r.holder = func(Marker) Holder { return HolderNone }
			r.stop.StopNote = tc.note
			r.at(limitResets.Add(time.Hour))
			r.at(limitResets.Add(2 * time.Hour))
			r.restart()
			r.at(limitResets.Add(3 * time.Hour))
			r.want(tc.want)
		})
	}
	// Run on a session the runner's record already shows as stopped.
	t.Run("a niwa stop beside a killed job", func(t *testing.T) {
		r := newStopRig(t)
		r.stop.StopNote.Kind = NoteStanding
		r.log("claimed-spare aaaaaaaa (shell)", "settled aaaaaaaa (killed)")
		r.at(limitResets.Add(time.Hour))
		r.want("stopped-on-purpose/leave/stopped-on-purpose")
	})
}

// TestUnreadableResetsAreNeverWaitedFor holds a reset time to its bounds: a
// usable one lies after the error, and no more than 8 days after it or after
// the pass.
func TestUnreadableResetsAreNeverWaitedFor(t *testing.T) {
	unknown := "reset-unknown/cant-tell/reset-unknown"
	pass := limitAt.Add(10 * time.Minute)
	for name, tc := range map[string]struct {
		line string
		want string
	}{
		"no reset time":             {limitLine(limitAt, time.Time{}, ""), unknown},
		"at the error":              {limitLine(limitAt, limitAt, "five_hour"), unknown},
		"before the error":          {limitLine(limitAt, limitAt.Add(-time.Minute), "five_hour"), unknown},
		"8 days and a second after": {limitLine(limitAt, limitAt.Add(ResetMax+time.Second), "seven_day"), unknown},
		"8 days after":              {limitLine(limitAt, limitAt.Add(ResetMax), "seven_day"), beforeReset},
		"an error ahead of the clock, past 8 days of it": {limitLine(pass.Add(24*time.Hour), pass.Add(ResetMax+time.Second), "seven_day"), unknown},
		"an error ahead of the clock, at 8 days of it":   {limitLine(pass.Add(24*time.Hour), pass.Add(ResetMax), "seven_day"), beforeReset},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			r.write(r.transcript, errUserLine+"\n"+tc.line+"\n")
			r.at(pass)
			r.want(tc.want)
		})
	}
}

// TestTheResetIsReadFromEitherPlace gives the same decision for a reset time
// the error carries in one place, in the other or in both, and waits for the
// later of two that differ. Any type niwa doesn't know reads other.
func TestTheResetIsReadFromEitherPlace(t *testing.T) {
	line := func(params, quota int64, limitType string) string {
		l := fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","timestamp":%q`, limitAt.Format(time.RFC3339))
		if params != 0 {
			l += fmt.Sprintf(`,"apiErrorParams":{"rate_limit_info":{"resetsAt":%d,"rateLimitType":%q}}`, params, limitType)
		}
		if quota != 0 {
			l += fmt.Sprintf(`,"quotaLimits":{"resetsAt":%d,"rateLimitType":%q}`, quota, limitType)
		}
		return l + `,"message":{"role":"assistant"}}`
	}
	at, later := limitResets.Unix(), limitResets.Add(time.Hour).Unix()
	for name, tc := range map[string]struct {
		line   string
		resets time.Time
		kind   string
	}{
		"quota limits alone":     {line(0, at, "five_hour"), limitResets, "five_hour"},
		"error parameters alone": {line(at, 0, "seven_day"), limitResets, "seven_day"},
		"both, equal":            {line(at, at, "five_hour"), limitResets, "five_hour"},
		"both, the first later":  {line(later, at, "five_hour"), limitResets.Add(time.Hour), "five_hour"},
		"both, the second later": {line(at, later, "five_hour"), limitResets.Add(time.Hour), "five_hour"},
		"a type nobody knows":    {line(at, at, "lunar"), limitResets, "other"},
		"no type":                {line(at, at, ""), limitResets, "other"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStopRig(t)
			r.holder = func(Marker) Holder { return HolderNone }
			r.write(r.transcript, errUserLine+"\n"+tc.line+"\n")
			r.at(tc.resets.Add(ResetGrace - time.Second))
			r.want(beforeReset)
			if l := r.last(); l["limit_type"] != tc.kind || l["resets"] != tc.resets.Format(time.RFC3339) {
				t.Fatalf("line = %v", l)
			}
			r.at(tc.resets.Add(ResetGrace))
			r.want(beforeReset, "usage-limit/would-act/usage-limit")
		})
	}
}

// TestTheStopKeepsWhatItNeeds keeps the first-seen time, the cause and what
// the session was last doing over ten passes with no dialog and a restart,
// and lets go of the stop once the session runs again.
func TestTheStopKeepsWhatItNeeds(t *testing.T) {
	r := newStopRig(t)
	seen := limitAt.Add(-10 * time.Minute)
	r.rows(busy(sessA, sessA[:8]))
	r.at(seen)
	first := limitAt.Add(10 * time.Minute)
	r.rows(stopRow)
	for i := range 11 {
		r.at(first.Add(time.Duration(i) * 2 * time.Minute))
		if i == 5 {
			r.restart()
		}
	}
	k := r.kept()
	if k.Cause != CauseUsageLimit || !k.FirstSeen.Equal(first) || k.LastLive == nil || *k.LastLive != (LastLive{What: LiveWorking, At: seen}) {
		t.Fatalf("kept = %+v, last live %+v", k, k.LastLive)
	}
	r.want(beforeReset)

	r.rows(busy(sessA, sessA[:8]))
	again := first.Add(time.Hour)
	r.at(again)
	if k := r.kept(); !reflect.DeepEqual(k, BringBackState{LastLive: &LastLive{What: LiveWorking, At: again}}) {
		t.Fatalf("kept after it ran again = %+v", k)
	}
	// Stopped again on the same limit, it is a new stop with its own line.
	r.rows(stopRow)
	r.at(again.Add(2 * time.Minute))
	r.want(beforeReset, beforeReset)
}

// TestTheLastLiveClassFollowsTheSession names what a live session was doing,
// and keeps through a stall what it was doing before.
func TestTheLastLiveClassFollowsTheSession(t *testing.T) {
	stalled := Reading{Class: ClassUsageLimit}
	var b BringBackState
	see := func(r Reading, stall bool, want LastLive) {
		t.Helper()
		b.sawLive(stopReading{Reading: r, TurnEnd: sources.TurnEndClean, Now: limitAt}, stall)
		want.At = limitAt
		if *b.LastLive != want {
			t.Fatalf("last live = %+v, want %+v", *b.LastLive, want)
		}
	}
	see(stalled, true, LastLive{What: LiveStalled})
	see(Reading{Class: ClassWorking}, false, LastLive{What: LiveWorking})
	see(Reading{Class: ClassPermissionPrompt}, false, LastLive{What: LiveDialog})
	see(Reading{Class: ClassQuestionDialog}, false, LastLive{What: LiveDialog})
	see(Reading{Class: ClassTurnEndedIdle}, false, LastLive{What: LiveIdle})
	see(Reading{Class: ClassTurnEndedIdle, WaitingOnPerson: true}, false, LastLive{What: LiveAsked})
	see(Reading{Class: ClassCantTell}, false, LastLive{What: LiveCantTell})
	see(Reading{Class: ClassTurnEndedAsked}, false, LastLive{What: LiveAsked})
	see(stalled, true, LastLive{What: LiveStalled, Before: LiveAsked})
	see(stalled, true, LastLive{What: LiveStalled, Before: LiveAsked})
}

// TestTheDialogsStateIsUntouchedByAStop runs the same passes with and without
// the bring-back's facts over a session that goes from a dialog to a stop,
// and holds the dialog's lines and kept fields to be equal.
func TestTheDialogsStateIsUntouchedByAStop(t *testing.T) {
	run := func(stop StopFacts) ([]map[string]any, UnstickState) {
		r := newStopRig(t)
		r.stop = stop
		prompt := waitingRowFor(sessA, "sandbox request")
		at := limitAt
		for _, row := range []runner.Row{prompt, prompt, stopRow, stopRow, busy(sessA, sessA[:8]), prompt} {
			at = at.Add(12 * time.Minute)
			r.rows(row)
			r.at(at)
		}
		dialog, stops := splitStopLines(decisionLines(t, r.home, sessA))
		if len(dialog) == 0 || len(stops) != 1 {
			t.Fatalf("%d dialog lines and %d stop lines", len(dialog), len(stops))
		}
		return dialog, dialogState(t, r.home, sessA)
	}
	wantLines, wantState := run(StopFacts{})
	gotLines, gotState := run(StopFacts{StopNote: NoteFact{Kind: NoteNone}, Over: OverNo, WakeRecord: WakeFact{Known: true}})
	if !reflect.DeepEqual(gotLines, wantLines) || !reflect.DeepEqual(gotState, wantState) {
		t.Fatalf("lines %v\nwant %v\nstate %+v\nwant %+v", gotLines, wantLines, gotState, wantState)
	}
}

// TestAStateThatCantBeReadIsSaidOnce writes the unreadable state's line once
// a run and leaves the file as it is.
func TestAStateThatCantBeReadIsSaidOnce(t *testing.T) {
	r := newStopRig(t)
	if err := os.MkdirAll(UnstickDir(r.home), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(UnstickDir(r.home), sessA+".json")
	r.write(path, "{broken")
	for i := range 3 {
		r.at(limitAt.Add(time.Duration(10+2*i) * time.Minute))
	}
	r.want("usage-limit/cant-tell/attempts-unreadable")
	if data, err := os.ReadFile(path); err != nil || string(data) != "{broken" {
		t.Fatalf("the state file reads %q, %v", data, err)
	}
}

// TestAStopThatCouldntBeRecordedIsRecordedLater keeps nothing of a decision
// whose pass couldn't be written, so the next pass writes it.
func TestAStopThatCouldntBeRecordedIsRecordedLater(t *testing.T) {
	r := newStopRig(t)
	dir := hostdir.ObserverRecordDir(r.home)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	r.write(dir, "in the way")
	r.now = limitAt.Add(10 * time.Minute)
	if err := r.w.Pass(context.Background()); err == nil {
		t.Fatal("the pass was recorded")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.at(limitAt.Add(12 * time.Minute))
	r.want(beforeReset)
}

// TestReadersAreAskedOnlyAboutAStop reads the stop facts for a stopped or
// stalled session alone, and never for a finished one or one at work.
func TestReadersAreAskedOnlyAboutAStop(t *testing.T) {
	r := newStopRig(t)
	asked := 0
	r.w.cfg.StopFacts = func(Marker, time.Time) StopFacts { asked++; return r.stop }
	r.rows(busy(sessA, sessA[:8]))
	r.at(limitAt)
	r.rows(waitingRowFor(sessA, "sandbox request"))
	r.at(limitAt.Add(2 * time.Minute))
	if asked != 0 {
		t.Fatalf("asked %d times about a running session", asked)
	}
	r.rows(stopRow)
	r.at(limitAt.Add(4 * time.Minute))
	if asked != 1 {
		t.Fatalf("asked %d times about one stop", asked)
	}
}

// TestAStopIsDecidedOnItsOwnFacts reads BringBackFacts for a stopped session
// and never for one on a dialog. With none set, a stop is decided on Facts,
// the stricter read.
func TestAStopIsDecidedOnItsOwnFacts(t *testing.T) {
	r := newStopRig(t)
	r.facts.LastPersonActivity = Fact[time.Time]{}
	asked := 0
	r.w.cfg.BringBackFacts = func(Marker, time.Time) SessionFacts { asked++; return readFacts() }
	r.rows(waitingRowFor(sessA, "input needed"))
	r.at(limitAt)
	dialogs, _ := splitStopLines(decisionLines(t, r.home, sessA))
	if len(dialogs) != 1 || dialogs[0]["reason"] != string(WhyActivityUnreadable) || asked != 0 {
		t.Fatalf("a dialog's lines = %v, with the bring-back facts asked %d times", dialogs, asked)
	}
	// Back at work, so nobody's answer is owed to it when it stops.
	r.rows(busy(sessA, sessA[:8]))
	r.at(limitAt.Add(time.Minute))
	r.rows(stopRow)
	r.at(limitAt.Add(2 * time.Minute))
	r.want(beforeReset)
	if asked != 1 {
		t.Fatalf("the bring-back facts were asked %d times about one stop", asked)
	}

	r = newStopRig(t)
	r.facts.LastPersonActivity = Fact[time.Time]{}
	r.at(limitAt.Add(2 * time.Minute))
	r.want("usage-limit/cant-tell/activity-unreadable")
}

const (
	benchSessions = 50
	benchPasses   = 100
	// benchBudget is the most a pass that finds nothing to act on may take
	// on average, over benchSessions watched sessions.
	benchBudget = 50 * time.Millisecond
	// benchTries is how many measurements TestDecidingIsQuick takes at most.
	benchTries = 3
)

// benchWatcher watches benchSessions sessions stopped on a usage limit whose
// reset is ahead, half of them live and stalled.
func benchWatcher(tb testing.TB) *Watcher {
	tb.Helper()
	home := tb.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		tb.Fatal(err)
	}
	dir := tb.TempDir()
	transcript, daemon := filepath.Join(dir, "t.jsonl"), filepath.Join(dir, "daemon.log")
	filler := strings.Repeat(errUserLine+"\n"+errCleanReply+"\n", 200)
	if err := os.WriteFile(transcript, []byte(filler+limitLine(limitAt, limitResets, "five_hour")+"\n"), 0o600); err != nil {
		tb.Fatal(err)
	}
	var rows []runner.Row
	var log strings.Builder
	trees := map[string]TreeReading{}
	jobs := filepath.Join(dir, "jobs")
	for i := range benchSessions {
		id := fmt.Sprintf("%08x-0000-4000-8000-000000000000", i+1)
		if err := WriteMarker(hostdir.ObserverWatchedDir(home), testMarker(id)); err != nil {
			tb.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(jobs, id[:8]), 0o700); err != nil {
			tb.Fatal(err)
		}
		state := `{"sessionId":"` + id + `","inFlight":{"queued":0}}`
		if err := os.WriteFile(filepath.Join(jobs, id[:8], "state.json"), []byte(state), 0o600); err != nil {
			tb.Fatal(err)
		}
		row := runner.Row{ID: id[:8], SessionID: id, State: "failed"}
		if i%2 == 0 {
			row.PID, row.Status, row.State = 100+i, "idle", "blocked"
		}
		rows = append(rows, row)
		trees[id] = TreeReading{Tree: TreeQuiet, Process: ProcessGone}
		log.WriteString(daemonLine(claimedAt, "claimed-spare "+id[:8]+" (shell)"))
		log.WriteString(daemonLine(limitAt, "settled "+id[:8]+" (crashed): exit 1"))
	}
	if err := os.WriteFile(daemon, []byte(log.String()), 0o600); err != nil {
		tb.Fatal(err)
	}
	now := limitAt
	return NewWatcher(Config{
		Home: home, Reader: &fakeReader{listing: runner.Listing{Rows: rows}}, PID: 77,
		Now: func() time.Time { now = now.Add(time.Second); return now }, DaemonLog: daemon, JobsDir: jobs,
		Transcript: func(Marker) string { return transcript },
		Trees:      func(context.Context, []TreeQuery) map[string]TreeReading { return trees },
		Facts:      func(Marker, time.Time) SessionFacts { return readFacts() },
		StopFacts: func(Marker, time.Time) StopFacts {
			return StopFacts{StopNote: NoteFact{Kind: NoteNone}, Over: OverNo, WakeRecord: WakeFact{Known: true}}
		},
	}, "v")
}

// BenchmarkDeciding times benchPasses passes over benchSessions stopped and
// stalled sessions none of which is due. It times the whole pass, which is
// more than what deciding adds to one: the pass reads each session's
// transcript, job state and kept state once as well. The facts package cli
// reads for a stop, its transcript walk among them, are stand-ins here and
// aren't timed.
func BenchmarkDeciding(b *testing.B) {
	w := benchWatcher(b)
	for b.Loop() {
		for range benchPasses {
			if err := w.Pass(context.Background()); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*benchPasses), "ns/pass")
}

// TestDecidingIsQuick runs the benchmark up to benchTries times and passes on
// the first mean at or under benchBudget a pass. A busy machine can push one
// measurement over the budget, while a real slowdown puts every one over it,
// so the test fails only when all of them are.
//
// The budget is for the code as it ships, so the test skips under the race
// detector, which makes a pass about three times slower. CI's unit tests all
// run under it: make test-deciding-time runs this one without it.
func TestDecidingIsQuick(t *testing.T) {
	if raceDetector {
		t.Skip("the race detector slows a pass down about three times; make test-deciding-time, part of make test-functional on Linux, runs this test without it")
	}
	var means []time.Duration
	for range benchTries {
		res := testing.Benchmark(BenchmarkDeciding)
		if res.N == 0 {
			t.Fatal("the benchmark failed")
		}
		mean := time.Duration(res.NsPerOp()) / benchPasses
		t.Logf("%v a pass over %d sessions", mean, benchSessions)
		if mean <= benchBudget {
			return
		}
		means = append(means, mean)
	}
	t.Fatalf("a pass takes %v on average in %d measurements, each over the %v it may", means, benchTries, benchBudget)
}
