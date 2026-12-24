package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ownerEcho is the echo a question-owner answer carries for the fixture's
// session.
var ownerEcho = fmt.Sprintf(`"question":"question-owner","session_id":"%s"`, answerTestSession)

// ownerAsk asks the fixture's workspace question-owner about its session
// through a fresh pass gate.
func ownerAsk(f *answerFixture, gone time.Time) observe.OwnerAnswer {
	m := observe.Marker{SessionID: answerTestSession, DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst}
	return newAnswerGate(f.home, answerPassBudget).Owner(m, orphanParentS, gone)
}

func TestQuestionOwnerAnswers(t *testing.T) {
	gone := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	id := orphanParentS + "/d1"
	for _, c := range []struct {
		name   string
		script string
		want   observe.OwnerAnswer
	}{
		{"orphaned", answerJSON(ownerEcho + `,"answer":"orphaned","identities":["` + id + `"]`),
			observe.OwnerAnswer{Answer: observe.OwnerOrphaned, Identities: []string{id}, Answers: []string{"question-owner=orphaned"}}},
		{"owned", answerJSON(ownerEcho + `,"answer":"owned","owners":["` + orphanGrandS + `"]`),
			observe.OwnerAnswer{Answer: observe.OwnerOwned, Owners: []string{orphanGrandS}, Answers: []string{"question-owner=owned"}}},
		{"none", answerJSON(ownerEcho + `,"answer":"none"`),
			observe.OwnerAnswer{Answer: observe.OwnerNone, Answers: []string{"question-owner=none"}}},
		{"an open list is ignored", answerJSON(ownerEcho + `,"answer":"none","open":["x"]`),
			observe.OwnerAnswer{Answer: observe.OwnerNone, Answers: []string{"question-owner=none"}}},
		{"undecided", answerJSON(ownerEcho + `,"answer":"undecided"`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUndecided, Answers: []string{"question-owner=undecided"}}},
		{"failed", "echo 'koto is not installed' >&2\nexit 1\n",
			observe.OwnerAnswer{Fail: observe.WhyAnswerFailed, Detail: "koto is not installed"}},
		{"orphaned with no identity", answerJSON(ownerEcho + `,"answer":"orphaned"`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: "an orphaned answer names no question"}},
		{"an identity that isn't one", answerJSON(ownerEcho + `,"answer":"orphaned","identities":["just-a-name"]`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: "an identity is not <session id>/<decision id>"}},
		{"an identity with a path in it", answerJSON(ownerEcho + `,"answer":"orphaned","identities":["a/b/c"]`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: "an identity is not <session id>/<decision id>"}},
		{"owned with no owner", answerJSON(ownerEcho + `,"answer":"owned"`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: "an owned answer names no owner"}},
		{"an owner that isn't a bare name", answerJSON(ownerEcho + `,"answer":"owned","owners":["../x"]`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: "an owner is not a bare name"}},
		{"a dialog word", answerJSON(ownerEcho + `,"answer":"go"`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: `"go" is not an answer question-owner takes`}},
		{"another session", answerJSON(`"question":"question-owner","session_id":"other","answer":"none"`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: "the answer doesn't echo the session id"}},
		{"another question", answerJSON(`"question":"mode","session_id":"` + answerTestSession + `","answer":"none"`),
			observe.OwnerAnswer{Fail: observe.WhyAnswerUnreadable, Detail: "the answer doesn't echo the question"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newAnswerFixture(t, "")
			cmd := f.script(t, "owner.sh", c.script)
			f.writeConfig(t, answersTable("question_owner", cmd))
			got := ownerAsk(f, gone)
			c.want.Command = cmd
			if got.Answer != c.want.Answer || got.Fail != c.want.Fail || got.Command != c.want.Command ||
				(c.want.Detail != "" && got.Detail != c.want.Detail) ||
				!slices.Equal(got.Identities, c.want.Identities) || !slices.Equal(got.Owners, c.want.Owners) || !slices.Equal(got.Answers, c.want.Answers) {
				t.Fatalf("answer = %+v, want %+v", got, c.want)
			}
		})
	}

	t.Run("lists over 32", func(t *testing.T) {
		f := newAnswerFixture(t, "")
		ids := make([]string, 33)
		for i := range ids {
			ids[i] = fmt.Sprintf(`"%s/d%d"`, orphanParentS, i)
		}
		cmd := f.script(t, "owner.sh", answerJSON(ownerEcho+`,"answer":"orphaned","identities":[`+strings.Join(ids, ",")+`]`))
		f.writeConfig(t, answersTable("question_owner", cmd))
		if got := ownerAsk(f, gone); got.Fail != observe.WhyAnswerUnreadable {
			t.Fatalf("answer = %+v", got)
		}
	})
}

