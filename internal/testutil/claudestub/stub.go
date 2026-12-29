// Package claudestub is the copy-rule stub of Claude Code that niwa's retask
// and resume tests put first on PATH as `claude`: a POSIX shell script,
// embedded here so the unit tests in internal/cli and the functional suite run
// the same one.
//
// It models Claude Code like this, and no further:
//
//   - `--version` prints "<FAKE_CLAUDE_VERSION> (Claude Code)", 2.1.314 by
//     default.
//   - `agents --json --all` lists one row per job entry, with id, sessionId
//     and cwd, and pid and status while the session's process is alive, and
//     waitingFor while it stands on a dialog (SetWaitingOn) until a stop or
//     a wake in place. The
//     pid is one no system assigns, so nothing runs behind it, unless the
//     session has a real worker process (PROCESS below).
//   - `stop <short>` stops the session but keeps its pid and status in the
//     next FAKE_CLAUDE_SETTLE_LISTINGS listings (2 by default) before
//     dropping them. A job whose turn had ended ("done") keeps its job state.
//     One stopped mid-turn, with a live process, has its state written as
//     "stopped" (tempo idle), unless STOP_KEEPS_STATE is 1; the cwd and saved
//     options stay as they were.
//     A real worker process ends LINGER seconds after the stop (at once when
//     unset), after the listing and the job state have settled, the way
//     Claude Code's worker outlives a stop while it writes its exit hand-off.
//   - `--bg --resume <id> [args]` starts a copy under a newly minted id (a new
//     job entry rooted at the same cwd, with its own transcript) when the args
//     hold anything other than "--" and one prompt element, when the
//     session's row still shows a pid or a status, when its real worker
//     process still runs (Claude Code's daemon counts the session as running
//     until it exits), or when the build is older than 2.1.314. A copy saves
//     only the flags on its command line plus
//     --model, whose value is the wake's ANTHROPIC_MODEL, else "host-default",
//     the way Claude Code gives a copy the model from the environment. The
//     wake's ANTHROPIC_MODEL, empty when unset, is kept for LastWakeModel.
//     Otherwise it continues the same id: it appends the prompt
//     as one line to that session's transcript and leaves the session live
//     and idle (pid, status idle, job state done/idle, or working/idle for an
//     armed worker). This copy rule is niwa's test model of the behavior
//     Claude Code documents, not a claim about Claude Code beyond it. A resume
//     of a session with no job entry starts one under the same id.
//   - `--bg [flags] -- <prompt>` (a dispatch) mints a session rooted at the
//     working directory, live and idle, with the flags saved as its
//     respawnFlags and the prompt as the first transcript line.
//   - `rm <short>` deletes the job entry; it refuses a session whose row
//     still shows a process.
//
// Every invocation is logged to FAKE_CLAUDE_LOG first, as a "\x01CALL"
// element and then each argument, each terminated by a NUL byte.
//
// Knobs, read on every invocation from the file <state>/knob-<NAME> when there
// is one, else from FAKE_CLAUDE_<NAME>: VERSION, SETTLE_LISTINGS, ALWAYS_COPY
// (1 copies every wake), COPY_SHORT ("same" lists a copy under the short id of
// the session it was made from, in place of that session: niwa#728),
// STOP_KEEPS_STATE (1 leaves the job state alone on a
// stop), STOP_FAIL and RM_FAIL (1 makes the verb exit 1),
// WAKE_OTHER_ID (a count: a session a wake continues in place is listed under
// the session id TemporaryID gives for that many listings, then under its own
// again; Claude Code was seen to do so briefly on 2.1.358, niwa#1929),
// WAKE ("dead" leaves the woken row with no pid and no status, "vanish" drops
// it from the listing, "untrusted" refuses to start the session in a directory
// Claude Code doesn't trust and exits 1), WAKE_RESPAWN (a JSON array of strings that replaces
// the session's saved options when a wake continues it in place, the way
// Claude Code writes the model a session resolved at startup into its own
// respawnFlags), WAKE_NOTE (the options a wake that continues a session in
// place says it kept, in the note Claude Code prints then: "note: woke session
// <short id> with its saved options (...)"; unset prints none), ARMED (1 makes a new session an armed keep-alive worker:
// state working, one session_cron task in flight), PROCESS ("real" gives each
// new session, and each session a wake continues in place, a real worker
// process whose pid the listing shows; it runs for at most a minute) and
// LINGER (the seconds a real worker process outlives its stop). A file
// no-process-records there stands for a Claude Code that keeps none.
//
// Beside it the stub installs `koto` (koto.sh), which answers the open-question
// read niwa retask makes before a wake: `session list` names an anchor,
// anchor-<id>, for each of the stub's sessions, and `decisions open` reports
// no open question. So no test that puts the stub first on PATH reads the
// host's koto.
package claudestub

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

