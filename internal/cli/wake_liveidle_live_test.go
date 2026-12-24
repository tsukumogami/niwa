//go:build live

package cli

// wake_liveidle_live_test.go holds the two VM probes behind the wake's stop
// of a live idle session:
//
//   - TestWakeLiveIdleCounts reads, for each kind of work a turn can leave
//     behind, the raw in-flight counts Claude Code's job state carries at the
//     turn's end and 20 minutes later, and what the stop guard answers on
//     them. A kind the probe can't set up is reported "not set up", never
//     read as a count.
//   - TestWakeLiveIdleStopResume dispatches workers into a scratch workspace,
//     meets their koto waits and runs the wake pass in this process, so it
//     can plant a message at the stop seam, right after the last read and
//     before the stop.
//
// Both start real Claude Code sessions, so they run only in the probes'
// throwaway VM: startLiveProbe refuses without NIWA_LIVE_DISPOSABLE=1, and the
// stop/resume probe writes its wake switch only once liveSeedGuard has
// checked the machine and the home. Run each on its own, since each takes most
// of the 40-minute limit:
//
//	NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m \
//	  -run 'TestWakeLiveIdleCounts$' -v ./internal/cli/
//	NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m \
//	  -run 'TestWakeLiveIdleStopResume$' -v ./internal/cli/
//
// What they log holds counts, states, line types and yes-or-no facts, never
// transcript text.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
)

const (
	// liTurnBudget is how long a job's first turn may take.
	liTurnBudget = 5 * time.Minute
	// liTurnSettle is how long after the last scripted call is answered the
	// turn-end read is made.
	liTurnSettle = 15 * time.Second
	// liLater is when the second read is made, after the turn-end read.
	liLater = 20 * time.Minute
	// liCountsBudget and liStopBudget are the least go test -timeout each
	// probe starts under.
	liCountsBudget = 30 * time.Minute
	liStopBudget   = 25 * time.Minute
	// liWakeBudget is how long after the pass a woken worker's wake turn
	// may take to arrive and end.
	liWakeBudget = 4 * time.Minute
)

// liSettings lets every scripted call run without a prompt.
const liSettings = `{"permissions":{"allow":["Bash(sleep:*)","Bash(setsid:*)","Monitor","CronCreate","Agent"]}}`

// liDetachedCount and liDetachedStop are the detached processes the two
// probes leave behind, each matched whole by pgrep.
const (
	liDetachedCount = "sleep 1803"
	liDetachedStop  = "sleep 1804"
)

// errNoScript is the attach helper's answer when util-linux script isn't
// installed.
var errNoScript = errors.New("script (util-linux) isn't installed, so no terminal can be attached")

// ---------------------------------------------------------------------------
// The counts probe.

// liCountRead is one labelled read of a job: the raw counts and kinds with
// whether each count is present, the listing and job state, the class, the
// stop guard's answer and whether its process is up.
type liCountRead struct {
	Label string
	turnRead
	Class    string
	Guard    string
	Up       bool
	Detached string `json:",omitempty"` // "alive" or "gone" for the detached job
}

func (r liCountRead) String() string {
	count := func(p *int) string {
		if p == nil {
			return "missing"
		}
		return fmt.Sprintf("present %d", *p)
	}
	kinds := "missing"
	if r.Kinds != nil {
		kinds = fmt.Sprintf("%q", []string(r.Kinds))
	}
	s := fmt.Sprintf("%s: tasks %s, queued %s, kinds %s, state %q, tempo %q, listing status %q, class %s, guard: %s, process up %t",
		r.Label, count(r.Tasks), count(r.Queued), kinds, r.State, r.Tempo, r.Status, r.Class, r.Guard, r.Up)
	if r.Detached != "" {
		s += ", detached process " + r.Detached
	}
	return s
}

type liCountJob struct {
	name, prompt, token string
	calls               []livegate.Call
	subToken            string // the subagent's own script, for the subagent job
	queue               bool   // a message is typed into it during its turn
	detached            string // a pgrep pattern, for the detached job
	notSetUp            string // why the kind couldn't be set up, or ""
	dir, short, session string
	reads               []liCountRead
	err                 error
}

type liCountProbe struct {
	*liveProbe
	root string
}

