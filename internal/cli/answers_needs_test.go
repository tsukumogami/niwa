package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// needsWaitDoc is a needs document whose wait is in effect for session, with
// its activity hook seen, listing entries.
func needsWaitDoc(session, entries string) string {
	return fmt.Sprintf(`{"v":1,"session":"work-1","armed":true,"wait":{"id":"w1","harness_session":%q,"activity_hook":"seen","ended_at":null,"items":[]},"needs":[%s]}`, session, entries)
}

// needEntry is one needs-document entry with the tag its identity gives.
func needEntry(identity, kind string, blocking bool) string {
	return fmt.Sprintf(`{"identity":%q,"need_kind":%q,"blocking":%t,"dialog_tag":%q}`, identity, kind, blocking, observe.NeedTag(identity))
}

func TestReadNeeds(t *testing.T) {
	const sid = answerTestSession
	cases := []struct {
		name string
		doc  string
		want []observe.Need
		why  string
	}{
		{"a wait naming the session", needsWaitDoc(sid, needEntry("n-1", "ask", true)+","+needEntry("n-2", "check", false)),
			[]observe.Need{{Identity: "n-1", Kind: "ask", Blocking: true, Tag: "[need n-1]"}, {Identity: "n-2", Kind: "check", Tag: "[need n-2]"}}, ""},
		{"no needs", needsWaitDoc(sid, ""), []observe.Need{}, ""},
		{"an ended wait whose hook wasn't seen", fmt.Sprintf(`{"v":1,"session":"work-1","wait":{"harness_session":%q,"activity_hook":"unseen","ended_at":"2026-12-12T03:00:00Z"},"needs":[]}`, sid),
			[]observe.Need{}, ""},
		{"no wait, the session named", fmt.Sprintf(`{"v":1,"session":%q,"wait":null,"needs":[%s]}`, sid, needEntry("n-1", "ask", true)),
			[]observe.Need{{Identity: "n-1", Kind: "ask", Blocking: true, Tag: "[need n-1]"}}, ""},
		{"no wait and no session, nothing blocking", `{"v":1,"session":null,"wait":null,"needs":[` + needEntry("n-1", "ask", false) + `]}`,
			[]observe.Need{{Identity: "n-1", Kind: "ask", Tag: "[need n-1]"}}, ""},
		{"unknown keys are ignored", `{"v":1,"session":null,"wait":null,"needs":[],"dialog_need":{"x":1},"later":true}`, []observe.Need{}, ""},

		{"a wait for another session", needsWaitDoc("other", ""), nil, "the needs document is about another session"},
		{"a wait naming no session", `{"v":1,"session":"work-1","wait":{"harness_session":null,"activity_hook":"seen","ended_at":null},"needs":[]}`, nil, "the needs document is about another session"},
		{"no wait, another session named", `{"v":1,"session":"work-1","wait":null,"needs":[]}`, nil, "the needs document is about another session"},
		{"no wait and no session, a blocking need", `{"v":1,"session":null,"wait":null,"needs":[` + needEntry("n-1", "ask", true) + `]}`, nil,
			"the needs document names no session and no wait, yet marks a need blocking"},
		{"a wait in effect whose hook wasn't seen", fmt.Sprintf(`{"v":1,"wait":{"harness_session":%q,"activity_hook":"unseen","ended_at":null},"needs":[]}`, sid), nil,
			"the session's wait is in effect but its activity hook isn't seen, so which needs block can't be told"},
		{"an error object", `{"v":1,"error":{"code":"no_session","message":"x"}}`, nil, "the needs read refused: no_session"},
		{"an unknown v", strings.Replace(needsWaitDoc(sid, ""), `"v":1`, `"v":2`, 1), nil, "the needs document's v is not 1"},
		{"no v", `{"session":null,"wait":null,"needs":[]}`, nil, "the needs document's v is not 1"},
		{"not JSON", "needs: none", nil, "the needs document is not a JSON object"},
		{"an array", "[]", nil, "the needs document is not a JSON object"},
		{"two documents", needsWaitDoc(sid, "") + needsWaitDoc(sid, ""), nil, "the needs document is more than one JSON value"},
		{"no needs list", fmt.Sprintf(`{"v":1,"wait":{"harness_session":%q,"activity_hook":"seen","ended_at":null}}`, sid), nil, "the needs document's needs is not a list"},
		{"an empty tag", needsWaitDoc(sid, `{"identity":"n-1","need_kind":"ask","blocking":true,"dialog_tag":""}`), nil,
			"a need's dialog_tag isn't [need <identity>] for its own identity"},
		{"another need's tag", needsWaitDoc(sid, `{"identity":"n-1","need_kind":"ask","blocking":true,"dialog_tag":"[need n-2]"}`), nil,
			"a need's dialog_tag isn't [need <identity>] for its own identity"},
		{"no identity", needsWaitDoc(sid, `{"identity":"","need_kind":"ask","blocking":true,"dialog_tag":"[need ]"}`), nil, "a need has no identity"},
		{"no blocking", needsWaitDoc(sid, `{"identity":"n-1","need_kind":"ask","dialog_tag":"[need n-1]"}`), nil, "a need doesn't say whether it is blocking"},
		{"no kind", needsWaitDoc(sid, `{"identity":"n-1","blocking":true,"dialog_tag":"[need n-1]"}`), nil, "a need has no need_kind"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, why := removalpass.ReadNeeds(&removalpass.CapBuffer{Buf: []byte(c.doc)}, sid)
			if why != c.why {
				t.Fatalf("why = %q, want %q", why, c.why)
			}
			if c.why != "" {
				if got != nil {
					t.Errorf("an unreadable document gave a list: %v", got)
				}
				return
			}
			if fmt.Sprint(got) != fmt.Sprint(c.want) || got == nil {
				t.Errorf("needs = %#v, want %#v", got, c.want)
			}
		})
	}
	if _, why := removalpass.ReadNeeds(&removalpass.CapBuffer{Buf: []byte("{}"), Over: true}, sid); why != "the needs document is over 64 KiB" {
		t.Errorf("an over-long document: %q", why)
	}
}

