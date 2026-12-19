//go:build live

package cli

// lifetime_live_test.go is the process-lifetime probe: how long Claude Code
// keeps an idle background session's process up after its turn ends, which
// Claude Code doesn't document and the wake pass's running hold and its
// six-minute overdue alert rest on. It is built only with the `live` tag, so
// `go test ./...` and hosted CI leave it out, and it lives in package cli so
// it classifies each read with retask's own classify, the function the wake
// acts on.
//
// It starts real `claude --bg` sessions and stops and removes them after, so
// it runs only in a throwaway machine: it refuses, starting nothing, unless
// NIWA_LIVE_DISPOSABLE=1 is set. Run it inside the probes' VM:
//
//	NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m \
//	  -run TestBackgroundProcessLifetime -v ./internal/cli/
//
// The sessions run in a livegate temp root with a scripted stand-in for the
// model (liveprobe_live_test.go). What's timed is Claude Code's own process,
// but with no login and no network. If either changes how long Claude Code
// keeps an idle process, this probe doesn't see it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

const (
	// lifetimeTurnPoll is how often a job is read until its first turn ends,
	// and lifetimeTurnBudget how long that turn may take.
	lifetimeTurnPoll   = 2 * time.Second
	lifetimeTurnBudget = 5 * time.Minute
	// lifetimeEvery is how often a job is read after its turn, for at most
	// lifetimeWindow.
	lifetimeEvery  = 10 * time.Second
	lifetimeWindow = 20 * time.Minute
	// lifetimeTestBudget is the least go test -timeout the probe starts
	// under: the window, the turns and the clean-up.
	lifetimeTestBudget = 30 * time.Minute
)

// lifetimeJobs are the three background jobs: each prompt does one thing and
// ends the turn, and calls are the same thing for the model stand-in.
var lifetimeJobs = []struct {
	name, prompt string
	calls        []livegate.Call
}{
	{"idle", "Reply with the single word ok. Run no tool, and end your turn.", nil},
	{"shell", "Use the Bash tool with run_in_background set to true to run the command `sleep 1800`. Don't wait for it. As soon as it has started, reply with the single word ok and end your turn.",
		[]livegate.Call{{Tool: "Bash", Input: map[string]any{
			"command": "sleep 1800", "description": "Sleep in the background", "run_in_background": true}}}},
	{"monitor", "Use the Monitor tool to watch the command `sleep 1800`, with the longest timeout the tool takes so the monitor isn't stopped before the command ends. Don't wait for it. As soon as it has started, reply with the single word ok and end your turn.",
		[]livegate.Call{{Tool: "Monitor", Input: map[string]any{
			"command": "sleep 1800", "description": "Watch a sleep", "timeout_ms": 1800000}}}},
}

// lifetimeSettings lets the two tool calls run without a prompt, so each turn
// ends on its own.
const lifetimeSettings = `{"permissions":{"allow":["Bash(sleep 1800)","Bash(sleep:*)","Monitor"]}}`

// lifetimeRead is one read of a job: the listing row's pid and status, the
// job state's lifecycle fields, and the class the wake would give it.
type lifetimeRead struct {
	At       time.Duration // since the turn ended
	Listed   bool
	PID      int
	Status   string
	JobState string // jobstate.State.State, or "missing"
	Tempo    string
	Class    string
}

// ended reports whether the read shows no live process: the session isn't
// listed, or its row carries neither a pid nor a status.
func (r lifetimeRead) ended() bool {
	return !r.Listed || (r.PID == 0 && r.Status == "")
}

type lifetimeJob struct {
	name, prompt   string
	token          string // finds its script with the model stand-in
	dir            string
	short, session string
	reads          []lifetimeRead
	endedAt        time.Duration // -1 while up
	err            error
}

type lifetimeProbe struct {
	*liveProbe
	root string // the jobs' scratch directories
}

func TestBackgroundProcessLifetime(t *testing.T) {
	p := &lifetimeProbe{liveProbe: startLiveProbe(t, lifetimeTestBudget, "")}
	p.root = filepath.Join(p.run.Root.Path, "lifetime")
	if err := os.Mkdir(p.root, 0o700); err != nil {
		t.Fatalf("creating the scratch directory: %v", err)
	}

	jobs := make([]*lifetimeJob, len(lifetimeJobs))
	for i, j := range lifetimeJobs {
		prompt, token := p.script(j.prompt, j.calls...)
		jobs[i] = &lifetimeJob{name: j.name, prompt: prompt, token: token, endedAt: -1}
	}
	// livegate's teardown runs after this one, and alone on an interrupt.
	t.Cleanup(func() { p.cleanup(t, jobs) })

	for _, j := range jobs {
		if err := p.start(j); err != nil {
			t.Fatalf("%s: the job didn't start: %v", j.name, err)
		}
	}
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func(j *lifetimeJob) {
			defer wg.Done()
			j.err = p.follow(j)
		}(j)
	}
	wg.Wait()

	for _, j := range jobs {
		t.Log(j.line())
	}
	for _, j := range jobs {
		if j.err != nil {
			t.Errorf("%s: couldn't observe the job: %v", j.name, j.err)
		}
	}
}

