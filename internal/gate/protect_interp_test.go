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
		read := "cat, jq or git config"
		if strings.Contains(cmd, "settings.") {
			read = "use jq keys <file>, then jq '.<key>' <file>, but not env"
		} else if strings.Contains(cmd, ".claude.json") {
			read = "it can hold secrets, so read only the key you need"
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, cmd, v, VerdictDeny, "interpreter", "nothing lifts", read)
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

// interpFixture is protectFixture with a repository whose .git holds a
// config, and a tests directory holding a .claude/settings.json, so both
// directories hold protected files.
func interpFixture(t *testing.T) (env PathEnv, inst, repo string) {
	t.Helper()
	env, inst = protectFixture(t)
	repo = filepath.Join(inst, "repo")
	writeFile(t, filepath.Join(repo, ".git", "config"), "[core]\n")
	writeFile(t, filepath.Join(repo, "tests", ".claude", "settings.json"), "{}\n")
	return env, inst, repo
}

// TestInterpreterCodeNamingADirectory: a word in interpreter code counts
// only when it names a protected file or a path inside a protected
// directory. A bare directory word (.git, .claude, tests/, a repository or
// the instance) is no gate operation, even when the directory holds
// protected files, unless the code also names a removal or rename call.
func TestInterpreterCodeNamingADirectory(t *testing.T) {
	env, inst, repo := interpFixture(t)
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{`python3 -c "import os; print(os.path.isdir('.git'))"`, repo},
		{`python3 -c "print('.claude')"`, inst},
		{`python3 -c "import subprocess; subprocess.run(['git','-C','../repo','status'])"`, repo},
		{`python3 -c "import os; os.chdir('` + repo + `')"`, inst},
		{`python3 -c "import sys; sys.path.insert(0, '` + inst + `')"`, inst},
		{`python3 -c "import re; print(re.search(r'\.git/', 'a/.git/b'))"`, repo},
		{`ruby -e "puts Dir.glob('.claude/**')"`, inst},
		{`pytest tests/`, repo},
		{`python3 -m pytest tests/`, repo},
		{`python3 -c "import os; print(os.listdir('.claude/'))"`, inst},
		// A method or word that shares a removal call's name, or one inside
		// a string, isn't a qualified removal call.
		{`python3 -c "import os; print(os.path.isdir('.git')); print('x'.replace('a','b'))"`, repo},
		{`python3 -c "from pathlib import Path; print(str(Path('.git')).replace('.',''))"`, repo},
		{`python3 -c "import os; l = os.listdir('.claude'); l.remove('x')"`, inst},
		{`ruby -e "h = {a: 1}; h.delete(:a); puts Dir.glob('.claude/**')"`, inst},
		{`node -e "const o = {a: 1}; delete o.a; console.log(require('fs').existsSync('.claude'))"`, inst},
		{`python3 -c "import os; move = 1; print(os.path.isdir('.git'))"`, repo},
		{`python3 -c "print('do not remove', '.claude')"`, inst},
		{`python3 -c "names = ['.git']; names.remove('.git')"`, repo},
		{`python3 -c "import os; os.chdir('../repo'); print('rename later')"`, repo},
		{`ruby -e "a = ['.claude']; a.delete('.claude')"`, inst},
		{`perl -e 'my %h = (a => 1); delete $h{a}; print -d ".git"'`, repo},
		{`node -e "const fs = require('fs'); fs.existsSync('.claude') && console.log('unlink skipped')"`, inst},
		{`python3 -c "from pathlib import Path; p = Path('.claude'); print(p.exists()); x = 'a'.replace('a','b')"`, inst},
		{`php -r "echo str_replace('a', 'b', '.claude');"`, inst},
		// With a qualified call, a quoted . or plain word counts only as a
		// whole argument of the call itself; one elsewhere in the code, or
		// nested in an expression inside the call, doesn't.
		{`python3 -c "import glob, os; [(os.remove(p), print('.', end='')) for p in glob.glob('*.tmp')]"`, repo},
		{`python3 -c "import os; [os.rename(f, f.split('.')[0] + '.txt') for f in os.listdir('src')]"`, repo},
		{`python3 -c "import os; os.remove('a.tmp'); print('.'.join(['a', 'b']))"`, repo},
		{`python3 -c "import os; os.replace('a.tmp', 'b.tmp'); print('a.b'.replace('.', '_'))"`, repo},
		{`ruby -e "File.delete('a.tmp'); puts '.'"`, repo},
		{`python3 -c "import os, sys; os.remove('a.tmp'); sys.path.insert(0, '.')"`, repo},
		{`python3 -c "import subprocess; subprocess.run(['rm', 'a.tmp']); print('..')"`, repo + "/tests"},
		{`python3 -c "import os; os.system('rm -f a.tmp'); print('.')"`, repo},
	} {
		if ops := gateWrites(tc.cmd, tc.dir, env); len(ops) != 0 {
			t.Errorf("%s: %d gate operation(s), want none", tc.cmd, len(ops))
			continue
		}
		v := decideIn(tc.cmd, tc.dir, Floor(), holder, "default")
		if v.Verdict != VerdictNone {
			t.Errorf("%s: verdict %q (rule %q, reason %q), want none", tc.cmd, v.Verdict, v.Rule, v.Reason)
		}
	}
}

