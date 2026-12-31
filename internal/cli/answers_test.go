package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The answer gate's tests run real observer passes over a temporary home and
// workspace, with a fake runner listing and fixture scripts written under the
// workspace's .niwa/. Nothing touches the network or this host's own
// workspaces.

const (
	answerTestSession = "4b1c0000-1111-4111-8111-111111111111"
	answerTestCall    = "toolu_01answertest"
)

// answerFixture is one workspace with one dispatched session stuck on a
// question dialog that has stood past the dialog wait, with nobody there. Its
// host is armed, since the watcher asks a workspace's commands only there, and
// the act is a stand-in that touches nothing.
type answerFixture struct {
	home, root, inst string
	clock            fixtureClock
	facts            observe.SessionFacts
	w                *observe.Watcher
	class            observe.Class
	waitingFor       string
	// extra are further sessions addSession added, each stuck on its own
	// question dialog in the same instance.
	extra []string
	// asksStops wires the mode command for stops, which observerConfig leaves
	// out while nothing brings a stopped session back.
	asksStops bool
	// answers are the question=word pairs the pass got about the session.
	answers []string
	// acts holds the acts on the session the stand-in was given, and acting
	// says the watcher may not have settled the last one yet.
	acts   chan observe.UnstickRequest
	acting bool
}

// fixtureClock is a fixture's made-up time. A watcher that acts reads it from
// a goroutine of its own while the test moves it on, so nothing but now and
// advance touches it.
type fixtureClock struct {
	mu sync.Mutex
	at time.Time
}

// now is the fixture's time, which its watcher reads as the current time.
func (f *answerFixture) now() time.Time {
	f.clock.mu.Lock()
	defer f.clock.mu.Unlock()
	return f.clock.at
}

// advance moves the fixture's time on by d.
func (f *answerFixture) advance(d time.Duration) {
	f.clock.mu.Lock()
	defer f.clock.mu.Unlock()
	f.clock.at = f.clock.at.Add(d)
}

// answerTestPID is the process id the listing gives the fixture's session. An
// added session's is the next one.
const answerTestPID = 4243

// newAnswerFixture builds the fixture. answers is appended to the workspace
// configuration as is; "" declares no [session.answers] table.
func newAnswerFixture(t testing.TB, answers string) *answerFixture {
	t.Helper()
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	registerAnswerWorkspace(t, home, "ws", filepath.Join(home, "ws"))
	f := &answerFixture{
		home:       home,
		root:       filepath.Join(home, "ws"),
		inst:       filepath.Join(home, "ws", "ws-1"),
		clock:      fixtureClock{at: time.Date(2026, 12, 12, 3, 30, 0, 0, time.UTC)},
		class:      observe.ClassQuestionDialog,
		waitingFor: "input needed",
		acts:       make(chan observe.UnstickRequest, 1),
		facts: observe.SessionFacts{
			Mode:                     observe.Fact[string]{Value: observe.ModeAuto, OK: true},
			Wait:                     observe.Fact[bool]{OK: true},
			LastPersonActivity:       observe.Fact[time.Time]{OK: true},
			LastUnattributedActivity: observe.Fact[time.Time]{OK: true},
		},
	}
	for _, d := range []string{f.inst, filepath.Join(f.root, ".niwa", "answers")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.writeConfig(t, answers)
	transcript := sessionattach.TranscriptPath(home, f.inst, answerTestSession)
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"user","message":{"role":"user","content":"go"}}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","id":"` + answerTestCall + `","name":"AskUserQuestion","input":{}}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	m := observe.Marker{SessionID: answerTestSession, DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst, DispatchedAt: f.now().Add(-time.Hour)}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	// The dialog has stood past the wait, so niwa's own table says
	// nobody-there.
	st := observe.UnstickState{Class: f.class, FirstSeen: f.now().Add(-observe.DialogWait - time.Minute), LastDialog: f.now().Add(-2 * time.Minute), Updated: f.now().Add(-2 * time.Minute), CallID: answerTestCall}
	if err := observe.WriteUnstickState(home, answerTestSession, st); err != nil {
		t.Fatal(err)
	}
	writeQuestionRecords(t, home, answerTestSession, answerTestPID)
	armThrowawayHome(t, home, f.now())
	f.w = observe.NewWatcher(f.config(), "v")
	return f
}

