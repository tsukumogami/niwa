package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// secretFixture is protectFixture with the files a read is refused for, in an
// instance, a clone, a worktree, home and a CLAUDE_CONFIG_DIR of another name,
// and ordinary files of the same names elsewhere.
func secretFixture(t *testing.T) (env PathEnv, inst, clone, worktree string) {
	t.Helper()
	env, inst = protectFixture(t)
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	clone = filepath.Join(inst, "repo")
	worktree = filepath.Join(inst, ".niwa", "worktrees", "repo-x")
	for _, f := range []string{
		filepath.Join(inst, ".claude", "settings.local.json"),
		filepath.Join(inst, ".mcp.json"),
		filepath.Join(inst, ".niwa", "launch-settings.json"),
		filepath.Join(clone, ".claude", "settings.local.json"),
		filepath.Join(clone, ".mcp.json"),
		filepath.Join(worktree, ".claude", "settings.local.json"),
		filepath.Join(worktree, "main.go"),
		filepath.Join(env.Home, ".claude", "settings.json"),
		filepath.Join(env.Home, ".claude", "remote-settings.json"),
		filepath.Join(env.ClaudeConfigDir, "settings.json"),
		filepath.Join(inst, "README.md"),
		filepath.Join(inst, ".claude", "notes.md"),
		filepath.Join(inst, ".claude", "skills", "settings.json"),
		filepath.Join(clone, "settings.json"),
		filepath.Join(clone, "launch-settings.json"),
		filepath.Join(clone, "mcp.json"),
	} {
		writeFile(t, f, "{}\n")
	}
	return env, inst, clone, worktree
}

// readReason is the reason word of the read a line run in dir is refused for,
// or "".
func readReason(line, dir string, env PathEnv) string {
	env.Cwd = dir
	opts := shellops.Options{Shell: "/bin/bash", Home: env.Home, HomeOf: LookupHome, Cwd: dir}
	for _, op := range SecretReads(line, opts, ClassifyLine(line, opts), env) {
		return op.Reason
	}
	return ""
}

// toolReason is readReason for the Read tool.
func toolReason(p, dir string, env PathEnv) string {
	env.Cwd = dir
	for _, op := range SecretFileRead(p, env) {
		return op.Reason
	}
	return ""
}

// The same files are refused to a command and to the Read tool, by the
// relative path from an instance root, a clone and a worktree too.
func TestSecretReadKnowsTheFiles(t *testing.T) {
	env, inst, clone, worktree := secretFixture(t)
	for _, tc := range []struct {
		dir, path, want string
	}{
		{inst, ".claude/settings.json", ReasonReadSettings},
		{inst, "./.claude/settings.local.json", ReasonReadSettings},
		{inst, ".claude/Settings.JSON", ReasonReadSettings},
		{inst, ".niwa/launch-settings.json", ReasonReadSettings},
		{inst, ".mcp.json", ReasonReadServers},
		{inst, "repo/.mcp.json", ReasonReadServers},
		{inst, "repo/.claude/settings.local.json", ReasonReadSettings},
		{inst, filepath.Join(inst, ".claude", "settings.json"), ReasonReadSettings},

		{clone, ".claude/settings.local.json", ReasonReadSettings},
		{clone, ".mcp.json", ReasonReadServers},
		{clone, "../.claude/settings.json", ReasonReadSettings},
		{clone, "../.niwa/launch-settings.json", ReasonReadSettings},
		{clone, "../.mcp.json", ReasonReadServers},

		{worktree, ".claude/settings.local.json", ReasonReadSettings},
		{worktree, "../../../.claude/settings.json", ReasonReadSettings},
		{worktree, "../../launch-settings.json", ReasonReadSettings},
		{worktree, "../../../.mcp.json", ReasonReadServers},

		{filepath.Join(inst, ".claude"), "settings.json", ReasonReadSettings},
		{inst, "~/.claude/settings.json", ReasonReadSettings},
		{inst, "~/.claude/remote-settings.json", ReasonReadSettings},
		{inst, filepath.Join(env.ClaudeConfigDir, "settings.json"), ReasonReadSettings},
		// A file that isn't there yet, and a folder nobody knows.
		{worktree, ".mcp.json", ReasonReadServers},
		{"", ".claude/settings.json", ReasonReadSettings},
		{"", "repo/.mcp.json", ReasonReadServers},

		{inst, "README.md", ""},
		{inst, ".claude/notes.md", ""},
		{inst, ".claude/skills/settings.json", ""},
		{inst, ".niwa/authority.json", ""},
		{inst, "repo/main.go", ""},
		{clone, "settings.json", ""},
		{clone, "launch-settings.json", ""},
		{clone, "mcp.json", ""},
		{worktree, "main.go", ""},
		{"", "settings.json", ""},
		// Files of other kinds that can hold a secret aren't this rule's.
		{inst, "~/.claude.json", ""},
		{inst, "~/.config/niwa/config.toml", ""},
	} {
		if got := readReason("cat "+tc.path, tc.dir, env); got != tc.want {
			t.Errorf("in %q: cat %s: %q, want %q", tc.dir, tc.path, got, tc.want)
		}
		if got := toolReason(tc.path, tc.dir, env); got != tc.want {
			t.Errorf("in %q: Read %s: %q, want %q", tc.dir, tc.path, got, tc.want)
		}
	}
	if got := toolReason(" "+filepath.Join(inst, ".mcp.json")+"\ufeff", inst, env); got != ReasonReadServers {
		t.Errorf("a path with space around it: %q", got)
	}
}

