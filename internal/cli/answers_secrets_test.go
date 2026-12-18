package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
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
	wantLine(t, line, map[string]any{"decision": "leave", "reason": "answer-failed", "question": "leave-standing", "command": cmd})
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
	cfg, err := loadWorkspaceConfig(f.root)
	if err != nil {
		t.Fatalf("a declared secret refused: %v", err)
	}
	if got := cfg.Session.Answers.Mode.Secrets; len(got) != 1 || got[0] != "STORE_ACCESS_KEY" {
		t.Errorf("secrets = %v", got)
	}
	f.writeConfig(t, answersTable("leave_standing", "l", `secrets = ["NOT_DECLARED"]`)+answerSecretDecls)
	if _, err := loadWorkspaceConfig(f.root); err == nil || !strings.Contains(err.Error(), "session.answers.leave_standing.secrets") {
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
