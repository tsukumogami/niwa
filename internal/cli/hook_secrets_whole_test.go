package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// madeUpHookURL is a secret that holds a login and a path, each of which another
// part of niwa could take for a value of its own.
const madeUpHookURL = "https://app:made-up-pw@hooks.example/services/made-up-path"

var hookURLDecls = strings.ReplaceAll(failingVaultDecls, "STORE_ACCESS_KEY", "HOOK_URL")

// What a command prints of a declared secret is replaced whole, also when the
// secret holds another value.
func TestCommandOutputShowsNoPartOfADeclaredSecret(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", "made-up-path")
	secrets := func(t *testing.T) {
		useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
		storeValues(t, time.Hour, map[string]string{"store-access": madeUpHookURL})
	}
	check := func(t *testing.T, name, text, want string) {
		t.Helper()
		if !strings.Contains(text, want) || strings.Contains(text, "hooks.example") {
			t.Errorf("%s: %q, want %q in it", name, text, want)
		}
	}
	t.Run("on_reap", func(t *testing.T) {
		root := setupHookWorkspace(t, true)
		secrets(t)
		appendConfigText(t, root, hookURLDecls)
		appendOnReapConfig(t, root, `command = "echo out $HOOK_URL.; echo key $NIWA_REAP_KEY; echo err $HOOK_URL. >&2; exit 1"
secrets = ["HOOK_URL"]`)
		var out bytes.Buffer
		step := removalpass.NewOnReapStep(root, &out)
		step.Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID, Mapped: true})
		check(t, "the output", out.String(), "out ***.\n")
		check(t, "the reason", step.LastWarning, "err ***.")
		if !strings.Contains(out.String(), "key "+reapDeadSessionID+"\n") {
			t.Errorf("the reap key isn't shown: %q", out.String())
		}
	})
	t.Run("before_remove", func(t *testing.T) {
		root := setupHookWorkspace(t, true)
		secrets(t)
		appendConfigText(t, root, hookURLDecls)
		appendBeforeRemoveConfig(t, root, "command = \"echo no $HOOK_URL.; exit 1\"\nsecrets = [\"HOOK_URL\"]")
		_, reason, _ := askGate(t, root)
		check(t, "the reason", reason, "no ***.")
	})
	t.Run("answers", func(t *testing.T) {
		for name, script := range map[string]string{
			"its error": "cat >/dev/null\necho \"no $HOOK_URL.\" >&2\nexit 1\n",
			"its reason": `req=$(cat)
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
printf '{"schema":"niwa.session.answer/v1","question":"leave-standing","session_id":"%s","call_id":"%s","answer":"leave","reason":"no %s."}\n' "$NIWA_SESSION_ID" "$call" "$HOOK_URL"
`,
		} {
			f := newAnswerFixture(t, "")
			secrets(t)
			cmd := f.script(t, "secret.sh", script)
			f.writeConfig(t, answersTable("leave_standing", cmd, `secrets = ["HOOK_URL"]`)+hookURLDecls)
			detail, _ := f.pass(t)["detail"].(string)
			check(t, name, detail, "no ***.")
		}
	})
}
