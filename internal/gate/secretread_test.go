package gate

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// stubSecretFile stands in for secretReadFile, by file name alone: these
// tests are about what the gate does once it knows a file's kind.
func stubSecretFile(w shellops.ReadWord, _ string, _ PathEnv) secretKind {
	name := func(want string) bool {
		if w.Glob {
			ok, _ := filepath.Match(filepath.Base(w.Path), want)
			return ok
		}
		return filepath.Base(w.Path) == want
	}
	switch {
	case name("set.json"):
		return secretSettings
	case name("srv.json"):
		return secretServers
	}
	return notSecret
}

// secretReadEnv is a session whose folders don't exist. Its home isn't below
// /home, where macOS asks its automounter about each name.
func secretReadEnv() PathEnv { return PathEnv{Home: "/nohome/u", Cwd: "/w"} }

// readVerdict decides the reads of a line for a session with the highest
// level.
func readVerdict(line string) Verdict {
	env := secretReadEnv()
	res := ClassifyLine(line, shellops.Options{Home: env.Home, HomeOf: LookupHome, Cwd: env.Cwd})
	in := Input{Operations: secretReads(res, env, stubSecretFile), Text: line}
	return Decide(in, Floor(), binder(bound(authority.Autonomous, authority.PermissionModeNone, authority.MergePR)), "default")
}

func TestSecretReadLetsTheNamedFormsThrough(t *testing.T) {
	for _, line := range []string{
		"jq keys set.json",
		"jq 'keys' set.json",
		`jq "keys" .claude/set.json`,
		"jq '.env | keys' set.json",
		"jq .hooks set.json",
		"jq '.permissions' set.json",
		`jq keys "$HOME/.claude/set.json"`,
		"jq keys ~/.claude/set.json",
		"f=set.json; jq keys $f",
		`for f in set.json other.json; do jq .hooks "$f"; done`,
		"cd .claude && jq keys set.json | head -5",
		"jq keys srv.json",
		"jq '.mcpServers | keys' srv.json",
		// Another file, or a command that prints nothing of the file.
		"cat other.json",
		"jq . other.json",
		"grep set.json other.json",
		"ls -l set.json",
		"test -f set.json",
	} {
		if v := readVerdict(line); v.Verdict != VerdictNone {
			t.Errorf("%s: %s (%s), want none", line, v.Verdict, v.Reason)
		}
	}
}

func TestSecretReadRefusesEveryOtherJqForm(t *testing.T) {
	for name, line := range map[string]string{
		"the whole file":              "jq . set.json",
		"no filter":                   "jq set.json",
		"env itself":                  "jq .env set.json",
		"a key under env":             "jq .env.TOKEN set.json",
		"two filters in one":          "jq '.hooks, .env' set.json",
		"every value":                 "jq '.[]' set.json",
		"a key in quotes":             `jq '."env"' set.json`,
		"a key in brackets":           `jq '.["env"]' set.json`,
		"a key with a dollar":         "jq '.$schema' set.json",
		"a key under a key":           "jq .hooks.PreToolUse set.json",
		"an optional key":             "jq '.env?' set.json",
		"more after the names":        "jq '.env | keys, .env' set.json",
		"entries":                     "jq to_entries set.json",
		"a line break in the filter":  "jq '.hooks\n' set.json",
		"an option before":            "jq -r keys set.json",
		"an option after":             "jq keys set.json -r",
		"--arg":                       "jq --arg a b keys set.json",
		"--args":                      "jq keys set.json --args x",
		"--slurpfile":                 "jq -n --slurpfile a set.json '$a'",
		"--rawfile":                   "jq -n --rawfile a set.json '$a'",
		"a filter from a file":        "jq -f prog.jq set.json",
		"two files":                   "jq keys set.json set.json",
		"another file first":          "jq keys other.json set.json",
		"a pipe from cat":             "cat set.json | jq keys",
		"an input redirect":           "jq keys < set.json",
		"a filter known at run time":  `jq "$F" set.json`,
		"a glob":                      "jq keys se*.json",
		"an assignment":               "HOME=/tmp jq keys set.json",
		"another program":             "gojq keys set.json",
		"jq by a path":                "./jq keys set.json",
		"words xargs adds":            "echo x | xargs jq keys set.json",
		"servers whole":               "jq . srv.json",
		"servers by plain key":        "jq .mcpServers srv.json",
		"another key of servers":      "jq .hooks srv.json",
		"env's names for servers":     "jq '.env | keys' srv.json",
		"servers' names for settings": "jq '.mcpServers | keys' set.json",
	} {
		if v := readVerdict(line); v.Verdict != VerdictDeny || v.Rule != "operation:secret-read" {
			t.Errorf("%s: %s: %s by %q, want deny", name, line, v.Verdict, v.Rule)
		}
	}
}