func TestQuestionOwnerRequest(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "owner.sh", `cat > .niwa/answers/request.json
echo "$NIWA_QUESTION" > .niwa/answers/question
`+answerJSON(ownerEcho+`,"answer":"none"`))
	f.writeConfig(t, answersTable("question_owner", cmd))
	gone := time.Date(2026, 12, 14, 8, 0, 0, 0, time.FixedZone("x", 3600))
	if got := ownerAsk(f, gone); got.Answer != observe.OwnerNone {
		t.Fatalf("answer = %+v", got)
	}
	data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	if req["schema"] != "niwa.session.question/v1" || req["question"] != "question-owner" || req["session_id"] != answerTestSession || req["dispatch_id"] != "d-answer-test" {
		t.Fatalf("request = %s", data)
	}
	for _, key := range []string{"dialog", "hold"} {
		if _, ok := req[key]; ok {
			t.Fatalf("a question-owner request carries %s: %s", key, data)
		}
	}
	owner, _ := req["owner"].(map[string]any)
	if owner["parent_session_id"] != orphanParentS || owner["parent_gone_since"] != "2026-12-14T07:00:00Z" {
		t.Fatalf("owner = %v", owner)
	}
	if q, _ := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "question")); strings.TrimSpace(string(q)) != "question-owner" {
		t.Fatalf("NIWA_QUESTION = %q", q)
	}
}

func TestQuestionOwnerUnconfigured(t *testing.T) {
	// A workspace that configures only the dialog questions, and one that
	// configures none, start nothing for question-owner.
	for _, answers := range []string{"", answersTable("leave_standing", ".niwa/answers/leave.sh")} {
		f := newAnswerFixture(t, answers)
		before := removalpass.ConfiguredCommandStarts.Load()
		if got := ownerAsk(f, time.Now()); got.Fail != observe.WhyQuestionOwnerUnconfigured || got.Command != "" {
			t.Fatalf("answer = %+v", got)
		}
		if n := removalpass.ConfiguredCommandStarts.Load() - before; n != 0 {
			t.Fatalf("%d commands started", n)
		}
	}
	f := newAnswerFixture(t, "")
	f.writeConfig(t, answersTable("question_owner", "true")+"\nthis is not toml [[\n")
	if got := ownerAsk(f, time.Now()); got.Fail != observe.WhyAnswersConfigUnreadable {
		t.Fatalf("answer = %+v", got)
	}
}

// TestQuestionOwnerAloneLeavesDialogsToNiwa keeps a question_owner table out
// of the dialog questions: a workspace that configures only it asks nothing
// about a dialog.
func TestQuestionOwnerAloneLeavesDialogsToNiwa(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "owner.sh", "echo asked >> .niwa/answers/asked\n"+answerJSON(ownerEcho+`,"answer":"none"`))
	f.writeConfig(t, answersTable("question_owner", cmd))
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there"}, "answers")
	if _, err := os.Stat(filepath.Join(f.root, ".niwa", "answers", "asked")); !os.IsNotExist(err) {
		t.Fatalf("question-owner was asked about a dialog: %v", err)
	}
}