// writeQuestionRecords writes what Claude Code keeps beside the transcript of
// a session at a question: its job state, with no subagent at work, and the
// status record of its process pid.
func writeQuestionRecords(t testing.TB, home, session string, pid int) {
	t.Helper()
	for path, body := range map[string]string{
		filepath.Join(jobsDirFor(home), session[:8], "state.json"): fmt.Sprintf(
			`{"sessionId":%q,"state":"working","inFlight":{"tasks":0,"queued":0,"kinds":[]}}`, session),
		filepath.Join(statusRecordsDirFor(home), fmt.Sprintf("%d.json", pid)): fmt.Sprintf(
			`{"pid":%d,"sessionId":%q,%s,%s}`, pid, session, statusAtQuestion, statusFirst),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// registerAnswerWorkspace adds name at root to the workspace registry the
// gate reads for home. The caller has pointed XDG_CONFIG_HOME at a temporary
// directory, so nothing reaches this host's own registry.
func registerAnswerWorkspace(t testing.TB, home, name, root string) {
	t.Helper()
	path := removalpass.GlobalConfigPathUnder(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "\n[registry.%s]\nsource = \"/dev/null\"\nroot = %q\n", name, root); err != nil {
		t.Fatal(err)
	}
}

// config is the observer's own configuration with a fake listing, a fixed
// clock, the fixture's facts and no other owner for the session's dialogs:
// the fixture's sessions have no launch record to read one from.
func (f *answerFixture) config() observe.Config {
	cfg := observerConfig(f.home, os.Getenv("PATH"), &strings.Builder{})
	rows := []runner.Row{{
		ID: answerTestSession[:8], SessionID: answerTestSession, PID: answerTestPID, Status: "waiting", State: "working", WaitingFor: f.waitingFor,
	}}
	for i, id := range f.extra {
		rows = append(rows, runner.Row{ID: id[:8], SessionID: id, PID: answerTestPID + 1 + i, Status: "waiting", State: "working", WaitingFor: f.waitingFor})
	}
	cfg.Reader = listingRunner{runner.Listing{Rows: rows}}
	cfg.Now = f.now
	cfg.Facts = func(observe.Marker, time.Time) observe.SessionFacts { return f.facts }
	cfg.PromptOwner = func(observe.Marker) observe.PromptOwner { return observe.PromptOwnerNone }
	cfg.FillIn = nil
	cfg.Unstick = f.act
	if f.asksStops {
		a := &observerAnswers{home: f.home}
		cfg.Answers, cfg.Mode, cfg.BringBackMode = a.decide, a.mode, a.bringBackMode
		cfg.PassBegin, cfg.PassEnd = a.begin, a.end
	}
	mode, answers := cfg.Mode, cfg.Answers
	cfg.Mode = func(m observe.Marker, d observe.Dialog, now time.Time) observe.ModeAnswer {
		a := mode(m, d, now)
		if m.SessionID == answerTestSession {
			f.answers = append(f.answers, a.Answers...)
		}
		return a
	}
	cfg.Answers = func(m observe.Marker, d observe.Dialog, st observe.UnstickState, now time.Time) observe.AnswerVerdict {
		v := answers(m, d, st, now)
		if m.SessionID == answerTestSession {
			f.answers = append(f.answers, v.Answers...)
		}
		return v
	}
	return cfg
}

// act stands in for the acting function. It touches no session and answers
// mode-changed, the refusal that leaves the kept state as it is and has the
// next pass decide again.
func (f *answerFixture) act(_ context.Context, m observe.Marker, req observe.UnstickRequest) observe.UnstickResult {
	if m.SessionID == answerTestSession {
		f.acts <- req
	}
	return observe.UnstickResult{State: string(observe.WhyModeChanged), Reason: string(observe.WhyModeChanged)}
}

// disarm turns acting off on the fixture's host.
func (f *answerFixture) disarm(t *testing.T) {
	t.Helper()
	if err := os.Remove(observe.ArmedPath(f.home)); err != nil {
		t.Fatal(err)
	}
}

// writeConfig replaces the workspace configuration.
func (f *answerFixture) writeConfig(t testing.TB, answers string) {
	t.Helper()
	body := "[workspace]\nname = \"ws\"\n\n" + answers
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "workspace.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// script writes an executable fixture script under the workspace's
// .niwa/answers/ and returns the command that runs it, relative to the
// workspace root.
func (f *answerFixture) script(t testing.TB, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "answers", name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return ".niwa/answers/" + name
}

// pass runs one observer pass and returns its decision about the session: its
// line, or, for a pass that started an act and so wrote none, act and
// nobody-there with the answers the pass got and the act's case. A pass that
// finds the last act not settled yet decides nothing, so it runs again.
func (f *answerFixture) pass(t *testing.T) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		before := len(f.decisionLines(t))
		f.answers = nil
		if err := f.w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		if st, err := observe.ReadUnstickState(f.home, answerTestSession); err == nil && !st.InFlight.IsZero() {
			req := <-f.acts
			f.acting = true
			// The stand-in is done, so nothing is in flight for a test that
			// reads the state or restarts the watcher.
			st.InFlight = time.Time{}
			if err := observe.WriteUnstickState(f.home, answerTestSession, st); err != nil {
				t.Fatal(err)
			}
			f.advance(2 * time.Minute)
			line := map[string]any{"decision": "act", "reason": "nobody-there", "attempts": st.Attempts}
			if len(f.answers) > 0 {
				line["answers"] = f.answers
			}
			if req.Case != "" {
				line["case"] = string(req.Case)
			}
			return line
		}
		lines := f.decisionLines(t)
		if len(lines) > before && lines[len(lines)-1]["actor"] == nil || !f.acting || time.Now().After(deadline) {
			if len(lines) == 0 {
				t.Fatal("the pass wrote no decision line")
			}
			f.acting = false
			f.advance(2 * time.Minute)
			return lines[len(lines)-1]
		}
		time.Sleep(time.Millisecond)
	}
}

// decisionLines reads every decision line the record holds for the session.
func (f *answerFixture) decisionLines(t *testing.T) []map[string]any {
	t.Helper()
	return f.linesFor(t, answerTestSession)
}

// linesFor reads every decision line the record holds for session.
func (f *answerFixture) linesFor(t *testing.T, session string) []map[string]any {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(f.home), "*.jsonl"))
	var out []map[string]any
	for _, path := range files {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(file)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var l map[string]any
			if json.Unmarshal(sc.Bytes(), &l) == nil && l["kind"] == "decision" && l["session"] == session {
				out = append(out, l)
			}
		}
		file.Close()
	}
	return out
}

