package observe

import (
	"strings"
	"testing"
	"time"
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

// TestAClearedAlertAsksNobodyToAnswer leaves the sentence out once the wait is
// over.
func TestAClearedAlertAsksNobodyToAnswer(t *testing.T) {
	a := alertText(alertDue{session: sessA, kind: AlertCleared, class: ClassPermissionPrompt}, passEntry{leftToPerson: true}, "devbox", true)
	if strings.Contains(a.Body, personMustAnswer) {
		t.Errorf("a cleared alert says a person must answer: %q", a.Body)
	}
}