// TestOrphanEndToEnd runs observer passes with package cli's own
// configuration over a real lineage store, a real jobs directory and a
// question-owner script: a worker whose coordinator was removed gets one
// would-act / orphaned line once the coordinator has been gone 10 minutes,
// and a coordinator that comes back writes parent-live.
func TestOrphanEndToEnd(t *testing.T) {
	f := newAnswerFixture(t, "")
	claudeDir := filepath.Join(f.home, "claude-config")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	jobs := filepath.Join(claudeDir, "jobs")
	if err := os.MkdirAll(filepath.Join(jobs, answerTestSession[:8]), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobs, answerTestSession[:8], "state.json"), []byte(`{"sessionId":"`+answerTestSession+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const workerD, parentD = "0b9a3c1e-5f2d-4a7b-8c6e-1d2f3a4b5c6d", "1c8b2d0f-6e3c-4b8a-9d7f-2e3f4a5b6c7d"
	m := observe.Marker{SessionID: answerTestSession, DispatchID: workerD, WorkspaceRoot: f.root, Instance: f.inst, DispatchedAt: f.now.Add(-time.Hour)}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(f.home), m); err != nil {
		t.Fatal(err)
	}
	entry := func(dispatch, session, parentDispatch, parentSession string) lineage.Entry {
		src := lineage.SourceNone
		if parentSession != "" {
			src = lineage.SourceObserved
		}
		return lineage.Entry{
			DispatchID: dispatch, SessionID: session, Instance: "ws-1", Agent: "claude", Origin: lineage.OriginDispatch,
			WrittenAt:      "2026-12-14T08:00:00Z",
			ParentSession:  lineage.Link{ID: parentSession, Source: src},
			ParentDispatch: lineage.Link{ID: parentDispatch, Source: src},
			Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
		}
	}
	for _, e := range []lineage.Entry{entry(parentD, orphanParentS, "", ""), entry(workerD, answerTestSession, parentD, orphanParentS)} {
		if err := workspace.CreateLineageEntry(f.root, e); err != nil {
			t.Fatal(err)
		}
	}
	id := orphanParentS + "/d1"
	cmd := f.script(t, "owner.sh", answerJSON(ownerEcho+`,"answer":"orphaned","identities":["`+id+`"]`))
	f.writeConfig(t, answersTable("question_owner", cmd))

	cfg := f.config()
	cfg.Reader = listingRunner{runner.Listing{Rows: []runner.Row{{ID: answerTestSession[:8], SessionID: answerTestSession, PID: 4243, Status: "idle", State: "working"}}}}
	if cfg.JobsDir != jobs {
		t.Fatalf("the observer reads jobs from %q, want %q", cfg.JobsDir, jobs)
	}
	w := observe.NewWatcher(cfg, "v")
	start := f.now
	for range 6 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(2 * time.Minute)
	}
	lines := f.decisionLines(t)
	var words []string
	for _, l := range lines {
		words = append(words, fmt.Sprint(l["decision"], "/", l["reason"]))
	}
	if strings.Join(words, ",") != "leave/parent-gone-waiting,would-act/orphaned" {
		t.Fatalf("lines = %v", words)
	}
	l := lines[1]
	wantLine(t, l, map[string]any{"parent": orphanParentS, "message": "orphan-return", "identities": "[" + id + "]", "answers": "[question-owner=orphaned]", "class": string(observe.ClassTurnEndedIdle)})
	if at, _ := time.Parse(time.RFC3339Nano, l["t"].(string)); at.Sub(start) != observe.OrphanWait {
		t.Fatalf("the would-send came %v after the first absent pass", at.Sub(start))
	}

	// The coordinator's job entry comes back.
	if err := os.MkdirAll(filepath.Join(jobs, orphanParentS[:8]), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobs, orphanParentS[:8], "state.json"), []byte(`{"sessionId":"`+orphanParentS+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if last := f.decisionLines(t); fmt.Sprint(last[len(last)-1]["reason"]) != "parent-live" || len(last) != 3 {
		t.Fatalf("after the parent came back: %v", last[len(last)-1])
	}
}

// TestQuestionOwnerGuideExampleWorks runs the guide's question-owner example,
// copied as written, against the gate.
func TestQuestionOwnerGuideExampleWorks(t *testing.T) {
	f := newAnswerFixture(t, "")
	f.writeConfig(t, guideExample(t, "question-owner-config"))
	script := filepath.Join(f.root, ".niwa", "answers", "owner.sh")
	if err := os.WriteFile(script, []byte(guideExample(t, "question-owner-command")), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.root, ".niwa", "answers", "owner")
	gone := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)

	if got := ownerAsk(f, gone); got.Answer != observe.OwnerNone {
		t.Fatalf("with no file: %+v", got)
	}
	id1, id2 := orphanParentS+"/d1", orphanParentS+"/d2"
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("other-session owned x\n" + answerTestSession + " orphaned " + id1 + " " + id2 + "\n")
	if got := ownerAsk(f, gone); got.Answer != observe.OwnerOrphaned || !slices.Equal(got.Identities, []string{id1, id2}) {
		t.Fatalf("orphaned: %+v", got)
	}
	write(answerTestSession + " owned " + orphanGrandS + "\n")
	if got := ownerAsk(f, gone); got.Answer != observe.OwnerOwned || !slices.Equal(got.Owners, []string{orphanGrandS}) {
		t.Fatalf("owned: %+v", got)
	}
	write(answerTestSession + " undecided\n")
	if got := ownerAsk(f, gone); got.Fail != observe.WhyAnswerUndecided {
		t.Fatalf("undecided: %+v", got)
	}
}