func TestWakeLiveIdleCounts(t *testing.T) {
	p := &liCountProbe{liveProbe: startLiveProbe(t, liCountsBudget, livegate.BypassPermissions)}
	p.root = filepath.Join(p.run.Root.Path, "counts")
	if err := os.Mkdir(p.root, 0o700); err != nil {
		t.Fatalf("creating the scratch directory: %v", err)
	}
	// The guard's answer is read with the switch on under the current
	// terms, so only the counts and the class decide it.
	keep := wakeStopIdleAllowed
	wakeStopIdleAllowed = func(string) (wake.Switch, bool, bool, *wake.StopsBlocked) {
		return wake.Switch{Terms: wake.CurrentTerms}, true, true, nil
	}
	t.Cleanup(func() { wakeStopIdleAllowed = keep })

	subPrompt, subToken := p.script("Use the Bash tool to run `sleep 1801` in the foreground and wait for it.",
		livegate.Call{Tool: "Bash", Input: map[string]any{"command": "sleep 1801", "description": "Sleep in the foreground"}})
	jobs := []*liCountJob{
		{name: "idle", prompt: "Reply with the single word ok. Run no tool, and end your turn."},
		{name: "shell", prompt: "Run `sleep 1800` with the Bash tool in the background, then end your turn.",
			calls: []livegate.Call{{Tool: "Bash", Input: map[string]any{"command": "sleep 1800", "description": "Sleep in the background", "run_in_background": true}}}},
		{name: "monitor", prompt: "Watch `sleep 1800` with the Monitor tool, then end your turn.",
			calls: []livegate.Call{{Tool: "Monitor", Input: map[string]any{"command": "sleep 1800", "description": "Watch a sleep", "timeout_ms": 1800000}}}},
		{name: "self-wake", prompt: "Schedule a session-scoped wake every 30 minutes that does nothing, then end your turn.",
			calls: []livegate.Call{{Tool: "CronCreate", Input: map[string]any{"cron": "*/30 * * * *", "prompt": "Do nothing and end your turn.", "recurring": true}}}},
		{name: "subagent", subToken: subToken, prompt: "Start a background subagent with the task below, then end your turn.",
			calls: []livegate.Call{{Tool: "Agent", Input: map[string]any{"description": "Sleep in a subagent", "prompt": subPrompt, "subagent_type": "general-purpose", "run_in_background": true}}}},
		{name: "queued", queue: true, prompt: "Run `sleep 90` with the Bash tool in the foreground, then end your turn.",
			calls: []livegate.Call{{Tool: "Bash", Input: map[string]any{"command": "sleep 90", "description": "Sleep in the foreground"}}}},
		{name: "detached", detached: liDetachedCount, prompt: "Start a detached `sleep 1803` with the Bash tool, then end your turn.",
			calls: []livegate.Call{{Tool: "Bash", Input: map[string]any{"command": "setsid sleep 1803 >/dev/null 2>&1 </dev/null &", "description": "Start a detached sleep"}}}},
	}
	for _, j := range jobs {
		j.prompt, j.token = p.script(j.prompt, j.calls...)
	}
	t.Cleanup(func() { p.cleanup(t, jobs) })

	for _, j := range jobs {
		if err := p.start(j); err != nil {
			j.notSetUp = "the session didn't start: " + err.Error()
		}
	}
	var wg sync.WaitGroup
	for _, j := range jobs {
		if j.notSetUp != "" {
			continue
		}
		wg.Add(1)
		go func(j *liCountJob) {
			defer wg.Done()
			j.err = p.follow(t, j)
		}(j)
	}
	wg.Wait()

	for _, j := range jobs {
		switch {
		case j.notSetUp != "":
			t.Logf("%s: not set up: %s", j.name, j.notSetUp)
		case j.err != nil:
			t.Logf("%s: not observed to the end: %v", j.name, j.err)
		}
		for _, r := range j.reads {
			t.Logf("%s: %s", j.name, r)
		}
	}
	for _, j := range jobs {
		if j.err != nil {
			t.Errorf("%s: couldn't observe the job: %v", j.name, j.err)
		}
	}
}

// start launches j in its own trusted scratch directory and waits for the
// listing to name it.
func (p *liCountProbe) start(j *liCountJob) error {
	j.dir = filepath.Join(p.root, j.name)
	if err := os.Mkdir(j.dir, 0o700); err != nil {
		return err
	}
	if o := claudetrust.Ensure(claudetrust.EnvFor(p.home), j.dir, nil, claudetrust.SourceReview); !o.Trusted {
		return fmt.Errorf("its directory couldn't be marked trusted: %s", o.Warning)
	}
	cmd := p.claudeCmd("--bg", "--settings", liSettings, "--", j.prompt)
	cmd.Dir = j.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("claude --bg: %v (%d bytes of output)", err, len(out))
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := p.list()
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Cwd != "" && sameDir(r.Cwd, j.dir) && r.ID != "" && r.SessionID != "" {
				j.short, j.session = r.ID, r.SessionID
				return nil
			}
		}
		time.Sleep(time.Second)
	}
	return errors.New("no background session appeared for its directory within 30s")
}