func TestSecretReadRefusesTheReadingCommands(t *testing.T) {
	for _, line := range []string{
		"cat set.json", "head -5 set.json", "tail set.json", "less set.json", "bat set.json", "nl set.json",
		"sed -n 1,5p set.json", "awk '{print}' set.json", "cut -c1-80 set.json", "sort set.json",
		"grep TOKEN set.json", "grep -r TOKEN set.json", "rg TOKEN set.json", "strings set.json", "xxd set.json",
		"base64 set.json", "diff set.json other.json", "dd if=set.json", "yq . set.json",
		"cat < set.json", "x=$(<set.json)", `while read -r l; do echo "$l"; done < set.json`,
		"sudo cat set.json", "bash -c 'cat set.json'", "cat other.json srv.json",
		`cat "$HOME/.claude/set.json"`, "cat ~/.claude/set.json", `cat "$PWD/set.json"`, "cat s*.json",
		`for f in set.json; do cat "$f"; done`,
	} {
		if v := readVerdict(line); v.Verdict != VerdictDeny || v.Rule != "operation:secret-read" {
			t.Errorf("%s: %s by %q, want deny", line, v.Verdict, v.Rule)
		}
	}
}

func TestSecretFileReadRefusesTheTool(t *testing.T) {
	env := secretReadEnv()
	for p, want := range map[string]string{
		"/w/.claude/set.json": ReasonReadSettings, "~/.claude/set.json": ReasonReadSettings,
		"/w/srv.json": ReasonReadServers, "/w/other.json": "",
	} {
		got := ""
		for _, op := range secretFileRead(p, env, stubSecretFile) {
			got = op.Reason
		}
		if got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
}

// The session's record and the log hold the reason's sentence and no path.
func TestSecretReadRecordNamesNoPath(t *testing.T) {
	v := readVerdict("cat .claude/set.json")
	if len(v.Steps) != 1 || strings.Contains(v.Steps[0].Reason, "set.json") || !strings.Contains(v.Steps[0].Reason, "jq keys <file>") {
		t.Errorf("steps %+v", v.Steps)
	}
	if !strings.Contains(v.Reason, "set.json") || strings.Contains(v.LogReason, "set.json") {
		t.Errorf("reason %q, logged %q", v.Reason, v.LogReason)
	}
}

var secretReadForm = regexp.MustCompile(`jq (?:keys|'[^']*') <file>`)

// The reads each reason names, taken from its words and run by a shell, pass
// the gate, work, and print no value that could be a secret.
func TestSecretReadHintsWorkAndPrintNoSecret(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq isn't installed; the reads the reasons name need it")
	}
	const secret = "made-up-value-1234"
	dir := t.TempDir()
	for _, tc := range []struct {
		file, body string
		reasons    []string
		forms      int
	}{
		{"set.json", `{"env":{"TOKEN":"` + secret + `"},"hooks":{},"permissions":{"deny":["X"]}}`, []string{reasonSettingsRead}, 3},
		{"srv.json", `{"mcpServers":{"a":{"url":"` + secret + `","env":{"T":"` + secret + `"},"args":["` + secret + `"]}}}`,
			[]string{reasonServersRead, reasonServersWrite, reasonServersInterpreter}, 2},
	} {
		file := filepath.Join(dir, tc.file)
		if err := os.WriteFile(file, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, why := range tc.reasons {
			forms := secretReadForm.FindAllString(why, -1)
			if len(forms) != tc.forms {
				t.Fatalf("%q names %d reads, want %d", why, len(forms), tc.forms)
			}
			for _, f := range forms {
				line := strings.NewReplacer("<file>", file, "<key>", "hooks").Replace(f)
				if v := readVerdict(line); v.Verdict != VerdictNone {
					t.Errorf("%s: %s (%s), want none", line, v.Verdict, v.Reason)
				}
				out, err := exec.Command("/bin/sh", "-c", line).CombinedOutput()
				if err != nil || len(out) == 0 || strings.Contains(string(out), secret) {
					t.Errorf("%s: %v, printed %q", line, err, out)
				}
			}
		}
	}
}
