package observe

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// promptRecords is a stand-in for what Claude Code keeps on disk about
// sessions at permission prompts: transcripts, job states and status records,
// each session's written with the shapes a real one has.
type promptRecords struct {
	t                    *testing.T
	jobs, sessions, proj string
}

func newPromptRecords(t *testing.T) *promptRecords {
	t.Helper()
	dir := t.TempDir()
	p := &promptRecords{t: t, jobs: filepath.Join(dir, "jobs"), sessions: filepath.Join(dir, "sessions"), proj: filepath.Join(dir, "proj")}
	for _, d := range []string{p.jobs, p.sessions, p.proj} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// use points cfg at the records.
func (p *promptRecords) use(cfg *Config) {
	cfg.Transcript = func(m Marker) string { return p.transcript(m.SessionID) }
	cfg.JobsDir, cfg.SessionsDir = p.jobs, p.sessions
}

func (p *promptRecords) transcript(session string) string {
	return filepath.Join(p.proj, session+".jsonl")
}

// promptPID is the process id a session's row and status record give. No two
// of the test sessions share one.
func promptPID(session string) int { return 4300 + int(session[0]) }

// promptRowOf is session's listing row at a dialog named waitingFor.
func promptRowOf(session, waitingFor string) runner.Row {
	r := waitingRowFor(session, waitingFor)
	r.PID = promptPID(session)
	return r
}

// recordsOf is the stand-in cfg already reads from.
func recordsOf(t *testing.T, cfg Config) *promptRecords {
	return &promptRecords{t: t, jobs: cfg.JobsDir, sessions: cfg.SessionsDir, proj: filepath.Dir(cfg.Transcript(testMarker(sessA)))}
}

// identity is the identity of the prompt session stands on now.
func (p *promptRecords) identity(session string) string {
	p.t.Helper()
	look := ReadPrompt(PromptSources{WaitingFor: waitingPermissionPrompt, PID: promptPID(session), Session: session, Recorded: session,
		Transcript: p.transcript(session), JobsDir: p.jobs, SessionsDir: p.sessions})
	if look.ID == "" {
		p.t.Fatalf("session %s stands on no prompt niwa can tell: %+v", session, look)
	}
	return look.ID
}

// question is the identity of the question session stands on now, which the
// listing names waitingFor.
func (p *promptRecords) question(session, waitingFor string) string {
	p.t.Helper()
	look := ReadQuestion(PromptSources{WaitingFor: waitingFor, PID: promptPID(session), Session: session, Recorded: session,
		Transcript: p.transcript(session), JobsDir: p.jobs, SessionsDir: p.sessions})
	if look.ID == "" {
		p.t.Fatalf("session %s stands on no question niwa can tell: %+v", session, look)
	}
	return look.ID
}

// write writes body to path, making its folder.
func (p *promptRecords) write(path, body string) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

// A call is a tool call as id and tool name, such as "toolu_1 Bash".
func callTurn(uuid string, sidechain bool, at time.Time, calls ...string) string {
	var blocks []string
	for _, c := range calls {
		id, name, _ := strings.Cut(c, " ")
		blocks = append(blocks, fmt.Sprintf(`{"type":"tool_use","id":%q,"name":%q,"input":{"command":%q}}`, id, name, callText))
	}
	return fmt.Sprintf(`{"type":"assistant","uuid":%q,"isSidechain":%t,"timestamp":%q,"message":{"id":"msg-%s","stop_reason":"tool_use","content":[%s]}}`,
		uuid, sidechain, at.UTC().Format(time.RFC3339Nano), uuid, strings.Join(blocks, ",")) + "\n"
}

// callText is in the input of every call these records hold, and must turn
// up in nothing niwa writes.
const callText = "text-of-a-call"

// resultLine is the line that answers call id, with callText in the result.
func resultLine(id string) string {
	return fmt.Sprintf(`{"type":"user","uuid":"r-%s","message":{"content":[{"type":"tool_result","tool_use_id":%q,"content":%q}]}}`, id, id, callText) + "\n"
}

// open writes session's transcript, whose last turn has calls open.
func (p *promptRecords) open(session string, calls ...string) {
	p.t.Helper()
	body := `{"type":"user","uuid":"u-0","message":{"content":"go"}}` + "\n"
	if len(calls) > 0 {
		body += callTurn("turn-1", false, armAt, calls...)
	}
	p.write(p.transcript(session), body)
}

// subagent writes the transcript of session's subagent agent, with calls
// open since at.
func (p *promptRecords) subagent(session, agent string, at time.Time, calls ...string) {
	p.t.Helper()
	p.write(p.agentFile(session, agent), `{"type":"user","isSidechain":true,"uuid":"s-0","message":{"content":"go"}}`+"\n"+callTurn("s-"+agent, true, at, calls...))
}

func (p *promptRecords) agentFile(session, agent string) string {
	return filepath.Join(p.proj, session, "subagents", "agent-"+agent+".jsonl")
}

// The job state fields of a session at a prompt.
const (
	noneInFlight = `"inFlight":{"tasks":0,"queued":0,"kinds":[],"drainableMonitors":0}`
	needsApprove = `"needs":"approve Bash: ` + callText + `"`
)

// agentsInFlight are the job state fields that show ids as subagents at work.
func agentsInFlight(ids ...string) string {
	var fan []string
	for _, id := range ids {
		fan = append(fan, fmt.Sprintf(`{"id":%q,"kind":"agent","label":"l","startedAt":1798387370092}`, id))
	}
	return fmt.Sprintf(`"inFlight":{"tasks":%d,"queued":0,"kinds":["local_agent"],"drainableMonitors":0},"fan":[%s]`, len(ids), strings.Join(fan, ","))
}

// job writes session's job state with fields after the ones every state has.
func (p *promptRecords) job(session string, fields ...string) {
	p.t.Helper()
	p.write(p.jobFile(session), `{"sessionId":"`+session+`","state":"working","tempo":"blocked",`+strings.Join(fields, ",")+`}`)
}

func (p *promptRecords) jobFile(session string) string {
	return filepath.Join(p.jobs, session[:8], "state.json")
}

// The status record fields of a session at a permission prompt.
const (
	atPrompt  = `"status":"waiting","waitingFor":"permission prompt"`
	firstTime = `"statusUpdatedAt":1798387436192`
	nextTime  = `"statusUpdatedAt":1798387499731`
	unwatched = `"unwatched":true`
)

// atQuestion are the status record fields of a session at a question.
const atQuestion = `"status":"waiting","waitingFor":"input needed"`

// record writes the status record of session's process.
func (p *promptRecords) record(session string, fields ...string) {
	p.t.Helper()
	p.write(p.recordFile(session), fmt.Sprintf(`{"pid":%d,"sessionId":%q,%s}`, promptPID(session), session, strings.Join(fields, ",")))
}

func (p *promptRecords) recordFile(session string) string {
	return filepath.Join(p.sessions, fmt.Sprintf("%d.json", promptPID(session)))
}

// stand puts session at a plain permission prompt every record agrees on,
// with one call open, and returns its listing row.
func (p *promptRecords) stand(session string) runner.Row {
	p.t.Helper()
	p.open(session, "toolu_1 Bash")
	p.job(session, needsApprove, noneInFlight)
	p.record(session, atPrompt, firstTime, unwatched)
	return promptRowOf(session, "permission prompt")
}

// ask puts session at a question with calls of its own open, every record
// agreeing on it, and returns its listing row.
func (p *promptRecords) ask(session string, calls ...string) runner.Row {
	p.t.Helper()
	p.open(session, calls...)
	p.job(session, noneInFlight)
	p.record(session, atQuestion, firstTime, unwatched)
	return promptRowOf(session, "input needed")
}