// state reads the session's kept state.
func (f *answerFixture) state(t *testing.T) observe.UnstickState {
	t.Helper()
	st, err := observe.ReadUnstickState(f.home, answerTestSession)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// answerLine is a printf line answering question with word and reason,
// echoing the fixture's session and call.
func answerLine(question, word, reason string) string {
	return fmt.Sprintf(`printf '%%s\n' '{"schema":"niwa.session.answer/v1","question":"%s","session_id":"%s","call_id":"%s","answer":"%s","reason":"%s"}'`+"\n",
		question, answerTestSession, answerTestCall, word, reason)
}

// answersTable is a [session.answers.<key>] table running command.
func answersTable(key, command string, extra ...string) string {
	return fmt.Sprintf("[session.answers.%s]\ncommand = %q\n%s\n", key, command, strings.Join(extra, "\n"))
}

// wantLine fails unless line carries every field in want and none of the
// fields in absent.
func wantLine(t *testing.T, line map[string]any, want map[string]any, absent ...string) {
	t.Helper()
	for k, v := range want {
		if fmt.Sprint(line[k]) != fmt.Sprint(v) {
			t.Errorf("%s = %v, want %v (line %v)", k, line[k], v, line)
		}
	}
	for _, k := range absent {
		if _, ok := line[k]; ok {
			t.Errorf("the line carries %s: %v", k, line)
		}
	}
}

// TestAnswerGateLeaveStandingPass is step 1's path end to end: a
// leave_standing command answering leave holds the session with
// workspace-held, its request and environment are the contract's, and with
// no table the pass decides as it did before and starts nothing.
func TestAnswerGateLeaveStandingPass(t *testing.T) {
	t.Run("leave holds the session", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "leave.sh", "cat > .niwa/answers/request.json\nenv > .niwa/answers/env.txt\n"+
			answerLine("leave-standing", "leave", "engine waits on a review"))
		f.writeConfig(t, answersTable("leave_standing", cmd, `env = ["ANSWER_TEST_PASSED"]`))
		t.Setenv("ANSWER_TEST_PASSED", "yes")
		t.Setenv("ANSWER_TEST_HIDDEN", "no")

		line := f.pass(t)
		wantLine(t, line, map[string]any{
			"decision": "leave", "reason": "workspace-held", "question": "leave-standing",
			"command": cmd, "detail": "engine waits on a review", "answers": "[leave-standing=leave]",
			"class": string(observe.ClassQuestionDialog), "attempts": 0,
		})

		data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "request.json"))
		if err != nil {
			t.Fatal(err)
		}
		var req map[string]any
		if err := json.Unmarshal(data, &req); err != nil {
			t.Fatalf("the request isn't one JSON document: %s", data)
		}
		dialog, _ := req["dialog"].(map[string]any)
		if req["schema"] != "niwa.session.question/v1" || req["question"] != "leave-standing" || req["session_id"] != answerTestSession ||
			req["dispatch_id"] != "d-answer-test" || req["workspace_root"] != f.root || req["instance"] != f.inst ||
			dialog["kind"] != "question" || dialog["call_id"] != answerTestCall || req["hold"] != nil {
			t.Fatalf("request = %s", data)
		}

		env, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "env.txt"))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, l := range strings.Split(strings.TrimSpace(string(env)), "\n") {
			k, v, _ := strings.Cut(l, "=")
			got[k] = v
		}
		// The shell adds PWD (and some shells SHLVL and _) to what it was
		// given; everything else must be the contract's.
		for _, shellOwn := range []string{"PWD", "SHLVL", "_", "OLDPWD"} {
			delete(got, shellOwn)
		}
		want := map[string]string{
			"PATH": "/usr/local/bin:/usr/bin:/bin", "NIWA_ANSWER_CONTRACT": "1", "NIWA_QUESTION": "leave-standing",
			"NIWA_SESSION_ID": answerTestSession, "NIWA_DISPATCH_ID": "d-answer-test", "ANSWER_TEST_PASSED": "yes",
		}
		home := got["HOME"]
		delete(got, "HOME")
		if home == "" {
			t.Errorf("the command got no HOME")
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("environment = %v, want %v and HOME", got, want)
		}
		if st := f.state(t); st.AnswerHold == nil || st.AnswerHold.Reason != "engine waits on a review" || st.AnswerHold.CallID != answerTestCall {
			t.Errorf("kept hold = %+v", st.AnswerHold)
		}
	})

	t.Run("no table decides as before and starts nothing", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		before := removalpass.ConfiguredCommandStarts.Load()
		line := f.pass(t)
		wantLine(t, line, map[string]any{"decision": "act", "reason": "nobody-there"}, "question", "command", "detail", "answers")
		if n := removalpass.ConfiguredCommandStarts.Load() - before; n != 0 {
			t.Fatalf("%d commands started with no [session.answers] table", n)
		}
	})

	t.Run("go carries on", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "go.sh", answerLine("leave-standing", "go", ""))
		f.writeConfig(t, answersTable("leave_standing", cmd))
		line := f.pass(t)
		wantLine(t, line, map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[leave-standing=go]"}, "question", "command", "detail")
	})
}

// answerJSON is a printf line writing one answer document with the given
// fields, in order.
func answerJSON(fields string) string {
	return `printf '%s\n' '{"schema":"niwa.session.answer/v1",` + fields + `}'` + "\n"
}

