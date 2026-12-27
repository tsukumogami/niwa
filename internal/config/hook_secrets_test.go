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
// a secret is refused, giving the entry's place and where to declare it. A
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
				want := fmt.Sprintf("session.%s.secrets[0]: this name is not declared as a secret in this workspace config; declare it in [env.secrets] or [claude.env.secrets]", table)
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

// TestListsOfNamesDontRepeatAnEntry: every refusal of an entry in a list of
// variable names gives its place and never the entry, which holds a value when
// someone wrote NAME=value or the value alone.
func TestListsOfNamesDontRepeatAnEntry(t *testing.T) {
	const good = `"FINE_NAME", `
	for _, tc := range []struct{ name, frag, want string }{
		{"name and value, passthrough", "[session.dispatch_env]\npassthrough = [" + good + `"THING=fakevalue"]`, "session.dispatch_env.passthrough[1]: not a variable name"},
		{"name and value, unset", "[session.dispatch_env]\nunset = [" + good + `"THING=fakevalue"]`, "session.dispatch_env.unset[1]: not a variable name"},
		{"name and value, on_reap env", "[session.on_reap]\ncommand = \"true\"\nenv = [" + good + `"THING=fakevalue"]`, "session.on_reap.env[1]: not a variable name"},
		{"name and value, before_remove env", "[session.before_remove]\ncommand = \"true\"\nenv = [" + good + `"THING=fakevalue"]`, "session.before_remove.env[1]: not a variable name"},
		{"name and value, answers env", "[session.answers.mode]\ncommand = \"true\"\nenv = [" + good + `"THING=fakevalue"]`, "session.answers.mode.env[1]: not a variable name"},
		{"name and value, secrets", "[session.on_reap]\ncommand = \"true\"\nsecrets = [\"STORE_ACCESS_KEY\", \"THING=fakevalue\"]", "session.on_reap.secrets[1]: not a variable name"},
		{"value alone, secrets", "[session.before_remove]\ncommand = \"true\"\nsecrets = [\"STORE_ACCESS_KEY\", \"fakevalue\"]", "session.before_remove.secrets[1]: this name is not declared as a secret"},
		{"value alone, answers secrets", "[session.answers.mode]\ncommand = \"true\"\nsecrets = [\"fakevalue\"]", "session.answers.mode.secrets[0]: this name is not declared as a secret"},
		{"value twice", "[session.dispatch_env]\npassthrough = [\"fakevalue\", \"fakevalue\"]", "session.dispatch_env.passthrough[1]: this name is listed more than once"},
		{"secret twice", "[session.on_reap]\ncommand = \"true\"\nsecrets = [\"STORE_ACCESS_KEY\", \"STORE_ACCESS_KEY\"]", "session.on_reap.secrets[1]: this name is listed more than once"},
		{"name and value, optional", "[session.on_reap]\ncommand = \"true\"\noptional_secrets = [\"STORE_ACCESS_KEY\", \"THING=fakevalue\"]", "session.on_reap.optional_secrets[1]: not a variable name"},
		{"value alone, optional", "[session.before_remove]\ncommand = \"true\"\noptional_secrets = [\"fakevalue\"]", "session.before_remove.optional_secrets[0]: this name is not declared as a secret"},
		{"optional twice", "[session.on_reap]\ncommand = \"true\"\noptional_secrets = [\"STORE_ACCESS_KEY\", \"STORE_ACCESS_KEY\"]", "session.on_reap.optional_secrets[1]: this name is listed more than once"},
		{"value in env and optional", "[session.on_reap]\ncommand = \"true\"\nenv = [\"fakevalue\"]\noptional_secrets = [\"fakevalue\"]", "session.on_reap.optional_secrets[0]: this name is also in the table's env list; a secret goes in optional_secrets only"},
		{"optional and required", "[session.on_reap]\ncommand = \"true\"\nsecrets = [\"STORE_ACCESS_KEY\"]\noptional_secrets = [\"STORE_ACCESS_KEY\"]", "session.on_reap.optional_secrets[0]: this name is also in the table's secrets list"},
		{"a profile's name", "[session.dispatch_env]\nunset = [\"enable_claudeai_mcp_servers\"]", "session.dispatch_env.unset[0]: a dispatch profile owns"},
		{"value in both lists", "[session.dispatch_env]\npassthrough = [\"fakevalue\"]\nunset = [\"fakevalue\"]", "session.dispatch_env.unset[0]: this name is also listed in passthrough"},
		{"value declared elsewhere", "[session.env]\npromote = [\"fakevalue\"]\n[session.dispatch_env]\npassthrough = [\"fakevalue\"]", "session.dispatch_env.passthrough[0]: this name is also declared in [session.env]"},
		{"value in env and secrets", "[session.on_reap]\ncommand = \"true\"\nenv = [\"fakevalue\"]\nsecrets = [\"fakevalue\"]", "session.on_reap.secrets[0]: this name is also in the table's env list"},
		{"value like a credential's name", "[session.on_reap]\ncommand = \"true\"\nenv = [\"fakevalue_key\"]", "session.on_reap.env[0]: it looks like a credential (ends _KEY)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(sessionConfigWith(hookSecretsDecls + "\n" + tc.frag + "\n")))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error saying %q", err, tc.want)
			}
			for _, entry := range []string{"fakevalue", "THING", "STORE_ACCESS_KEY", "enable_claudeai_mcp_servers"} {
				if strings.Contains(err.Error(), entry) {
					t.Errorf("the error repeats the entry: %v", err)
				}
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
		want := fmt.Sprintf(`session.%s.env[0]: it looks like a credential (ends _KEY); these lists never carry credentials`, table)
		if err.Error() != want {
			t.Errorf("%s: error = %q\nwant      %q", table, err.Error(), want)
		}
	}
}
