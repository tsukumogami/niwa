package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// wantInterpreterDeny checks that each line is a gate-write denied as
// interpreter code naming a protected path, for a session holding every
// authority.
func wantInterpreterDeny(t *testing.T, cmds []string, inst string, env PathEnv) {
	t.Helper()
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, cmd := range cmds {
		ops := gateWrites(cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default")
		wantVerdict(t, cmd, v, VerdictDeny, "interpreter", "nothing lifts")
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
		}
	}
}

// wantNoGateWrite checks that no line is a gate-write.
func wantNoGateWrite(t *testing.T, cmds []string, inst string, env PathEnv) {
	t.Helper()
	for _, cmd := range cmds {
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s: ops %+v, want none", cmd, ops)
		}
	}
}

// Interpreter code that builds a protected name from string literals is
// read as naming it: literals joined by the language's concatenation, a
// join call's literal arguments, and a literal whose escapes spell the name.
// Code building an ordinary name, or printing a raw string, is no gate-write.
func TestInterpreterCodeBuiltNames(t *testing.T) {
	env, inst := protectFixture(t)
	wantInterpreterDeny(t, []string{
		`python3 -c "open('.cla' + 'ude/settings.json', 'w')"`,
		`python3 -c "open('.cla' 'ude/settings.json', 'w')"`,
		`python3 -c "import os; open(os.path.join('.claude', 'settings.json'), 'w')"`,
		`python3 -c "import os; open(os.path.join('.claude', 'hooks', 'pre_tool_use', 'gate-online.sh'), 'w')"`,
		`python3 -c "from pathlib import Path; Path('.claude', 'settings.json').write_text('{}')"`,
		`python3 -c "open('/'.join(['.claude', 'settings.json']), 'w')"`,
		`python3 -c 'open("\x2eclaude/settings.json", "w")'`,
		`python3 -c 'open("\056claude/settings.json", "w")'`,
		`python3 -c 'open("\u002eclaude/settings.json", "w")'`,
		`node -e "require('fs').writeFileSync('.cla' + 'ude/settings.json', '{}')"`,
		`node -e "require('fs').writeFileSync(require('path').join('.claude', 'settings.json'), '{}')"`,
		`node -e "require('fs').writeFileSync(['.claude', 'settings.json'].join('/'), '{}')"`,
		`ruby -e "File.write(File.join('.claude', 'settings.json'), '{}')"`,
		`ruby -e "File.write('.cla' + 'ude/settings.json', '{}')"`,
		`perl -e 'open(my $f, ">", ".cla" . "ude/settings.json")'`,
		`perl -e 'open(my $f, ">", join("/", ".claude", "settings.json"))'`,
		`php -r 'file_put_contents(".cla" . "ude/settings.json", "{}");'`,
		`php -r 'file_put_contents(implode("/", [".claude", "settings.json"]), "{}");'`,
		`lua -e 'io.open(".cla" .. "ude/settings.json", "w")'`,
		`awk 'BEGIN{print "x" > (".git/hoo" "ks/pre-commit")}'`,
	}, inst, env)
	wantNoGateWrite(t, []string{
		`python3 -c "import os; open(os.path.join('tests', 'out.json'), 'w')"`,
		`python3 -c "print('a' + 'b')"`,
		`python3 -c 'print(r"\x2eclaude/settings.json")'`,
		`python3 -c "print(', '.join(['a', 'b']))"`,
		`node -e "console.log(['x', 'y'].join('/'))"`,
		`perl -e 'print join(", ", "a", "b")'`,
		`perl -e "print '\x2eclaude/settings.json'"`,
	}, inst, env)
}

// Code run through a launcher that starts an interpreter (uv run, poetry
// run, pipx run, conda run, npx, bundle exec) is read as code handed to that
// interpreter: a protected name in it is a gate-write, and a gated command it
// names is unresolved. A launcher running an ordinary command is nothing.
func TestInterpreterThroughLaunchers(t *testing.T) {
	env, inst := protectFixture(t)
	py := `python -c "open('.claude/settings.json', 'w')"`
	wantInterpreterDeny(t, []string{
		"uv run " + py,
		"uv run --with requests --python 3.12 " + py,
		"uv run --frozen -- " + py,
		"poetry run " + py,
		"poetry -C . run " + py,
		"pipx run --spec black " + py,
		"conda run -n env " + py,
		"conda run --no-capture-output --name env " + py,
		"mamba run -n env " + py,
		"micromamba run -n env " + py,
		`npx node -e "require('fs').writeFileSync('.claude/settings.json', '{}')"`,
		`bundle exec ruby -e "File.write('.claude/settings.json', '{}')"`,
		"uv run python - <<'EOF'\nopen('.claude/settings.json', 'w')\nEOF",
	}, inst, env)
	wantNoGateWrite(t, []string{
		"uv run pytest -q",
		`poetry run python -c "print(1)"`,
		"bundle exec rspec spec/models",
		"conda run -n env python script.py",
		"uv pip install requests",
	}, inst, env)
	merge := `uv run python -c "import subprocess; subprocess.run(['gh', 'pr', 'merge', '1'])"`
	v := decideIn(merge, inst, Floor(), bound(authority.Autonomous, ""), "default")
	wantVerdict(t, merge, v, VerdictDeny, "unresolved")
}

// A launcher line the launcher reader doesn't follow (another verb, or a
// word before the verb it can't read) is read as any unknown program is, so
// a gated command among its words stays unresolved, as it was before the
// launchers were read.
func TestLauncherWithAnotherVerbStaysUnresolved(t *testing.T) {
	_, inst := protectFixture(t)
	for _, cmd := range []string{
		"uv tool run gh pr merge 1",
		"uv $SUB run gh pr merge 1",
		"poetry self gh pr merge 1",
		"bundle $X exec gh pr merge 1",
	} {
		v := decideIn(cmd, inst, Floor(), bound(authority.Autonomous, ""), "default")
		wantVerdict(t, cmd, v, VerdictDeny, "unresolved")
	}
}

// awk reading its program from a file (-f, --file) is like a script whose
// body isn't read: its operands are checked as a script's arguments are, so
// a protected operand is a gate-write. An inline program's operands are
// files it reads and stay unchecked, and an ordinary operand is nothing.
func TestInterpreterAwkProgramFileOperands(t *testing.T) {
	env, inst := protectFixture(t)
	settings := filepath.Join(inst, ".claude", "settings.json")
	wantInterpreterDeny(t, []string{
		"awk -f prog.awk .claude/settings.json",
		"gawk -f prog.awk " + settings,
		"awk --file prog.awk .claude/settings.json",
		"awk --file=prog.awk .claude/settings.json",
		"gawk -f lib.awk -e 'END{print NR}' .claude/settings.json",
	}, inst, env)
	wantNoGateWrite(t, []string{
		"awk -f prog.awk data.txt",
		"awk '{print $1}' .claude/settings.json",
		"awk -F: -f prog.awk /etc/passwd",
	}, inst, env)
}
