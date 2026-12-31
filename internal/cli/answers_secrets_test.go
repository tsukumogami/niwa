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
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// answerSecretDecls declares the stand-in provider and three secrets for an
// answer fixture's workspace configuration, as appendHookSecretDecls does for
// a removal command's.
const answerSecretDecls = `
[vault.providers.team]
kind = "hookstub"

[env.secrets]
STORE_ACCESS_KEY = "vault://team/store-access"
OTHER_TOKEN = "vault://team/other"

[claude.env.secrets]
STORE_SECRET_KEY = "vault://team/store-secret"
`

// An answering command receives the secrets its table lists, resolved the way
// a removal command's are, in its process environment only. A name the table
// doesn't list isn't passed, whether it's declared as a secret or set in
// niwa's own environment. A value the command echoes into stderr is redacted
// from the can't-tell reason the decision line and the kept state carry.
func TestAnswerCommandGetsItsDeclaredSecrets(t *testing.T) {
	useHookStubVault(t)
	t.Setenv("OTHER_TOKEN", "from-niwas-environment")
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "secret.sh", `cat >/dev/null
env | cut -d= -f1 > .niwa/answers/env-names
echo "store refused key $STORE_ACCESS_KEY" >&2
exit 1
`)
	f.writeConfig(t, answersTable("leave_standing", cmd, `secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`)+answerSecretDecls)

	line := f.pass(t)
	wantLine(t, line, map[string]any{"decision": "cant-tell", "reason": "answer-failed", "question": "leave-standing", "command": cmd})
	if d, _ := line["detail"].(string); d != "store refused key ***" {
		t.Errorf("detail %q, want the value redacted", d)
	}
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(f.home), "*.jsonl"))
	if len(files) == 0 {
		t.Fatal("no record file")
	}
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		assertNoSecretValue(t, "the observer's record", string(data))
	}
	if n := f.state(t).AnswerHold; n != nil {
		assertNoSecretValue(t, "the kept hold", n.Reason)
	}
	names := commandEnvNames(t, filepath.Join(f.root, ".niwa", "answers", "env-names"))
	for _, want := range []string{"STORE_ACCESS_KEY", "STORE_SECRET_KEY"} {
		if !slices.Contains(names, want) {
			t.Errorf("the command's environment %v lacks %s", names, want)
		}
	}
	if slices.Contains(names, "OTHER_TOKEN") {
		t.Errorf("the command's environment %v holds OTHER_TOKEN, which its table doesn't list", names)
	}
}

// A table's secrets list loads when every name is declared as a secret, and
// is refused, naming the key, when one isn't.
func TestAnswerSecretsLoad(t *testing.T) {
	f := newAnswerFixture(t, "")
	f.writeConfig(t, answersTable("mode", "m", `secrets = ["STORE_ACCESS_KEY"]`)+answerSecretDecls)
	cfg, err := sessionlist.LoadWorkspaceConfig(f.root)
	if err != nil {
		t.Fatalf("a declared secret refused: %v", err)
	}
	if got := cfg.Session.Answers.Mode.Secrets; len(got) != 1 || got[0] != "STORE_ACCESS_KEY" {
		t.Errorf("secrets = %v", got)
	}
	f.writeConfig(t, answersTable("leave_standing", "l", `secrets = ["NOT_DECLARED"]`)+answerSecretDecls)
	if _, err := sessionlist.LoadWorkspaceConfig(f.root); err == nil || !strings.Contains(err.Error(), "session.answers.leave_standing.secrets") {
		t.Errorf("an undeclared name: err = %v, want a refusal naming the key", err)
	}
}

