package gate

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

var catWord = regexp.MustCompile(`\bcat\b`)

// hintedRead matches the reads a settings file's refusal names.
var hintedRead = regexp.MustCompile(`jq (?:keys|'?\.<key>'?) <file>`)

// settingsFixture is protectFixture with the settings files of an instance, a
// repository, home and a CLAUDE_CONFIG_DIR of another name.
func settingsFixture(t *testing.T) (env PathEnv, inst string, files []string) {
	t.Helper()
	env, inst = protectFixture(t)
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	files = []string{
		filepath.Join(inst, ".claude", "settings.json"),
		filepath.Join(inst, "repo", ".claude", "settings.local.json"),
		filepath.Join(env.Home, ".claude", "settings.json"),
		filepath.Join(env.Home, ".claude", "remote-settings.json"),
		filepath.Join(env.ClaudeConfigDir, "settings.json"),
		filepath.Join(inst, ".niwa", "launch-settings.json"),
	}
	for _, f := range files {
		writeFile(t, f, "{}\n")
	}
	return env, inst, files
}

// A refused write to one of Claude Code's settings files doesn't suggest a
// read that prints the whole file, whose env can hold secrets: it names one
// that lists the keys and one that prints a single key.
func TestSettingsWriteReasonNamesAReadByKey(t *testing.T) {
	env, inst, files := settingsFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	check := func(cmd, dir string) {
		t.Helper()
		v := decideHookLine(cmd, "/bin/bash", dir, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "jq keys <file>", "jq '.<key>' <file>", "plain key", "not env", "ask a person")
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
		}
		if catWord.MatchString(v.Reason) {
			t.Errorf("%s: the reason suggests cat: %s", cmd, v.Reason)
		}
	}
	for _, f := range files {
		for _, c := range []string{
			"echo '{}' > F",
			"echo '{}' | tee F",
			"cp new.json F",
			"mv new.json F",
			"rm -f F",
			"sed -i.bak s/a/b/ F",
			`python3 -c "open('F', 'w').write('{}')"`,
			"python3 -c 'import sys; open(sys.argv[1])' F",
		} {
			check(strings.ReplaceAll(c, "F", f), inst)
		}
	}
	check("echo x > .claude/settings.json", inst)
	check("echo x > .claude/settings.local.json", filepath.Join(inst, "repo"))
	check("rm -f .claude/settings*.json", inst)
	// Only the refused match is named, so the reason is that file's, whatever
	// else the pattern matches.
	writeFile(t, filepath.Join(inst, ".claude", "notes.json"), "{}\n")
	check("rm -f .claude/*.json", inst)
	// A folder nobody knows: the file counts by its name alone.
	check(`cd "$D" && echo x > .claude/settings.json`, inst)
}

// Interpreter code naming a repository's own launch settings gets that reason
// too, though a role's entry could let the edit tools write the file. Another
// file there keeps the reason that says so.
func TestLaunchSettingsInARepositoryKeepTheReadByKey(t *testing.T) {
	env, inst := protectFixture(t)
	dir := filepath.Join(inst, "repo", ".niwa")
	b := holding("upkeep", []string{"repo/.niwa/**"})
	for name, wants := range map[string][]string{
		"launch-settings.json": {"jq keys <file>", "jq '.<key>' <file>", "plain key", "not env"},
		"notes.txt":            {"a role may let the edit tools write it"},
	} {
		f := filepath.Join(dir, name)
		writeFile(t, f, "{}\n")
		cmd := `python3 -c "print(open('` + f + `').read())"`
		v := decideHookLine(cmd, "/bin/bash", inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, wants...)
		if name == "launch-settings.json" && catWord.MatchString(v.Reason) {
			t.Errorf("%s: the reason suggests cat: %s", cmd, v.Reason)
		}
	}
}

// A refused write to an .mcp.json names the reads that print names only.
func TestServersWriteReasonNamesTheNameReads(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, f := range []string{filepath.Join(inst, ".mcp.json"), filepath.Join(inst, "repo", ".mcp.json")} {
		writeFile(t, f, "{}\n")
		for _, c := range []string{"echo x > F", "rm -f F", "cp new F", `python3 -c "print(open('F').read())"`} {
			cmd := strings.ReplaceAll(c, "F", f)
			v := decideHookLine(cmd, "/bin/bash", inst, env, b)
			wantVerdict(t, cmd, v, VerdictDeny, "jq keys <file>", "jq '.mcpServers | keys' <file>", "ask a person")
			if v.Rule != RuleGateWrite || catWord.MatchString(v.Reason) {
				t.Errorf("%s: rule %q, reason %s", cmd, v.Rule, v.Reason)
			}
		}
	}
}