// TestAnswerGateFailureWords is step 2: every way a command can fail to
// settle a question gives its own reason word with the decision the word
// table gives it, counts no attempt and records no hold.
func TestAnswerGateFailureWords(t *testing.T) {
	echo := fmt.Sprintf(`"question":"leave-standing","session_id":"%s","call_id":"%s"`, answerTestSession, answerTestCall)
	cases := []struct {
		name     string
		script   string
		extra    string
		decision string
		reason   string
		detail   string
	}{
		{"exit 1", "echo 'engine is down' >&2\nexit 1\n", "", "cant-tell", "answer-failed", "engine is down"},
		{"exit 1 silent", "exit 3\n", "", "cant-tell", "answer-failed", "exited with status 3"},
		{"garbage", "echo 'not json at all'\n", "", "cant-tell", "answer-unreadable", ""},
		{"two objects", answerJSON(echo+`,"answer":"go"`) + answerJSON(echo+`,"answer":"go"`), "", "cant-tell", "answer-unreadable", "the answer is more than one JSON value"},
		{"over 64 KiB", "head -c 66560 /dev/zero | tr '\\0' ' '\n" + answerJSON(echo+`,"answer":"go"`), "", "cant-tell", "answer-unreadable", "the answer is over 64 KiB"},
		{"unknown word", answerJSON(echo + `,"answer":"maybe"`), "", "cant-tell", "answer-unreadable", ""},
		{"another session", answerJSON(`"question":"leave-standing","session_id":"other","call_id":"` + answerTestCall + `","answer":"go"`), "", "cant-tell", "answer-unreadable", "the answer doesn't echo the session id"},
		{"another call", answerJSON(`"question":"leave-standing","session_id":"` + answerTestSession + `","call_id":"toolu_other","answer":"go"`), "", "cant-tell", "answer-unreadable", "the answer doesn't echo the call id"},
		{"no call echo", answerJSON(`"question":"leave-standing","session_id":"` + answerTestSession + `","answer":"go"`), "", "cant-tell", "answer-unreadable", "the answer doesn't echo the call id"},
		{"another question", answerJSON(`"question":"mode","session_id":"` + answerTestSession + `","call_id":"` + answerTestCall + `","answer":"go"`), "", "cant-tell", "answer-unreadable", "the answer doesn't echo the question"},
		{"leave with no reason", answerJSON(echo + `,"answer":"leave","reason":" "`), "", "cant-tell", "answer-unreadable", "a leave answer gives no reason"},
		{"undecided", answerJSON(echo + `,"answer":"undecided"`), "", "cant-tell", "answer-undecided", ""},
		{"missing program", "", "", "cant-tell", "answer-failed", ""},
		{"timeout", "sleep 30 &\necho $! > .niwa/answers/child.pid\nsleep 5\n", `timeout = "1s"`, "cant-tell", "answer-timeout", "timed out after 1s"},
		{"default timeout", "sleep 7\n", "", "cant-tell", "answer-timeout", "timed out after 5s"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newAnswerFixture(t, "")
			cmd := ".niwa/answers/no-such-program"
			if c.name != "missing program" {
				cmd = f.script(t, "answer.sh", c.script)
			}
			f.writeConfig(t, answersTable("leave_standing", cmd, c.extra))
			start := time.Now()
			line := f.pass(t)
			want := map[string]any{"decision": c.decision, "reason": c.reason, "question": "leave-standing", "command": cmd, "attempts": 0}
			if c.detail != "" {
				want["detail"] = c.detail
			}
			wantLine(t, line, want)
			if st := f.state(t); st.AnswerHold != nil || st.Attempts != 0 {
				t.Errorf("state after a failure = %+v", st)
			}
			if c.name == "timeout" {
				if took := time.Since(start); took > 3*time.Second {
					t.Errorf("a 1s limit returned after %s", took)
				}
				assertChildGone(t, filepath.Join(f.root, ".niwa", "answers", "child.pid"))
			}
		})
	}

	t.Run("an unknown field is accepted", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "answer.sh", answerJSON(echo+`,"answer":"go","engine":{"run":7}`))
		f.writeConfig(t, answersTable("leave_standing", cmd))
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[leave-standing=go]"})
	})

	t.Run("an unparseable configuration", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		f.script(t, "answer.sh", answerJSON(echo+`,"answer":"leave","reason":"x"`))
		f.writeConfig(t, answersTable("leave_standing", ".niwa/answers/answer.sh")+"\nthis is not toml [[\n")
		before := removalpass.ConfiguredCommandStarts.Load()
		line := f.pass(t)
		wantLine(t, line, map[string]any{"decision": "cant-tell", "reason": "answers-config-unreadable", "attempts": 0}, "question", "command")
		if n := removalpass.ConfiguredCommandStarts.Load() - before; n != 0 {
			t.Errorf("%d commands started under an unreadable configuration", n)
		}
	})
}

// wordScript answers whatever question it's asked with the word in
// .niwa/answers/<question>.word, echoing the request's session and call. It
// appends the question to .niwa/answers/asked and keeps the request in
// .niwa/answers/last-<question>.json.
const wordScript = `req=$(cat)
printf '%s\n' "$req" > ".niwa/answers/last-$NIWA_QUESTION.json"
echo "$NIWA_QUESTION" >> .niwa/answers/asked
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
word=$(cat ".niwa/answers/$NIWA_QUESTION.word")
extra=$(cat ".niwa/answers/$NIWA_QUESTION.extra" 2>/dev/null)
printf '{"schema":"niwa.session.answer/v1","question":"%s","session_id":"%s","call_id":"%s","answer":"%s","reason":"held by %s"%s}\n' "$NIWA_QUESTION" "$NIWA_SESSION_ID" "$call" "$word" "$NIWA_QUESTION" "$extra"
`

