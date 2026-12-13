package observe

import (
	"sync"
	"testing"
	"time"
)

// ownerSwitch answers Config.PromptOwner with whatever it is set to, so a
// test can change the answer between passes.
type ownerSwitch struct {
	mu    sync.Mutex
	owner PromptOwner
	reads int
}

func (o *ownerSwitch) read(Marker) PromptOwner {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reads++
	return o.owner
}

func (o *ownerSwitch) set(p PromptOwner) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.owner = p
}

// An armed host never acts on a permission prompt another owner holds, or
// one whose owner can't be read: every pass records the session on its
// prompt and a decision line saying why it's left, and the acting function
// is never called.
func TestAPromptWithAnotherOwnerIsNeverActedOn(t *testing.T) {
	for _, c := range []struct {
		owner    PromptOwner
		decision Decision
		reason   DecisionReason
	}{
		{PromptOwnerOther, DecisionLeave, WhyPromptOwned},
		{PromptOwnerUnreadable, DecisionCantTell, WhyPromptOwnerUnreadable},
	} {
		t.Run(string(c.reason), func(t *testing.T) {
			h := newActHarness(t, delivered, nil)
			o := &ownerSwitch{owner: c.owner}
			h.w.cfg.PromptOwner = o.read
			for i := 0; i < 3; i++ {
				pass(t, h.w)
			}
			if got := h.f.requests(); len(got) != 0 {
				t.Fatalf("an owned prompt was acted on: %+v", got)
			}
			lines := decisionLines(t, h.home, sessA)
			if len(lines) != 3 {
				t.Fatalf("decision lines = %v, want one a pass", lines)
			}
			for _, l := range lines {
				if l["decision"] != string(c.decision) || l["reason"] != string(c.reason) || l["would"] != string(WouldLeaveAlone) || l["class"] != string(ClassPermissionPrompt) {
					t.Fatalf("decision line = %v", l)
				}
			}
			var session map[string]any
			for _, l := range recordLines(t, h.home) {
				if l["kind"] == kindSession && l["session"] == sessA {
					session = l
				}
			}
			if session == nil || session["class"] != string(ClassPermissionPrompt) || session["would"] != string(WouldUnstickDialog) {
				t.Fatalf("session line = %v, want the prompt recorded as before", session)
			}
			if st := h.state(t); st.Attempts != 0 || !st.InFlight.IsZero() || len(st.Wakes) != 0 {
				t.Fatalf("an owned prompt moved the state: %+v", st)
			}
		})
	}
}

// With no owner the armed host acts as it always did, and the line carries no
// would field.
func TestAPromptWithNoOwnerIsActedOnAsBefore(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	o := &ownerSwitch{}
	h.w.cfg.PromptOwner = o.read
	pass(t, h.w)
	h.waitAct(t)
	pass(t, h.w)
	if got := h.f.requests(); len(got) != 1 {
		t.Fatalf("requests = %+v, want one act", got)
	}
	l := lineWithOutcome(t, h.home)
	if _, ok := l["would"]; ok || l["decision"] != string(DecisionAct) {
		t.Fatalf("outcome line = %v", l)
	}
	if o.reads == 0 {
		t.Fatal("the owner was never read")
	}
}

// An act the acting function refused for the prompt's owner records that word
// with would leave-alone.
func TestAnActRefusedForTheOwnerCarriesWould(t *testing.T) {
	h := newActHarness(t, func(UnstickRequest) UnstickResult {
		return UnstickResult{State: string(WhyPromptOwned), Reason: string(WhyPromptOwned)}
	}, nil)
	pass(t, h.w)
	h.waitAct(t)
	pass(t, h.w)
	l := lineWithOutcome(t, h.home)
	if l["decision"] != string(DecisionLeave) || l["reason"] != string(WhyPromptOwned) || l["would"] != string(WouldLeaveAlone) {
		t.Fatalf("outcome line = %v", l)
	}
}

// A question dialog reads the owner too: a PermissionRequest hook with
// matcher `*` gets question and plan dialogs as well as permission prompts.
func TestAQuestionDialogReadsTheOwner(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	w := &Watcher{cfg: Config{PromptOwner: func(Marker) PromptOwner { return PromptOwnerOther }}}
	in := w.decideInput(Marker{SessionID: sessA}, ClassQuestionDialog, false, &hostHistory{ok: true}, true, now)
	if in.PromptOwner != PromptOwnerOther {
		t.Fatalf("owner = %v, want the owner read", in.PromptOwner)
	}
	if d, why := Decide(in); d != DecisionLeave || why != WhyPromptOwned {
		t.Fatalf("decision = %s %s, want leave prompt-owned", d, why)
	}
}

// A wake owed after a stop is still sent when the owner reads as another by
// then: the prompt went with the stop, and an unsent wake would leave the
// session stopped.
func TestAPendingWakeIsSentWhateverTheOwner(t *testing.T) {
	stoppedAt := armAt.Add(90 * time.Second)
	h := newActHarness(t, func(req UnstickRequest) UnstickResult {
		if req.Finish {
			return UnstickResult{State: OutcomeDelivered, Sent: true}
		}
		return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: stoppedAt, TurnID: "turn-1"}
	}, nil)
	o := &ownerSwitch{}
	h.w.cfg.PromptOwner = o.read
	pass(t, h.w)
	h.waitAct(t)
	o.set(PromptOwnerOther)
	h.stop()
	pass(t, h.w)
	h.waitAct(t)
	reqs := h.f.requests()
	if len(reqs) != 2 || !reqs[1].Finish {
		t.Fatalf("requests = %+v, want the act and the wake it owed", reqs)
	}
}
