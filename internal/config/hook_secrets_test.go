package config

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// hookSecretsDecls declares the secrets the hook-secrets tests list: one with
// a value in [env.secrets], one only described in [env.secrets.optional], and
// one in [claude.env.secrets].
const hookSecretsDecls = `
[vault.providers.team]
kind = "fake"

[env.secrets]
STORE_ACCESS_KEY = "vault://team/store-access"

[env.secrets.optional]
STORE_SECRET_KEY = "the store's secret key"

[claude.env.secrets]
SETTINGS_TOKEN = "vault://team/settings"
`

// TestHookSecretsListLoads: both tables take a secrets list of declared
// names, credential-shaped ones included, and it reads back as written.
func TestHookSecretsListLoads(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith(hookSecretsDecls + `
[session.on_reap]
command = "true"
env = ["STORE_DIR"]
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]

[session.before_remove]
command = "true"
secrets = ["SETTINGS_TOKEN"]
`)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing reported %v; the secrets key must decode", result.Warnings)
	}
	s := result.Config.Session
	if got := s.OnReap.Secrets; !slices.Equal(got, []string{"STORE_ACCESS_KEY", "STORE_SECRET_KEY"}) {
		t.Errorf("on_reap secrets = %v", got)
	}
	if got := s.BeforeRemove.Secrets; !slices.Equal(got, []string{"SETTINGS_TOKEN"}) {
		t.Errorf("before_remove secrets = %v", got)
	}
}

// TestHookSecretsRefusesUndeclaredName: a name the config doesn't declare as
// a secret is refused, naming the field, the name and where to declare it. A
// name declared only as a plain variable doesn't count.
func TestHookSecretsRefusesUndeclaredName(t *testing.T) {
	for _, table := range []string{"on_reap", "before_remove"} {
		for _, name := range []string{"HOST_ONLY_KEY", "PLAIN_VAR"} {
			t.Run(table+"/"+name, func(t *testing.T) {
				_, err := Parse([]byte(sessionConfigWith(hookSecretsDecls + fmt.Sprintf(`
[env.vars]
PLAIN_VAR = "x"

[session.%s]
command = "true"
secrets = [%q]
`, table, name))))
				if err == nil {
					t.Fatalf("%q loaded without complaint", name)
				}
				want := fmt.Sprintf("session.%s.secrets: %q is not declared as a secret in this workspace config; declare it in [env.secrets] or [claude.env.secrets]", table, name)
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v\nwant it to contain %q", err, want)
				}
			})
		}
	}
}

// TestHookSecretsRefusals: reserved names, a name listed twice and a name in
// both env and secrets are refused.
func TestHookSecretsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, frag, want string
	}{
		{"reserved", `secrets = ["NIWA_STORE_KEY"]`, "names starting NIWA_ are reserved"},
		{"path", `secrets = ["PATH"]`, "niwa sets PATH itself"},
		{"twice", `secrets = ["STORE_ACCESS_KEY", "STORE_ACCESS_KEY"]`, "is listed more than once"},
		{"both", "env = [\"STORE_ACCESS_KEY\"]\nsecrets = [\"STORE_ACCESS_KEY\"]", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decls := strings.Replace(hookSecretsDecls, "[env.secrets.optional]\n", "[env.secrets.optional]\nNIWA_STORE_KEY = \"x\"\nPATH = \"x\"\n", 1)
			_, err := Parse([]byte(sessionConfigWith(decls + "\n[session.on_reap]\ncommand = \"true\"\n" + tc.frag + "\n")))
			if err == nil {
				t.Fatal("loaded without complaint")
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestHookSecretsLeaveEnvRefusalsUnchanged: a credential-shaped name in a
// table's env list is refused exactly as before, even when the same config
// lists declared secrets, and even when the name is itself a declared secret.
func TestHookSecretsLeaveEnvRefusalsUnchanged(t *testing.T) {
	for _, table := range []string{"on_reap", "before_remove"} {
		_, err := Parse([]byte(sessionConfigWith(hookSecretsDecls + fmt.Sprintf(`
[session.%s]
command = "true"
env = ["STORE_ACCESS_KEY"]
secrets = ["STORE_SECRET_KEY"]
`, table))))
		if err == nil {
			t.Fatalf("%s: a credential-shaped env name loaded", table)
		}
		want := fmt.Sprintf(`session.%s.env: "STORE_ACCESS_KEY": it looks like a credential (ends _KEY); these lists never carry credentials`, table)
		if err.Error() != want {
			t.Errorf("%s: error = %q\nwant      %q", table, err.Error(), want)
		}
	}
}