//go:embed claude.sh
var script []byte

//go:embed koto.sh
var kotoScript []byte

// Script returns the stub's text.
func Script() []byte { return bytes.Clone(script) }

// Stub is one installed stub.
type Stub struct {
	// BinDir holds the `claude` and `koto` scripts; put it first on PATH.
	BinDir string
	// State is FAKE_CLAUDE_STATE, where the stub keeps its sessions and knobs.
	State string
	// Log is FAKE_CLAUDE_LOG.
	Log string
	// Home is the HOME the stub's job entries and transcripts are under.
	Home string

	mu sync.Mutex
	// exited holds, by short id, a channel closed once the worker process
	// AddSession started for that session has exited.
	exited map[string]chan struct{}
}

// New writes the stub under dir for a home directory.
func New(dir, home string) (*Stub, error) {
	s := &Stub{
		BinDir: filepath.Join(dir, "bin"),
		State:  filepath.Join(dir, "state"),
		Log:    filepath.Join(dir, "claude.log"),
		Home:   home,
	}
	for _, d := range []string{s.BinDir, filepath.Join(s.State, "sessions")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(s.BinDir, "claude"), script, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.BinDir, "koto"), kotoScript, 0o755); err != nil {
		return nil, err
	}
	return s, nil
}

// Env returns the environment entries the stub needs.
func (s *Stub) Env() []string {
	return []string{"FAKE_CLAUDE_STATE=" + s.State, "FAKE_CLAUDE_LOG=" + s.Log}
}

// SetKnob sets a knob for every later invocation.
func (s *Stub) SetKnob(name, value string) error {
	return os.WriteFile(filepath.Join(s.State, "knob-"+name), []byte(value), 0o644)
}