// A value the command puts in a leave's reason is redacted from the hold the
// session's kept state records and from the decision line.
func TestAnswerSecretRedactedFromALeaveReason(t *testing.T) {
	useHookStubVault(t)
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "secret.sh", `req=$(cat)
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
printf '{"schema":"niwa.session.answer/v1","question":"leave-standing","session_id":"%s","call_id":"%s","answer":"leave","reason":"held with %s"}\n' "$NIWA_SESSION_ID" "$call" "$STORE_SECRET_KEY"
`)
	f.writeConfig(t, answersTable("leave_standing", cmd, `secrets = ["STORE_SECRET_KEY"]`)+answerSecretDecls)
	line := f.pass(t)
	wantLine(t, line, map[string]any{"decision": "leave", "reason": "workspace-held", "detail": "held with ***"})
	h := f.state(t).AnswerHold
	if h == nil || h.Reason != "held with ***" {
		t.Fatalf("kept hold %+v, want the value redacted", h)
	}
}

// assertNoSecretText fails when the first six bytes of a secret value, enough
// to show its front survived a cut, reached the decision record or
// the session's kept state.
func (f *answerFixture) assertNoSecretText(t *testing.T) {
	t.Helper()
	kept, err := json.Marshal(f.state(t))
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{"the kept state": string(kept)}
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(f.home), "*.jsonl"))
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		texts["the observer's record"] += string(data)
	}
	for where, text := range texts {
		for _, v := range []string{hookAccessValue, hookSecretValue} {
			if strings.Contains(text, v[:6]) {
				t.Errorf("the front of a secret value reached %s:\n%s", where, text)
			}
		}
	}
}

// An answer word that isn't one the question takes is quoted, cut to 40
// bytes, in the unreadable line. A secret value in it is redacted before
// it's cut, so not even the value's front survives the cut.
func TestAnswerSecretRedactedBeforeAnUnknownWordIsCut(t *testing.T) {
	useHookStubVault(t)
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "secret.sh", `req=$(cat)
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
printf '{"schema":"niwa.session.answer/v1","question":"leave-standing","session_id":"%s","call_id":"%s","answer":"%s"}\n' "$NIWA_SESSION_ID" "$call" "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa$STORE_ACCESS_KEY"
`)
	f.writeConfig(t, answersTable("leave_standing", cmd, `secrets = ["STORE_ACCESS_KEY"]`)+answerSecretDecls)
	line := f.pass(t)
	wantLine(t, line, map[string]any{"decision": "cant-tell", "reason": "answer-unreadable", "question": "leave-standing"})
	if d, _ := line["detail"].(string); !strings.Contains(d, "aaa***") {
		t.Errorf("detail %q, want the value redacted before the cut", d)
	}
	f.assertNoSecretText(t)
}

// A mode answer's basis and holder are shown on the decision line and kept
// as given, so one that holds a secret value is refused as unreadable, and
// the value reaches neither the line nor the kept state.
func TestModeAnswerBasisOrHolderHoldingASecretIsUnreadable(t *testing.T) {
	for _, field := range []string{"basis", "holder"} {
		t.Run(field, func(t *testing.T) {
			useHookStubVault(t)
			f := newAnswerFixture(t, "")
			cmd := f.script(t, "mode.sh", modeAnswerScript(`"answer":"interactive","`+field+`":"'"$STORE_ACCESS_KEY"'"`))
			f.writeConfig(t, answersTable("mode", cmd, `secrets = ["STORE_ACCESS_KEY"]`)+answerSecretDecls)
			line := f.pass(t)
			wantLine(t, line, map[string]any{"decision": "cant-tell", "reason": "answer-unreadable", "question": "mode", "command": cmd}, "basis", "holder")
			if d, _ := line["detail"].(string); !strings.Contains(d, "holds a secret value") {
				t.Errorf("detail %q", d)
			}
			for _, k := range []string{"basis", "holder"} {
				if _, ok := line[k]; ok {
					t.Errorf("the line carries %s: %v", k, line)
				}
			}
			f.assertNoSecretText(t)
		})
	}
}

