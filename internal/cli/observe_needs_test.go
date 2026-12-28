package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// withNeedsRead configures rf's workspace with a needs read that prints doc,
// or runs body when doc is empty, counting its runs in .niwa/answers/needs-n.
func withNeedsRead(t *testing.T, rf *retaskFixture, doc, body string) string {
	t.Helper()
	cmd := ".niwa/answers/needs.sh"
	appendAnswersConfig(t, rf.root, answersTable("needs", cmd))
	if body == "" {
		body = "cat >/dev/null\nprintf '%s\\n' '" + doc + "'\n"
	}
	count := "n=$(cat .niwa/answers/needs-n 2>/dev/null || echo 0)\necho $((n+1)) > .niwa/answers/needs-n\n"
	if err := os.WriteFile(filepath.Join(rf.root, ".niwa", "answers", "needs.sh"), []byte("#!/bin/sh\n"+count+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return cmd
}

// needsRuns is how many times the needs read ran.
func needsRuns(t *testing.T, rf *retaskFixture) string {
	t.Helper()
	n, _ := os.ReadFile(filepath.Join(rf.root, ".niwa", "answers", "needs-n"))
	return strings.TrimSpace(string(n))
}

// taggedQuestionLines is a transcript whose last turn holds an open question
// asking text.
func taggedQuestionLines(text string) []string {
	return []string{
		tUserPrompt("first task"),
		tLine(map[string]any{"type": "assistant", "uuid": "turn-2", "message": map[string]any{"model": guardModel, "stop_reason": "tool_use", "content": []any{
			map[string]any{"type": "tool_use", "id": "toolu_q", "name": "AskUserQuestion", "input": map[string]any{
				"questions": []any{map[string]any{"question": text, "options": []any{map[string]any{"label": "yes"}}}}}},
		}}}),
	}
}

// The act reads the needs again before the stop and before the wake, from
// the same sources as the pass, and its hold check asks the same read.
func TestObserverActNeeds(t *testing.T) {
	doc := needsWaitDoc(resumeTestSessionID, needEntry("n-1", "ask", true)+","+needEntry("n-2", "review", false))
	setup := func(t *testing.T, lines []string) *retaskFixture {
		rf := newRetaskFixture(t, permissionPrompt)
		withAuthority(t, rf, authority.Autonomous)
		rf.writeTranscriptLines(t, lines...)
		withFacts(t, autoFacts)
		return rf
	}

	t.Run("an untagged prompt moves", func(t *testing.T) {
		rf := setup(t, promptLines())
		withNeedsRead(t, rf, doc, "")
		res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_perm", Case: observe.CaseUntagged, StillArmed: armedNow}))
		if res.State != observe.OutcomeDelivered {
			t.Fatalf("result = %+v", res)
		}
		if n := needsRuns(t, rf); n != "2" {
			t.Errorf("the needs read ran %s times, want 2 (before the stop and before the wake)", n)
		}
	})

	t.Run("a held non-blocking dialog moves", func(t *testing.T) {
		rf := setup(t, taggedQuestionLines("Ready for review? [need n-2]"))
		writeHoldRecord(t, rf.root, resumeTestSessionID, "waiting on review", holdTestSetAt)
		withNeedsRead(t, rf, doc, "")
		res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassQuestionDialog, CallID: "toolu_q", Case: observe.CaseNonBlocking, StillArmed: armedNow}))
		if res.State != observe.OutcomeDelivered {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("a held blocking dialog stands", func(t *testing.T) {
		rf := setup(t, taggedQuestionLines("Pick the branch [need n-1]"))
		writeHoldRecord(t, rf.root, resumeTestSessionID, "waiting on the owner", holdTestSetAt)
		withNeedsRead(t, rf, doc, "")
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassQuestionDialog, CallID: "toolu_q", Case: observe.CaseBlocking, StillArmed: armedNow})
		if res.Reason != string(observe.WhyBlockingNeed) || res.Stopped || res.Sent {
			t.Fatalf("result = %+v", res)
		}
		rf.assertNoAction(t)
	})

	t.Run("a changed case refuses", func(t *testing.T) {
		rf := setup(t, promptLines())
		withNeedsRead(t, rf, doc, "")
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_perm", Case: observe.CaseNonBlocking, StillArmed: armedNow})
		if res.Reason != string(observe.WhyCaseChanged) || res.Stopped || res.Sent {
			t.Fatalf("result = %+v", res)
		}
		rf.assertNoAction(t)
	})

	t.Run("a blocking permission need refuses", func(t *testing.T) {
		rf := setup(t, promptLines())
		withNeedsRead(t, rf, needsWaitDoc(resumeTestSessionID, needEntry("p-1", observe.NeedKindPermissionPrompt, true)), "")
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_perm", Case: observe.CaseUntagged, StillArmed: armedNow})
		if res.Reason != string(observe.WhyCaseChanged) || res.Stopped {
			t.Fatalf("result = %+v", res)
		}
		rf.assertNoAction(t)
	})

	t.Run("a failing read refuses needs-unreadable", func(t *testing.T) {
		rf := setup(t, promptLines())
		cmd := withNeedsRead(t, rf, "", "cat >/dev/null\necho 'store is down' >&2\nexit 1\n")
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_perm", Case: observe.CaseUntagged, StillArmed: armedNow})
		if res.Reason != string(observe.WhyNeedsUnreadable) || res.Question != observe.QuestionNeeds || res.Command != cmd ||
			res.Detail != "failed: store is down" || res.Stopped || res.Sent {
			t.Fatalf("result = %+v", res)
		}
		rf.assertNoAction(t)
	})

	t.Run("a read that turns unreadable after the stop refuses the wake", func(t *testing.T) {
		rf := setup(t, promptLines())
		withNeedsRead(t, rf, "", "cat >/dev/null\nn=$(cat .niwa/answers/needs-n)\n[ \"$n\" -ge 2 ] && exit 1\nprintf '%s\\n' '"+doc+"'\n")
		res := observerUnstick(context.Background(), unstickMarker(rf), rf.standOn(t, unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_perm", Case: observe.CaseUntagged, StillArmed: armedNow}))
		if res.Reason != string(observe.WhyNeedsUnreadable) || !res.Stopped || res.Sent {
			t.Fatalf("result = %+v", res)
		}
		if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
			t.Errorf("a refused act made %d wake calls", wakes)
		}
	})

	t.Run("the command line still refuses a held session", func(t *testing.T) {
		rf := setup(t, taggedQuestionLines("Ready for review? [need n-2]"))
		writeHoldRecord(t, rf.root, resumeTestSessionID, "waiting on review", holdTestSetAt)
		withNeedsRead(t, rf, doc, "")
		_, _, _, err := runRetaskCommandLine(t, []string{resumeTestInstance, retaskTestPrompt})
		assertRefusal(t, err, resumeTestInstance, retaskHeldForPerson)
		if n := needsRuns(t, rf); n != "" {
			t.Errorf("the command line ran the needs read %s times", n)
		}
		rf.assertNoAction(t)
	})
}

// A finishing wake keeps the held rule in the act as in the table, needs read
// or not: a held session on a question dialog is refused held-for-person
// (which the observer settles as leave held), with no wake
// sent and no needs read run, and one not held is woken. The table's half is
// TestAFinishingWakeKeepsTheHeldRuleWithNeedsConnected in package observe.
func TestObserverFinishingWakeKeepsTheHeldRule(t *testing.T) {
	doc := needsWaitDoc(resumeTestSessionID, needEntry("n-2", "review", false))
	for _, held := range []bool{true, false} {
		t.Run(map[bool]string{true: "held", false: "not held"}[held], func(t *testing.T) {
			rf := newRetaskFixture(t, stoppedWorker)
			withAuthority(t, rf, authority.Autonomous)
			withFacts(t, autoFacts)
			if held {
				writeHoldRecord(t, rf.root, resumeTestSessionID, "waiting on review", holdTestSetAt)
			}
			withNeedsRead(t, rf, doc, "")
			req := observe.UnstickRequest{Class: observe.ClassQuestionDialog, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: lastTurn(t, rf)}
			res := observerUnstick(context.Background(), unstickMarker(rf), req)
			if held {
				// held-for-person with no reason is what the observer
				// settles as leave held, the table's own line.
				if res.State != retaskHeldForPerson || res.Reason != "" || res.Sent {
					t.Fatalf("result = %+v, want held-for-person with no wake", res)
				}
				if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
					t.Errorf("a held finishing wake made %d wake calls", wakes)
				}
			} else if res.State != observe.OutcomeDelivered {
				t.Fatalf("result = %+v, want delivered", res)
			}
			if n := needsRuns(t, rf); n != "" {
				t.Errorf("a finishing wake ran the needs read %s times", n)
			}
		})
	}
}

