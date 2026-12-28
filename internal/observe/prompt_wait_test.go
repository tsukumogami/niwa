package observe

import (
	"testing"
	"time"
)

// waitRig passes over sessA every passEvery and says when its prompt is due.
type waitRig struct{ *leftPass }

func newWaitRig(t *testing.T) *waitRig { return &waitRig{newLeftPass(t)} }

// due makes a pass and reports whether it would act, failing on a decision
// that is about anything but the wait.
func (r *waitRig) due(t *testing.T) bool {
	t.Helper()
	decision, reason := r.pass(t)
	switch {
	case decision == string(DecisionWouldAct) && reason == string(WhyNobodyThere):
		return true
	case decision == string(DecisionLeave) && reason == string(WhyTooSoon):
		return false
	}
	t.Fatalf("at %v decided %s %s", r.clock.now().Sub(armAt), decision, reason)
	return false
}

// waitsFull makes passes from now on and fails unless the prompt comes due
// after a full DialogWait and not before.
func (r *waitRig) waitsFull(t *testing.T) {
	t.Helper()
	from := r.clock.now()
	for ; r.clock.now().Sub(from) < DialogWait; r.clock.add(passEvery) {
		if r.due(t) {
			t.Fatalf("due %v after its first pass", r.clock.now().Sub(from))
		}
	}
	if !r.due(t) {
		t.Fatalf("not due %v after its first pass", r.clock.now().Sub(from))
	}
}

// One untouched prompt keeps its time over passes and a restart.
func TestAPromptKeepsItsTime(t *testing.T) {
	r := newWaitRig(t)
	for ; r.clock.now().Sub(armAt) < DialogWait/2; r.clock.add(passEvery) {
		if r.due(t) {
			t.Fatal("due early")
		}
	}
	cfg := r.w.cfg
	cfg.PID++
	r.w = NewWatcher(cfg, "v")
	for ; r.clock.now().Sub(armAt) < DialogWait; r.clock.add(passEvery) {
		if r.due(t) {
			t.Fatal("due early after the restart")
		}
	}
	if !r.due(t) {
		t.Fatal("not due after ten minutes")
	}
}

// A prompt that follows another with no pass in between waits its own ten
// minutes, and so does one niwa can't tell from the last.
func TestTheNextPromptWaitsItsOwnTime(t *testing.T) {
	for name, c := range map[string]struct{ start, next func(*waitRig) }{
		"another call":                    {next: func(r *waitRig) { r.open(sessA, "toolu_2 Bash"); r.record(sessA, atPrompt, nextTime, unwatched) }},
		"another call, the time the same": {next: func(r *waitRig) { r.open(sessA, "toolu_2 Bash") }},
		"the same call, asked again":      {next: func(r *waitRig) { r.record(sessA, atPrompt, nextTime, unwatched) }},
		"the first of two approved": {
			// Both stood open from the start, the way one turn asks for them.
			start: func(r *waitRig) { r.open(sessA, "toolu_1 Bash", "toolu_2 Bash") },
			next:  func(r *waitRig) { r.record(sessA, atPrompt, nextTime, unwatched) },
		},
		"a subagent's next call": {
			start: func(r *waitRig) {
				r.open(sessA)
				r.job(sessA, agentsInFlight("a1"))
				r.subagent(sessA, "a1", armAt, "toolu_s1 Bash")
			},
			next: func(r *waitRig) { r.subagent(sessA, "a1", armAt, "toolu_s2 Bash") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newWaitRig(t)
			if c.start != nil {
				c.start(r)
			}
			for range 5 {
				r.due(t)
				r.clock.add(passEvery)
			}
			c.next(r)
			r.waitsFull(t)
		})
	}
	t.Run("one pass that can't tell", func(t *testing.T) {
		r := newWaitRig(t)
		r.due(t)
		r.clock.add(passEvery)
		r.record(sessA, atPrompt, unwatched)
		if _, reason := r.pass(t); reason != string(WhyStatusRecordUndecided) {
			t.Fatalf("a record with no time decided %s", reason)
		}
		r.clock.add(passEvery)
		r.record(sessA, atPrompt, firstTime, unwatched)
		r.waitsFull(t)
	})
	t.Run("kept by a niwa that didn't tell prompts apart", func(t *testing.T) {
		r := newWaitRig(t)
		seen := armAt.Add(-time.Hour)
		if err := WriteUnstickState(r.home, sessA, UnstickState{Class: ClassPermissionPrompt, FirstSeen: seen, Updated: seen}); err != nil {
			t.Fatal(err)
		}
		r.waitsFull(t)
	})
}