// ClearKnob removes a knob set with SetKnob.
func (s *Stub) ClearKnob(name string) error {
	err := os.Remove(filepath.Join(s.State, "knob-"+name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Session is a job entry to start the stub with.
type Session struct {
	Short     string
	SessionID string
	// StartedAs is the id the job started under, for a job Claude Code
	// resumed under SessionID: the row lists SessionID, while the job state's
	// sessionId reads StartedAs and its resumeSessionId SessionID. Empty is a
	// job that runs under the id it started under.
	StartedAs string
	Cwd       string
	// Alive gives the row a pid and Status while true.
	Alive  bool
	Status string
	// State and Tempo are the job state's fields; empty reads done and idle.
	State string
	Tempo string
	// InFlight lists the kinds of the job's in-flight tasks.
	InFlight []string
	// Tasks is inFlight.tasks when it is more than len(InFlight). Claude Code
	// names each kind once however many tasks of it are in flight, so a worker
	// with three self-wakes armed reads tasks 3 and kinds ["session_cron"].
	Tasks int
	// NothingInFlight writes an inFlight that says so, tasks 0 and queued 0,
	// as Claude Code does. InFlight empty without it writes no inFlight at all.
	NothingInFlight bool
	// Respawn is the job's saved options (respawnFlags).
	Respawn []string
	// Process gives the session a real worker process, as the PROCESS knob
	// does for sessions the stub starts. It applies when the session is
	// added; SetAlive(true) later starts none.
	Process bool
}

// taskCount is the inFlight.tasks the job state reads.
func (sess Session) taskCount() int {
	return max(sess.Tasks, len(sess.InFlight))
}

// AddSession starts the stub with a session and writes its job state.
func (s *Stub) AddSession(sess Session) error {
	d := filepath.Join(s.State, "sessions", sess.Short)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if sess.State == "" {
		sess.State = "done"
	}
	if sess.Tempo == "" {
		sess.Tempo = "idle"
	}
	respawn, err := json.Marshal(sess.Respawn)
	if err != nil {
		return err
	}
	if sess.Respawn == nil {
		respawn = []byte("[]")
	}
	extra := ""
	if sess.NothingInFlight {
		extra = `"inFlight":{"tasks":0,"queued":0,"kinds":[]}`
	}
	if len(sess.InFlight) > 0 {
		kinds, _ := json.Marshal(sess.InFlight)
		extra = fmt.Sprintf(`"inFlight":{"tasks":%d,"kinds":%s}`, sess.taskCount(), kinds)
	}
	alive := "0"
	if sess.Alive {
		alive = "1"
	}
	files := map[string]string{
		"sid":     sess.SessionID,
		"cwd":     sess.Cwd,
		"alive":   alive,
		"pid":     "2000004242",
		"status":  sess.Status,
		"settle":  "0",
		"state":   sess.State,
		"tempo":   sess.Tempo,
		"respawn": string(respawn),
		"extra":   extra,
	}
	if sess.StartedAs != "" {
		files["job_sid"] = sess.StartedAs
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o644); err != nil {
			return err
		}
	}
	if sess.Process {
		done, err := startProcess(d)
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.exited == nil {
			s.exited = map[string]chan struct{}{}
		}
		s.exited[sess.Short] = done
		s.mu.Unlock()
	}
	jobSID := sess.SessionID
	if sess.StartedAs != "" {
		jobSID = sess.StartedAs
	}
	doc := map[string]any{
		"sessionId":    jobSID,
		"template":     "bg",
		"cwd":          sess.Cwd,
		"state":        sess.State,
		"tempo":        sess.Tempo,
		"respawnFlags": json.RawMessage(respawn),
	}
	if sess.StartedAs != "" {
		doc["resumeSessionId"] = sess.SessionID
	}
	if sess.NothingInFlight {
		doc["inFlight"] = map[string]any{"tasks": 0, "queued": 0, "kinds": []string{}}
	}
	if len(sess.InFlight) > 0 {
		doc["inFlight"] = map[string]any{"tasks": sess.taskCount(), "kinds": sess.InFlight}
	}
	return s.WriteJobState(sess.Short, doc)
}

// WriteJobState replaces a job entry's state.json with doc.
func (s *Stub) WriteJobState(short string, doc map[string]any) error {
	// The stub's fixture home is the whole of its Claude Code state, and the
	// tests that use it run with CLAUDE_CONFIG_DIR unset, so the jobs sit at
	// the default spot under that home.
	dir := filepath.Join(s.Home, ".claude", "jobs", short)
	// Claude Code keeps its process records in a sessions folder beside its jobs.
	for _, d := range []string{dir, filepath.Join(s.Home, ".claude", "sessions")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "state.json"), append(data, '\n'), 0o600)
}

// SetAlive gives a session's row a process (pid and status) or takes it away,
// as a worker starting or stopping on its own would. Taking it away also ends
// a real worker process at once, without LINGER.
func (s *Stub) SetAlive(short string, alive bool, status string) error {
	d := filepath.Join(s.State, "sessions", short)
	v := "0"
	if alive {
		v = "1"
	}
	if err := os.WriteFile(filepath.Join(d, "alive"), []byte(v), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d, "settle"), []byte("0"), 0o644); err != nil {
		return err
	}
	if !alive {
		if err := os.Remove(filepath.Join(d, "hold")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.WriteFile(filepath.Join(d, "status"), []byte(status), 0o644)
}

// SetWaitingOn makes a live session stand on a dialog: its row reads status
// waiting with waitingFor, and its job state working and blocked, the way
// Claude Code lists a worker waiting on a permission prompt. A stop or a wake
// in place clears waitingFor.
func (s *Stub) SetWaitingOn(short, waitingFor string) error {
	d := filepath.Join(s.State, "sessions", short)
	for name, body := range map[string]string{
		"alive": "1", "settle": "0", "status": "waiting", "waiting_for": waitingFor,
		"state": "working", "tempo": "blocked",
	} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o644); err != nil {
			return err
		}
	}
	return s.setJobFields(short, map[string]any{"state": "working", "tempo": "blocked"})
}

