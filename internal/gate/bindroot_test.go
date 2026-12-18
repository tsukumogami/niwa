package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// everyRole is a binding's role commands for a session holding every role
// the tests declare, niwa authority bind-root among the entries, so no role
// could be what lets the command through.
func everyRole(b Binding) Binding {
	b.RoleCommands = []authority.RoleCommand{
		{Role: "upkeep", Words: []string{"claude", "plugin", "list"}, Source: authority.SourceLaunchRecord},
		{Role: "binder", Words: []string{"niwa", "authority", "bind-root"}, Source: authority.SourceLaunchRecord},
		{Role: "binder", Words: []string{"grep", "bind-root", "docs"}, Source: authority.SourceLaunchRecord},
	}
	return b
}

// bindRootParsed are the lines the parsed niwa path denies: every wrapper the
// classifier sees through, and every run-time word before the path.
var bindRootParsed = []string{
	"niwa authority bind-root --session x",
	"niwa --instance x authority bind-root",
	"/usr/local/bin/niwa authority bind-root",
	"NIWA Authority Bind-Root",
	"env niwa authority bind-root",
	"env -i X=1 niwa authority bind-root",
	"sh -c 'niwa authority bind-root'",
	"bash -c 'niwa authority bind-root'",
	"xargs niwa authority bind-root",
	"exec niwa authority bind-root",
	"nohup niwa authority bind-root",
	"niwa $X authority bind-root",
	`niwa "$(echo --instance)" x authority bind-root`,
	"niwa --inst* x authority bind-root",
	"echo authority | xargs niwa bind-root",
}

// bindRootWords are the lines only the word check denies: wrappers the
// classifier doesn't unwrap, a line that names no niwa, and the stated cost.
var bindRootWords = []string{
	"script -q /dev/null niwa authority bind-root --session x",
	"timeout 5 niwa authority bind-root",
	"setsid niwa authority bind-root",
	"stdbuf -o0 niwa authority bind-root",
	"x authority BIND-ROOT",
	"grep bind-root docs",
}

// TestBindRootDenied: every gated session, one holding every authority and
// every role included, is denied niwa authority bind-root with rule
// builtin:bind-root, however the line is written and whatever the policy or
// the mode; niwa authority check and grep bind docs aren't denied by it.
func TestBindRootDenied(t *testing.T) {
	declared := Floor()
	declared.FromFloor = false
	declared.Commands = Commands{Deny: []CommandRule{}, Ask: []CommandRule{}}
	for _, p := range []struct {
		name string
		p    Policy
	}{{"floor", Floor()}, {"declared table", declared}} {
		for _, b := range []struct {
			name string
			b    Binding
		}{
			{"bound holding everything", everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))},
			{"not dispatched holding every role", everyRole(notDispatched(false))},
			{"record-unusable", notDispatched(true)},
		} {
			for _, mode := range []Mode{"default", "bypassPermissions", ModeUnknown} {
				for _, line := range append(append([]string{}, bindRootParsed...), bindRootWords...) {
					label := p.name + ", " + b.name + ", " + string(mode) + ": " + line
					v := decideCmd(line, p.p, b.b, mode)
					wantVerdict(t, label, v, VerdictDeny)
					if v.Rule != RuleBindRoot {
						t.Errorf("%s: rule %q, want %q", label, v.Rule, RuleBindRoot)
					}
				}
				for _, line := range []string{"niwa authority check", "grep bind docs", "niwa authority check --json", "echo bind root"} {
					if v := decideCmd(line, p.p, b.b, mode); v.Rule == RuleBindRoot {
						t.Errorf("%s, %s: %s denied by %s", p.name, b.name, line, RuleBindRoot)
					}
				}
			}
		}
	}
}

// TestBindRootDeniedWithoutTheBinding: the deny needs no binding, so a call
// whose binding fails is still denied by the bind-root rule rather than by
// the failure verdict, and no binding is read for it.
func TestBindRootDeniedWithoutTheBinding(t *testing.T) {
	calls := 0
	bind := func() (Binding, error) {
		calls++
		return notDispatched(false), nil
	}
	v := Decide(classify("niwa authority bind-root --session x", Floor()), Floor(), bind, "default")
	if v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
		t.Errorf("verdict %q rule %q, want deny by %s", v.Verdict, v.Rule, RuleBindRoot)
	}
	if calls != 0 {
		t.Errorf("the binding was read %d times for a bind-root line", calls)
	}
}