// setWord sets the word question's wordScript answers with.
func (f *answerFixture) setWord(t *testing.T, question, word string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "answers", question+".word"), []byte(word+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setExtra sets the JSON fields wordScript adds to question's answer, such
// as `,"since":"…"`; "" adds none.
func (f *answerFixture) setExtra(t *testing.T, question, fields string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "answers", question+".extra"), []byte(fields), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setAutoSince sets the kept state's auto_since, as a pass under a mode
// command with final_say would have.
func (f *answerFixture) setAutoSince(t *testing.T, at time.Time) {
	t.Helper()
	st := f.state(t)
	st.AutoSince = at
	if err := observe.WriteUnstickState(f.home, answerTestSession, st); err != nil {
		t.Fatal(err)
	}
}

// modeFinalSay is a mode table with final_say set, running cmd.
func modeFinalSay(cmd string) string {
	return answersTable("mode", cmd, "final_say = true")
}

// oldSince is a since well before any fixture's dialog, so the dialog wait
// still counts from the dialog's first sighting.
const oldSince = `,"since":"2020-01-01T00:00:00Z"`

// asked returns the questions wordScript was asked, in order, and forgets
// them.
func (f *answerFixture) asked(t *testing.T) []string {
	t.Helper()
	path := filepath.Join(f.root, ".niwa", "answers", "asked")
	data, _ := os.ReadFile(path)
	_ = os.Remove(path)
	return strings.Fields(string(data))
}

// setCall rewrites the transcript so the question dialog stands on call id.
func (f *answerFixture) setCall(t *testing.T, id string) {
	t.Helper()
	body := `{"type":"user","message":{"role":"user","content":"go"}}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","id":"` + id + `","name":"AskUserQuestion","input":{}}]}}` + "\n"
	if err := os.WriteFile(sessionattach.TranscriptPath(f.home, f.inst, answerTestSession), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// restart replaces the watcher, as a restarted observer does.
func (f *answerFixture) restart() {
	f.w = observe.NewWatcher(f.config(), "v")
}

// TestAnswerGateKeptHold is step 3: a leave's reason is kept per dialog call
// across passes and a restart, is released when its reason has gone, and is
// dropped when the call changes or both commands are removed.
func TestAnswerGateKeptHold(t *testing.T) {
	t.Run("reason_gone releases the hold", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, answersTable("leave_standing", cmd)+answersTable("reason_gone", cmd))
		f.setWord(t, "leave-standing", "leave")
		f.setWord(t, "reason-gone", "standing")
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "workspace-held", "question": "leave-standing", "detail": "held by leave-standing"})

		f.restart()
		line := f.pass(t)
		wantLine(t, line, map[string]any{"decision": "leave", "reason": "workspace-held", "question": "reason-gone", "detail": "held by leave-standing", "answers": "[reason-gone=standing]"})
		if got := f.asked(t); fmt.Sprint(got) != "[leave-standing reason-gone]" {
			t.Errorf("asked %v", got)
		}
		var req struct {
			Hold struct{ Question, Command, Reason string }
		}
		data, _ := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "last-reason-gone.json"))
		if err := json.Unmarshal(data, &req); err != nil || req.Hold.Question != "leave-standing" || req.Hold.Command != cmd || req.Hold.Reason != "held by leave-standing" {
			t.Errorf("reason-gone request = %s", data)
		}

		f.setWord(t, "reason-gone", "gone")
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[reason-gone=gone]"}, "question")
		if st := f.state(t); st.AnswerHold != nil || st.AnswerReleased == nil || st.AnswerReleased.CallID != answerTestCall {
			t.Errorf("after gone: hold %+v, release %+v", st.AnswerHold, st.AnswerReleased)
		}
		// The release sticks for this call: leave-standing isn't asked again.
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there"}, "answers")
		if got := f.asked(t); fmt.Sprint(got) != "[reason-gone]" {
			t.Errorf("asked %v after the release, want the one reason-gone", got)
		}

		// A new call is a new dialog for answers: leave-standing is asked
		// again, and niwa's own first-seen time stays.
		before := f.state(t).FirstSeen
		f.setCall(t, "toolu_01next")
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "workspace-held", "question": "leave-standing"})
		if st := f.state(t); st.CallID != "toolu_01next" || st.AnswerHold == nil || st.AnswerHold.CallID != "toolu_01next" || !st.FirstSeen.Equal(before) {
			t.Errorf("after a new call: %+v", st)
		}
	})

	t.Run("leave_standing go releases when reason_gone is unset", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, answersTable("leave_standing", cmd))
		f.setWord(t, "leave-standing", "leave")
		f.pass(t)
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "workspace-held", "question": "leave-standing", "detail": "held by leave-standing"})
		f.setWord(t, "leave-standing", "go")
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[leave-standing=go]"})
		if st := f.state(t); st.AnswerHold != nil || st.AnswerReleased == nil {
			t.Errorf("after go: %+v", st)
		}
	})

	t.Run("removing both commands drops the hold", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, answersTable("leave_standing", cmd))
		f.setWord(t, "leave-standing", "leave")
		f.pass(t)
		f.writeConfig(t, answersTable("mode", f.script(t, "auto.sh", answerJSON(`"question":"mode","session_id":"`+answerTestSession+`","call_id":"`+answerTestCall+`","answer":"auto"`))))
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[mode=auto]"})
		if st := f.state(t); st.AnswerHold != nil || st.AnswerReleased != nil {
			t.Errorf("after removing the commands: %+v", st)
		}
	})
}

// TestAnswerGateMode is step 4. Without final_say the mode command is asked
// by the answer gate after the table and can only hold a session back:
// interactive holds it with workspace-held and asks nothing else, auto lets
// the other questions run, and a session niwa's own row leaves isn't asked
// about. With final_say it is asked first, before niwa's own mode row, and
// its answer is the session's mode in both directions: interactive leaves
// the session as niwa's interactive row does, naming the command, and auto
// lets the other questions run even where niwa's own record says
// interactive.
func TestAnswerGateMode(t *testing.T) {
	t.Run("without final_say the answer only holds back", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, answersTable("mode", cmd)+answersTable("leave_standing", cmd))
		f.setWord(t, "mode", "interactive")
		f.setWord(t, "leave-standing", "go")
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "workspace-held", "question": "mode", "command": cmd, "detail": "answered interactive", "answers": "[mode=interactive]"}, "mode_source")
		if got := f.asked(t); fmt.Sprint(got) != "[mode]" {
			t.Errorf("asked %v, want mode alone", got)
		}
		if st := f.state(t); st.AnswerHold != nil {
			t.Errorf("interactive recorded a hold: %+v", st.AnswerHold)
		}

		f.setWord(t, "mode", "auto")
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[mode=auto leave-standing=go]"}, "mode_source")
		if got := f.asked(t); fmt.Sprint(got) != "[mode leave-standing]" {
			t.Errorf("asked %v, want mode then leave-standing", got)
		}

		// niwa's own interactive row comes first: the command isn't asked.
		f.facts.Mode.Value = observe.ModeInteractive
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive"}, "answers", "question")
		if got := f.asked(t); len(got) != 0 {
			t.Errorf("asked %v about a session niwa leaves", got)
		}
	})

	t.Run("with final_say the answer is the mode", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, modeFinalSay(cmd)+answersTable("leave_standing", cmd))
		f.setWord(t, "mode", "interactive")
		f.setWord(t, "leave-standing", "go")
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive", "question": "mode", "command": cmd, "answers": "[mode=interactive]", "mode_source": "workspace"})
		if got := f.asked(t); fmt.Sprint(got) != "[mode]" {
			t.Errorf("asked %v, want mode alone", got)
		}
		if st := f.state(t); st.AnswerHold != nil {
			t.Errorf("interactive recorded a hold: %+v", st.AnswerHold)
		}

		f.setWord(t, "mode", "auto")
		f.setExtra(t, "mode", oldSince)
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[mode=auto leave-standing=go]"})
		if got := f.asked(t); fmt.Sprint(got) != "[mode leave-standing]" {
			t.Errorf("asked %v, want mode then leave-standing", got)
		}

		// niwa's own record says interactive, but the command is asked
		// first and its auto is the session's mode.
		f.facts.Mode.Value = observe.ModeInteractive
		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[mode=auto leave-standing=go]"})
		if got := f.asked(t); fmt.Sprint(got) != "[mode leave-standing]" {
			t.Errorf("asked %v about a session niwa's own record calls interactive, want mode then leave-standing", got)
		}
	})
}