// setQuestion rewrites the transcript so the question dialog stands on a
// question tool call asking text.
func (f *answerFixture) setQuestion(t *testing.T, text string) {
	t.Helper()
	f.setCalls(t, fmt.Sprintf(`{"type":"tool_use","id":%q,"name":"AskUserQuestion","input":{"questions":[{"question":%q,"options":[{"label":"yes"}]}]}}`, answerTestCall, text))
}

// setCalls rewrites the transcript so its last turn leaves the tool_use blocks
// calls pending.
func (f *answerFixture) setCalls(t *testing.T, calls ...string) {
	t.Helper()
	body := `{"type":"user","message":{"role":"user","content":"go"}}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[` + strings.Join(calls, ",") + `]}}` + "\n"
	if err := os.WriteFile(sessionattach.TranscriptPath(f.home, f.inst, answerTestSession), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// needsScript is a needs command that records its request and prints doc.
func (f *answerFixture) needsScript(t *testing.T, doc string) string {
	t.Helper()
	return f.script(t, "needs.sh", "cat > .niwa/answers/needs-request\nprintf '%s\\n' '"+doc+"'\n")
}

// TestNeedsReadCases is the three cases through a pass, with the session
// holding a wait record throughout: with the needs read connected, an
// untagged and a non-blocking dialog move and a blocking one stands, and the
// line names the case. Without it the hold decides, as before, and the line
// names no case.
func TestNeedsReadCases(t *testing.T) {
	entries := needEntry("n-1", "ask", true) + "," + needEntry("n-2", "review", false)
	cases := []struct {
		name, question, decision, reason, kase string
	}{
		{"untagged", "Which branch should I use?", "would-act", "nobody-there", "untagged"},
		{"non-blocking", "Ready for review? [need n-2]", "would-act", "nobody-there", "non-blocking"},
		{"blocking", "Pick the branch [need n-1]", "leave", "blocking-need", "blocking"},
		{"blocking beside non-blocking", "[need n-2] and [need n-1]", "leave", "blocking-need", "blocking"},
		{"a near miss is untagged", "Pick the branch [need n-1 ] or [need n-10]", "would-act", "nobody-there", "untagged"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newAnswerFixture(t, "")
			f.facts.Wait.Value = true
			cmd := f.needsScript(t, needsWaitDoc(answerTestSession, entries))
			f.writeConfig(t, answersTable("needs", cmd))
			f.setQuestion(t, c.question)
			wantLine(t, f.pass(t), map[string]any{"decision": c.decision, "reason": c.reason, "case": c.kase, "attempts": 0})
		})
	}

	t.Run("the request", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.needsScript(t, needsWaitDoc(answerTestSession, ""))
		f.writeConfig(t, answersTable("needs", cmd))
		f.pass(t)
		data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "needs-request"))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []string{`"question":"needs"`, `"session_id":"` + answerTestSession + `"`, `"dispatch_id":"d-answer-test"`} {
			if !strings.Contains(string(data), w) {
				t.Errorf("request lacks %s: %s", w, data)
			}
		}
	})

	// A question dialog with no question text to match can't be told: the
	// blocking need may be what it asks, so it reads unreadable and stands,
	// never untagged.
	noText := []struct{ name, calls string }{
		{"no question call", `{"type":"tool_use","id":"toolu_01shell","name":"Bash","input":{"command":"ls"}}`},
		{"a question call with empty input", `{"type":"tool_use","id":"` + answerTestCall + `","name":"AskUserQuestion","input":{}}`},
	}
	for _, c := range noText {
		t.Run("a question dialog with "+c.name+" stands", func(t *testing.T) {
			f := newAnswerFixture(t, "")
			f.facts.Wait.Value = true
			cmd := f.needsScript(t, needsWaitDoc(answerTestSession, needEntry("n-1", "ask", true)))
			f.writeConfig(t, answersTable("needs", cmd))
			f.setCalls(t, c.calls)
			before := f.state(t)
			wantLine(t, f.pass(t), map[string]any{"decision": "cant-tell", "reason": "needs-unreadable", "case": "unreadable", "attempts": 0})
			if st := f.state(t); st.Attempts != 0 || !st.InFlight.IsZero() || !st.FirstSeen.Equal(before.FirstSeen) {
				t.Errorf("the kept state moved: %+v", st)
			}
		})
	}

	t.Run("without the needs read the hold decides", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		f.facts.Wait.Value = true
		f.setQuestion(t, "Ready for review? [need n-2]")
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "held"}, "case")
	})
}

