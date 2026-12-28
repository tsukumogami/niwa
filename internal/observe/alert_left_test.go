package observe

import (
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestAnAlertSaysAPersonMustAnswer holds the first alert and a repeat about a
// prompt with a subagent's call beside another to saying that niwa won't act
// on it, with the session's text withheld too, and every other alert to not
// saying it.
func TestAnAlertSaysAPersonMustAnswer(t *testing.T) {
	besideAnother := func(p *leftPass) {
		p.open(sessA)
		p.subagent(sessA, "a1", armAt, "toolu_s1 Bash")
		p.subagent(sessA, "a2", armAt, "toolu_s2 Bash")
		p.job(sessA, agentsInFlight("a1", "a2"))
	}
	for name, tc := range map[string]struct {
		change   func(*leftPass)
		withhold bool
		want     bool
	}{
		"text included":            {besideAnother, false, true},
		"text withheld":            {besideAnother, true, true},
		"a prompt niwa may act on": {func(*leftPass) {}, true, false},
		"one subagent's prompt": {func(p *leftPass) {
			p.open(sessA)
			p.subagent(sessA, "a1", armAt, "toolu_s1 Bash")
			p.job(sessA, agentsInFlight("a1"))
		}, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newLeftPass(t)
			setTestRoute(t, p.home, tc.withhold)
			send := &recordingSend{}
			p.w.cfg.Send, p.w.cfg.Host = send.send, "devbox"
			tc.change(p)
			pass(t, p.w)
			p.clock.add(AlertRepeatEvery + time.Minute)
			pass(t, p.w)
			got := send.sent()
			if len(got) != 2 || got[0].Kind != AlertFirst || got[1].Kind != AlertRepeat {
				t.Fatalf("sent %+v, want a first alert and a repeat", got)
			}
			for _, a := range got {
				if strings.Contains(a.Body, personMustAnswer) != tc.want {
					t.Errorf("%s alert: %q, says a person must answer: want %t", a.Kind, a.Body, tc.want)
				}
				if tc.withhold && strings.Contains(a.Title+a.Body, callText) {
					t.Errorf("%s alert quotes a call: %q", a.Kind, a.Body)
				}
			}
		})
	}
}

// TestTheFirstAlertSaysAPersonMustAnswerOverAGrownTranscript holds the first
// alert to it in a pass that decides nothing yet: the session's own transcript
// grew since the last pass, with no call of its own open, so only the status
// record names the prompt.
func TestTheFirstAlertSaysAPersonMustAnswerOverAGrownTranscript(t *testing.T) {
	p := newLeftPass(t)
	setTestRoute(t, p.home, true)
	send := &recordingSend{}
	p.w.cfg.Send, p.w.cfg.Host = send.send, "devbox"
	working := promptRowOf(sessA, "")
	working.Status = "busy"
	p.open(sessA)
	p.r.listing = runner.Listing{Rows: []runner.Row{working}}
	pass(t, p.w)

	p.write(p.transcript(sessA), readText(t, p.transcript(sessA))+callTurn("turn-1", false, armAt, "toolu_1 Agent")+resultLine("toolu_1"))
	p.subagent(sessA, "a1", armAt, "toolu_s1 Bash")
	p.subagent(sessA, "a2", armAt, "toolu_s2 Bash")
	p.job(sessA, agentsInFlight("a1", "a2"))
	p.waitsFor("permission prompt")
	p.clock.add(time.Minute)
	if decision, reason := p.pass(t); reason != string(WhyTranscriptUndecided) {
		t.Fatalf("decided %s %s, want a pass that decides nothing", decision, reason)
	}
	got := send.sent()
	if len(got) != 1 || got[0].Kind != AlertFirst || !strings.Contains(got[0].Body, personMustAnswer) {
		t.Fatalf("sent %+v, want a first alert that says a person must answer", got)
	}
}

// TestAClearedAlertAsksNobodyToAnswer leaves the sentence out once the wait is
// over.
func TestAClearedAlertAsksNobodyToAnswer(t *testing.T) {
	a := alertText(alertDue{session: sessA, kind: AlertCleared, class: ClassPermissionPrompt}, passEntry{leftToPerson: true}, "devbox", true)
	if strings.Contains(a.Body, personMustAnswer) {
		t.Errorf("a cleared alert says a person must answer: %q", a.Body)
	}
}