// appendAnswersConfig adds tables to the workspace configuration under root,
// writing one with a [workspace] table when there's none.
func appendAnswersConfig(t *testing.T, root, tables string) {
	t.Helper()
	path := filepath.Join(root, ".niwa", "workspace.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		data = []byte("[workspace]\nname = \"ws\"\n")
	}
	if err := os.MkdirAll(filepath.Join(root, ".niwa", "answers"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, []byte("\n"+tables)...), 0o644); err != nil {
		t.Fatal(err)
	}
	// The retask fixture points HOME and XDG_CONFIG_HOME at temporary
	// directories, so this registers the root in the fixture's registry.
	registerAnswerWorkspace(t, enginebase.HomeDir(), "ws", root)
}

// countingScript answers leave-standing with go on its first run and leave
// from its second on, echoing the request's session and call.
const countingScript = `req=$(cat)
n=$(cat .niwa/answers/n 2>/dev/null || echo 0)
n=$((n+1))
echo "$n" > .niwa/answers/n
word=go
[ "$n" -ge "$LEAVE_FROM" ] && word=leave
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
printf '{"schema":"niwa.session.answer/v1","question":"%s","session_id":"%s","call_id":"%s","answer":"%s","reason":"engine says wait"}\n' "$NIWA_QUESTION" "$NIWA_SESSION_ID" "$call" "$word"
`

// TestAnswerGateRefusesTheAct is step 5: retask's PreStop and PreDeliver ask
// the questions again after the authority check and the facts, and a leave
// refuses the act with its reason word, question and command.
func TestAnswerGateRefusesTheAct(t *testing.T) {
	for _, tc := range []struct {
		name      string
		leaveFrom string
		stopped   bool
		runs      string
	}{
		{"before the stop", "1", false, "1"},
		{"before the wake", "2", true, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, permissionPrompt)
			withAuthority(t, rf, authority.Autonomous)
			rf.writeTranscriptLines(t, promptLines()...)
			withFacts(t, autoFacts)
			script := filepath.Join(rf.root, ".niwa", "answers", "count.sh")
			appendAnswersConfig(t, rf.root, answersTable("leave_standing", ".niwa/answers/count.sh", `env = ["LEAVE_FROM"]`))
			if err := os.WriteFile(script, []byte("#!/bin/sh\n"+countingScript), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("LEAVE_FROM", tc.leaveFrom)

			res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_01act", StillArmed: armedNow}))
			if res.Reason != string(observe.WhyWorkspaceHeld) || res.Question != "leave-standing" || res.Command != ".niwa/answers/count.sh" ||
				res.Detail != "engine says wait" || res.Sent || res.Stopped != tc.stopped {
				t.Fatalf("result = %+v", res)
			}
			if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
				t.Errorf("a refused act made %d wake calls", wakes)
			}
			if n, _ := os.ReadFile(filepath.Join(rf.root, ".niwa", "answers", "n")); strings.TrimSpace(string(n)) != tc.runs {
				t.Errorf("the command ran %s times, want %s", n, tc.runs)
			}
			want := "[leave-standing=leave]"
			if tc.stopped {
				want = "[leave-standing=go leave-standing=leave]"
			}
			if fmt.Sprint(res.Answers) != want {
				t.Errorf("answers = %v, want %s", res.Answers, want)
			}
		})
	}

	t.Run("nothing configured starts nothing", func(t *testing.T) {
		rf := newRetaskFixture(t, permissionPrompt)
		withAuthority(t, rf, authority.Autonomous)
		rf.writeTranscriptLines(t, promptLines()...)
		withFacts(t, autoFacts)
		before := removalpass.ConfiguredCommandStarts.Load()
		res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow}))
		if res.State != observe.OutcomeDelivered || res.Question != "" || len(res.Answers) != 0 {
			t.Fatalf("result = %+v", res)
		}
		if n := removalpass.ConfiguredCommandStarts.Load() - before; n != 0 {
			t.Errorf("%d commands started", n)
		}
	})
}

// costEachRun makes every answer run cost d on the gate's clock: each read
// of the clock moves it on by d, and a run reads it once at its start and
// once at its end.
func costEachRun(t *testing.T, d time.Duration) {
	t.Helper()
	var mu sync.Mutex
	clock := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	prev := removalpass.AnswerNow
	removalpass.AnswerNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(d)
		return clock
	}
	t.Cleanup(func() { removalpass.AnswerNow = prev })
}