// observerAdmitHeld: without a needs read, today's rule; with one, the read
// decides, and a read or open calls that can't be used refuse hold-unreadable.
func TestObserverAdmitHeld(t *testing.T) {
	bash := sources.PendingCall{ID: "b", Name: "Bash", Input: json.RawMessage(`{}`)}
	q := func(text string) sources.PendingCall {
		in, _ := json.Marshal(map[string]any{"questions": []any{map[string]any{"question": text}}})
		return sources.PendingCall{ID: "q", Name: "AskUserQuestion", Input: in}
	}
	doc := needsWaitDoc(resumeTestSessionID, needEntry("n-1", "ask", true)+","+needEntry("n-2", "review", false))
	prompt := observe.UnstickRequest{Class: observe.ClassPermissionPrompt}
	dialog := observe.UnstickRequest{Class: observe.ClassQuestionDialog}

	t.Run("without a needs read", func(t *testing.T) {
		rf := newRetaskFixture(t, permissionPrompt)
		m := unstickMarker(rf)
		for _, c := range []struct {
			name  string
			req   observe.UnstickRequest
			open  []sources.PendingCall
			err   error
			admit bool
		}{
			{"a prompt with no question", prompt, []sources.PendingCall{bash}, nil, true},
			{"a prompt beside a question", prompt, []sources.PendingCall{bash, q("which?")}, nil, false},
			{"a prompt whose calls can't be read", prompt, nil, errors.New("gone"), false},
			{"a question dialog", dialog, []sources.PendingCall{q("which?")}, nil, false},
		} {
			if v := observerAdmitHeld(m, c.req)(c.open, c.err); v.Admit != c.admit || v.Reason != "" {
				t.Errorf("%s: verdict %+v, want admit %t", c.name, v, c.admit)
			}
		}
	})

	t.Run("with a needs read", func(t *testing.T) {
		rf := newRetaskFixture(t, permissionPrompt)
		withNeedsRead(t, rf, doc, "")
		m := unstickMarker(rf)
		for _, c := range []struct {
			name string
			req  observe.UnstickRequest
			open []sources.PendingCall
			err  error
			want holdVerdict
		}{
			{"an untagged question", dialog, []sources.PendingCall{q("which?")}, nil, holdVerdict{Admit: true}},
			{"a non-blocking question", dialog, []sources.PendingCall{q("review? [need n-2]")}, nil, holdVerdict{Admit: true}},
			{"a blocking question", dialog, []sources.PendingCall{q("pick [need n-1]")}, nil, holdVerdict{Reason: string(observe.WhyBlockingNeed)}},
			{"a prompt beside a blocking question", prompt, []sources.PendingCall{bash, q("pick [need n-1]")}, nil, holdVerdict{Reason: string(observe.WhyBlockingNeed)}},
			{"calls that can't be read", dialog, nil, errors.New("gone"), holdVerdict{Reason: retaskHoldUnreadable}},
			{"a question dialog with no question call", dialog, []sources.PendingCall{bash}, nil, holdVerdict{Reason: retaskHoldUnreadable}},
			{"a question dialog with no pending call", dialog, nil, nil, holdVerdict{Reason: retaskHoldUnreadable}},
			{"a finishing wake keeps today's rule", observe.UnstickRequest{Class: observe.ClassQuestionDialog, Finish: true}, []sources.PendingCall{q("which?")}, nil, holdVerdict{}},
		} {
			if v := observerAdmitHeld(m, c.req)(c.open, c.err); v != c.want {
				t.Errorf("%s: verdict %+v, want %+v", c.name, v, c.want)
			}
		}
	})

	t.Run("with a needs read that fails", func(t *testing.T) {
		rf := newRetaskFixture(t, permissionPrompt)
		withNeedsRead(t, rf, "", "cat >/dev/null\nexit 1\n")
		if v := observerAdmitHeld(unstickMarker(rf), dialog)([]sources.PendingCall{q("which?")}, nil); v != (holdVerdict{Reason: retaskHoldUnreadable}) {
			t.Errorf("verdict %+v, want hold-unreadable", v)
		}
	})
}

// A hold refusal's reason reaches the observer's result.
func TestUnstickResultCopiesTheHoldReason(t *testing.T) {
	for _, c := range []struct{ state, reason string }{
		{retaskHeldForPerson, string(observe.WhyBlockingNeed)},
		{retaskHoldUnreadable, retaskHoldUnreadable},
		{retaskHeldForPerson, ""},
	} {
		out := unstickResult(retaskResult{Outcome: retaskRefused, State: c.state, Reason: c.reason}, &workerRefusal{State: c.state})
		if out.State != c.state || out.Reason != c.reason {
			t.Errorf("result %+v, want state %s and reason %q", out, c.state, c.reason)
		}
	}
}