// setJobFields sets fields of a job entry's state.json and keeps the others.
func (s *Stub) setJobFields(short string, fields map[string]any) error {
	// Under the fixture home, as in WriteJobState.
	path := filepath.Join(s.Home, ".claude", "jobs", short, "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	maps.Copy(doc, fields)
	return s.WriteJobState(short, doc)
}

// SetHelpersLeft leaves a session whose turn ended and whose process is gone
// with a job state that still counts tasks helpers in flight, as Claude Code
// was seen to leave one (niwa#1993). A wake in place writes the job state anew,
// without them.
func (s *Stub) SetHelpersLeft(short string, tasks int) error {
	if err := s.SetAlive(short, false, ""); err != nil {
		return err
	}
	return s.setJobFields(short, map[string]any{
		"state": "done", "tempo": "idle",
		"inFlight": map[string]any{"tasks": tasks, "queued": 0, "kinds": []string{"in_process_teammate"}},
	})
}

// SetFailed leaves a session as a crash of its host does: no process, and a
// job state that reads failed over whatever the worker was doing.
func (s *Stub) SetFailed(short string) error {
	if err := s.SetAlive(short, false, ""); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(s.State, "sessions", short, "state"), []byte("failed"), 0o644); err != nil {
		return err
	}
	return s.setJobFields(short, map[string]any{"state": "failed"})
}

// holdLoop is the real worker process: it runs while the file named by its
// first argument exists, for at most a minute (1200 polls of 50 ms).
// claude.sh's start_proc runs the same loop; keep the two in step.
const holdLoop = `i=0; while [ -e "$1" ] && [ "$i" -lt 1200 ]; do sleep 0.05; i=$((i + 1)); done`

// startProcess gives the session in d a real worker process and records its
// pid, as claude.sh's start_proc does. The channel it returns is closed once
// the process has exited and been reaped.
func startProcess(d string) (chan struct{}, error) {
	hold := filepath.Join(d, "hold")
	for _, name := range []string{hold, filepath.Join(d, "real")} {
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command("sh", "-c", holdLoop, "sh", hold)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// Wait reaps it once it exits, so it doesn't linger as a zombie that a
	// liveness check would still find.
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	pid := []byte(strconv.Itoa(cmd.Process.Pid))
	// The hold file names its process, as start_proc's does.
	if err := os.WriteFile(hold, pid, 0o644); err != nil {
		return nil, err
	}
	return done, os.WriteFile(filepath.Join(d, "pid"), pid, 0o644)
}

// WaitProcessExit blocks until the worker process AddSession started for the
// session short has exited and been reaped, which holdLoop bounds at a
// minute. It is the stub's own signal that a stopped worker is gone: a stop
// only asks the process to end, and it may still be running when the stop
// returns (LINGER). A process a wake started from claude.sh isn't tracked.
func (s *Stub) WaitProcessExit(short string) error {
	s.mu.Lock()
	done := s.exited[short]
	s.mu.Unlock()
	if done == nil {
		return fmt.Errorf("stub claude: session %s has no worker process AddSession started", short)
	}
	<-done
	return nil
}

// Calls returns every logged invocation's argv, in order.
func (s *Stub) Calls() ([][]string, error) {
	return ReadLog(s.Log)
}

// ReadLog parses a stub log.
func ReadLog(path string) ([][]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var calls [][]string
	// Every element ends in a NUL, so the split's last piece is the empty
	// tail after the final one, not an argument of the last call.
	elems := strings.Split(string(data), "\x00")
	if n := len(elems); n > 0 && elems[n-1] == "" {
		elems = elems[:n-1]
	}
	for _, el := range elems {
		if el == "\x01CALL" {
			calls = append(calls, []string{})
			continue
		}
		if len(calls) == 0 {
			continue
		}
		calls[len(calls)-1] = append(calls[len(calls)-1], el)
	}
	return calls, nil
}

// JobEntries returns the short ids of the stub's job entries.
func (s *Stub) JobEntries() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.State, "sessions"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// SessionID returns the full id of the stub's session short.
func (s *Stub) SessionID(short string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.State, "sessions", short, "sid"))
	return string(data), err
}

