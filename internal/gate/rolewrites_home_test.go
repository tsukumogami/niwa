package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// parallelEntries are a role's entries naming each of GNU parallel's
// configuration paths under the home directory.
var parallelEntries = []string{"~/.parallel/**", "~/.parallel", "~/.config/parallel/**", "~/.parallelrc"}

// homeWritesFixture is protectFixture with GNU parallel's configuration
// under the hook's home and the account's, a $PARALLEL_HOME and an
// $XDG_CONFIG_HOME outside the home directory, and a directory outside
// everything a link can lead to.
func homeWritesFixture(t *testing.T) (PathEnv, string, string) {
	t.Helper()
	env, inst := protectFixture(t)
	base := filepath.Dir(env.Home)
	env.AccountHome = filepath.Join(base, "account")
	env.ParallelConfigDirs = []string{filepath.Join(base, "phome"), filepath.Join(base, "xdg", "parallel")}
	for _, h := range []string{env.Home, env.AccountHome} {
		writeFile(t, filepath.Join(h, ".parallel", "config"), "-j2\n")
		writeFile(t, filepath.Join(h, ".parallelrc"), "--plus\n")
		writeFile(t, filepath.Join(h, ".config", "parallel", "config"), "-j2\n")
	}
	writeFile(t, filepath.Join(base, "phome", "config"), "-j2\n")
	writeFile(t, filepath.Join(base, "xdg", "parallel", "config"), "-j2\n")
	writeFile(t, filepath.Join(base, "elsewhere", "file"), "x\n")
	return env, inst, base
}

// decideHomeWrite is decideWrite with ~ expanded against env.Home, as the
// hook classifies a line.
func decideHomeWrite(t *testing.T, cmd, dir string, env PathEnv, b Binding) Verdict {
	t.Helper()
	o := Floor().ShellopsOptions()
	o.Cwd = dir
	o.Home = env.Home
	o.HomeOf = LookupHome
	r := shellops.Classify(cmd, o)
	ws := append(append([]shellops.WriteTarget{}, r.Writes...), GlobWrites(r.Commands)...)
	e := env
	e.Cwd = dir
	ops := ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, e)
	return Decide(Input{Operations: ops, Instance: env.Instance}, Floor(), binder(b), "default")
}

// offersEntry reports whether a refusal's reason names an entry or the key
// that would lift the write.
func offersEntry(reason string) bool {
	return strings.Contains(reason, "'s writes entry") || strings.Contains(reason, "[authority.roles.")
}

// A session holding a role whose ~/ entries name GNU parallel's
// configuration writes it under the hook's home, by one Bash write as its
// own call, through ~, as a full path and from a directory under home, and
// through the edit tools' full path; the verdict names the role and the
// entry.
func TestRoleWritesHomeLift(t *testing.T) {
	env, inst, _ := homeWritesFixture(t)
	h := env.Home
	b := holding("par", parallelEntries)
	for _, tc := range []struct{ cmd, entry string }{
		{"echo -- -j4 > " + filepath.Join(h, ".parallel", "config"), "~/.parallel/**"},
		{"printf '%s\\n' --plus >> ~/.parallelrc", "~/.parallelrc"},
		{"echo -- -j4 > ~/.Parallel/config", "~/.parallel/**"},
		{"tee ~/.config/parallel/config < f", "~/.config/parallel/**"},
		{"cp prof ~/.parallel/prof", "~/.parallel/**"},
		{"touch " + filepath.Join(h, ".parallel", "new"), "~/.parallel/**"},
		{"rm " + filepath.Join(h, ".parallel", "config"), "~/.parallel/**"},
		{"rm -rf " + filepath.Join(h, ".parallel"), "~/.parallel"},
		{"cd " + h + " && echo -- --plus > .parallelrc", "~/.parallelrc"},
	} {
		v := decideHomeWrite(t, tc.cmd, inst, env, b)
		wantVerdict(t, tc.cmd, v, VerdictNone)
		if v.Rule != "role:par" || !strings.Contains(v.Reason, "writes entry "+tc.entry) {
			t.Errorf("%s: rule %q reason %q, want role:par naming %s", tc.cmd, v.Rule, v.Reason, tc.entry)
		}
	}
	// A directory under home the session stands in.
	v := decideHomeWrite(t, "echo -- -j4 > config", filepath.Join(h, ".parallel"), env, b)
	wantVerdict(t, "relative in ~/.parallel", v, VerdictNone)
}

// A session that doesn't hold the role, or holds one whose entries don't
// name the path, is refused; the reason names the declared entry that would
// lift it, or the key that could. A record-unusable session never gets it.
func TestRoleWritesHomeNotLifted(t *testing.T) {
	env, inst, _ := homeWritesFixture(t)
	target := filepath.Join(env.Home, ".parallel", "prof")
	declared := authority.RoleWrite{Role: "par", Pattern: "~/.parallel/**", Source: authority.SourceDeclared}
	for _, tc := range []struct {
		label string
		b     Binding
		want  string
	}{
		{"another role", holding("other", nil, declared), `role par's writes entry "~/.parallel/**" lifts it`},
		{"not dispatched", notDispatched(false), "[authority.roles.<name>] writes"},
		{"entry not naming it", holding("par", []string{"~/.parallel/config"}), "[authority.roles.<name>] writes"},
	} {
		v := decideHomeWrite(t, "echo x > "+target, inst, env, tc.b)
		wantVerdict(t, tc.label, v, VerdictDeny, "GNU parallel", tc.want)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", tc.label, v.Rule)
		}
	}
	u := unusable("bad record")
	u.RoleWrites = holding("par", parallelEntries).RoleWrites
	wantVerdict(t, "unusable", decideHomeWrite(t, "echo x > "+target, inst, env, u), VerdictDeny)
}

