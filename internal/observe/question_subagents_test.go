package observe

import (
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// besideSubagents puts sessA at a question of its subagent a, with a subagent b
// at work on a Bash call.
func besideSubagents(p *promptRecords, tool string) {
	p.ask(sessA)
	p.subagent(sessA, "a", armAt, "toolu_a "+tool)
	p.subagent(sessA, "b", armAt, "toolu_b Bash")
	p.job(sessA, agentsInFlight("a", "b"))
}

// answered answers call id of session's subagent agent.
func (p *promptRecords) answered(session, agent, id string) {
	p.t.Helper()
	p.write(p.agentFile(session, agent), readText(p.t, p.agentFile(session, agent))+resultLine(id))
}

// questionSources are where to read about session's question, which the listing
// names "input needed".
func (p *promptRecords) questionSources(session string) PromptSources {
	return PromptSources{WaitingFor: "input needed", PID: promptPID(session), Session: session, Recorded: session,
		Transcript: p.transcript(session), JobsDir: p.jobs, SessionsDir: p.sessions}
}

// TestAQuestionOfASubagentStillStands holds the look right before a stop to the
// subagent's question the pass saw, whatever else happened since. Claude Code
// can leave the status time as it was when one of two dialogs is answered, so
// it stays the same in every case that doesn't say otherwise.
//
// Three orders of events have no case here:
//   - A change between the pass's own reads can't lead to a wrong stop: the last
//     look reads everything again, so an identity put together from two dialogs
//     matches only if each part still holds, and then the question the pass read
//     is still the only one open.
//   - A change after the subagents' transcripts and before the status record is
//     seen by its time, since the record is read last. If the time doesn't move,
//     it is the case the guide names as open: a subagent asks after its
//     transcript was read.
//   - A new session id is refused whatever the dialog is; in internal/cli
//     TestAnActOnAContinuedSessionIsRefusedBeforeTheStop holds that at permission
//     prompts. A new process has a status record of its own, with its own time,
//     and one that comes up while the act runs is refused by the retask code
//     every act goes through (TestRetaskRechecksBeforeStop).
func TestAQuestionOfASubagentStillStands(t *testing.T) {
	for _, tool := range []string{"AskUserQuestion", "ExitPlanMode"} {
		for name, tc := range map[string]struct {
			change func(*promptRecords)
			want   DecisionReason
		}{
			"nothing changed": {func(*promptRecords) {}, ""},
			"another subagent's ordinary call gives way to the next": {func(p *promptRecords) {
				p.subagent(sessA, "b", armAt, "toolu_c Bash")
			}, ""},
			"another subagent's ordinary call ends": {func(p *promptRecords) { p.answered(sessA, "b", "toolu_b") }, ""},
			"another subagent starts": {func(p *promptRecords) {
				p.subagent(sessA, "c", armAt, "toolu_c Bash")
				p.job(sessA, agentsInFlight("a", "b", "c"))
			}, ""},
			"it is answered": {func(p *promptRecords) { p.answered(sessA, "a", "toolu_a") }, WhyOpenCallsUnreadable},
			"it is answered and another subagent asks": {func(p *promptRecords) {
				p.answered(sessA, "a", "toolu_a")
				p.subagent(sessA, "b", armAt, "toolu_q "+tool)
			}, WhyDialogChanged},
			"it is answered and its subagent asks again": {func(p *promptRecords) {
				p.subagent(sessA, "a", armAt, "toolu_q "+tool)
			}, WhyDialogChanged},
			"it is answered and the session asks": {func(p *promptRecords) {
				p.answered(sessA, "a", "toolu_a")
				p.open(sessA, "toolu_q "+tool)
			}, WhyDialogChanged},
			"another subagent asks too": {func(p *promptRecords) {
				p.subagent(sessA, "b", armAt, "toolu_q "+tool)
			}, WhySubagentBesideCall},
			"its subagent has a second question open": {func(p *promptRecords) {
				p.subagent(sessA, "a", armAt, "toolu_a "+tool, "toolu_q "+tool)
			}, WhySubagentBesideCall},
			"its subagent is cancelled and another subagent asks": {func(p *promptRecords) {
				p.job(sessA, agentsInFlight("b"))
				p.subagent(sessA, "b", armAt, "toolu_q "+tool)
			}, WhySubagentBesideCall},
			"the status record names another session": {func(p *promptRecords) {
				p.write(p.recordFile(sessA), `{"sessionId":"another",`+atQuestion+`,`+firstTime+`,`+unwatched+`}`)
			}, WhyStatusRecordUndecided},
			"the session asks too": {func(p *promptRecords) { p.open(sessA, "toolu_q "+tool) }, WhySubagentBesideCall},
			"another subagent's transcript can't be read": {func(p *promptRecords) {
				p.write(p.agentFile(sessA, "b"), "{\n")
			}, WhyOpenCallsUnreadable},
			"the job state is gone": {func(p *promptRecords) { remove(p.t, p.jobFile(sessA)) }, WhyOpenCallsUnreadable},
			"the job state no longer says who is at work": {func(p *promptRecords) {
				p.job(sessA, needsApprove)
			}, WhyOpenCallsUnreadable},
			"a permission prompt comes up in the status record alone": {func(p *promptRecords) {
				p.record(sessA, atPrompt, firstTime, unwatched)
			}, WhyStatusRecordUndecided},
			"a sandbox request comes up in the status record alone": {func(p *promptRecords) {
				p.record(sessA, `"status":"waiting","waitingFor":"sandbox request"`, firstTime, unwatched)
			}, WhyStatusRecordUndecided},
			"the status record says busy": {func(p *promptRecords) {
				p.record(sessA, `"status":"busy","waitingFor":"input needed"`, firstTime, unwatched)
			}, WhyStatusRecordUndecided},
			"the status record names another kind of question": {func(p *promptRecords) {
				p.record(sessA, `"status":"waiting","waitingFor":"goal proposal"`, firstTime, unwatched)
			}, WhyDialogChanged},
			"the status time moves": {func(p *promptRecords) { p.record(sessA, atQuestion, nextTime, unwatched) }, WhyDialogChanged},
		} {
			t.Run(tool+", "+name, func(t *testing.T) {
				p := newPromptRecords(t)
				besideSubagents(p, tool)
				req := UnstickRequest{Class: ClassQuestionDialog, PromptID: p.question(sessA, "input needed")}
				tc.change(p)
				if got := StillStands(req, p.questionSources(sessA)); got != tc.want {
					t.Errorf("StillStands = %q, want %q", got, tc.want)
				}
			})
		}
	}
}

// TestAQuestionIsLeftWhileAnAgentAtWorkHasNoTranscript: the job state shows a
// subagent at work whose transcript niwa can't find, so the question that
// stands now may be its own.
func TestAQuestionIsLeftWhileAnAgentAtWorkHasNoTranscript(t *testing.T) {
	p := newPromptRecords(t)
	besideSubagents(p, "AskUserQuestion")
	req := UnstickRequest{Class: ClassQuestionDialog, PromptID: p.question(sessA, "input needed")}
	p.job(sessA, agentsInFlight("a", "b", "c"))
	if got := StillStands(req, p.questionSources(sessA)); got != WhyOpenCallsUnreadable {
		t.Errorf("StillStands = %q, want %q", got, WhyOpenCallsUnreadable)
	}
}

// TestTheSessionsOwnQuestionBesideSubagents holds the session's own question to
// the same rule: only another question beside it, or one niwa can't rule out,
// leaves it.
func TestTheSessionsOwnQuestionBesideSubagents(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*promptRecords)
		want   DecisionReason
	}{
		"a subagent goes on working": {func(p *promptRecords) { p.subagent(sessA, "a", armAt, "toolu_c Bash") }, ""},
		"a subagent asks too": {func(p *promptRecords) {
			p.subagent(sessA, "a", armAt, "toolu_a AskUserQuestion")
		}, WhySubagentBesideCall},
		"it is answered and a subagent asks": {func(p *promptRecords) {
			p.open(sessA)
			p.subagent(sessA, "a", armAt, "toolu_a AskUserQuestion")
		}, WhyDialogChanged},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPromptRecords(t)
			p.ask(sessA, "toolu_q AskUserQuestion")
			p.subagent(sessA, "a", armAt, "toolu_b Bash")
			p.job(sessA, agentsInFlight("a"))
			req := UnstickRequest{Class: ClassQuestionDialog, CallID: "toolu_q", PromptID: p.question(sessA, "input needed")}
			tc.change(p)
			if got := StillStands(req, p.questionSources(sessA)); got != tc.want {
				t.Errorf("StillStands = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAPassLeavesAQuestionItCantTellApart decides about a question in the pass
// as the last look does, so niwa doesn't start an act on every pass only to
// refuse it. An alert about a question beside another says a person must answer.
func TestAPassLeavesAQuestionItCantTellApart(t *testing.T) {
	const leave, cantTell, wouldAct = DecisionLeave, DecisionCantTell, DecisionWouldAct
	for name, tc := range map[string]struct {
		change   func(*promptRecords)
		decision Decision
		reason   DecisionReason
		person   bool
	}{
		"one question": {func(*promptRecords) {}, wouldAct, WhyNobodyThere, false},
		"two subagents' questions": {func(p *promptRecords) {
			p.subagent(sessA, "b", armAt, "toolu_b AskUserQuestion")
		}, leave, WhySubagentBesideCall, true},
		"a question and a plan": {func(p *promptRecords) {
			p.subagent(sessA, "b", armAt, "toolu_b ExitPlanMode")
		}, leave, WhySubagentBesideCall, true},
		"the session's own beside a subagent's": {func(p *promptRecords) {
			p.open(sessA, "toolu_q AskUserQuestion")
		}, leave, WhySubagentBesideCall, true},
		"an agent at work with no transcript": {func(p *promptRecords) {
			p.job(sessA, agentsInFlight("a", "b", "c"))
		}, cantTell, WhyOpenCallsUnreadable, false},
		"more subagents waited for than seen": {func(p *promptRecords) {
			p.open(sessA, "toolu_1 Agent", "toolu_2 Agent", "toolu_3 Agent")
		}, cantTell, WhyOpenCallsUnreadable, false},
		"two subagents' ordinary calls": {func(p *promptRecords) {
			p.subagent(sessA, "a", armAt, "toolu_a mcp__x__y")
			p.subagent(sessA, "b", armAt, "toolu_b mcp__x__y")
		}, cantTell, WhyOpenCallsUnreadable, false},
		"an ordinary call of a subagent the job state doesn't show": {func(p *promptRecords) {
			p.subagent(sessA, "a", armAt, "toolu_a mcp__x__y")
			p.job(sessA, noneInFlight)
		}, cantTell, WhyOpenCallsUnreadable, false},
		"no call open, a subagent at work": {func(p *promptRecords) {
			p.answered(sessA, "a", "toolu_a")
			p.answered(sessA, "b", "toolu_b")
		}, cantTell, WhyOpenCallsUnreadable, false},
		"a status record at a permission prompt": {func(p *promptRecords) {
			p.record(sessA, atPrompt, firstTime, unwatched)
		}, cantTell, WhyStatusRecordUndecided, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newLeftPass(t)
			setTestRoute(t, p.home, true)
			send := &recordingSend{}
			p.w.cfg.Send, p.w.cfg.Host = send.send, "devbox"
			besideSubagents(p.promptRecords, "AskUserQuestion")
			tc.change(p.promptRecords)
			p.r.listing = runner.Listing{Rows: []runner.Row{promptRowOf(sessA, "input needed")}}

			decision, reason := p.last(t)
			if decision != string(tc.decision) || reason != string(tc.reason) {
				t.Errorf("decided %s %s, want %s %s", decision, reason, tc.decision, tc.reason)
			}
			p.clock.add(AlertRepeatEvery + time.Minute)
			pass(t, p.w)
			got := send.sent()
			if len(got) < 2 {
				t.Fatalf("sent %+v, want a first alert and a repeat", got)
			}
			for _, a := range got {
				if strings.Contains(a.Body, personMustAnswer) != tc.person {
					t.Errorf("%s alert: %q, says a person must answer: want %t", a.Kind, a.Body, tc.person)
				}
			}
		})
	}
}

// TestAQuestionWaitsWhileAnotherSubagentIsBetweenCalls: the session waits for
// two subagents, and the one that asks nothing has no call open just then. niwa
// can't rule out a question of its own, so it leaves this one, and acts once
// that subagent is finished.
func TestAQuestionWaitsWhileAnotherSubagentIsBetweenCalls(t *testing.T) {
	p := newLeftPass(t)
	besideSubagents(p.promptRecords, "AskUserQuestion")
	p.open(sessA, "toolu_1 Agent", "toolu_2 Agent")
	p.answered(sessA, "b", "toolu_b")
	p.r.listing = runner.Listing{Rows: []runner.Row{promptRowOf(sessA, "input needed")}}
	if decision, reason := p.last(t); decision != string(DecisionCantTell) || reason != string(WhyOpenCallsUnreadable) {
		t.Errorf("between calls: decided %s %s, want %s %s", decision, reason, DecisionCantTell, WhyOpenCallsUnreadable)
	}

	p.write(p.transcript(sessA), readText(t, p.transcript(sessA))+resultLine("toolu_2"))
	p.job(sessA, agentsInFlight("a"))
	if decision, reason := p.last(t); decision != string(DecisionWouldAct) || reason != string(WhyNobodyThere) {
		t.Errorf("finished: decided %s %s, want %s %s", decision, reason, DecisionWouldAct, WhyNobodyThere)
	}
}