// Pid is the process id short's row lists.
func (s *Stub) Pid(short string) (int, error) {
	data, err := os.ReadFile(filepath.Join(s.State, "sessions", short, "pid"))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}

// TemporaryID is the session id WAKE_OTHER_ID lists the session short under
// (list in claude.sh builds the same one).
func TemporaryID(short string) string {
	return "0ddba11e-0000-4000-8000-0000" + short
}

// Cwd returns the working directory of the stub's session short.
func (s *Stub) Cwd(short string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.State, "sessions", short, "cwd"))
	return string(data), err
}

// SetCwd changes the working directory the session short is listed in and its
// job state names, for a test of what niwa does when those differ from the
// directory its transcript belongs to.
func (s *Stub) SetCwd(short, cwd string) error {
	if err := os.WriteFile(filepath.Join(s.State, "sessions", short, "cwd"), []byte(cwd), 0o644); err != nil {
		return err
	}
	// Under the fixture home, as in WriteJobState.
	data, err := os.ReadFile(filepath.Join(s.Home, ".claude", "jobs", short, "state.json"))
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	doc["cwd"] = cwd
	return s.WriteJobState(short, doc)
}

// LastWakeDir returns the working directory the last wake ran in.
func (s *Stub) LastWakeDir() (string, error) {
	data, err := os.ReadFile(filepath.Join(s.State, "last-wake-cwd"))
	return string(data), err
}

// LaunchWakeVars returns, for each launch and wake in order, the
// KOTO_WAKE_WATCHER and KOTO_WAKE_WATCHER_ON values it ran with, separated by
// a space, each "unset" when it had none.
func (s *Stub) LaunchWakeVars() ([]string, error) {
	data, err := os.ReadFile(filepath.Join(s.State, "launch-wake-vars"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n"), nil
}

// LastWakeModel returns the ANTHROPIC_MODEL the last wake ran with, empty when
// it had none.
func (s *Stub) LastWakeModel() (string, error) {
	data, err := os.ReadFile(filepath.Join(s.State, "last-wake-model"))
	return string(data), err
}

// TranscriptPrompts returns the prompts in a transcript the stub wrote, in
// order.
func TranscriptPrompts(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		var rec struct {
			Prompt *string `json:"prompt"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil || rec.Prompt == nil {
			continue
		}
		out = append(out, *rec.Prompt)
	}
	return out, nil
}

// Count reports how many calls start with args.
func Count(calls [][]string, args ...string) int {
	n := 0
	for _, c := range calls {
		if HasPrefix(c, args...) {
			n++
		}
	}
	return n
}

// HasPrefix reports whether a call starts with args.
func HasPrefix(call []string, args ...string) bool {
	if len(call) < len(args) {
		return false
	}
	for i, a := range args {
		if call[i] != a {
			return false
		}
	}
	return true
}

// Quote renders a call for a test failure.
func Quote(calls [][]string) string {
	var b strings.Builder
	for _, c := range calls {
		parts := make([]string, len(c))
		for i, a := range c {
			parts[i] = strconv.Quote(a)
		}
		b.WriteString(strings.Join(parts, " "))
		b.WriteString("\n")
	}
	return b.String()
}