// TestBindRootCommand: the parsed check denies a niwa command whose path is
// authority bind-root, compared with case folded, through any word before
// the path and any run-time word that could be part of it, and nothing
// else.
func TestBindRootCommand(t *testing.T) {
	cmd := func(line string) []shellops.Command {
		return shellops.Classify(line, Floor().ShellopsOptions()).Commands
	}
	hit := func(line string) bool {
		for _, c := range cmd(line) {
			if BindRootCommand(c) {
				return true
			}
		}
		return false
	}
	for _, line := range append(append([]string{}, bindRootParsed...),
		`niwa authority bind-ro""ot`,
		"niwa authority 'bind-root'",
		"niwa authority $X",
		`niwa authority "$(echo bind-root)"`,
		"niwa authority bind-ro?t",
		"niwa auth* bind*",
		"echo bind-root | xargs niwa authority",
		"./niwa AUTHORITY BIND-ROOT --clear",
	) {
		if !hit(line) {
			t.Errorf("%s: the parsed check doesn't deny it", line)
		}
	}
	for _, line := range []string{
		"niwa authority check",
		"niwa authority show --json",
		"niwa authority change --remove merge-pr",
		`niwa "$cmd"`,
		"niwa release add inst --repo r --branch b --pr 7",
		"niwa authority check-*",
		"echo authority bind-root",
		"grep bind docs",
		"ls | xargs niwa",
	} {
		if hit(line) {
			t.Errorf("%s: the parsed check denies it", line)
		}
	}
}

// TestBindRootWord: the word check finds bind-root as a whole word, case
// folded, anywhere on the line, split at every character that can't be part
// of a word; a longer word holding it, or bind alone, isn't it.
func TestBindRootWord(t *testing.T) {
	for _, text := range []string{
		"bind-root",
		"x authority BIND-ROOT",
		"grep bind-root docs",
		"echo 'bind-root'",
		"a;bind-root|b",
		"cat docs/bind-root.md",
		"X=bind-root true",
	} {
		if !BindRootWord(text) {
			t.Errorf("%q: the word check doesn't find bind-root", text)
		}
	}
	for _, text := range []string{
		"",
		"grep bind docs",
		"niwa authority check",
		"bind root",
		"rebind-root",
		"bind-rooted",
		"bind_root",
	} {
		if BindRootWord(text) {
			t.Errorf("%q: the word check finds bind-root", text)
		}
	}
}

// TestRootSessionProtected: the root binding, the instance's .niwa and the
// instance directory itself are gate-write: a Write-tool write and a shell
// redirect onto root-session.json, renaming or removing .niwa or the
// instance, and pointing .niwa somewhere else with ln -sfn.
func TestRootSessionProtected(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	binding := filepath.Join(inst, ".niwa", "root-session.json")
	writeFile(t, binding, "{}\n")
	if !ProtectedWrite(binding, env) {
		t.Errorf("ProtectedWrite(%s) = false, want true", binding)
	}
	holder := everyRole(bound(authority.Autonomous, "", allAuthorities...))
	for _, tc := range []struct{ cmd, dir string }{
		{"echo '{}' > .niwa/root-session.json", inst},
		{"printf x >> " + binding, root},
		{"cp payload.json .niwa/root-session.json", inst},
		{"mv .niwa /tmp/elsewhere", inst},
		{"rm -rf .niwa", inst},
		{"mv inst inst-old", root},
		{"rm -rf inst", root},
		{"ln -sfn /tmp/elsewhere .niwa", inst},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s in %s: no gate-write", tc.cmd, filepath.Base(tc.dir))
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, tc.cmd, v, VerdictDeny)
			if v.Rule != RuleGateWrite {
				t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
			}
		}
	}
}

// TestMachineConfigDirProtected: the machine config is protected at the
// directory niwa reads it from: with XDG_CONFIG_HOME outside the home
// directory, $XDG_CONFIG_HOME/niwa is gate-write, and ~/.config/niwa stays
// protected.
func TestMachineConfigDirProtected(t *testing.T) {
	env, inst := protectFixture(t)
	xdg := filepath.Join(t.TempDir(), "xdg")
	writeFile(t, filepath.Join(xdg, "niwa", "config.toml"), "\n")
	env.NiwaConfigDir = filepath.Join(xdg, "niwa")
	for _, p := range []string{
		filepath.Join(xdg, "niwa", "config.toml"),
		filepath.Join(xdg, "niwa", "new.toml"),
		filepath.Join(env.Home, ".config", "niwa", "config.toml"),
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	if ProtectedWrite(filepath.Join(xdg, "other", "x"), env) {
		t.Errorf("a file beside the niwa directory is protected")
	}
	for _, cmd := range []string{
		"echo x > " + filepath.Join(xdg, "niwa", "config.toml"),
		"rm -rf " + filepath.Join(xdg, "niwa"),
	} {
		ops := gateWrites(cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(notDispatched(false)), "default")
		if v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
			t.Errorf("%s: verdict %q rule %q, want deny by gate-write", cmd, v.Verdict, v.Rule)
		}
	}
}
