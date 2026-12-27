package observe

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestStillStands holds the look right before a stop to the dialog the pass
// decided on. Package cli's act tests go through the rest of what can change
// about a permission prompt; ReadPrompt's own tests hold what it refuses.
func TestStillStands(t *testing.T) {
	const prompt, question = ClassPermissionPrompt, ClassQuestionDialog
	for name, tc := range map[string]struct {
		class  Class
		calls  []string // open at the pass
		now    []string // open at the look
		word   string
		change func(*promptRecords)
		want   DecisionReason
	}{
		"the same prompt":              {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_1 Bash"}, word: "permission prompt"},
		"another prompt":               {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_2 Bash"}, word: "permission prompt", want: WhyDialogChanged},
		"a prompt that is a question":  {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_1 Bash"}, word: "input needed", want: WhyDialogChanged},
		"a prompt and no dialog now":   {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_1 Bash"}, want: WhyDialogChanged},
		"a prompt with an open choice": {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_q AskUserQuestion"}, word: "permission prompt", want: WhyQuestionOpen},
		"a word niwa doesn't know":     {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_1 Bash"}, word: "worker request", want: WhyWaitWordUnknown},
		"a status time that moved": {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_1 Bash"}, word: "permission prompt",
			change: func(p *promptRecords) { p.record(sessA, atPrompt, nextTime, unwatched) }, want: WhyDialogChanged},
		"a prompt with lines of other kinds after the call": {class: prompt, calls: []string{"toolu_1 Bash"}, now: []string{"toolu_1 Bash"}, word: "permission prompt", change: addOtherKinds},

		"the same question":                                   {class: question, calls: []string{"toolu_q AskUserQuestion"}, now: []string{"toolu_q AskUserQuestion"}, word: "input needed"},
		"another question":                                    {class: question, calls: []string{"toolu_q AskUserQuestion"}, now: []string{"toolu_r AskUserQuestion"}, word: "input needed", want: WhyDialogChanged},
		"a question that is a prompt":                         {class: question, calls: []string{"toolu_q AskUserQuestion"}, now: []string{"toolu_1 Bash"}, word: "permission prompt", want: WhyDialogChanged},
		"a dialog with no call, still":                        {class: question, word: "dialog open"},
		"another dialog with no call":                         {class: question, word: "dialog open", change: func(p *promptRecords) { p.record(sessA, atPrompt, nextTime) }, want: WhyDialogChanged},
		"no call and no status record":                        {class: question, word: "dialog open", change: func(p *promptRecords) { _ = os.Remove(p.recordFile(sessA)) }, want: WhyStatusRecordUndecided},
		"a next question, the same call":                      {class: question, calls: []string{"toolu_1 Agent"}, now: []string{"toolu_1 Agent"}, word: "input needed", change: func(p *promptRecords) { p.record(sessA, atPrompt, nextTime) }, want: WhyDialogChanged},
		"a call and no status record":                         {class: question, calls: []string{"toolu_q AskUserQuestion"}, now: []string{"toolu_q AskUserQuestion"}, word: "input needed", change: func(p *promptRecords) { _ = os.Remove(p.recordFile(sessA)) }, want: WhyStatusRecordUndecided},
		"a dialog with no call, asked":                        {class: question, now: []string{"toolu_q AskUserQuestion"}, word: "dialog open", want: WhyDialogChanged},
		"a question with no transcript":                       {class: question, calls: []string{"toolu_q AskUserQuestion"}, word: "input needed", change: func(p *promptRecords) { _ = os.Remove(p.transcript(sessA)) }, want: WhyOpenCallsUnreadable},
		"a question, a word nobody knows":                     {class: question, calls: []string{"toolu_q AskUserQuestion"}, now: []string{"toolu_q AskUserQuestion"}, word: "worker request", want: WhyWaitWordUnknown},
		"a question with lines of other kinds after the call": {class: question, calls: []string{"toolu_q AskUserQuestion"}, now: []string{"toolu_q AskUserQuestion"}, word: "input needed", change: addOtherKinds},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPromptRecords(t)
			p.stand(sessA)
			p.open(sessA, tc.calls...)
			req := UnstickRequest{Class: tc.class}
			if tc.class == ClassPermissionPrompt {
				req.PromptID = p.identity(sessA)
			} else {
				req.PromptID = QuestionID(PromptSources{PID: promptPID(sessA), Session: sessA, SessionsDir: p.sessions})
				if len(tc.calls) > 0 {
					req.CallID, _, _ = strings.Cut(tc.calls[0], " ")
				}
			}
			p.open(sessA, tc.now...)
			if tc.change != nil {
				tc.change(p)
			}
			got := StillStands(req, PromptSources{WaitingFor: tc.word, PID: promptPID(sessA), Session: sessA, Recorded: sessA,
				Transcript: p.transcript(sessA), JobsDir: p.jobs, SessionsDir: p.sessions})
			if got != tc.want {
				t.Errorf("StillStands = %q, want %q", got, tc.want)
			}
		})
	}
}

// addOtherKinds ends sessA's transcript with lines that are no turn. A call
// one of them names is none of the session's.
func addOtherKinds(p *promptRecords) {
	p.write(p.transcript(sessA), readText(p.t, p.transcript(sessA))+
		`{"type":"bridge-session","sessionId":"s1","bridgeSessionId":"cse_fixture","lastSequenceNum":16}`+"\n"+
		`{"type":"api-request-blob","sessionId":"s1","hash":"h1","message":"{\"content\":[{\"type\":\"tool_use\",\"id\":\"toolu_x\"}]}"}`+"\n")
}

// TestAnUnknownPromptNeverStillStands refuses a request with no identity, such
// as one a pass that couldn't tell the prompt would make.
func TestAnUnknownPromptNeverStillStands(t *testing.T) {
	p := newPromptRecords(t)
	p.stand(sessA)
	got := StillStands(UnstickRequest{Class: ClassPermissionPrompt}, PromptSources{WaitingFor: waitingPermissionPrompt, PID: promptPID(sessA),
		Session: sessA, Recorded: sessA, Transcript: p.transcript(sessA), JobsDir: p.jobs, SessionsDir: p.sessions})
	if got != WhyDialogChanged {
		t.Errorf("StillStands = %q, want %q", got, WhyDialogChanged)
	}
	// A question whose status record gave the pass no time comes with none.
	p.open(sessA)
	got = StillStands(UnstickRequest{Class: ClassQuestionDialog}, PromptSources{WaitingFor: "dialog open", PID: promptPID(sessA),
		Session: sessA, Recorded: sessA, Transcript: p.transcript(sessA), JobsDir: p.jobs, SessionsDir: p.sessions})
	if got != WhyStatusRecordUndecided {
		t.Errorf("a question with no identity: StillStands = %q, want %q", got, WhyStatusRecordUndecided)
	}
}

// TestAnActKnowsTheDialogItsPassSaw hands the act the prompt's identity, and
// for a question its own and its call, in a workspace that answers no questions too.
func TestAnActKnowsTheDialogItsPassSaw(t *testing.T) {
	t.Run("a permission prompt", func(t *testing.T) {
		h := newActHarness(t, delivered, nil)
		pass(t, h.w)
		h.waitAct(t)
		if reqs := h.f.requests(); len(reqs) != 1 || reqs[0].PromptID != h.identity(sessA) {
			t.Fatalf("requests = %+v, want one with the prompt's identity", reqs)
		}
	})
	t.Run("a question", func(t *testing.T) {
		h, clock := newPassHarness(t, delivered)
		h.open(sessA, "toolu_q AskUserQuestion")
		h.r.listing = runner.Listing{Rows: []runner.Row{promptRowOf(sessA, "input needed")}}
		pass(t, h.w)
		clock.add(11 * time.Minute)
		pass(t, h.w)
		h.waitAct(t)
		want := QuestionID(PromptSources{PID: promptPID(sessA), Session: sessA, SessionsDir: h.sessions})
		if reqs := h.f.requests(); len(reqs) != 1 || reqs[0].Class != ClassQuestionDialog || reqs[0].CallID != "toolu_q" || want == "" || reqs[0].PromptID != want {
			t.Fatalf("requests = %+v, want one on the question's call with the identity %q", reqs, want)
		}
	})
}

// TestAQuestionWithNoCallIsKnownByItsTime hands the act the identity of the
// dialog this pass saw, not of the one the wait began with: a question that
// follows another shares its wait.
func TestAQuestionWithNoCallIsKnownByItsTime(t *testing.T) {
	h, clock := newPassHarness(t, delivered)
	h.open(sessA)
	h.record(sessA, `"status":"waiting","waitingFor":"dialog open"`, firstTime)
	h.r.listing = runner.Listing{Rows: []runner.Row{promptRowOf(sessA, "dialog open")}}
	pass(t, h.w)
	h.record(sessA, `"status":"waiting","waitingFor":"dialog open"`, nextTime)
	clock.add(11 * time.Minute)
	pass(t, h.w)
	h.waitAct(t)
	want := QuestionID(PromptSources{PID: promptPID(sessA), Session: sessA, SessionsDir: h.sessions})
	if reqs := h.f.requests(); len(reqs) != 1 || reqs[0].CallID != "" || want == "" || reqs[0].PromptID != want {
		t.Fatalf("requests = %+v, want one with the identity %q", reqs, want)
	}
}

// TestADialogThatChangedDoesntCountAsAnAct gives the host's entry back when the
// look right before the stop refused the act, so sessions whose prompts keep
// changing can't use up the hourly limit.
func TestADialogThatChangedDoesntCountAsAnAct(t *testing.T) {
	for _, why := range []DecisionReason{WhyDialogChanged, WhyWaitWordUnknown} {
		t.Run(string(why), func(t *testing.T) {
			h, clock := newPassHarness(t, refusedWith(why))
			h.actAndSettle(t, clock)
			h.wantActs(t, armAt)
			if lines := decisionLines(t, h.home, sessA); len(lines) != 1 || lines[0]["reason"] != string(why) {
				t.Errorf("lines = %v, want one with %s", lineWords(lines), why)
			}
		})
	}
}