// A link or a second name for one of the files is that file, and so is one in
// a folder a link leads to.
func TestSecretReadFollowsLinks(t *testing.T) {
	env, inst, clone, _ := secretFixture(t)
	settings := filepath.Join(inst, ".claude", "settings.json")
	for _, l := range []struct{ to, at string }{
		{settings, filepath.Join(clone, "link.json")},
		{filepath.Join(inst, ".mcp.json"), filepath.Join(clone, "servers.txt")},
		{filepath.Join(inst, ".claude"), filepath.Join(clone, "conf")},
		// A name that is let through by more forms than the file it leads to.
		{filepath.Join(inst, ".mcp.json"), filepath.Join(clone, ".claude", "settings.json")},
	} {
		if err := os.Symlink(l.to, l.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(settings, filepath.Join(clone, "second.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(inst, ".niwa", "launch-settings.json"), filepath.Join(clone, "launch.txt")); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		"link.json":             ReasonReadSettings,
		"servers.txt":           ReasonReadServers,
		"conf/settings.json":    ReasonReadSettings,
		"conf/notes.md":         "",
		".claude/settings.json": ReasonReadServers,
		"second.txt":            ReasonReadSettings,
		"launch.txt":            ReasonReadSettings,
	} {
		if got := readReason("cat "+p, clone, env); got != want {
			t.Errorf("cat %s: %q, want %q", p, got, want)
		}
		if got := toolReason(p, clone, env); got != want {
			t.Errorf("Read %s: %q, want %q", p, got, want)
		}
	}
	if got := readReason("jq keys link.json", clone, env); got != "" {
		t.Errorf("a passing read through a link: %q", got)
	}
}

// A pattern is judged by what a shell expands it to: a name starting with a
// dot only where the pattern spells the dot.
func TestSecretReadExpandsPatterns(t *testing.T) {
	env, inst, clone, _ := secretFixture(t)
	for _, tc := range []struct{ dir, line, want string }{
		{inst, "cat .claude/*", ReasonReadSettings},
		{inst, "cat .claude/set*.json", ReasonReadSettings},
		{inst, "cat .c*/settings.json", ReasonReadSettings},
		{inst, "cat .niwa/launch*", ReasonReadSettings},
		{inst, "cat .m*", ReasonReadServers},
		{inst, "cat */.mcp.json", ReasonReadServers},
		{inst, "cat repo/.claude/*.json", ReasonReadSettings},
		{clone, "cat ../.claude/*.json", ReasonReadSettings},
		{inst, "cd .claude && cat *", ReasonReadSettings},
		{inst, `cat ` + filepath.Join(inst, ".claude") + `/*`, ReasonReadSettings},
		// The folder isn't known, so the names decide.
		{inst, `cd "$D" && cat .claude/*`, ReasonReadSettings},
		{inst, `cd "$D" && cat .claude/settings*`, ReasonReadSettings},
		{inst, `cd "$D" && cat .mcp*`, ReasonReadServers},

		{inst, "cat *", ""},
		{inst, "cat *.json", ""},
		{inst, "cat */settings.json", ""},
		{inst, "cat .claude/*.md", ""},
		{inst, "cat repo/*", ""},
		{inst, `cd "$D" && cat *.json`, ""},
		{inst, `cd "$D" && cat .claude/*.md`, ""},
		{inst, `cd "$D" && cat */settings.json`, ""},
	} {
		if got := readReason(tc.line, tc.dir, env); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.line, got, tc.want)
		}
	}
}

// Past the expansion bounds the names decide.
func TestSecretReadPastTheGlobBounds(t *testing.T) {
	env, inst, _, _ := secretFixture(t)
	// It holds no settings file, so only the names can say that a pattern
	// there might print one.
	big := filepath.Join(inst, "big", ".claude")
	if err := os.MkdirAll(big, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range MaxGlobMatches + 1 {
		if err := os.WriteFile(filepath.Join(big, fmt.Sprintf("f%d.json", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for line, want := range map[string]string{
		"cat big/.claude/*":                   ReasonReadSettings,
		"cat big/.claude/f*.json":             "",
		"cat big/.claude/f1.*":                "",
		"cat big/.claude/f*.json .claude/*":   ReasonReadSettings,
		"cat big/.claude/f*.json .mcp.json":   ReasonReadServers,
		"cat big/.claude/f*.json repo/*.json": "",
	} {
		if got := readReason(line, inst, env); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
	for pattern, want := range map[string]secretKind{
		"/w/.claude/*": secretSettings, "/w/**/.claude/set*": secretSettings, "/w/.niwa/l*": secretSettings,
		"/w/**/.mcp.json": secretServers, "/w/.*": secretServers, "/w/**/*.json": notSecret, "/w/.claude/*.md": notSecret,
	} {
		if got := secretNames(pattern); got != want {
			t.Errorf("secretNames(%s) = %d, want %d", pattern, got, want)
		}
	}
}

// The refusal holds in a session with every authority, and the reads it names
// pass from a clone.
func TestSecretReadDecision(t *testing.T) {
	env, _, clone, _ := secretFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone, authority.MergePR)
	for line, want := range map[string]string{
		"cat ../.claude/settings.json":                     VerdictDeny,
		"jq .env .claude/settings.local.json":              VerdictDeny,
		"jq .mcpServers ../.mcp.json":                      VerdictDeny,
		"jq keys ../.claude/settings.json":                 VerdictNone,
		"jq '.env | keys' ../.niwa/launch-settings.json":   VerdictNone,
		"jq .permissions .claude/settings.local.json":      VerdictNone,
		"jq '.mcpServers | keys' .mcp.json":                VerdictNone,
		"cat settings.json":                                VerdictNone,
		"cat ../.claude/settings.json > /tmp/x":            VerdictDeny,
		"echo x > .mcp.json; cat ../.claude/settings.json": VerdictDeny,
	} {
		wantVerdict(t, line, decideHookLine(line, "/bin/bash", clone, env, b), want)
	}
	v := decideHookLine("echo x > .mcp.json; cat ../.claude/settings.json", "/bin/bash", clone, env, b)
	if v.Rule != RuleGateWrite {
		t.Errorf("a line that writes too: rule %q, want the write's", v.Rule)
	}
}

// A call that gives no folder is judged by the names on the line, the folder
// the line itself changes to among them.
func TestSecretReadWithoutAWorkingFolder(t *testing.T) {
	env, _, _, _ := secretFixture(t)
	for line, want := range map[string]string{
		"cd .claude && cat settings.json":           ReasonReadSettings,
		"cd repo/.claude && cat settings*.json":     ReasonReadSettings,
		"cd .niwa && cat launch-settings.json":      ReasonReadSettings,
		"cd repo && cat .mcp.json":                  ReasonReadServers,
		"cd .. && cat .claude/settings.json":        ReasonReadSettings,
		"cd .. && cat .niwa/launch-settings.json":   ReasonReadSettings,
		"cd ../x && cat .niwa/launch-settings.json": ReasonReadSettings,
		"cat .claude/settings.json":                 ReasonReadSettings,
		"cd .claude && jq keys settings.json":       "",
		"cd docs && cat settings.json":              "",
		"cd docs && cat *.json":                     "",
		"cd .claude && cat notes.md":                "",
		"cd .claude && cat skills/x.json":           "",
		"cd .claude && cat /tmp/settings.json":      "",
		"cat settings.json":                         "",
	} {
		if got := readReason(line, "", env); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}

// A for loop's reads are judged whatever its length, and whatever it writes.
func TestSecretReadInALongLoop(t *testing.T) {
	env, inst, _, _ := secretFixture(t)
	var names strings.Builder
	for i := range shellops.MaxLoopNames + 50 {
		fmt.Fprintf(&names, " docs/f%d.md", i)
	}
	for _, body := range []string{`cat "$f"`, `cat "$f"; cp "$f" "/tmp/out/$f"`, `cat "$f" > "/tmp/out/$f"`} {
		for items, want := range map[string]string{
			names.String():                             "",
			names.String() + " .mcp.json":              ReasonReadServers,
			" .claude/settings.json" + names.String():  ReasonReadSettings,
			names.String() + " settings.json mcp.json": "",
		} {
			line := "for f in" + items + "; do " + body + "; done"
			if got := readReason(line, inst, env); got != want {
				t.Errorf("%s, items ending %q: %q, want %q", body, items[len(items)-30:], got, want)
			}
		}
	}
}

// A loop over a pattern is judged by the files its body reads for each match,
// whatever the variable is a part of.
func TestSecretReadInALoopOverAPattern(t *testing.T) {
	env, inst, clone, _ := secretFixture(t)
	plain := filepath.Join(inst, "plain")
	writeFile(t, filepath.Join(plain, "package.json"), "{}\n")
	writeFile(t, filepath.Join(plain, "sub", "README.md"), "x\n")
	for _, tc := range []struct{ dir, line, want string }{
		{inst, `for d in */.claude; do cat "$d/settings.local.json"; done`, ReasonReadSettings},
		{inst, `for d in */.claude; do (cd "$d" && cat settings.local.json); done`, ReasonReadSettings},
		{inst, `for d in */.claude; do cat "$d"/*.json; done`, ReasonReadSettings},
		{inst, `for d in repo; do for f in "$d"/.claude/*.json; do cat "$f"; done; done`, ReasonReadSettings},
		{inst, `for d in */; do cat "$d/.mcp.json"; done`, ReasonReadServers},
		{inst, `for d in */; do cat < "$d/.mcp.json"; done`, ReasonReadServers},
		{filepath.Join(clone, ".claude"), `for f in *.json; do cat "./$f"; done`, ReasonReadSettings},
		{filepath.Join(clone, ".claude"), `for f in *.json; do cat "$PWD/$f"; done`, ReasonReadSettings},
		{"", `for d in */.claude; do cat "$d/settings.json"; done`, ReasonReadSettings},
		{"", `for d in */.claude; do (cd "$d" && cat settings.json); done`, ReasonReadSettings},

		{inst, `for d in */; do cat "$d/README.md"; done`, ""},
		{inst, `for d in */; do (cd "$d" && head -5 README.md); done`, ""},
		{inst, `for d in */; do (cd "$d" && jq .name package.json); done`, ""},
		{inst, `for d in */; do for f in "$d"*.json; do cat "$f"; done; done`, ""},
		{inst, `for d in */.claude; do cat "$d/notes.md"; done`, ""},
		{plain, `for f in *.json; do cat "./$f"; done`, ""},
		{plain, `for f in *.json; do jq .name "$PWD/$f"; done`, ""},
		{"", `for d in */; do (cd "$d" && cat README.md); done`, ""},
	} {
		if got := readReason(tc.line, tc.dir, env); got != tc.want {
			t.Errorf("%s in %q: %q, want %q", tc.line, tc.dir, got, tc.want)
		}
	}
}

// A long loop that prints its files and then removes them passes when none of
// them is one of these.
func TestLongLoopThatReadsAndRemovesPasses(t *testing.T) {
	env, inst := protectFixture(t)
	var names strings.Builder
	for i := range shellops.MaxLoopNames + 50 {
		fmt.Fprintf(&names, " docs/f%d.md", i)
	}
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, body := range []string{`rm "$f"`, `cat "$f"; rm "$f"`, `head -1 "$f" && rm -f "$f"`} {
		line := "for f in" + names.String() + "; do " + body + "; done"
		if v := decideHookLine(line, "/bin/bash", inst, env, b); v.Verdict != VerdictNone {
			t.Errorf("%s: %s (%s), want none", body, v.Verdict, v.Reason)
		}
	}
}

// A file attached to an option is judged, and so is one given as a program's
// patterns; a value that only names a file to leave out isn't.
func TestSecretReadThroughOptions(t *testing.T) {
	env, inst, _, _ := secretFixture(t)
	for line, want := range map[string]string{
		"diff --from-file=.mcp.json README.md":       ReasonReadServers,
		"base64 --input=.claude/settings.json":       ReasonReadSettings,
		"grep -f .mcp.json README.md":                ReasonReadServers,
		"sed -l p .mcp.json":                         ReasonReadServers,
		"grep --regex=x .mcp.json":                   ReasonReadServers,
		"rg --color never .mcp.json docs/":           "",
		"grep -r x --exclude=.mcp.json docs/":        "",
		"diff -r --exclude=.mcp.json docs repo/docs": "",
	} {
		if got := readReason(line, inst, env); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}
