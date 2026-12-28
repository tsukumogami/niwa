package observe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// leftPass is a watcher over sessA at a permission prompt, on a host where
// acting is off, so a prompt the table lets through reads would-act.
type leftPass struct {
	*promptRecords
	home  string
	w     *Watcher
	r     *fakeReader
	clock *passClock
	log   strings.Builder
}

func newLeftPass(t *testing.T) *leftPass {
	t.Helper()
	p := &leftPass{promptRecords: newPromptRecords(t), home: testHome(t, sessA), clock: &passClock{t: armAt}}
	p.r = &fakeReader{listing: runner.Listing{Rows: []runner.Row{p.stand(sessA)}}}
	cfg := Config{Home: p.home, Reader: p.r, PID: 77, Now: p.clock.now, Log: &p.log,
		Facts:        func(Marker, time.Time) SessionFacts { return readFacts() },
		ProcessStart: func(int) time.Time { return armAt.Add(-time.Hour) },
	}
	p.use(&cfg)
	p.w = NewWatcher(cfg, "v")
	return p
}

func (p *leftPass) waitsFor(word string) {
	p.r.listing = runner.Listing{Rows: []runner.Row{promptRowOf(sessA, word)}}
}

// last is the decision line of a pass eleven minutes after a first one, both
// over the same records.
func (p *leftPass) last(t *testing.T) (decision, reason string) {
	t.Helper()
	pass(t, p.w)
	p.clock.add(11 * time.Minute)
	return p.pass(t)
}