// follow waits for j's turn to end, reads it, waits liLater and reads it
// again. A scripted call that couldn't be made marks the kind not set up.
func (p *liCountProbe) follow(t *testing.T, j *liCountJob) error {
	deadline := time.Now().Add(liTurnBudget)
	queuedTyped := false
	for {
		if err := p.scriptProblem(j.token); err != nil {
			j.notSetUp = err.Error()
			return nil
		}
		if j.queue && !queuedTyped && len(j.calls) > 0 {
			if res := p.scripted(j.token); len(res) > 0 && res[0].Dispatched && !res[0].Arrived {
				queuedTyped = true
				if err := p.queueMessage(t, j); err != nil {
					j.notSetUp = "no message could be queued: " + err.Error()
					return nil
				}
			}
		}
		if p.asked(j.token) && p.scriptAnswered(j.token) == nil {
			break
		}
		if time.Now().After(deadline) {
			if !p.asked(j.token) {
				return errors.New("its turn never reached the model stand-in")
			}
			j.notSetUp = "its scripted call wasn't answered within " + liTurnBudget.String() + ": " + fmt.Sprint(p.scriptAnswered(j.token))
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	if j.queue && !queuedTyped {
		j.notSetUp = "its foreground call ended before a message could be typed"
	}
	if j.subToken != "" && !p.asked(j.subToken) {
		time.Sleep(30 * time.Second)
		if !p.asked(j.subToken) {
			j.notSetUp = "the subagent never reached the model stand-in"
		}
	}
	time.Sleep(liTurnSettle)
	end := time.Now()
	r, err := p.read(j, "turn end")
	if err != nil {
		return err
	}
	j.reads = append(j.reads, r)
	time.Sleep(time.Until(end.Add(liLater)))
	r, err = p.read(j, fmt.Sprintf("%s after the turn end", liLater))
	if err != nil {
		return err
	}
	j.reads = append(j.reads, r)
	return nil
}

func (p *liCountProbe) asked(token string) bool {
	if p.run.StandIn == nil {
		return true
	}
	_, _, first := p.run.StandIn.Results(token)
	return !first.IsZero()
}

// queueMessage attaches to j while its foreground call runs, types one
// message and sends it, and records reads until the queued count reads
// above 0 or 20 seconds pass.
func (p *liCountProbe) queueMessage(t *testing.T, j *liCountJob) error {
	a, err := p.attach(j.short, filepath.Join(p.root, j.name+".attach.log"))
	if err != nil {
		return err
	}
	defer a.close()
	msg, _ := p.script("Reply with the single word ok and end your turn.")
	if err := a.send(msg + "\r"); err != nil {
		return err
	}
	for i := 0; i < 10; i++ {
		time.Sleep(2 * time.Second)
		r, err := p.read(j, "while queued")
		if err != nil {
			return err
		}
		if r.Queued != nil && *r.Queued > 0 || i == 9 {
			j.reads = append(j.reads, r)
			return nil
		}
	}
	return nil
}

// read takes one listing and job state read of j, classifies it as the wake
// would, and asks the stop guard.
func (p *liCountProbe) read(j *liCountJob, label string) (liCountRead, error) {
	rows, err := p.list()
	if err != nil {
		return liCountRead{}, err
	}
	turn, err := readTurn(rows, p.jobsDir, j.session)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		turn.State = "missing"
	case err != nil:
		return liCountRead{}, fmt.Errorf("its job state can't be decoded: %v", err)
	}
	r := liCountRead{Label: label, turnRead: turn, Up: turn.Listed && (turn.PID != 0 || turn.Status != "")}
	r.Class, r.Guard = p.guard(j, rows)
	if j.detached != "" {
		r.Detached = pgrepAnswer(j.detached)
	}
	return r, nil
}

// guard is the class the wake gives j and what the stop guard answers on the
// same read: wakeStopIdleRefusal, run with the switch on under the current
// terms, so the class and the counts alone decide it.
func (p *liCountProbe) guard(j *liCountJob, rows []removalpass.ClaudeSessionRow) (class, answer string) {
	run := &retaskRun{
		ctx:     context.Background(),
		v:       workerView{SessionID: j.session, ShortID: j.short, InstancePath: j.dir, Root: p.root},
		c:       retaskCaller{Kind: retaskCallerWake},
		target:  j.short,
		jobsDir: p.jobsDir,
	}
	snap, res, err := run.classify(rows)
	if err != nil {
		return "refused " + res.State, "not asked: retask refuses before the guard (" + res.State + ")"
	}
	class = snap.State.String()
	if snap.State != liveIdle {
		return class, "not asked: the session isn't live idle"
	}
	if r := wakeStopIdleRefusal(run.v, snap); r != nil {
		return class, "holds " + r.Reason
	}
	return class, "may stop"
}

func (p *liCountProbe) cleanup(t *testing.T, jobs []*liCountJob) {
	for _, j := range jobs {
		if j.short == "" {
			continue
		}
		if out, err := p.claudeCmd("stop", j.short).CombinedOutput(); err != nil {
			t.Logf("%s: claude stop reported %v (tolerated, %d bytes of output)", j.name, err, len(out))
		}
		if out, err := p.claudeCmd("rm", j.short).CombinedOutput(); err != nil {
			t.Logf("%s: claude rm reported %v (%d bytes of output)", j.name, err, len(out))
		}
	}
}

// pgrepAnswer says whether a process whose whole command line is pattern is
// alive, with the system's own pgrep.
func pgrepAnswer(pattern string) string {
	bin := lookPathIn("pgrep", "/usr/bin:/bin")
	if bin == "" {
		return "can't tell (pgrep isn't installed)"
	}
	if exec.Command(bin, "-fx", pattern).Run() == nil {
		return "alive"
	}
	return "gone"
}

// ---------------------------------------------------------------------------
// An attached terminal.

// liAttach is `claude attach <short>` run under util-linux script, so it has a
// terminal, with its input from a pipe the probe writes and its screen kept in
// a log the probe reads.
type liAttach struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	log  string
	done chan struct{}
}

