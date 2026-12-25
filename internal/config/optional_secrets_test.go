package config

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Both removal tables take an optional_secrets list, and it reads back as
// written.
func TestOptionalSecretsListLoads(t *testing.T) {
	result, err := Parse([]byte(sessionConfigWith(hookSecretsDecls + `
[session.on_reap]
command = "true"
optional_secrets = ["STORE_ACCESS_KEY"]

[session.before_remove]
command = "true"
secrets = ["SETTINGS_TOKEN"]
optional_secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]
`)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("parsing reported %v; the optional_secrets key must decode", result.Warnings)
	}
	s := result.Config.Session
	if got := s.OnReap.OptionalSecrets; !slices.Equal(got, []string{"STORE_ACCESS_KEY"}) {
		t.Errorf("on_reap optional_secrets = %v", got)
	}
	if got := s.BeforeRemove.OptionalSecrets; !slices.Equal(got, []string{"STORE_ACCESS_KEY", "STORE_SECRET_KEY"}) {
		t.Errorf("before_remove optional_secrets = %v", got)
	}
}

// What a secrets list refuses, an optional_secrets list refuses too, naming
// itself; and a name can't be on both.
func TestOptionalSecretsRefusals(t *testing.T) {
	decls := strings.Replace(hookSecretsDecls, "[env.secrets.optional]\n",
		"[env.secrets.optional]\nNIWA_STORE_KEY = \"x\"\nPATH = \"x\"\nSTORE_DIR = \"x\"\n", 1)
	for _, table := range []string{"on_reap", "before_remove"} {
		for _, tc := range []struct{ name, frag, want string }{
			{"undeclared", `optional_secrets = ["HOST_ONLY_KEY"]`, `"HOST_ONLY_KEY" is not declared as a secret in this workspace config`},
			{"reserved", `optional_secrets = ["NIWA_STORE_KEY"]`, "names starting NIWA_ are reserved"},
			{"path", `optional_secrets = ["PATH"]`, "niwa sets PATH itself"},
			{"twice", `optional_secrets = ["STORE_DIR", "STORE_DIR"]`, "is listed more than once"},
			{"on env too", "env = [\"STORE_DIR\"]\noptional_secrets = [\"STORE_DIR\"]", "is also in the table's env list; a secret goes in optional_secrets only"},
			{"on secrets too", "secrets = [\"STORE_DIR\"]\noptional_secrets = [\"STORE_DIR\"]", "is also in the table's secrets list"},
		} {
			t.Run(table+"/"+tc.name, func(t *testing.T) {
				_, err := Parse([]byte(sessionConfigWith(decls + fmt.Sprintf("\n[session.%s]\ncommand = \"true\"\n%s\n", table, tc.frag))))
				if err == nil {
					t.Fatal("loaded without complaint")
				}
				for _, want := range []string{"session." + table + ".optional_secrets", tc.want} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %v, want %q", err, want)
					}
				}
			})
		}
	}
}