// pass makes one pass and is its decision line.
func (p *leftPass) pass(t *testing.T) (decision, reason string) {
	t.Helper()
	pass(t, p.w)
	lines := decisionLines(t, p.home, sessA)
	if len(lines) == 0 {
		t.Fatal("no decision was made about the prompt")
	}
	l := lines[len(lines)-1]
	return l["decision"].(string), l["reason"].(string)
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// TestAPromptIsMovedOnlyWhenEveryRecordAgrees passes twice over sessA at a
// permission prompt, with one thing about its records changed per case. A
// case with no reason is a prompt that is still moved.
func TestAPromptIsMovedOnlyWhenEveryRecordAgrees(t *testing.T) {
	const own, sub = "toolu_1 Bash", "toolu_s1 Bash"
	cases := map[string]struct {
		set  func(t *testing.T, p *leftPass)
		want DecisionReason
	}{
		"a plain prompt": {func(*testing.T, *leftPass) {}, ""},
		"needs alone, with no word of a question": {func(_ *testing.T, p *leftPass) {
			p.job(sessA, `"needs":"which one?"`, noneInFlight)
		}, ""},
		"no fan while no subagent is counted, and no needs": {func(_ *testing.T, p *leftPass) { p.job(sessA, noneInFlight) }, ""},
		"a finished subagent": {func(_ *testing.T, p *leftPass) {
			p.job(sessA, noneInFlight, `"fan":[{"id":"a1","kind":"agent","startedAt":1,"doneAt":2}]`)
		}, ""},
		"two of the session's own calls": {func(_ *testing.T, p *leftPass) { p.open(sessA, own, "toolu_2 Write") }, ""},

		// Questions.
		"a question alone":            {func(_ *testing.T, p *leftPass) { p.open(sessA, "toolu_1 AskUserQuestion") }, WhyQuestionOpen},
		"a plan alone":                {func(_ *testing.T, p *leftPass) { p.open(sessA, "toolu_1 ExitPlanMode") }, WhyQuestionOpen},
		"a question behind a command": {func(_ *testing.T, p *leftPass) { p.open(sessA, own, "toolu_2 AskUserQuestion") }, WhyQuestionOpen},
		"a question a subagent asks": {func(_ *testing.T, p *leftPass) {
			p.open(sessA)
			p.subagent(sessA, "a1", armAt, "toolu_s1 AskUserQuestion")
		}, WhyQuestionOpen},
		"a question, and an unreadable subagent": {func(_ *testing.T, p *leftPass) {
			p.open(sessA, "toolu_1 AskUserQuestion")
			p.write(p.agentFile(sessA, "a1"), "junk\n")
		}, WhyQuestionOpen},
		"needsAsk in the job state":       {func(_ *testing.T, p *leftPass) { p.job(sessA, `"needsAsk":{"q":1}`, noneInFlight) }, WhyQuestionRecorded},
		"a block record in the job state": {func(_ *testing.T, p *leftPass) { p.job(sessA, `"block":{"kind":"x"}`, noneInFlight) }, WhyQuestionRecorded},
		"a sandbox request over a question": {func(_ *testing.T, p *leftPass) {
			p.waitsFor("sandbox request")
			p.open(sessA, "toolu_1 AskUserQuestion")
		}, WhyQuestionOpen},
		"a sandbox request with no question":        {func(_ *testing.T, p *leftPass) { p.waitsFor("sandbox request") }, WhySandboxRequest},
		"a sandbox request nothing more is read of": {func(t *testing.T, p *leftPass) { p.waitsFor("sandbox request"); remove(t, p.jobFile(sessA)) }, WhySandboxRequest},

		// Open calls.
		"no open call": {func(_ *testing.T, p *leftPass) { p.open(sessA) }, WhyNoOpenCall},

		"a line that doesn't decode after the call": {func(_ *testing.T, p *leftPass) {
			p.write(p.transcript(sessA), readText(p.t, p.transcript(sessA))+`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_q","na`+"\n")
		}, WhyOpenCallsUnreadable},
		"a line of an unknown form after the call": {func(_ *testing.T, p *leftPass) {
			p.write(p.transcript(sessA), readText(p.t, p.transcript(sessA))+`{"type":"assistant","message":{"content":{"question":"toolu_q"}}}`+"\n")
		}, WhyOpenCallsUnreadable},

		// Subagents.
		"a subagent's prompt": {func(_ *testing.T, p *leftPass) {
			p.open(sessA)
			p.subagent(sessA, "a1", armAt, sub)
			p.job(sessA, agentsInFlight("a1"))
		}, ""},
		"a subagent's prompt under the session's agent call": {func(_ *testing.T, p *leftPass) {
			p.open(sessA, "toolu_1 Agent")
			p.subagent(sessA, "a1", armAt, sub)
			p.job(sessA, agentsInFlight("a1"))
		}, ""},
		"a subagent's prompt, another at work": {func(_ *testing.T, p *leftPass) {
			p.open(sessA)
			p.subagent(sessA, "a1", armAt, sub)
			p.write(p.agentFile(sessA, "a2"), `{"type":"user","isSidechain":true,"uuid":"s","message":{"content":"go"}}`+"\n")
			p.job(sessA, agentsInFlight("a1", "a2"))
		}, ""},
		"two subagents' calls": {func(_ *testing.T, p *leftPass) {
			p.open(sessA)
			p.subagent(sessA, "a1", armAt, sub)
			p.subagent(sessA, "a2", armAt, "toolu_s2 Bash")
			p.job(sessA, agentsInFlight("a1", "a2"))
		}, WhySubagentBesideCall},
		"two calls of one subagent": {func(_ *testing.T, p *leftPass) {
			p.open(sessA)
			p.subagent(sessA, "a1", armAt, sub, "toolu_s2 Bash")
			p.job(sessA, agentsInFlight("a1"))
		}, WhySubagentBesideCall},
		"a subagent's call beside the session's": {func(_ *testing.T, p *leftPass) {
			p.subagent(sessA, "a1", armAt, sub)
			p.job(sessA, agentsInFlight("a1"))
		}, WhySubagentBesideCall},
		"a subagent's call from before the process": {func(_ *testing.T, p *leftPass) {
			p.subagent(sessA, "a1", armAt.Add(-2*time.Hour), sub)
		}, ""},
		"a subagent's call with no time": {func(_ *testing.T, p *leftPass) {
			p.subagent(sessA, "a1", armAt, sub)
			body, _ := os.ReadFile(p.agentFile(sessA, "a1"))
			p.write(p.agentFile(sessA, "a1"), strings.Replace(string(body), `"timestamp"`, `"at"`, 1))
		}, WhySubagentBesideCall},
		"a subagent at work with no transcript": {func(_ *testing.T, p *leftPass) { p.job(sessA, agentsInFlight("a1")) }, WhyOpenCallsUnreadable},
		"an agent call and no subagent's":       {func(_ *testing.T, p *leftPass) { p.open(sessA, "toolu_1 Agent") }, WhyOpenCallsUnreadable},
		"an older agent call and no subagent's": {func(_ *testing.T, p *leftPass) { p.open(sessA, own, "toolu_2 Task") }, WhyOpenCallsUnreadable},
		"two agent calls and one subagent's": {func(_ *testing.T, p *leftPass) {
			p.open(sessA, "toolu_1 Agent", "toolu_2 Agent")
			p.subagent(sessA, "a1", armAt, sub)
			p.job(sessA, `"inFlight":{"tasks":2,"kinds":["local_agent","local_bash"]},"fan":[{"id":"a1","kind":"agent"}]`)
		}, WhyOpenCallsUnreadable},
		"three agent calls and two subagents'": {func(_ *testing.T, p *leftPass) {
			p.open(sessA, "toolu_1 Agent", "toolu_2 Agent", "toolu_3 Agent")
			p.subagent(sessA, "a1", armAt, sub)
			p.subagent(sessA, "a2", armAt, "toolu_s2 Bash")
			p.job(sessA, agentsInFlight("a1", "a2"))
		}, WhySubagentBesideCall},
		"work of a kind niwa doesn't know": {func(_ *testing.T, p *leftPass) {
			p.job(sessA, `"inFlight":{"tasks":1,"kinds":["local_other"]}`)
		}, WhyOpenCallsUnreadable},
		"a call answered before the open one": {func(_ *testing.T, p *leftPass) {
			p.write(p.transcript(sessA), callTurn("turn-0", false, armAt, "toolu_0 Bash")+resultLine("toolu_0")+callTurn("turn-1", false, armAt, own))
		}, ""},
		"a subagent's answered call before its open one": {func(_ *testing.T, p *leftPass) {
			p.open(sessA)
			p.write(p.agentFile(sessA, "a1"), callTurn("s-0", true, armAt, "toolu_s0 Bash")+resultLine("toolu_s0")+callTurn("s-1", true, armAt, sub))
			p.job(sessA, agentsInFlight("a1"))
		}, ""},
		"a subagent's transcript in no known form": {func(_ *testing.T, p *leftPass) {
			p.write(p.agentFile(sessA, "a1"), `{"kind":"new"}`+"\n")
		}, WhyOpenCallsUnreadable},
		"a subagent's transcript too large": {func(t *testing.T, p *leftPass) {
			// Nothing in it settles what is open, however far back one reads.
			p.write(p.agentFile(sessA, "a1"), `{"type":"system"}`+"\n")
			if err := os.Truncate(p.agentFile(sessA, "a1"), sources.PendingMaxBytes+1); err != nil {
				t.Fatal(err)
			}
		}, WhyOpenCallsUnreadable},
		"a subagents folder that is a link": {func(t *testing.T, p *leftPass) {
			p.subagent(sessB, "a1", armAt, sub)
			if err := os.Mkdir(filepath.Join(p.proj, sessA), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(p.proj, sessB, "subagents"), filepath.Join(p.proj, sessA, "subagents")); err != nil {
				t.Fatal(err)
			}
		}, WhyOpenCallsUnreadable},
		"another session's calls in the same folder": {func(_ *testing.T, p *leftPass) {
			p.open(sessB, "toolu_9 AskUserQuestion")
			p.subagent(sessB, "a1", armAt, "toolu_s9 AskUserQuestion")
		}, ""},

		// Fields the act depends on.
		"no job state":                {func(t *testing.T, p *leftPass) { remove(t, p.jobFile(sessA)) }, WhyJobStateUnreadable},
		"a job state that isn't one":  {func(_ *testing.T, p *leftPass) { p.write(p.jobFile(sessA), "junk") }, WhyJobStateUnreadable},
		"a needsAsk of another type":  {func(_ *testing.T, p *leftPass) { p.job(sessA, `"needsAsk":7`, noneInFlight) }, WhyJobStateUnreadable},
		"a block of another type":     {func(_ *testing.T, p *leftPass) { p.job(sessA, `"block":7`, noneInFlight) }, WhyJobStateUnreadable},
		"no inFlight":                 {func(_ *testing.T, p *leftPass) { p.job(sessA, needsApprove) }, WhyOpenCallsUnreadable},
		"no kinds":                    {func(_ *testing.T, p *leftPass) { p.job(sessA, `"inFlight":{"tasks":0}`) }, WhyOpenCallsUnreadable},
		"no fan while one is counted": {func(_ *testing.T, p *leftPass) { p.job(sessA, `"inFlight":{"tasks":1,"kinds":["local_agent"]}`) }, WhyOpenCallsUnreadable},
		"no status record":            {func(t *testing.T, p *leftPass) { remove(t, p.recordFile(sessA)) }, WhyStatusRecordUndecided},
		"a record of another session": {func(_ *testing.T, p *leftPass) {
			p.write(p.recordFile(sessA), `{"sessionId":"`+sessB+`",`+atPrompt+`,`+firstTime+`,`+unwatched+`}`)
		}, WhyStatusRecordUndecided},
		"a record with no status": {func(_ *testing.T, p *leftPass) {
			p.record(sessA, `"waitingFor":"permission prompt"`, firstTime, unwatched)
		}, WhyStatusRecordUndecided},
		"a record with no waitingFor": {func(_ *testing.T, p *leftPass) { p.record(sessA, `"status":"waiting"`, firstTime, unwatched) }, WhyStatusRecordUndecided},
		"a record at another dialog": {func(_ *testing.T, p *leftPass) {
			p.record(sessA, `"status":"waiting","waitingFor":"input needed"`, firstTime, unwatched)
		}, WhyStatusRecordUndecided},
		"a record with no time":        {func(_ *testing.T, p *leftPass) { p.record(sessA, atPrompt, unwatched) }, WhyStatusRecordUndecided},
		"a time of another type":       {func(_ *testing.T, p *leftPass) { p.record(sessA, atPrompt, `"statusUpdatedAt":"now"`, unwatched) }, WhyStatusRecordUndecided},
		"no word on a terminal":        {func(_ *testing.T, p *leftPass) { p.record(sessA, atPrompt, firstTime) }, WhyTerminalAttached},
		"a terminal, as another value": {func(_ *testing.T, p *leftPass) { p.record(sessA, atPrompt, firstTime, `"unwatched":1`) }, WhyTerminalAttached},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := newLeftPass(t)
			tc.set(t, p)
			decision, reason := p.last(t)
			want, wantReason := string(DecisionWouldAct), string(WhyNobodyThere)
			if tc.want != "" {
				want, wantReason = string(refusalDecision(tc.want)), string(tc.want)
			}
			if decision != want || reason != wantReason {
				t.Fatalf("decided %s %s, want %s %s", decision, reason, want, wantReason)
			}
			for what, text := range map[string]string{"the record": recordText(t, p.home), "the log": p.log.String(), "the kept state": readText(t, filepath.Join(UnstickDir(p.home), sessA+".json"))} {
				if strings.Contains(text, callText) {
					t.Errorf("%s quotes a call:\n%s", what, text)
				}
			}
		})
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A prompt nobody will move is known as one before its ten minutes are over,
// so the first line and the first alert about it can say so.
func TestAPromptThatIsLeftSaysSoFromTheFirstPass(t *testing.T) {
	p := newLeftPass(t)
	p.open(sessA)
	p.subagent(sessA, "a1", armAt, "toolu_s1 Bash")
	p.subagent(sessA, "a2", armAt, "toolu_s2 Bash")
	p.job(sessA, agentsInFlight("a1", "a2"))
	pass(t, p.w)
	lines := decisionLines(t, p.home, sessA)
	if len(lines) != 1 || lines[0]["decision"] != string(DecisionLeave) || lines[0]["reason"] != string(WhySubagentBesideCall) {
		t.Fatalf("decision lines = %v", lines)
	}
}

// A session continued under a new id has its job state under the first one,
// which is read only when the pass is certain the two are one session.
func TestAContinuedSessionsPromptNeedsACertainID(t *testing.T) {
	for certain, want := range map[bool]DecisionReason{true: WhyTooSoon, false: WhyJobStateUnreadable} {
		p := newLeftPass(t)
		m := testMarker(sessA)
		m.RecordedID = sessB
		if err := WriteMarker(hostdir.ObserverWatchedDir(p.home), m); err != nil {
			t.Fatal(err)
		}
		remove(t, p.jobFile(sessA))
		p.write(p.jobFile(sessB), `{"sessionId":"`+sessB+`","resumeSessionId":"`+sessA+`",`+noneInFlight+`}`)
		p.w.cfg.CurrentID = func(m Marker) CurrentIDs {
			return CurrentIDs{Running: sessA, Recorded: sessB, Certain: certain}
		}
		pass(t, p.w)
		lines := decisionLines(t, p.home, sessA)
		if len(lines) != 1 || lines[0]["reason"] != string(want) {
			t.Errorf("certain %t: decision lines = %v, want %s", certain, lines, want)
		}
	}
}

// TestAPromptsIdentity changes one thing between two looks at a prompt.
func TestAPromptsIdentity(t *testing.T) {
	look := func(p *promptRecords) PromptLook {
		return ReadPrompt(PromptSources{WaitingFor: waitingPermissionPrompt, PID: promptPID(sessA), Session: sessA, Recorded: sessA,
			Transcript: p.transcript(sessA), JobsDir: p.jobs, SessionsDir: p.sessions, Started: armAt.Add(-time.Hour)})
	}
	for name, tc := range map[string]struct {
		change func(t *testing.T, p *promptRecords)
		same   bool
	}{
		"nothing":                       {func(*testing.T, *promptRecords) {}, true},
		"a terminal attached":           {func(_ *testing.T, p *promptRecords) { p.record(sessA, atPrompt, firstTime) }, true},
		"another order of the calls":    {func(_ *testing.T, p *promptRecords) { p.open(sessA, "toolu_2 Bash", "toolu_1 Bash") }, true},
		"another call":                  {func(_ *testing.T, p *promptRecords) { p.open(sessA, "toolu_3 Bash") }, false},
		"one call fewer":                {func(_ *testing.T, p *promptRecords) { p.open(sessA, "toolu_1 Bash") }, false},
		"the status's time":             {func(_ *testing.T, p *promptRecords) { p.record(sessA, atPrompt, nextTime, unwatched) }, false},
		"a subagent's call":             {func(_ *testing.T, p *promptRecords) { p.subagent(sessA, "a1", armAt, "toolu_s1 Bash") }, false},
		"the record gone":               {func(t *testing.T, p *promptRecords) { remove(t, p.recordFile(sessA)) }, false},
		"no time":                       {func(_ *testing.T, p *promptRecords) { p.record(sessA, atPrompt, unwatched) }, false},
		"the transcript gone":           {func(t *testing.T, p *promptRecords) { remove(t, p.transcript(sessA)) }, false},
		"a subagent niwa can't look at": {func(_ *testing.T, p *promptRecords) { p.job(sessA, agentsInFlight("a1")) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPromptRecords(t)
			p.stand(sessA)
			p.open(sessA, "toolu_1 Bash", "toolu_2 Bash")
			first := look(p)
			if first.Refusal != "" || first.ID == "" {
				t.Fatalf("first look = %+v", first)
			}
			tc.change(t, p)
			second := look(p)
			if got := SamePrompt(first.ID, second.ID); got != tc.same {
				t.Errorf("same = %t, want %t: %+v then %+v", got, tc.same, first, second)
			}
			if second.ID == "" && second.Refusal == "" {
				t.Error("a prompt niwa can't tell apart has no refusal")
			}
		})
	}
	if SamePrompt("", "") {
		t.Error("two prompts niwa can't tell are taken for the same")
	}
}