// Only a secret value of 8 bytes or more refuses a basis or holder: a short
// one equal to an ordinary label, here "lease", doesn't refuse that label,
// while a long value in the same answer's holder still does.
func TestModeAnswerShortSecretDoesNotRefuseALabel(t *testing.T) {
	useHookStubVault(t)
	decls := answerSecretDecls + "SHORT_KEY = \"vault://team/short\"\n"
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "mode.sh", modeAnswerScript(`"answer":"interactive","basis":"lease","holder":"someone"`))
	f.writeConfig(t, answersTable("mode", cmd, `secrets = ["SHORT_KEY", "STORE_ACCESS_KEY"]`)+decls)
	line := f.pass(t)
	if line["reason"] == "answer-unreadable" || line["basis"] != "lease" {
		t.Fatalf("a 5-byte secret refused basis lease: %v", line)
	}

	f = newAnswerFixture(t, "")
	cmd = f.script(t, "mode.sh", modeAnswerScript(`"answer":"interactive","basis":"lease","holder":"'"$STORE_ACCESS_KEY"'"`))
	f.writeConfig(t, answersTable("mode", cmd, `secrets = ["SHORT_KEY", "STORE_ACCESS_KEY"]`)+decls)
	wantLine(t, f.pass(t), map[string]any{"reason": "answer-unreadable", "detail": "a mode answer's basis or holder holds a secret value"}, "basis", "holder")
	f.assertNoSecretText(t)
}

// idleWithParentGone makes the fixture's session an idle worker whose parent
// has no job entry, and returns a watcher that lists it so.
func (f *answerFixture) idleWithParentGone(t *testing.T) *observe.Watcher {
	t.Helper()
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
	m := observe.Marker{SessionID: answerTestSession, DispatchID: workerD, WorkspaceRoot: f.root, Instance: f.inst, DispatchedAt: f.now().Add(-time.Hour)}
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
	cfg := f.config()
	cfg.Reader = listingRunner{runner.Listing{Rows: []runner.Row{{ID: answerTestSession[:8], SessionID: answerTestSession, PID: 4243, Status: "idle", State: "working"}}}}
	return observe.NewWatcher(cfg, "v")
}

// A question-owner answer's lists are redacted after they're checked, so a
// kept identity can hold ***. The worker's kept state still reads back with
// it, and the next passes compare it as the same note: no new line, no
// refusal, no failure. An owner that held a secret reads back as *** too.
func TestOwnerListsHoldingARedactedSecretReadBack(t *testing.T) {
	useHookStubVault(t)
	f := newAnswerFixture(t, "")
	w := f.idleWithParentGone(t)
	cmd := f.script(t, "owner.sh", answerJSON(ownerEcho+`,"answer":"orphaned","identities":["`+orphanParentS+`/'"$STORE_ACCESS_KEY"'"]`))
	f.writeConfig(t, answersTable("question_owner", cmd, `secrets = ["STORE_ACCESS_KEY"]`)+answerSecretDecls)
	for range 9 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.advance(2 * time.Minute)
	}
	var words []string
	for _, l := range f.decisionLines(t) {
		words = append(words, fmt.Sprint(l["decision"], "/", l["reason"]))
	}
	if strings.Join(words, ",") != "leave/parent-gone-waiting,would-act/orphaned" {
		t.Fatalf("lines = %v, want the would-act once and no line after it", words)
	}
	st, err := observe.ReadUnstickState(f.home, answerTestSession)
	if err != nil {
		t.Fatalf("the kept state doesn't read back: %v", err)
	}
	if st.Orphan == nil || !slices.Equal(st.Orphan.Identities, []string{orphanParentS + "/***"}) {
		t.Fatalf("kept orphan note %+v", st.Orphan)
	}
	f.assertNoSecretText(t)

	owner := f.script(t, "owned.sh", answerJSON(ownerEcho+`,"answer":"owned","owners":["'"$STORE_ACCESS_KEY"'"]`))
	f.writeConfig(t, answersTable("question_owner", owner, `secrets = ["STORE_ACCESS_KEY"]`)+answerSecretDecls)
	if a := ownerAsk(f, f.now()); a.Fail != "" || !slices.Equal(a.Owners, []string{"***"}) {
		t.Fatalf("owned answer %+v, want the owner redacted", a)
	}
}
