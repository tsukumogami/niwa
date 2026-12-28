package observe

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestANewPromptOnTheSameCallDropsAnswers: a call that stays open can bring up
// one permission prompt after another. What a workspace answered for the first
// says nothing of the next, so the hold, the release and the refusal go, and
// the time starts again.
func TestANewPromptOnTheSameCallDropsAnswers(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	later := t0.Add(time.Minute)
	st := UnstickState{Class: ClassPermissionPrompt, FirstSeen: t0, PromptID: "p1", CallID: "a", RefusedAt: t0,
		AnswerHold: &AnswerHold{Reason: "r", CallID: "a"}, AnswerReleased: &AnswerRelease{CallID: "a"}}

	same := st.onDialog(ClassPermissionPrompt, "a", "p1", later)
	if same.AnswerHold == nil || same.AnswerReleased == nil || same.RefusedAt.IsZero() || !same.FirstSeen.Equal(t0) {
		t.Fatalf("the same prompt lost its answers or its time: %+v", same)
	}
	for name, id := range map[string]string{"another prompt": "p2", "a prompt niwa can't tell": ""} {
		next := st.onDialog(ClassPermissionPrompt, "a", id, later)
		if next.AnswerHold != nil || next.AnswerReleased != nil || !next.RefusedAt.IsZero() || !next.FirstSeen.Equal(later) {
			t.Errorf("%s on the same call = %+v, want no answers and the time from %v", name, next, later)
		}
	}
}

// TestGuideNamesTheTimeThatRemains holds the guide to what #2025 asks of it:
// it says that a short time is left before the stop, and what an answer given
// in that time can come to.
func TestGuideNamesTheTimeThatRemains(t *testing.T) {
	data, err := os.ReadFile(guidePath)
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(data), "**The time that remains.**")
	if !found {
		t.Fatal("the guide has no passage on the time that remains before the stop")
	}
	passage, _, _ := strings.Cut(after, "\n**")
	passage = strings.Join(strings.Fields(passage), " ")
	for _, want := range []string{
		"a short time is left between niwa's last read and the stop",
		"the call they approved may already be running, and the stop cuts it off",
		"the session may have reached a question, and the stop closes it unanswered",
	} {
		if !strings.Contains(passage, want) {
			t.Errorf("the passage on the time that remains doesn't say %q", want)
		}
	}
}