// The other protected files niwa or a person may keep a secret in get a
// reason that says so and names no command that prints one whole.
func TestSecretsFileWriteReasonSaysNotToPrintIt(t *testing.T) {
	env, inst := protectFixture(t)
	env.NiwaConfigDir = filepath.Join(filepath.Dir(env.Home), "xdg", "niwa")
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, f := range []string{
		filepath.Join(env.Home, ".claude.json"),
		filepath.Join(env.ClaudeConfigDir, ".claude.json"),
		filepath.Join(env.Home, ".config", "gh", "hosts.yml"),
		filepath.Join(env.Home, ".config", "niwa", "provider-auth.toml"),
		filepath.Join(env.Home, ".config", "niwa", "config.toml"),
		filepath.Join(env.NiwaConfigDir, "config.toml"),
	} {
		writeFile(t, f, "\n")
		for _, c := range []string{"echo x > ", "rm -f ", "cp new "} {
			cmd := c + f
			v := decideHookLine(cmd, "/bin/bash", inst, env, b)
			wantVerdict(t, cmd, v, VerdictDeny, "can hold secrets", "don't print it whole", "ask a person")
			if catWord.MatchString(v.Reason) {
				t.Errorf("%s: the reason suggests cat: %s", cmd, v.Reason)
			}
		}
		cmd := `python3 -c "print(open('` + f + `').read())"`
		v := decideHookLine(cmd, "/bin/bash", inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "interpreter code", "can hold secrets, so read only the key you need", "ask a person")
		if catWord.MatchString(v.Reason) {
			t.Errorf("%s: the reason suggests cat: %s", cmd, v.Reason)
		}
	}
}

// Every other protected file keeps the general reason.
func TestOtherProtectedFilesKeepTheirReadHint(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	writeFile(t, filepath.Join(inst, "repo", ".git", "config"), "[core]\n")
	for _, f := range []string{
		"repo/.git/config",
		".claude/hooks/pre_tool_use/gate-online.sh",
		".claude/skills/settings.json",
		".niwa/authority.json",
		filepath.Join(env.Home, ".config", "niwa", "other.toml"),
	} {
		cmd := "echo x > " + f
		v := decideHookLine(cmd, "/bin/bash", inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "use cat or jq in a command of its own")
	}
}

// The reads the reason names, taken from its words and run by a shell, pass the
// gate and print no value of env, whatever keys the file has. $schema is no plain
// key, so the gate refuses the read of it, and a shell prints nothing for it.
func TestSettingsReadHintPrintsNoEnvValue(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq isn't installed; the reads the reason names need it")
	}
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	const secret = "made-up-value-1234"
	for name, body := range map[string]string{
		"hooks and env": `{"env":{"TOKEN":"` + secret + `"},"hooks":{"PreToolUse":[]},"permissions":{"deny":["X"]}}`,
		"no hooks":      `{"env":{"TOKEN":"` + secret + `"},"permissions":{"deny":["X"]}}`,
		"no env":        `{"hooks":{"PreToolUse":[]},"permissions":{"deny":["X"]}}`,
		"a $schema key": `{"$schema":"made-up","env":{"TOKEN":"` + secret + `"},"hooks":{},"permissions":{}}`,
	} {
		for _, base := range []string{"settings.json", "settings.local.json"} {
			file := filepath.Join(inst, ".claude", base)
			writeFile(t, file, body+"\n")
			v := decideHookLine("echo x > "+file, "/bin/bash", inst, env, b)
			reads := hintedRead.FindAllString(v.Reason, -1)
			if len(reads) != 2 {
				t.Fatalf("%s: the reason names %d reads, want 2: %s", base, len(reads), v.Reason)
			}
			for _, r := range reads {
				for _, key := range []string{"hooks", "permissions", "$schema"} {
					cmd := strings.NewReplacer("<key>", key, "<file>", file).Replace(r)
					want := VerdictNone
					if strings.Contains(cmd, "$schema") {
						want = VerdictDeny
					}
					if v := decideHookLine(cmd, "/bin/bash", inst, env, b); v.Verdict != want {
						t.Errorf("%s: %s: verdict %q (%s), want %q", name, cmd, v.Verdict, v.Reason, want)
					}
					sh := exec.Command("/bin/sh", "-c", cmd)
					sh.Env = []string{"PATH=" + os.Getenv("PATH")}
					out, err := sh.CombinedOutput()
					// jq takes no $schema after a dot: an error, and nothing printed.
					if err != nil && key != "$schema" {
						t.Errorf("%s: %s: %v: %s", name, cmd, err, out)
					}
					if strings.Contains(string(out), secret) {
						t.Errorf("%s: %s prints a value of env", name, cmd)
					}
				}
			}
		}
	}
}
