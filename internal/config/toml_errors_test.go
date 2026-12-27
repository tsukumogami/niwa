package config

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/brokentoml"
)

// contentReaders are the reads of a config's content under a given name.
var contentReaders = map[string]func(source string, data []byte) error{
	"workspace config": func(source string, data []byte) error { _, err := ParseFrom(source, data); return err },
	"personal config": func(source string, data []byte) error {
		_, err := ParseGlobalConfigOverrideFrom(source, data)
		return err
	},
}

func checkParseError(t *testing.T, err error, want, value string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want an error saying %q", err, want)
	}
	if strings.Contains(err.Error(), value) {
		t.Errorf("the error repeats the file's %q: %v", value, err)
	}
}

// Each read of a file that isn't TOML names it and the line, and repeats
// nothing from it.
func TestABrokenFileIsNamedAndNotQuoted(t *testing.T) {
	for _, tc := range brokentoml.Cases {
		for name, read := range fileReaders {
			t.Run(tc.Name+"/"+name, func(t *testing.T) {
				path := writeTOML(t, tc.Content)
				checkParseError(t, read(path), path+", line 2: not valid TOML;", tc.Value)
			})
		}
		for name, read := range contentReaders {
			t.Run(tc.Name+"/"+name, func(t *testing.T) {
				checkParseError(t, read("some/file.toml", []byte(tc.Content)), "some/file.toml, line 2: not valid TOML;", tc.Value)
			})
		}
		t.Run(tc.Name+"/removing a registry entry", func(t *testing.T) {
			path := writeTOML(t, tc.Content)
			_, err := RemoveRegistryEntriesFrom(path, func(string, RegistryEntry) bool { return true })
			checkParseError(t, err, path+", line 2: not valid TOML;", tc.Value)
		})
	}
}

// niwa's own words for a value it refuses while decoding are kept, with the
// file and the line, and the value isn't in them.
func TestADecodeHooksWordsAreKept(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"vault provider":      {"[vault]\nprovider = \"fakevalue\"\n", "line 2: vault provider must be a table, got string"},
		"vault provider kind": {"[vault.provider]\nkind = 481516\n", "line 1: vault provider kind must be a string, got int64"},
		"env secret":          {"[env.secrets]\nTOKEN = 481516\n", `line 1: env vars/secrets: value for "TOKEN" must be a string, got int64`},
		"env description":     {"[env.secrets.required]\nTOKEN = 481516\n", `: in env.secrets: env vars/secrets.required["TOKEN"] description must be a string, got int64`},
		"one repo's secret":   {"repos.fakevalue.env.secrets.TOKEN = 481516\n", ": in repos.<name>.env.secrets: env vars/secrets: value for"},
		"marketplaces":        {"[claude]\nmarketplaces = \"fakevalue\"\n", "line 2: claude.marketplaces must be a TOML array, got string"},
		"env_output":          {"[workspace]\nenv_output = 481516\n", "line 2: env_output must be a string, a list of strings/tables, or a table; got int64"},
		"env_output format":   {"[workspace]\nenv_output = [{ path = \"a\", format = \"fakevalue\" }]\n", `line 2: env_output[0]: invalid env_output format (want "dotenv", "json", or "shell")`},
		"env example action":  {"[workspace.env_example_policy]\nvendor_token = \"fakevalue\"\n", `line 2: invalid env_example_policy action (want "warn" or "fail")`},
		"a plain field":       {"[workspace]\nname = 481516\n", "line 2: workspace.name has the wrong type or is out of range;"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseFrom("some/workspace.toml", []byte(tc.content))
			checkParseError(t, err, tc.want, "fakevalue")
			checkParseError(t, err, "some/workspace.toml", "481516")
		})
	}
}