// TestActHooksEachHaveTheirOwnBudget: a question whose timeout is the whole
// act budget is asked before the stop and again before the wake, and a run
// that takes all of it in PreStop doesn't starve PreDeliver, which would
// refuse after the stop and leave the session stopped with no wake.
func TestActHooksEachHaveTheirOwnBudget(t *testing.T) {
	costEachRun(t, removalpass.AnswerActBudget)
	rf := newRetaskFixture(t, permissionPrompt)
	withAuthority(t, rf, authority.Autonomous)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	appendAnswersConfig(t, rf.root, answersTable("leave_standing", ".niwa/answers/count.sh", `env = ["LEAVE_FROM"]`, `timeout = "20s"`))
	if err := os.WriteFile(filepath.Join(rf.root, ".niwa", "answers", "count.sh"), []byte("#!/bin/sh\n"+countingScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEAVE_FROM", "99")

	res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_01act", StillArmed: armedNow}))
	if res.State != observe.OutcomeDelivered || !res.Stopped || !res.Sent || fmt.Sprint(res.Answers) != "[leave-standing=go leave-standing=go]" {
		t.Fatalf("result = %+v, want a delivered wake after both hooks' asks", res)
	}

	// One gate shared by both hooks is what this guards against: its
	// second ask can't fit once the first took the whole budget.
	g := newActAnswerGate(enginebase.HomeDir(), false)
	m := unstickMarker(rf)
	req := observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_01act"}
	if _, err := actAnswers(g, m, req, time.Now()); err != nil {
		t.Fatalf("first ask on a fresh gate: %v", err)
	}
	var hr *retaskHookRefusal
	if _, err := actAnswers(g, m, req, time.Now()); !errors.As(err, &hr) || hr.Reason != string(observe.WhyAnswerTimeout) || hr.Detail != removalpass.DetailBudgetSpent {
		t.Fatalf("second ask on a spent gate = %v, want answer-timeout with %q", err, removalpass.DetailBudgetSpent)
	}
}

// TestAnswerGateReadsOnlyRegisteredWorkspaces: a marker's workspace_root can
// name any path, so a root the registry doesn't hold configures nothing,
// even when its workspace.toml holds [session.answers]; and a registry that
// can't be read is a configuration that can't be read.
func TestAnswerGateReadsOnlyRegisteredWorkspaces(t *testing.T) {
	t.Run("an unregistered root never runs its command", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, answersTable("leave_standing", cmd))
		f.setWord(t, "leave-standing", "leave")
		// The registry names another root only.
		if err := os.WriteFile(removalpass.GlobalConfigPathUnder(f.home), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		registerAnswerWorkspace(t, f.home, "elsewhere", filepath.Join(f.home, "elsewhere"))
		before := removalpass.ConfiguredCommandStarts.Load()

		wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there"}, "answers", "question")
		if n := removalpass.ConfiguredCommandStarts.Load() - before; n != 0 {
			t.Errorf("%d commands started for an unregistered root", n)
		}
		// An act on the question compares its call right before the stop, so the
		// pass keeps it with nothing to ask too.
		if st := f.state(t); st.CallID != answerTestCall {
			t.Errorf("the pass kept the call %q, want %q", st.CallID, answerTestCall)
		}
		v, err := actAnswers(newActAnswerGate(f.home, false), observe.Marker{SessionID: answerTestSession, WorkspaceRoot: f.root, Instance: f.inst}, observe.UnstickRequest{Class: f.class}, f.now())
		if err != nil || len(v.Answers) != 0 || removalpass.ConfiguredCommandStarts.Load() != before {
			t.Errorf("the act path asked an unregistered root: %+v, %v", v, err)
		}
	})

	t.Run("a symlink to a registered root isn't the root", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "word.sh", wordScript)
		f.writeConfig(t, answersTable("leave_standing", cmd))
		link := filepath.Join(f.home, "link")
		if err := os.Symlink(f.root, link); err != nil {
			t.Fatal(err)
		}
		g := newAnswerGate(f.home, answerPassBudget)
		if g.Active(link) || !g.Active(f.root) {
			t.Errorf("active(link) = %v, active(root) = %v", g.Active(link), g.Active(f.root))
		}
	})

	t.Run("a registry that can't be read is can't tell", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		if err := os.WriteFile(removalpass.GlobalConfigPathUnder(f.home), []byte("not = [toml"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := removalpass.ConfiguredCommandStarts.Load()
		wantLine(t, f.pass(t), map[string]any{"decision": "cant-tell", "reason": "answers-config-unreadable"})
		if n := removalpass.ConfiguredCommandStarts.Load() - before; n != 0 {
			t.Errorf("%d commands started", n)
		}
	})
}

// TestActAnswersFinishAsksModeOnly: a finishing act asks mode (actMode, before
// niwa's own mode row) where it has final_say, and its gate's answers ask nothing else, and the act path never writes the kept state.
func TestActAnswersFinishAsksModeOnly(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd)+answersTable("leave_standing", cmd))
	f.setWord(t, "mode", "auto")
	f.setExtra(t, "mode", oldSince)
	f.setAutoSince(t, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	f.setWord(t, "leave-standing", "leave")
	m := observe.Marker{SessionID: answerTestSession, DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst}
	before := f.state(t)

	g := newActAnswerGate(f.home, true)
	mode, err := actMode(g, m, observe.UnstickRequest{Class: f.class, Finish: true}, f.now())
	if err != nil || mode.Mode != "auto" || fmt.Sprint(mode.Answers) != "[mode=auto]" {
		t.Fatalf("finish: mode %+v, err %v", mode, err)
	}
	v, err := actAnswers(g, m, observe.UnstickRequest{Class: f.class, Finish: true}, f.now())
	if err != nil || v.Leave || len(v.Answers) != 0 {
		t.Fatalf("finish: verdict %+v, err %v", v, err)
	}
	if got := f.asked(t); fmt.Sprint(got) != "[mode]" {
		t.Errorf("a finishing act asked %v", got)
	}

	v, err = actAnswers(newActAnswerGate(f.home, false), m, observe.UnstickRequest{Class: f.class, CallID: answerTestCall}, f.now())
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) || !hr.Answer || hr.Reason != string(observe.WhyWorkspaceHeld) || v.SetHold == nil {
		t.Fatalf("first act: verdict %+v, err %v", v, err)
	}
	if after := f.state(t); after.AnswerHold != nil || fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("the act path wrote the kept state: %+v", after)
	}
}

