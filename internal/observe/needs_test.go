package observe

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

func question(id, text string) sources.PendingCall {
	in, _ := json.Marshal(map[string]any{"questions": []any{map[string]any{"question": text, "options": []any{map[string]any{"label": "a"}}}}})
	return sources.PendingCall{ID: id, Name: "AskUserQuestion", Input: in}
}

func TestDialogCase(t *testing.T) {
	needs := Needs{Configured: true, List: []Need{
		{Identity: "n-1", Kind: "ask", Blocking: true, Tag: NeedTag("n-1")},
		{Identity: "n-2", Kind: "review", Tag: NeedTag("n-2")},
	}}
	bash := sources.PendingCall{ID: "b", Name: "Bash", Input: json.RawMessage(`{"command":"echo '[need n-1]'"}`)}
	permNeed := Needs{Configured: true, List: []Need{{Identity: "p-1", Kind: NeedKindPermissionPrompt, Blocking: true, Tag: NeedTag("p-1")}}}
	cases := []struct {
		name     string
		class    Class
		calls    []sources.PendingCall
		callsErr error
		n        Needs
		want     NeedsCase
	}{
		{"no tag", ClassQuestionDialog, []sources.PendingCall{question("q", "which branch?")}, nil, needs, CaseUntagged},
		{"no needs listed", ClassQuestionDialog, []sources.PendingCall{question("q", "[need n-1]")}, nil, Needs{Configured: true}, CaseUntagged},
		{"a non-blocking tag", ClassQuestionDialog, []sources.PendingCall{question("q", "review? [need n-2]")}, nil, needs, CaseNonBlocking},
		{"a blocking tag", ClassQuestionDialog, []sources.PendingCall{question("q", "pick [need n-1]")}, nil, needs, CaseBlocking},
		{"a blocking tag in an option", ClassQuestionDialog, []sources.PendingCall{{ID: "q", Name: "AskUserQuestion",
			Input: json.RawMessage(`{"questions":[{"question":"pick","options":[{"label":"x","description":"[need n-1]"}]}]}`)}}, nil, needs, CaseBlocking},
		{"both tags", ClassQuestionDialog, []sources.PendingCall{question("q", "[need n-2]"), question("r", "[need n-1]")}, nil, needs, CaseBlocking},
		{"a tag with a different case is no match", ClassQuestionDialog, []sources.PendingCall{question("q", "[Need n-1]")}, nil, needs, CaseUntagged},
		{"a longer identity is no match", ClassQuestionDialog, []sources.PendingCall{question("q", "[need n-10]")}, nil, needs, CaseUntagged},
		{"a shell command's input is never read", ClassPermissionPrompt, []sources.PendingCall{bash}, nil, needs, CaseUntagged},
		{"a permission prompt beside a tagged question", ClassPermissionPrompt, []sources.PendingCall{bash, question("q", "[need n-1]")}, nil, needs, CaseBlocking},
		{"a permission prompt with a blocking permission need", ClassPermissionPrompt, []sources.PendingCall{bash}, nil, permNeed, CaseBlocking},
		{"a question dialog with a blocking permission need", ClassQuestionDialog, []sources.PendingCall{question("q", "go?")}, nil, permNeed, CaseUntagged},
		{"a permission need that isn't blocking", ClassPermissionPrompt, []sources.PendingCall{bash}, nil,
			Needs{Configured: true, List: []Need{{Identity: "p-1", Kind: NeedKindPermissionPrompt, Tag: NeedTag("p-1")}}}, CaseUntagged},
		{"the read unreadable", ClassQuestionDialog, []sources.PendingCall{question("q", "go?")}, nil, Needs{Configured: true, Unreadable: true}, CaseUnreadable},
		{"the calls unreadable", ClassQuestionDialog, nil, errors.New("gone"), needs, CaseUnreadable},
		{"a question input that isn't JSON", ClassQuestionDialog, []sources.PendingCall{{ID: "q", Name: "AskUserQuestion", Input: json.RawMessage(`{`)}}, nil, needs, CaseUnreadable},
		{"a broken shell input is never read", ClassPermissionPrompt, []sources.PendingCall{{ID: "b", Name: "Bash", Input: json.RawMessage(`{`)}}, nil, needs, CaseUntagged},
		{"a question dialog with no question call", ClassQuestionDialog, nil, nil, needs, CaseUnreadable},
		{"a question dialog with only a shell call", ClassQuestionDialog, []sources.PendingCall{bash}, nil, needs, CaseUnreadable},
		{"a question dialog whose question call has no input", ClassQuestionDialog, []sources.PendingCall{{ID: "q", Name: "AskUserQuestion"}}, nil, needs, CaseUnreadable},
		{"a question dialog with no question call and nothing listed", ClassQuestionDialog, nil, nil, Needs{Configured: true}, CaseUnreadable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DialogCase(c.class, c.calls, c.callsErr, c.n); got != c.want {
				t.Errorf("DialogCase = %s, want %s", got, c.want)
			}
		})
	}
}

func TestNeedsRows(t *testing.T) {
	cases := []struct {
		name      string
		connected bool
		c         NeedsCase
		held      bool
		d         Decision
		why       DecisionReason
		ok        bool
	}{
		{"not connected, held", false, "", true, DecisionLeave, WhyHeld, true},
		{"not connected, not held", false, "", false, "", "", false},
		{"connected, held and untagged", true, CaseUntagged, true, "", "", false},
		{"connected, non-blocking", true, CaseNonBlocking, true, "", "", false},
		{"connected, blocking", true, CaseBlocking, false, DecisionLeave, WhyBlockingNeed, true},
		{"connected, unreadable", true, CaseUnreadable, false, DecisionCantTell, WhyNeedsUnreadable, true},
		{"connected, not read", true, "", true, "", "", false},
	}
	for _, c := range cases {
		d, why, ok := NeedsRows(c.connected, c.c, c.held)
		if d != c.d || why != c.why || ok != c.ok {
			t.Errorf("%s: NeedsRows = %s, %s, %t; want %s, %s, %t", c.name, d, why, ok, c.d, c.why, c.ok)
		}
	}
}
