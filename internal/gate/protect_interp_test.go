package gate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestInterpreterCodeNamingAProtectedPath: gate-write decides from the
// command line, and a write made inside an interpreter doesn't show its
// target there (#1144). Code handed to an interpreter (-c, -e, -, a heredoc
// or piped text) and the arguments after it are read for path names, and one
// that names a protected path, folded and resolved as ProtectedWrite does, is
// a protected write, denied as any other gate-write is. The gate doesn't tell
// a read from a write in the code, so the reason names the rewrites.
func TestInterpreterCodeNamingAProtectedPath(t *testing.T) {
	env, inst := protectFixture(t)
	settings := filepath.Join(env.Home, ".claude", "settings.json")
	writeFile(t, settings, "{}\n")
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, cmd := range []string{
		`python3 -c "open('` + settings + `', 'w').write('{}')"`,
		`python -c "import json; json.dump({}, open('` + settings + `', 'w'))"`,
		`python3 -c "import os; open(os.path.expanduser('~/.claude/settings.json'), 'w')"`,
		`python3 -c "import sys; open(sys.argv[1], 'w')" ` + settings,
		"python3 - <<'EOF'\nwith open('" + settings + "', 'w') as f:\n    f.write('{}')\nEOF",
		`echo "open('` + settings + `', 'w')" | python3 -`,
		`node -e "require('fs').writeFileSync('` + settings + `', '{}')"`,
		`ruby -e "File.write('` + settings + `', '{}')"`,
		`perl -e "open(my \$f, '>', '` + settings + `')"`,
		`python3 -c "open('` + filepath.Join(inst, ".claude", "settings.local.json") + `', 'w')"`,
		`python3 -c "open('` + filepath.Join(env.Home, ".claude.json") + `', 'w')"`,
		`python3 -c "open('` + filepath.Join(env.Home, ".claude", "hooks", "x.sh") + `', 'w')"`,
		`awk 'BEGIN{print "x" > ".git/hooks/pre-commit"}'`,
	} {
		ops := gateWrites(cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, cmd, v, VerdictDeny, "interpreter", "cat or jq", "edit tools")
			if v.Rule != RuleGateWrite {
				t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
			}
		}
	}
}

// TestInterpreterCodeNamingOrdinaryPaths: code that names only ordinary
// paths, reading or writing them, is no gate operation.
func TestInterpreterCodeNamingOrdinaryPaths(t *testing.T) {
	env, inst := protectFixture(t)
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, cmd := range []string{
		`python3 -c "import json; print(json.load(open('package.json'))['version'])"`,
		`python3 -c "import json; print(json.load(open('tests/fixtures/settings.json')))"`,
		`python3 -c "open('/tmp/out.txt', 'w').write(open('repo/main.go').read())"`,
		`python3 -c "import os.path; print(os.path.join('a', 'b'))"`,
		`node -e "console.log(require('./package.json').version)"`,
		`ruby -e "puts File.read('Gemfile.lock')"`,
		"python3 - <<'EOF'\nimport json\nprint(json.load(open('docs/data.json')))\nEOF",
		`python3 -c "import sys; print(open(sys.argv[1]).read())" ` + filepath.Join(inst, "repo", "main.go"),
		`python3 tools/gen.py --out build/x.json`,
		// awk's operands are files it reads, protected or not.
		`awk '{print}' .git/config`,
		`awk -F= '/url/{print $2}' .git/config`,
	} {
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s: %d gate operation(s), want none", cmd, len(ops))
			continue
		}
		v := decideIn(cmd, inst, Floor(), holder, "default")
		if v.Verdict != VerdictNone {
			t.Errorf("%s: verdict %q (rule %q, reason %q), want none", cmd, v.Verdict, v.Rule, v.Reason)
		}
	}
}

// TestInterpreterScriptByPathIsNotRead: a script passed by path isn't read,
// so what it writes isn't seen; only the arguments on the line are.
func TestInterpreterScriptByPathIsNotRead(t *testing.T) {
	env, inst := protectFixture(t)
	settings := filepath.Join(env.Home, ".claude", "settings.json")
	writeFile(t, filepath.Join(inst, "repo", "edit.py"), "open('"+settings+"', 'w')\n")
	if ops := gateWrites("python3 repo/edit.py", inst, env); len(ops) != 0 {
		t.Errorf("a script's body was read: %d gate operation(s)", len(ops))
	}
	ops := gateWrites("python3 repo/edit.py "+settings, inst, env)
	if len(ops) == 0 {
		t.Fatal("a protected path given to a script as an argument isn't a gate-write")
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default")
	if v.Verdict != VerdictDeny || !strings.Contains(v.Reason, "interpreter") {
		t.Errorf("verdict %q (reason %q), want deny naming the interpreter", v.Verdict, v.Reason)
	}
}