// addSession adds a second dispatched session in the fixture's instance,
// stuck on its own question dialog as long as the first, and restarts the
// watcher so its listing shows it.
func (f *answerFixture) addSession(t *testing.T, id string) {
	t.Helper()
	transcript := sessionattach.TranscriptPath(f.home, f.inst, id)
	body := `{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_01` + id[:8] + `","name":"AskUserQuestion","input":{}}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	writeQuestionRecords(t, f.home, id, answerTestPID+1+len(f.extra))
	m := observe.Marker{SessionID: id, DispatchID: "d-" + id[:8], WorkspaceRoot: f.root, Instance: f.inst, DispatchedAt: f.now().Add(-time.Hour)}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(f.home), m); err != nil {
		t.Fatal(err)
	}
	st := observe.UnstickState{Class: f.class, FirstSeen: f.now().Add(-observe.DialogWait - time.Minute), LastDialog: f.now().Add(-2 * time.Minute), Updated: f.now().Add(-2 * time.Minute), CallID: "toolu_01" + id[:8]}
	if err := observe.WriteUnstickState(f.home, id, st); err != nil {
		t.Fatal(err)
	}
	f.extra = append(f.extra, id)
	f.restart()
}

// sessionScript answers every ask with leave and appends the session it
// was asked about to .niwa/answers/sessions.
const sessionScript = `req=$(cat)
echo "$NIWA_SESSION_ID" >> .niwa/answers/sessions
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
printf '{"schema":"niwa.session.answer/v1","question":"%s","session_id":"%s","call_id":"%s","answer":"leave","reason":"engine says wait"}\n' "$NIWA_QUESTION" "$NIWA_SESSION_ID" "$call"
`

// TestAnswerGatePassBudget is step 6: a pass spends no more than its budget
// on answer commands; a run that can't fit reads answer-timeout with the
// detail pass budget spent and starts nothing, and the next pass asks the
// skipped session first.
func TestAnswerGatePassBudget(t *testing.T) {
	const second = "4b1c0001-2222-4111-8111-111111111111"
	prev := answerPassBudget
	answerPassBudget = time.Second
	t.Cleanup(func() { answerPassBudget = prev })

	f := newAnswerFixture(t, "")
	f.addSession(t, second)
	cmd := f.script(t, "sessions.sh", sessionScript)
	f.writeConfig(t, answersTable("leave_standing", cmd, `timeout = "1s"`))
	sessions := func() []string {
		path := filepath.Join(f.root, ".niwa", "answers", "sessions")
		data, _ := os.ReadFile(path)
		_ = os.Remove(path)
		return strings.Fields(string(data))
	}
	last := func(id string) map[string]any {
		lines := f.linesFor(t, id)
		if len(lines) == 0 {
			t.Fatalf("no decision line for %s", id)
		}
		return lines[len(lines)-1]
	}

	// The first pass decides in marker order: the first session's run fits,
	// the second's can't.
	f.pass(t)
	if got := sessions(); fmt.Sprint(got) != "["+answerTestSession+"]" {
		t.Fatalf("first pass asked about %v", got)
	}
	wantLine(t, last(answerTestSession), map[string]any{"decision": "leave", "reason": "workspace-held", "detail": "engine says wait"})
	wantLine(t, last(second), map[string]any{"decision": "cant-tell", "reason": "answer-timeout", "question": "leave-standing", "command": cmd, "detail": "pass budget spent"})
	if st, err := observe.ReadUnstickState(f.home, second); err != nil || st.AnswerHold != nil {
		t.Errorf("a skipped ask recorded a hold: %+v, %v", st.AnswerHold, err)
	}

	// The next pass asks the skipped session first, and now the first
	// session's ask is the one that can't fit.
	f.pass(t)
	if got := sessions(); fmt.Sprint(got) != "["+second+"]" {
		t.Fatalf("second pass asked about %v, want the skipped session first", got)
	}
	wantLine(t, last(second), map[string]any{"decision": "leave", "reason": "workspace-held", "detail": "engine says wait"})
	wantLine(t, last(answerTestSession), map[string]any{"decision": "cant-tell", "reason": "answer-timeout", "detail": "pass budget spent"})
	// A kept hold survives a pass that couldn't ask about it.
	if st := f.state(t); st.AnswerHold == nil {
		t.Error("a budget skip dropped the first session's kept hold")
	}
}

// guideExample returns the fenced block that follows the marker
// "<!-- example: name -->" in the session-watcher guide.
func guideExample(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "session-watcher.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(data), "<!-- example: "+name+" -->\n")
	if !ok {
		t.Fatalf("the guide has no example %s", name)
	}
	fence, rest, ok := strings.Cut(after, "\n")
	if !ok || !strings.HasPrefix(fence, "```") {
		t.Fatalf("example %s isn't followed by a fenced block", name)
	}
	body, _, ok := strings.Cut(rest, "\n```\n")
	if !ok {
		t.Fatalf("example %s's block isn't closed", name)
	}
	return body + "\n"
}

// TestAnswerGuideExampleWorks is step 7: the guide's example configuration
// and command, copied as written, hold a session while the hold file exists
// and let it go once the file is removed.
func TestAnswerGuideExampleWorks(t *testing.T) {
	f := newAnswerFixture(t, "")
	f.writeConfig(t, guideExample(t, "workspace-answers-config"))
	script := filepath.Join(f.root, ".niwa", "answers", "hold.sh")
	if err := os.WriteFile(script, []byte(guideExample(t, "workspace-answers-command")), 0o755); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(f.root, ".niwa", "answers", "hold")
	if err := os.WriteFile(hold, []byte(`waiting on the "release" review`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "workspace-held", "question": "leave-standing",
		"command": ".niwa/answers/hold.sh", "detail": "waiting on the release review", "answers": "[leave-standing=leave]"})
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "workspace-held", "question": "reason-gone",
		"detail": "waiting on the release review", "answers": "[reason-gone=standing]"})

	// An empty hold file still gives a reason.
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "workspace-held", "answers": "[reason-gone=standing]"})

	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[reason-gone=gone]"}, "question")

	// A new call with no hold file goes straight on.
	f.setCall(t, "toolu_01guide")
	wantLine(t, f.pass(t), map[string]any{"decision": "act", "reason": "nobody-there", "answers": "[leave-standing=go]"})
}

// assertChildGone fails when the pid recorded in path is still a live
// process: the timeout's kill must take the command's whole process group.
func assertChildGone(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the child's pid wasn't recorded: %v", err)
	}
	pid := strings.TrimSpace(string(data))
	deadline := time.Now().Add(2 * time.Second)
	for {
		status, err := os.ReadFile("/proc/" + pid + "/stat")
		// A killed child that init hasn't reaped yet shows as a zombie.
		if err != nil || strings.Contains(string(status), ") Z ") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the forked child %s outlived the timeout", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