// Nothing outside the hook's home is lifted, even by a role naming all of
// parallel's paths there: the account's home, $PARALLEL_HOME and an
// $XDG_CONFIG_HOME outside home, /etc/parallel and /parallel. Nor is a
// link leading out of the entry, a hard link to another protected file, a
// directory holding a protected name or a link, or a glob; a .. on the way
// asks for the full path.
func TestRoleWritesHomeNeverLifted(t *testing.T) {
	env, inst, base := homeWritesFixture(t)
	h := env.Home
	b := holding("par", parallelEntries)

	if err := os.Symlink(filepath.Join(base, "elsewhere", "file"), filepath.Join(h, ".parallel", "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(h, ".config", "niwa", "config.toml"), filepath.Join(h, ".parallel", "hard")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(h, ".parallel", "held", ".claude", "settings.json"), "{}\n")
	writeFile(t, filepath.Join(h, ".parallel", "linked", "a"), "x\n")
	if err := os.Symlink(filepath.Join(base, "elsewhere"), filepath.Join(h, ".parallel", "linked", "l")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"echo x > " + filepath.Join(env.AccountHome, ".parallel", "config"), "GNU parallel"},
		{"echo x > " + filepath.Join(env.AccountHome, ".parallelrc"), "GNU parallel"},
		{"echo x > " + filepath.Join(base, "phome", "config"), "GNU parallel"},
		{"echo x > " + filepath.Join(base, "xdg", "parallel", "config"), "GNU parallel"},
		{"echo x > /etc/parallel/config", "GNU parallel"},
		{"echo x > /parallel/config", "GNU parallel"},
		{"echo x > " + filepath.Join(h, ".parallel", "out"), "GNU parallel"},
		{"echo x > " + filepath.Join(h, ".parallel", "hard"), "no role lifts"},
		{"rm -rf " + filepath.Join(h, ".parallel", "held"), "no role lifts"},
		{"rm -rf " + filepath.Join(h, ".parallel", "linked"), "GNU parallel"},
		{"rm " + filepath.Join(h, ".parallel") + "/*", "glob"},
		{"echo x > " + filepath.Join(h, ".parallel") + "/../.parallelrc", "full path"},
	} {
		v := decideHomeWrite(t, tc.cmd, inst, env, b)
		wantVerdict(t, tc.cmd, v, VerdictDeny, tc.want)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
		}
		if offersEntry(v.Reason) {
			t.Errorf("%s: reason %q offers an entry", tc.cmd, v.Reason)
		}
	}
}

// When ~/.parallel is itself a link, as a dotfiles manager makes it, the
// path with the link followed leaves the entry, so no write through it is
// lifted.
func TestRoleWritesHomeLinkedConfigDir(t *testing.T) {
	env, inst, base := homeWritesFixture(t)
	h := env.Home
	writeFile(t, filepath.Join(base, "dotfiles", "parallel", "config"), "-j2\n")
	if err := os.RemoveAll(filepath.Join(h, ".parallel")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "dotfiles", "parallel"), filepath.Join(h, ".parallel")); err != nil {
		t.Fatal(err)
	}
	v := decideHomeWrite(t, "echo x > "+filepath.Join(h, ".parallel", "config"), inst, env, holding("par", parallelEntries))
	wantVerdict(t, "through a linked ~/.parallel", v, VerdictDeny)
	if v.Rule != RuleGateWrite {
		t.Errorf("rule %q, want gate-write", v.Rule)
	}
}

// The reason for a stopped lift of parallel's configuration fits MaxReason
// with each of the gate's own stops.
func TestRoleWritesHomeStopReasonFits(t *testing.T) {
	for _, stop := range []string{stopOutside, stopUnnamed, stopLink, stopInto, stopGlob, StopTilde} {
		for _, r := range []string{parallelLift.stopped(stop), niwaLift.stopped(stop)} {
			if len(r) > MaxReason {
				t.Errorf("%q is %d bytes, over %d", r, len(r), MaxReason)
			}
		}
	}
}

// An instance-relative path whose first component is a directory named ~ is
// never read as a home entry's path.
func TestRoleWritesTildeDirectoryInInstance(t *testing.T) {
	env, inst := roleWritesFixture(t)
	writeFile(t, filepath.Join(inst, "~", ".parallel", ".niwa", "x"), "x\n")
	writeFile(t, filepath.Join(inst, "~", ".parallel", ".git", "HEAD"), "x\n")
	b := holding("par", parallelEntries)
	v := decideWrite(t, "echo x > ./~/.parallel/.niwa/x", inst, env, b)
	wantVerdict(t, "a ~ directory in the instance", v, VerdictDeny)
}