// start launches j in its own scratch directory, which it marks trusted in
// the run's own Claude Code configuration, since claude --bg refuses an
// untrusted one, and waits for the listing to name it.
func (p *lifetimeProbe) start(j *lifetimeJob) error {
	j.dir = filepath.Join(p.root, j.name)
	if err := os.Mkdir(j.dir, 0o700); err != nil {
		return err
	}
	if o := claudetrust.Ensure(claudetrust.EnvFor(p.home), j.dir, nil, claudetrust.SourceReview); !o.Trusted {
		return fmt.Errorf("its directory couldn't be marked trusted: %s", o.Warning)
	}
	cmd := p.claudeCmd("--bg", "--settings", lifetimeSettings, "--", j.prompt)
	cmd.Dir = j.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("claude --bg: %v\n%s", err, out)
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

func sameDir(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// follow waits for j's turn to end, then reads it every lifetimeEvery until
// its process has read ended twice running or the window is over.
func (p *lifetimeProbe) follow(j *lifetimeJob) error {
	turnDeadline := time.Now().Add(lifetimeTurnBudget)
	var turnEnd time.Time
	for {
		r, err := p.read(j, 0)
		if err != nil {
			return err
		}
		if r.Class != "busy" {
			if r.Class == "live waiting" {
				return errors.New("its turn ended waiting on a person, so its prompt didn't run as given")
			}
			turnEnd = time.Now()
			// A job whose tool call didn't go through has nothing running,
			// so its time would be read for the wrong thing.
			if err := p.scriptAnswered(j.token); err != nil {
				return fmt.Errorf("its turn ended without doing its one action: %v", err)
			}
			j.reads = append(j.reads, r)
			break
		}
		if time.Now().After(turnDeadline) {
			return fmt.Errorf("its first turn didn't end within %s", lifetimeTurnBudget)
		}
		time.Sleep(lifetimeTurnPoll)
	}
	for {
		at := time.Since(turnEnd)
		if at >= lifetimeWindow {
			return nil
		}
		time.Sleep(lifetimeEvery)
		r, err := p.read(j, time.Since(turnEnd).Round(time.Second))
		if err != nil {
			return err
		}
		prev := j.reads[len(j.reads)-1]
		j.reads = append(j.reads, r)
		if r.ended() && prev.ended() {
			j.endedAt = prev.At
			return nil
		}
	}
}

// read takes one listing and one job state read of j and classifies them.
func (p *lifetimeProbe) read(j *lifetimeJob, at time.Duration) (lifetimeRead, error) {
	rows, err := p.list()
	if err != nil {
		return lifetimeRead{}, err
	}
	r := lifetimeRead{At: at, JobState: "missing"}
	if row, ok := findSessionRow(rows, j.session); ok {
		r.Listed, r.PID, r.Status = true, row.PID, row.Status
	}
	js, jsErr := readJobStateChecked(p.jobsDir, j.session)
	switch {
	case jsErr == nil:
		r.JobState, r.Tempo = js.State, js.Tempo
	case !errors.Is(jsErr, fs.ErrNotExist):
		return lifetimeRead{}, fmt.Errorf("its job state can't be decoded: %v", jsErr)
	}
	r.Class = p.classify(j, rows)
	return r, nil
}

// classify is the class the wake would give j: retask's classify, run as the
// wake's caller on this listing.
func (p *lifetimeProbe) classify(j *lifetimeJob, rows []claudeSessionRow) string {
	run := &retaskRun{
		ctx:     context.Background(),
		v:       workerView{SessionID: j.session, ShortID: j.short, InstancePath: j.dir, Root: p.root},
		c:       retaskCaller{Kind: retaskCallerWake},
		target:  j.short,
		jobsDir: p.jobsDir,
	}
	snap, res, err := run.classify(rows)
	if err == nil {
		return snap.State.String()
	}
	switch res.State {
	case retaskBusy:
		return "busy"
	case retaskJobEntryGone:
		return "gone"
	}
	return "refused " + res.State
}

// line is the job's result: whether its process ended and when, and the
// classes read in order with the first time each was read.
func (j *lifetimeJob) line() string {
	outcome := fmt.Sprintf("still up at %s", lifetimeWindow.Round(time.Minute))
	if j.endedAt >= 0 {
		outcome = fmt.Sprintf("process ended %ds after the turn", int(j.endedAt.Seconds()))
	}
	if j.err != nil {
		outcome = "not observed to the end"
	}
	var classes []string
	last := ""
	for _, r := range j.reads {
		if r.Class != last {
			classes = append(classes, fmt.Sprintf("%s at %ds", r.Class, int(r.At.Seconds())))
			last = r.Class
		}
	}
	if len(classes) == 0 {
		classes = []string{"none read"}
	}
	b, _ := json.Marshal(j.reads)
	return fmt.Sprintf("%s: %s; classes: %s; reads: %s", j.name, outcome, strings.Join(classes, ", "), b)
}

// cleanup stops and removes every job the probe started, and says when the
// listing still names one. livegate removes the scratch directories.
func (p *lifetimeProbe) cleanup(t *testing.T, jobs []*lifetimeJob) {
	for _, j := range jobs {
		if j.short == "" {
			continue
		}
		if out, err := p.claudeCmd("stop", j.short).CombinedOutput(); err != nil {
			t.Logf("%s: claude stop %s reported %v (tolerated)\n%s", j.name, j.short, err, out)
		}
		if out, err := p.claudeCmd("rm", j.short).CombinedOutput(); err != nil {
			t.Logf("%s: claude rm %s reported %v\n%s", j.name, j.short, err, out)
		}
	}
	if rows, err := p.list(); err == nil {
		for _, j := range jobs {
			if _, ok := findSessionRow(rows, j.session); ok && j.session != "" {
				t.Errorf("%s: Claude Code still lists session %s after claude rm", j.name, j.short)
			}
		}
	} else {
		t.Logf("the listing after clean-up couldn't be read: %v", err)
	}
}