// attach starts the attached terminal and waits until it has drawn something
// and a few seconds more for Claude Code's interface to settle.
func (p *liveProbe) attach(short, log string) (*liAttach, error) {
	bin := lookPathIn("script", "/usr/bin:/bin")
	if bin == "" {
		return nil, errNoScript
	}
	if !watch.IsSafeHandle(short) || strings.ContainsAny(p.claude, "'\n") {
		return nil, fmt.Errorf("refusing to build the attach command for handle %q", short)
	}
	cmd := exec.Command(bin, "-q", "-f", "-c", "'"+p.claude+"' attach "+short, log)
	cmd.Dir = p.run.Root.Path
	cmd.Env = append(append([]string(nil), p.env...), "TERM=xterm-256color", "COLUMNS=160", "LINES=48")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	a := &liAttach{cmd: cmd, in: in, log: log, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(a.done) }()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if a.exited() {
			return nil, errors.New("the attached terminal exited before it drew anything")
		}
		if fi, err := os.Stat(log); err == nil && fi.Size() > 0 {
			// Then wait for the screen to stop changing: text typed while
			// the interface still draws its prompt isn't echoed.
			a.settle(3*time.Second, 30*time.Second)
			return a, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	a.close()
	return nil, errors.New("the attached terminal drew nothing within 20s")
}

func (a *liAttach) send(s string) error {
	for _, r := range s {
		if _, err := a.in.Write([]byte(string(r))); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

func (a *liAttach) exited() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// size is how many bytes of screen the log holds now.
func (a *liAttach) size() int64 {
	fi, err := os.Stat(a.log)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// settle waits until the screen log hasn't grown for quiet, or bound has
// passed.
func (a *liAttach) settle(quiet, bound time.Duration) {
	last, since := a.size(), time.Now()
	for end := time.Now().Add(bound); time.Now().Before(end) && !a.exited(); time.Sleep(250 * time.Millisecond) {
		if n := a.size(); n != last {
			last, since = n, time.Now()
		} else if time.Since(since) >= quiet {
			return
		}
	}
}

// shows reports whether text is on the screen drawn from byte from on, with
// the terminal's control sequences and all white space taken out: the
// interface moves the cursor rather than drawing some characters.
func (a *liAttach) shows(from int64, text string) bool {
	data, err := os.ReadFile(a.log)
	if err != nil || from > int64(len(data)) {
		return false
	}
	return strings.Contains(strings.Join(strings.Fields(stripTerminal(data[from:])), ""), text)
}

// awaitShows polls shows until it is true or bound has passed.
func (a *liAttach) awaitShows(from int64, text string, bound time.Duration) bool {
	for end := time.Now().Add(bound); ; time.Sleep(250 * time.Millisecond) {
		if a.shows(from, text) {
			return true
		}
		if !time.Now().Before(end) || a.exited() {
			return false
		}
	}
}

func (a *liAttach) close() {
	_ = a.in.Close()
	select {
	case <-a.done:
	case <-time.After(3 * time.Second):
		_ = a.cmd.Process.Kill()
		<-a.done
	}
}

var terminalSeq = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[@-Z\\-_]|\r`)

func stripTerminal(b []byte) string {
	return terminalSeq.ReplaceAllString(string(b), "")
}

// ---------------------------------------------------------------------------
// The stop and resume probe.

// liWorker is one dispatched worker of the stop/resume probe.
type liWorker struct {
	*dcWorker
	detached    string // a pgrep pattern its turn leaves alive, or ""
	quiet       bool   // a person's message is typed into it before the settle
	halfType    bool   // text is typed into an attached terminal and not sent
	seam        bool   // a message is planted at the stop seam
	detachFirst bool   // a terminal is attached and closed again before the passes

	att       *liAttach
	msgToken  string // the token of the message typed into it, if any
	pidBefore int    // its listed pid before the pass under older terms
	notSetUp  string

	// Facts read after the passes.
	passes            map[int][]string
	rec               wake.Record
	recRead           string // "read", "none" or why it can't be read
	humanTurns        int    // person-labelled turns in its transcript at the settle
	heldAfterOldTerms bool
	stillSamePID      bool
	detachedAfter     string
	plantedSeen       bool // the planted message reached the transcript before the stop
	plantedKept       bool // the planted message is in the transcript after the resume
	plantedAnswered   bool // the stand-in got the planted message's turn
	shownBeforeStop   bool
	sentAsTurn        bool
	attachExited      bool
	unwatchedBack     string // how the status record read before a pass with no terminal attached

	// The half-typed worker's facts after the pass under the current
	// terms, with its terminal still attached.
	held           wake.Record
	heldRead       string
	heldSamePID    bool
	heldShows      bool // the typed text still on the attached screen
	heldExited     bool // the attached terminal exited
	heldSentAsTurn bool
	wakeTurns      int
	failures       []string
}

func (w *liWorker) fail(format string, args ...any) {
	w.failures = append(w.failures, fmt.Sprintf(format, args...))
}

// liHalfTyped is the text typed into the attached terminal and never sent.
const liHalfTyped = "halftypedqz7"

func TestWakeLiveIdleStopResume(t *testing.T) {
	guard := newLiveSeedGuard()
	if err := guard.machine(); err != nil {
		t.Fatalf("refusing to start: the probe turns the wake switch on in its own home, which it does only in the probes' throwaway VM: %v. Nothing was started and nothing was written", err)
	}
	p := &dcProbe{liveProbe: startLiveProbe(t, liStopBudget, livegate.BypassPermissions)}
	if err := guard.check(p.run.Root); err != nil {
		t.Fatalf("refusing to start: %v; no session was started", err)
	}
	if err := liSeedSwitch(p.home, false); err != nil {
		t.Fatalf("refusing to start: seeding the wake switch: %v", err)
	}
	t.Logf("the wake switch under %s was SEEDED for this VM probe, first under the older terms; no person ran niwa wake on", p.home)

	mk := func(name, need, waitID string) *dcWorker {
		return &dcWorker{name: name, need: need, waitID: waitID, closedAt: -1, wakeAt: -1}
	}
	workers := []*liWorker{
		{dcWorker: mk("idle", "n-b01", "w-b01b01b01b01")},
		{dcWorker: mk("detached", "n-b02", "w-b02b02b02b02"), detached: liDetachedStop},
		{dcWorker: mk("quiet", "n-b03", "w-b03b03b03b03"), quiet: true},
		{dcWorker: mk("half-typed", "n-b04", "w-b04b04b04b04"), halfType: true},
		{dcWorker: mk("seam", "n-b05", "w-b05b05b05b05"), seam: true},
		{dcWorker: mk("detached-terminal", "n-b06", "w-b06b06b06b06"), detachFirst: true},
	}
	p.setUp(t)
	all := make([]*dcWorker, len(workers))
	for i, w := range workers {
		all[i] = w.dcWorker
	}
	p.cleanupOn(t, all)
	t.Cleanup(func() {
		for _, w := range workers {
			if w.att != nil {
				w.att.close()
			}
		}
	})

	for _, w := range workers {
		if err := liDispatch(t, p, w); err != nil {
			t.Fatalf("not observed: %s: the dispatch failed: %v", w.name, err)
		}
	}
	for _, w := range workers {
		if err := liAwaitIdle(p, w, w.token); err != nil {
			t.Fatalf("not observed: %s: %v", w.name, err)
		}
	}

	// The person's message for the quiet worker, the text for the
	// half-typed one, and a terminal attached and closed again for the
	// detached-terminal one. The seam's terminal is attached at the stop
	// itself: one attached before the pass would hold it attached.
	for _, w := range workers {
		if !w.quiet && !w.halfType && !w.detachFirst {
			continue
		}
		a, err := p.attach(w.short, filepath.Join(p.scratch, w.name+".attach.log"))
		if err != nil {
			w.notSetUp = "no terminal could be attached: " + err.Error()
			continue
		}
		w.att = a
		switch {
		case w.quiet:
			msg, token := p.script("Reply with the single word ok and end your turn.")
			w.msgToken = token
			if err := a.send(msg + "\r"); err != nil {
				w.notSetUp = "the message couldn't be typed: " + err.Error()
				continue
			}
			if err := liAwaitIdle(p, w, token); err != nil {
				w.notSetUp = "the typed message's turn didn't end: " + err.Error()
			}
			a.close()
			w.att = nil
		case w.halfType:
			if err := a.send(liHalfTyped); err != nil {
				w.notSetUp = "the text couldn't be typed: " + err.Error()
			}
			w.shownBeforeStop = a.awaitShows(0, liHalfTyped, 10*time.Second)
		case w.detachFirst:
			a.close()
			w.att = nil
		}
	}
	// A terminal closed again: the status record reads unwatched true a few
	// seconds after it goes (the attach-signal probe saw 5s).
	for _, w := range workers {
		if w.detachFirst && w.notSetUp == "" {
			w.unwatchedBack = liAwaitUnwatched(p, w, 60*time.Second)
		}
	}

	// Meet every wait.
	for _, w := range workers {
		if res, err := activity.Scan(p.transcriptPath(w.dcWorker, w.sessionID), 64<<20); err == nil {
			for _, turn := range res.Turns {
				if turn.Human {
					w.humanTurns++
				}
			}
		}
		if err := p.writeDoc(w.dcWorker, true); err != nil {
			t.Fatalf("not observed: %s: writing its stand-in document: %v", w.name, err)
		}
	}
	rows, err := p.list()
	if err != nil {
		t.Fatalf("not observed: %v", err)
	}
	for _, w := range workers {
		if r, ok := dcRow(rows, w.short); ok {
			w.pidBefore = r.PID
		}
	}

	// The pass under the older terms: nothing may be stopped.
	if err := liPass(t, p, workers, 1, nil); err != nil {
		t.Fatalf("not observed: the pass under the older terms: %v", err)
	}
	if rows, err = p.list(); err != nil {
		t.Fatalf("not observed: %v", err)
	}
	for _, w := range workers {
		r, ok := dcRow(rows, w.short)
		w.stillSamePID = ok && r.PID != 0 && r.PID == w.pidBefore
		if rec, err := wake.ReadRecord(p.home, w.sessionID); err == nil {
			w.heldAfterOldTerms = rec.State == wake.StateHeld
		}
	}

	// The pass under the current terms, with the seam's message planted
	// between the last read and the stop.
	if err := liSeedSwitch(p.home, true); err != nil {
		t.Fatalf("not observed: turning the switch on under the current terms: %v", err)
	}
	var seamWorker *liWorker
	for _, w := range workers {
		if w.seam {
			seamWorker = w
		}
	}
	var mu sync.Mutex
	plant := func(short string) {
		mu.Lock()
		defer mu.Unlock()
		if seamWorker == nil || short != seamWorker.short || seamWorker.msgToken != "" || seamWorker.notSetUp != "" {
			return
		}
		// After the last read: a person attaching and typing here is the
		// seam the stop can't close.
		a, err := p.attach(short, filepath.Join(p.scratch, seamWorker.name+".attach.log"))
		if err != nil {
			seamWorker.notSetUp = "no terminal could be attached at the stop: " + err.Error()
			return
		}
		seamWorker.att = a
		msg, token := p.script("Reply with the single word ok and end your turn.")
		seamWorker.msgToken = token
		if seamWorker.att.send(msg+"\r") != nil {
			return
		}
		path := p.transcriptPath(seamWorker.dcWorker, seamWorker.sessionID)
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
			if liTranscriptHas(path, token) {
				seamWorker.plantedSeen = true
				return
			}
		}
	}
	if err := liPass(t, p, workers, 2, plant); err != nil {
		t.Fatalf("not observed: the pass under the current terms: %v", err)
	}
	liAwaitWakeTurns(t, p, workers)

	// The half-typed worker, its terminal still attached: held attached,
	// its process the same, its text on the screen and not sent. Then the
	// terminal goes, and a third pass stops and resumes it.
	if rows, err = p.list(); err != nil {
		t.Fatalf("not observed: %v", err)
	}
	for _, w := range workers {
		if !w.halfType || w.att == nil || w.notSetUp != "" {
			continue
		}
		switch rec, err := wake.ReadRecord(p.home, w.sessionID); {
		case err == nil:
			w.held, w.heldRead = rec, "read"
		case errors.Is(err, fs.ErrNotExist):
			w.heldRead = "none"
		default:
			w.heldRead = "can't be read: " + err.Error()
		}
		r, ok := dcRow(rows, w.short)
		w.heldSamePID = ok && r.PID != 0 && r.PID == w.pidBefore
		w.heldExited = w.att.exited()
		w.heldShows = w.att.shows(0, liHalfTyped)
		w.heldSentAsTurn = liTranscriptHas(p.transcriptPath(w.dcWorker, p.running(w.dcWorker, rows)), liHalfTyped)
		w.att.close()
		w.att = nil
		w.unwatchedBack = liAwaitUnwatched(p, w, 60*time.Second)
	}
	if err := liPass(t, p, workers, 3, nil); err != nil {
		t.Fatalf("not observed: the pass after the terminal closed: %v", err)
	}
	liAwaitWakeTurns(t, p, workers)
	for _, w := range workers {
		if w.seam && w.att != nil {
			w.attachExited = w.att.exited()
		}
	}

	liJudge(t, p, workers)
	for _, w := range workers {
		t.Log(w.line())
	}
	for _, w := range workers {
		for _, f := range w.failures {
			t.Errorf("%s: %s", w.name, f)
		}
	}
}

// liAwaitWakeTurns waits until every worker the wake stopped live has its
// wake turn in its transcript, or liWakeBudget has passed, then lets the
// turns settle.
func liAwaitWakeTurns(t *testing.T, p *dcProbe, workers []*liWorker) {
	deadline := time.Now().Add(liWakeBudget)
	for time.Now().Before(deadline) {
		rows, err := p.list()
		if err != nil {
			t.Fatalf("not observed: %v", err)
		}
		pending := 0
		for _, w := range workers {
			if rec, err := wake.ReadRecord(p.home, w.sessionID); err == nil && rec.StoppedLive {
				s, _ := dcScanTranscript(p.transcriptPath(w.dcWorker, p.running(w.dcWorker, rows)), "", w.waitID)
				if s.wakeTurns == 0 {
					pending++
				}
			}
		}
		if pending == 0 {
			break
		}
		time.Sleep(5 * time.Second)
	}
	time.Sleep(liTurnSettle)
}

// liAwaitUnwatched waits until w's status record reads unwatched true, as
// the wake's check reads it, and says how it last read.
func liAwaitUnwatched(p *dcProbe, w *liWorker, bound time.Duration) string {
	last := "not read"
	for end := time.Now().Add(bound); time.Now().Before(end); time.Sleep(time.Second) {
		rows, err := p.list()
		if err != nil {
			last = "the listing can't be read: " + err.Error()
			continue
		}
		r, ok := dcRow(rows, w.short)
		if !ok || r.PID <= 0 {
			last = "not listed with a pid"
			continue
		}
		if err := sources.ReadUnwatched(statusRecordsDirFor(p.home), r.PID, p.running(w.dcWorker, rows)); err != nil {
			last = err.Error()
			continue
		}
		return "unwatched true"
	}
	return "not unwatched true within " + bound.String() + ": " + last
}

// liSeedSwitch turns the wake switch on under home: under the current terms,
// or under the older ones, which carry no terms field.
func liSeedSwitch(home string, current bool) error {
	by := wake.OnBy{User: dcSeedUser, Attribution: attribution.Attribution{Kind: attribution.Person, Evidence: dcSeedEvidence}}
	if _, err := wake.TurnOn(home, by, nil, time.Now()); err != nil {
		return err
	}
	if current {
		return nil
	}
	path := hostdir.WakeOnPath(home)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	delete(doc, "terms")
	if data, err = json.Marshal(doc); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	if sw, err := wake.ReadSwitch(home); err != nil || sw.StopsIdle() {
		return fmt.Errorf("the older-terms switch reads stops-idle %t (%v)", sw.StopsIdle(), err)
	}
	return nil
}

// liDispatch launches w with niwa dispatch and writes its unmet wait.
func liDispatch(t *testing.T, p *dcProbe, w *liWorker) error {
	var calls []livegate.Call
	prompt := "Reply with the single word ok. Run no tool, and end your turn."
	if w.detached != "" {
		prompt = "Start a detached `" + w.detached + "` with the Bash tool, then end your turn."
		calls = []livegate.Call{{Tool: "Bash", Input: map[string]any{"command": "setsid " + w.detached + " >/dev/null 2>&1 </dev/null &", "description": "Start a detached sleep"}}}
	}
	w.prompt, w.token = p.script(prompt, calls...)
	cmd := p.niwaCmd("dispatch", "--detach", "--json", "--skip-admission", "--name", "li-"+w.name, w.prompt)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("niwa dispatch: %v\n%s", err, stderr.Bytes())
	}
	var doc struct {
		Schema  string `json:"schema"`
		Session struct {
			SessionID    string `json:"session_id"`
			ShortID      string `json:"short_id"`
			InstanceName string `json:"instance_name"`
			InstancePath string `json:"instance_path"`
		} `json:"session"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.Schema != "niwa.dispatch/v1" {
		return fmt.Errorf("niwa dispatch printed no niwa.dispatch/v1 document (%v)", err)
	}
	s := doc.Session
	if s.SessionID == "" || s.ShortID == "" || s.InstancePath == "" {
		return errors.New("the dispatch document names no session, handle or instance")
	}
	w.sessionID, w.short, w.instanceName, w.instancePath = s.SessionID, s.ShortID, s.InstanceName, s.InstancePath
	t.Logf("%s: dispatched as %s in %s", w.name, w.short, w.instanceName)
	return p.writeDoc(w.dcWorker, false)
}

// liAwaitIdle waits until the turn token started has reached the model, its
// calls are answered, and the session reads live idle with nothing in flight
// for turnEndSettle.
func liAwaitIdle(p *dcProbe, w *liWorker, token string) error {
	_, _, err := awaitTurnEnd(context.Background(), func() (turnRead, error) {
		if p.run.StandIn != nil {
			if _, _, first := p.run.StandIn.Results(token); first.IsZero() {
				return turnRead{}, errors.New("its turn hasn't reached the model yet")
			}
		}
		if err := p.scriptAnswered(token); err != nil {
			return turnRead{}, err
		}
		rows, err := p.list()
		if err != nil {
			return turnRead{}, err
		}
		return readTurn(rows, p.jobsDir, p.running(w.dcWorker, rows))
	}, 0, liTurnBudget, 2*time.Second, turnEndSettle)
	return err
}

// liPass runs one wake pass in this process, so stopSessionFunc can be
// wrapped, and keeps what it printed for each worker. before, when set, runs
// right before each stop the pass makes, after the last read.
func liPass(t *testing.T, p *dcProbe, workers []*liWorker, n int, before func(short string)) error {
	// The pass runs with the probe's own environment, which livegate put on
	// this process, and with the niwa built from this checkout first on
	// PATH, so the hooks a resume runs find it.
	t.Setenv("PATH", filepath.Dir(p.niwa)+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The package's tests list no Claude Code sessions unless a test asks
	// for the real listing (claude_vet_test.go's init), and the pass runs
	// in this process, so it asks: without it every worker reads unlisted
	// with its job state present, which retask refuses state-unknown.
	keepList := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = removalpass.RealListClaudeSessions
	defer func() { removalpass.ListClaudeSessionsFunc = keepList }()
	// Likewise the attach check, which the package's tests answer "not
	// attached" (wake_attached_test.go's init): the probe reads the real
	// status records and process table.
	keepAttached := wakeAttachedFunc
	wakeAttachedFunc = wakeAttached
	defer func() { wakeAttachedFunc = keepAttached }()
	// Each refusal's own text goes to the log: the pass's lines carry only
	// its word.
	keepCore := wakeRetaskCore
	wakeRetaskCore = func(ctx context.Context, v workerView, c retaskCaller) (retaskResult, error) {
		res, err := keepCore(ctx, v, c)
		switch {
		case errors.Is(err, errWakeSlotNotYet):
			// Not a refusal: the pass waits for the earlier wake's slot
			// and runs the core again, before anything was stopped.
			t.Logf("pass %d: %s: retask's core: waits for an earlier wake's send slot, then runs again", n, v.SessionID)
		case err != nil:
			t.Logf("pass %d: %s: retask's core: %s: %v", n, v.SessionID, res.State, err)
		}
		return res, err
	}
	defer func() { wakeRetaskCore = keepCore }()
	if before != nil {
		real := stopSessionFunc
		stopSessionFunc = func(ctx context.Context, short string) error {
			before(short)
			return real(ctx, short)
		}
		defer func() { stopSessionFunc = real }()
	}
	var out bytes.Buffer
	err := runWakePass(context.Background(), p.home, &out)
	t.Logf("pass %d: %v", n, err)
	for _, w := range workers {
		for _, l := range strings.Split(out.String(), "\n") {
			if rest, ok := strings.CutPrefix(l, w.sessionID+": "); ok {
				if w.passes == nil {
					w.passes = map[int][]string{}
				}
				w.passes[n] = append(w.passes[n], rest)
			}
		}
	}
	return err
}

// liTranscriptHas reports whether a main-chain user line of the transcript at
// path holds text. It returns only the answer.
func liTranscriptHas(path, text string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(text)) {
			continue
		}
		var l struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
		}
		if json.Unmarshal(line, &l) == nil && l.Type == "user" && !l.IsSidechain {
			return true
		}
	}
	return false
}

// liJudge reads each worker's end state and checks it against what the wake
// must do.
func liJudge(t *testing.T, p *dcProbe, workers []*liWorker) {
	rows, err := p.list()
	if err != nil {
		t.Fatalf("not observed: %v", err)
	}
	for _, w := range workers {
		running := p.running(w.dcWorker, rows)
		path := p.transcriptPath(w.dcWorker, running)
		s, err := dcScanTranscript(path, "", w.waitID)
		if err != nil {
			t.Fatalf("not observed: %s: its transcript can't be read: %v", w.name, err)
		}
		w.wakeTurns = s.wakeTurns
		switch rec, err := wake.ReadRecord(p.home, w.sessionID); {
		case err == nil:
			w.rec, w.recRead = rec, "read"
		case errors.Is(err, fs.ErrNotExist):
			w.recRead = "none"
		default:
			w.recRead = "can't be read: " + err.Error()
		}
		if w.detached != "" {
			w.detachedAfter = pgrepAnswer(w.detached)
		}
		if w.msgToken != "" && w.seam {
			w.plantedKept = liTranscriptHas(path, w.msgToken)
			if p.run.StandIn != nil {
				_, _, first := p.run.StandIn.Results(w.msgToken)
				w.plantedAnswered = !first.IsZero()
			}
		}
		if w.halfType {
			w.sentAsTurn = liTranscriptHas(path, liHalfTyped)
		}

		if w.notSetUp != "" {
			continue
		}
		// Under the older terms nothing is stopped.
		if !w.quiet && !w.heldAfterOldTerms {
			w.fail("after the pass under the older terms its wake record isn't held")
		}
		if !w.stillSamePID {
			w.fail("the pass under the older terms changed or ended its process")
		}
		switch {
		case w.quiet:
			if w.humanTurns == 0 {
				w.notSetUp = "the typed message isn't labelled a person's turn in the transcript"
				continue
			}
			if w.rec.State != wake.StateHeld || w.rec.Reason != wakeReasonQuietPeriod {
				w.fail("its wake record reads %q (%s), want held (%s)", w.rec.State, w.rec.Reason, wakeReasonQuietPeriod)
			}
			if w.wakeTurns != 0 || w.rec.StoppedLive {
				w.fail("it was stopped or woken inside the quiet period")
			}
		case w.seam:
			// A message landing between the last read and the stop: the
			// stop can't split them, so the session is resumed, the
			// message stays in the transcript, and the record says the
			// stop cut a turn short. Whether the stand-in answered the
			// message is reported, not judged.
			if w.msgToken == "" {
				w.notSetUp = "the message wasn't planted at the stop"
				continue
			}
			if w.rec.State != wake.StateDelivered || !w.rec.StoppedLive {
				w.fail("its wake record reads %q (%s, stopped live %t), want delivered after a live stop", w.rec.State, w.rec.Reason, w.rec.StoppedLive)
			}
			if !w.plantedKept {
				w.fail("the message planted at the stop isn't in the transcript")
			}
			if !w.rec.CutShort {
				w.fail("its record doesn't say the stop cut a turn short, with a message planted at the stop")
			}
		case w.halfType:
			// With its terminal attached, the pass under the current terms
			// holds it attached and touches nothing: the same process, the
			// typed text still on the screen, nothing sent, the terminal
			// still open. Once the terminal is gone, the next pass stops and
			// resumes it. Whether the text, typed into a terminal that then
			// closed, was sent is reported, not judged.
			if !w.shownBeforeStop {
				w.notSetUp = "the typed text never showed on the attached screen"
				continue
			}
			// The hold must come from the attach process found, not from a
			// status record niwa couldn't read as unwatched.
			if w.held.State != wake.StateHeld || w.held.Reason != wakeReasonAttached {
				w.fail("with a terminal attached its wake record reads %q (%s, attach_read %q), want held (%s) on the attach process, not %s", w.held.State, w.held.Reason, w.held.AttachRead, wakeReasonAttached, wakeReasonAttachUnknown)
			}
			if w.held.StoppedLive || !w.heldSamePID {
				w.fail("it was stopped with a terminal attached (stopped live %t, same process %t)", w.held.StoppedLive, w.heldSamePID)
			}
			if w.heldExited || !w.heldShows || w.heldSentAsTurn {
				w.fail("with a terminal attached: terminal exited %t, typed text on screen %t, sent as a turn %t; want open, on screen, not sent", w.heldExited, w.heldShows, w.heldSentAsTurn)
			}
			if w.unwatchedBack != "unwatched true" {
				w.notSetUp = "after the terminal closed, the status record read " + w.unwatchedBack
				continue
			}
			if w.rec.State != wake.StateDelivered || !w.rec.StoppedLive {
				w.fail("after the terminal closed its wake record reads %q (%s, stopped live %t), want delivered after a live stop", w.rec.State, w.rec.Reason, w.rec.StoppedLive)
			}
			if w.wakeTurns != 1 {
				w.fail("%d wake turns arrived, want exactly 1", w.wakeTurns)
			}
		default:
			if w.detachFirst && w.unwatchedBack != "unwatched true" {
				w.notSetUp = "after the terminal closed, the status record read " + w.unwatchedBack
				continue
			}
			// The dispatch prompt alone isn't a person's turn, so the
			// idle worker isn't held by the quiet period.
			if w.rec.State != wake.StateDelivered || !w.rec.StoppedLive {
				w.fail("its wake record reads %q (%s, stopped live %t), want delivered after a live stop", w.rec.State, w.rec.Reason, w.rec.StoppedLive)
			}
			if w.wakeTurns != 1 {
				w.fail("%d wake turns arrived, want exactly 1", w.wakeTurns)
			}
			if w.rec.CutShort {
				w.fail("its record says the stop cut a turn short, with nothing typed")
			}
			if w.detached != "" && w.detachedAfter != "alive" {
				w.fail("its detached process reads %s after the stop", w.detachedAfter)
			}
		}
	}
}

// line is the worker's result, with no transcript text.
func (w *liWorker) line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: ", w.name)
	if w.notSetUp != "" {
		fmt.Fprintf(&b, "not set up: %s; ", w.notSetUp)
	}
	if len(w.failures) > 0 {
		b.WriteString("FAILED; ")
	}
	fmt.Fprintf(&b, "person-labelled turns at the settle %d; older terms: held %t, same process %t; ", w.humanTurns, w.heldAfterOldTerms, w.stillSamePID)
	fmt.Fprintf(&b, "wake record %s: state %q, reason %q, stopped live %t, cut short %t; wake turns %d",
		w.recRead, w.rec.State, w.rec.Reason, w.rec.StoppedLive, w.rec.CutShort, w.wakeTurns)
	if w.detached != "" {
		fmt.Fprintf(&b, "; detached process after the stop: %s", w.detachedAfter)
	}
	if w.halfType {
		fmt.Fprintf(&b, "; half-typed text on screen before the pass %t; with the terminal attached: wake record %s, state %q, reason %q, stopped live %t, same process %t, text on screen %t, sent as a turn %t, terminal exited %t; after it closed: status record %s, text sent as a turn %t",
			w.shownBeforeStop, w.heldRead, w.held.State, w.held.Reason, w.held.StoppedLive, w.heldSamePID, w.heldShows, w.heldSentAsTurn, w.heldExited, w.unwatchedBack, w.sentAsTurn)
	}
	if w.detachFirst {
		fmt.Fprintf(&b, "; terminal attached and closed before the passes: status record %s", w.unwatchedBack)
	}
	if w.seam {
		fmt.Fprintf(&b, "; terminal attached and message planted at the stop seam (between the last read and the stop): reached the transcript before the stop %t, in the transcript after the resume %t, its turn reached the model %t, terminal exited %t",
			w.plantedSeen, w.plantedKept, w.plantedAnswered, w.attachExited)
	}
	for n := 1; n <= 3; n++ {
		fmt.Fprintf(&b, "; pass %d: %s", n, strings.Join(w.passes[n], " | "))
	}
	return b.String()
}