// TestNeedsReadFailuresCantTell is every way the needs read can't be used:
// each records cant-tell needs-unreadable with case unreadable, names the
// command, counts no attempt, and never reads as an empty list.
func TestNeedsReadFailuresCantTell(t *testing.T) {
	cases := []struct {
		name, script, extra, detail string
	}{
		{"a failed run", "cat >/dev/null\necho 'store is down' >&2\nexit 2\n", "", "failed: store is down"},
		{"a run past its time", "cat >/dev/null\nsleep 5\n", `timeout = "1s"`, "timed out after 1s"},
		{"an unknown version", "cat >/dev/null\necho '{\"v\":2,\"needs\":[]}'\n", "", "the needs document's v is not 1"},
		{"not JSON", "cat >/dev/null\necho 'no needs'\n", "", "the needs document is not a JSON object"},
		{"another session", "cat >/dev/null\necho '" + needsWaitDoc("other", "") + "'\n", "", "the needs document is about another session"},
		{"an empty tag", "cat >/dev/null\necho '" + needsWaitDoc(answerTestSession, `{"identity":"n-1","need_kind":"ask","blocking":false,"dialog_tag":""}`) + "'\n", "",
			"a need's dialog_tag isn't [need <identity>] for its own identity"},
		{"an error object", "cat >/dev/null\necho '{\"v\":1,\"error\":{\"code\":\"no_session\",\"message\":\"m\"}}'\n", "", "the needs read refused: no_session"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newAnswerFixture(t, "")
			cmd := f.script(t, "needs.sh", c.script)
			f.writeConfig(t, answersTable("needs", cmd, c.extra))
			before := f.state(t)
			wantLine(t, f.pass(t), map[string]any{"decision": "cant-tell", "reason": "needs-unreadable", "case": "unreadable",
				"question": "needs", "command": cmd, "detail": c.detail, "attempts": 0})
			if st := f.state(t); st.Attempts != 0 || !st.FirstSeen.Equal(before.FirstSeen) || !st.InFlight.IsZero() {
				t.Errorf("the kept state moved: %+v", st)
			}
		})
	}

	t.Run("an interactive session reads interactive with the read broken", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		f.facts.Mode.Value = observe.ModeInteractive
		cmd := f.script(t, "needs.sh", "cat >/dev/null\ntouch .niwa/answers/ran\nexit 1\n")
		f.writeConfig(t, answersTable("needs", cmd))
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive"}, "case")
		if _, err := os.Stat(filepath.Join(f.root, ".niwa", "answers", "ran")); err == nil {
			t.Error("the needs read ran for an interactive session")
		}
	})

	t.Run("unreadable pending calls", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		cmd := f.needsScript(t, needsWaitDoc(answerTestSession, ""))
		f.writeConfig(t, answersTable("needs", cmd))
		if err := os.Remove(sessionattach.TranscriptPath(f.home, f.inst, answerTestSession)); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(sessionattach.TranscriptPath(f.home, f.inst, answerTestSession), 0o700); err != nil {
			t.Fatal(err)
		}
		line := f.pass(t)
		if line["reason"] == "nobody-there" || line["decision"] == "would-act" {
			t.Errorf("a dialog whose calls couldn't be read moved: %v", line)
		}
	})
}

// TestNeedsConfiguredGate: an answers configuration that can't be read
// configures no needs read, and a needs table alone turns no other question
// on.
func TestNeedsConfiguredGate(t *testing.T) {
	f := newAnswerFixture(t, "")
	g := newAnswerGate(f.home, removalpass.AnswerActBudget)
	if g.NeedsConnected(f.root) {
		t.Fatal("a workspace with no needs table reads connected")
	}
	if n := g.Needs(observe.Marker{SessionID: answerTestSession, WorkspaceRoot: f.root}); n.Configured {
		t.Fatalf("no needs table gave %+v", n)
	}
	f.writeConfig(t, answersTable("needs", ".niwa/answers/needs.sh"))
	g = newAnswerGate(f.home, removalpass.AnswerActBudget)
	if !g.NeedsConnected(f.root) {
		t.Fatal("a needs table doesn't read connected")
	}
	f.writeConfig(t, "[session.answers.needs\n")
	g = newAnswerGate(f.home, removalpass.AnswerActBudget)
	if g.NeedsConnected(f.root) {
		t.Fatal("an unreadable configuration reads connected")
	}
}