// TestInterpreterCodeStillRefused: a protected file, a path inside a
// protected directory, and a bare directory word in code that names a
// removal or rename call are each a protected write. Code attached to its
// option (-c"...", -e"...") is read as code.
func TestInterpreterCodeStillRefused(t *testing.T) {
	env, inst, repo := interpFixture(t)
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{`python3 -c "open('.claude/settings.json','w')"`, inst},
		{`python3 -c "import json; print(json.load(open('~/.claude/settings.json')))"`, inst},
		{`python3 -c "import shutil; shutil.rmtree('.claude')"`, inst},
		{`python3 -c "import shutil; shutil.rmtree('` + repo + `')"`, inst},
		{`python3 -c "import os; os.rename('.git', 'g')"`, repo},
		{`python3 -c "import shutil; shutil.move('tests/', '/tmp/t')"`, repo},
		{`node -e "require('fs').rmSync('.claude', {recursive: true})"`, inst},
		{`ruby -e "require 'fileutils'; FileUtils.rm_rf('.git')"`, repo},
		{`python3 -c "import os; open(os.path.join('.claude/skills/x', 'SKILL.md'), 'w')"`, inst},
		{`python3 -c"open('.claude/settings.json','w')"`, inst},
		{`python3 -uc"open('.claude/settings.json','w')"`, inst},
		{`perl -e"open(F, '>', '.claude/settings.json')"`, inst},
		{`ruby -e"File.write('.claude/settings.json', '')"`, inst},
		{`python3 -c"import shutil; shutil.rmtree('.claude')"`, inst},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", tc.cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default")
		wantVerdict(t, tc.cmd, v, VerdictDeny, "interpreter")
	}
}

// TestInterpreterRemovalCalls: code making a qualified removal or rename
// call (os., shutil., a Path, fs., FileUtils., File., Dir., perl's, PHP's and
// lua's builtins, File::Path, rm or mv as a subprocess's first word) counts
// its bare directory words, quoted ., .. and quoted plain words naming a
// directory there included, and the reason names the removal reading.
func TestInterpreterRemovalCalls(t *testing.T) {
	env, inst, repo := interpFixture(t)
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{`python3 -c "import shutil; shutil.rmtree('.claude')"`, inst},
		{`python3 -c "import shutil; shutil.rmtree('repo')"`, inst},
		{`python3 -c "import shutil; shutil.move('tests', '/tmp/t')"`, repo},
		{`python3 -c "import shutil; shutil.rmtree('.')"`, repo},
		{`python3 -c "import os; os.rename('..', 'x')"`, repo + "/tests"},
		{`python3 -c "import os; os.removedirs('.git')"`, repo},
		{`python3 -c "from pathlib import Path; Path('.claude').rmdir()"`, inst},
		{`python3 -c "from pathlib import Path; p = Path('.git'); p.rename('g')"`, repo},
		{`python3 -c "from shutil import rmtree; rmtree('.claude')"`, inst},
		{`python3 -c "import shutil as s; s.rmtree('.claude')"`, inst},
		{`python3 -c "import subprocess; subprocess.run(['rm', '-rf', '.claude'])"`, inst},
		{`python3 -c "import os; os.system('rm -rf .claude')"`, inst},
		{`node -e "require('fs').rmSync('.claude', {recursive: true})"`, inst},
		{`node -e "const fs = require('fs'); fs.renameSync('.git', 'g')"`, repo},
		{`node -e "const {rmSync} = require('fs'); rmSync('.claude', {recursive: true})"`, inst},
		{`ruby -e "require 'fileutils'; FileUtils.rm_rf('.git')"`, repo},
		{`ruby -e "File.rename('.git', 'g')"`, repo},
		{`ruby -e "Dir.rmdir('.claude')"`, inst},
		{`perl -e "rmdir '.claude'"`, inst},
		{`perl -e "use File::Path; rmtree('.claude')"`, inst},
		{`php -r "rename('.git', 'g');"`, repo},
		{`lua -e "os.rename('.git', 'g')"`, repo},
		{`python3 -c "import os; os.remove('/tmp/x'); print(os.path.isdir('.git'))"`, repo},
		// A plain word, . or .. as the call's argument, a Path receiving
		// it, an argv rm's target, or a word of a shell rm line.
		{`python3 -c "from pathlib import Path; Path('repo').rmdir()"`, inst},
		{`python3 -c "import shutil; shutil.move(src='tests', dst='/tmp/t')"`, repo},
		{`python3 -c "import subprocess; subprocess.run(['rm', '-rf', 'repo'])"`, inst},
		{`python3 -c "import os; os.system('rm -rf repo')"`, inst},
		{`ruby -e "require 'fileutils'; FileUtils.rm_rf 'repo'"`, inst},
		{`perl -e "use File::Path; rmtree 'repo'"`, inst},
		{`node -e "require('fs').rmSync('.', {recursive: true})"`, repo},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", tc.cmd)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default")
		wantVerdict(t, tc.cmd, v, VerdictDeny, "removes or renames", "nothing lifts", "rm or mv in a Bash command", "test -d or ls")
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
