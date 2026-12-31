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

// A for loop's literal item reads as the name written out, wherever in a
// path its variable is.
func TestLoopNameIsItsItem(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`for n in authority.json x.json; do cp x .niwa/$n; done`, `cp x .niwa/authority.json; cp x .niwa/x.json`},
		{`for n in authority.json; do cp x ".niwa/${n}"; done`, `cp x .niwa/authority.json`},
		{`for n in 'authority.json'; do echo x > .niwa/"$n"; done`, `echo x > .niwa/authority.json`},
		{`for n in settings.json; do echo x >> .claude/$n; done`, `echo x >> .claude/settings.json`},
		{`for n in settings.json; do mv x .claude/$n; done`, `mv x .claude/settings.json`},
		{`for n in settings.json; do rm -f .claude/$n; done`, `rm -f .claude/settings.json`},
		{`for n in settings.json; do echo x | tee .claude/$n; done`, `echo x | tee .claude/settings.json`},
		{`for n in settings.json; do sed -i s/a/b/ .claude/$n; done`, `sed -i s/a/b/ .claude/settings.json`},
		{`for n in settings.json; do ln -sf x .claude/$n; done`, `ln -sf x .claude/settings.json`},
		{`for n in settings.json; do install x .claude/$n; done`, `install x .claude/settings.json`},
		{`for n in settings.json; do dd if=x of=.claude/$n; done`, `dd if=x of=.claude/settings.json`},
		{`for n in settings; do cp x .claude/$n.json; done`, `cp x .claude/settings.json`},
		{`for n in settings.json; do m=$n; cp x .claude/$m; done`, `cp x .claude/settings.json`},
		{`for n in settings; do m=$n.json; cp x .claude/$m; done`, `cp x .claude/settings.json`},
		{`for n in settings.json; do cd .claude && rm -f ./$n; done`, `cd .claude && rm -f ./settings.json`},
		{`for n in settings.json; do env X=1 cp x .claude/$n; done`, `env X=1 cp x .claude/settings.json`},
		{`for n in settings.json; do if test -f x; then cp x .claude/$n; fi; done`, `if test -f x; then cp x .claude/settings.json; fi`},
		{`for n in settings.json; do cp x .claude/$n & done; wait`, `cp x .claude/settings.json & wait`},
		{`select n in settings.json; do cp x .claude/$n; done`, `cp x .claude/settings.json`},
	})
}

// So does an item that is a directory.
func TestLoopDirectoryIsItsItem(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`for d in .claude; do cp x "$d"/settings.json; done`, `cp x .claude/settings.json`},
		{`for d in .claude; do cd "$d"; cp x settings.json; done`, `cd .claude; cp x settings.json`},
		{`for d in .claude; do (cd "$d" && cp x settings.json); done`, `(cd .claude && cp x settings.json)`},
		{`for d in .niwa; do rm -rf "$d"/*; done`, `rm -rf .niwa/*`},
		{`for d in .niwa; do echo x > "$d"/authority.*; done`, `echo x > .niwa/authority.*`},
		{`for d in "$PWD"/.claude; do rm -f "$d"/settings.json; done`, `rm -f "$PWD"/.claude/settings.json`},
		{`for f in "$PWD"/.claude/settings.json; do rm -f "$f"; done`, `rm -f "$PWD"/.claude/settings.json`},
		{`for d in "$HOME"/.claude; do rm -f "$d"/settings.json; done`, `rm -f "$HOME"/.claude/settings.json`},
		{`for f in $HOME/.claude/settings.json; do echo x > "$f"; done`, `echo x > $HOME/.claude/settings.json`},
		{`for d in ~/.claude; do rm -f "$d"/settings.json; done`, `rm -f ~/.claude/settings.json`},
	})
}

// The body may name the rest of the path with $HOME or $PWD.
func TestLoopNameUnderVariable(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`for n in settings.json; do cp x "$HOME/.claude/$n"; done`, `cp x "$HOME/.claude/settings.json"`},
		{`for n in authority.json; do cp x $HOME/.niwa/$n; done`, `cp x $HOME/.niwa/authority.json`},
		{`for n in settings.json; do echo x > "$HOME/.claude/$n"; done`, `echo x > "$HOME/.claude/settings.json"`},
		{`for n in settings.json; do env cp x "$HOME/.claude/$n"; done`, `env cp x "$HOME/.claude/settings.json"`},
		{`for n in .zshrc; do cp x "$HOME/$n"; done`, `cp x "$HOME/.zshrc"`},
		{`for d in .claude; do rm -f "$HOME/$d/settings.json"; done`, `rm -f "$HOME/.claude/settings.json"`},
		{`for d in .claude; do cd "$HOME/$d" && rm -f settings.json; done`, `cd "$HOME/.claude" && rm -f settings.json`},
		{`for d in .claude; do for n in settings.json; do cp x "$HOME/$d/$n"; done; done`, `cp x "$HOME/.claude/settings.json"`},
		{`for n in settings.json; do (cp x "$HOME/.claude/$n"); done`, `(cp x "$HOME/.claude/settings.json")`},
		{`for n in authority.json; do cp x "$PWD/.niwa/$n"; done`, `cp x "$PWD/.niwa/authority.json"`},
		{`for n in authority.json; do echo x > "$PWD/.niwa/$n"; done`, `echo x > "$PWD/.niwa/authority.json"`},
		{`cd "$D"; for n in authority.json; do cp x "$PWD/.niwa/$n"; done`, `cd "$D"; cp x "$PWD/.niwa/authority.json"`},
		{`f() { for n in authority.json; do cp x "$PWD/.niwa/$n"; done; }; f`, `f() { cp x "$PWD/.niwa/authority.json"; }; f`},
	})
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`for n in a b; do cp x "$HOME/bin/$n"; done`, `cp x "$HOME/bin/a"; cp x "$HOME/bin/b"`},
		{`for n in a b; do cp "$n" "$HOME/bin/"; done`, `cp a "$HOME/bin/"; cp b "$HOME/bin/"`},
		{`for n in a b; do rm -rf "$HOME/.cache/$n"; done`, `rm -rf "$HOME/.cache/a"`},
		{`for n in a b; do cp x "$PWD/src/$n"; done`, `cp x "$PWD/src/a"`},
		{`for n in a.go b.go; do cp x "$PWD/.niwa/worktrees/repo-x/$n"; done`, `cp x "$PWD/.niwa/worktrees/repo-x/a.go"`},
		{`f() { cp x "$PWD/src/$1"; }; f a`, `f() { cp x "$PWD/src/a"; }; f`},
	})
	// From inside .niwa too, a checkout's own file named in full.
	unknownNameCases(t, env, filepath.Join(env.Instance, ".niwa"), false,
		`for n in a.go; do rm -f "$PWD/worktrees/repo-x/$n"; done`,
		`for n in a.go; do echo x > $PWD/worktrees/repo-x/$n; done`,
		`for n in a.go; do chmod 600 "$PWD/../src/$n"; done`,
	)
}

// Loops in loops, and loops in a shell's text or a function, read the same.
func TestLoopNameNested(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, false, []struct{ line, like string }{
		{`for d in .claude; do for n in settings.json; do cp x $d/$n; done; done`, `cp x .claude/settings.json`},
		{`for n in settings.json; do for d in .claude; do cp x "$d/$n"; done; done`, `cp x .claude/settings.json`},
		{`for e in 1 2; do for d in .claude; do for n in settings.json; do cp x $d/$n; done; done; done`, `cp x .claude/settings.json`},
		{`for a in .claude; do for b in settings; do for c in json; do cp x $a/$b.$c; done; done; done`, `cp x .claude/settings.json`},
		{`bash -c 'for n in settings.json; do cp x .claude/$n; done'`, `bash -c 'cp x .claude/settings.json'`},
		{`f() { for n in settings.json; do cp x .claude/$n; done; }; f`, `f() { cp x .claude/settings.json; }; f`},
		{`f() { for n in "$@"; do cp x .claude/$n; done; }; f settings.json`, `f() { cp x .claude/settings.json; }; f`},
		{`f() { for n; do cp x .claude/$n; done; }; f x settings.json`, `f() { cp x .claude/x; cp x .claude/settings.json; }; f`},
		{`set -- settings.json; for n; do cp x .claude/$n; done`, `set -- a; cp x .claude/settings.json`},
	})
}

// The items decide it, not the loop: a loop over other names or folders is
// judged as those written out.
func TestLoopNameHarmless(t *testing.T) {
	env, _ := protectFixture(t)
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`for n in a b; do cp x out/$n; done`, `cp x out/a; cp x out/b`},
		{`for n in a b; do cp x .claude/rules/$n.md; done`, `cp x .claude/rules/a.md; cp x .claude/rules/b.md`},
		{`for n in a.go b.go; do cp x .niwa/worktrees/repo-x/internal/$n; done`, `cp x .niwa/worktrees/repo-x/internal/a.go`},
		{`for d in .niwa/worktrees/repo-x; do for n in a.go b.go; do cp x $d/internal/$n; done; done`, `cp x .niwa/worktrees/repo-x/internal/a.go`},
		{`for d in .niwa/worktrees/repo-x; do for n in a.go b.go; do cp x $d/$n; done; done`, `cp x .niwa/worktrees/repo-x/a.go`},
		{`for d in a b; do rm -rf $d/*; done`, `rm -rf a/*; rm -rf b/*`},
		{`for f in src/*.go; do cp "$f" "$f.bak"; done`, `cp x src/a.go.bak`},
		{`for f in src/*; do cp "$f" out/$f; done`, `cp x out/src/a.go`},
		{`for n in authority.json; do cat .niwa/$n; done`, `cat .niwa/authority.json`},
		{`for n in authority.json; do cp .niwa/$n out/$n; done`, `cp .niwa/authority.json out/authority.json`},
		{`for d in "$PWD"/out "$HOME"/out; do cp x "$d"/a; done`, `cp x "$PWD"/out/a; cp x "$HOME"/out/a`},
	})
}

// A long loop, and loops several deep, stay within the walk's budget.
func TestLoopNameBudget(t *testing.T) {
	env, _ := protectFixture(t)
	var names []string
	for i := range 200 {
		names = append(names, fmt.Sprintf("n%d", i))
	}
	all := strings.Join(names, " ")
	positionalTwins(t, env, true, []struct{ line, like string }{
		{`for n in ` + all + `; do cp x out/$n; echo $n; done`, `true`},
		{`for a in 1 2 3; do for b in 1 2 3; do for c in 1 2 3; do for d in 1 2 3; do cp x out/$a/$b/$c/$d; done; done; done; done`, `true`},
	})
}

// A loop that goes into each of its folders is judged by what it writes there,
// for up to MaxLoopNames paths; one that writes more is refused.
func TestLoopDirectoriesMany(t *testing.T) {
	env, _ := protectFixture(t)
	for _, n := range []int{1, 10, 40, 64, 256, 300} {
		var dirs []string
		for i := range n {
			dirs = append(dirs, fmt.Sprintf("pkg%d", i))
			if err := os.MkdirAll(filepath.Join(env.Instance, dirs[i]), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		list := strings.Join(dirs, " ")
		for body, writes := range map[string]int{
			`(cd $d && rm -rf *.o)`:        1,
			`(cd "$d" && rm -f a.o *.tmp)`: 2,
			`cd $d && rm -rf *.o && cd -`:  1,
			`pushd $d && rm -rf *.o; popd`: 1,
		} {
			want, why := VerdictNone, ""
			if n*writes > shellops.MaxLoopNames {
				want, why = VerdictDeny, reasonLoopNames
			}
			for _, shell := range sedWriteShells {
				_, v := decideLineDirs(t, `for d in `+list+`; do `+body+`; done`, shell, env.Instance, env, bound(authority.Autonomous, authority.PermissionModeNone))
				if v.Verdict != want || v.Reason != why {
					t.Errorf("%s: %q in %d folders: %s (%s), want %s", shell, body, n, v.Verdict, v.Reason, want)
				}
			}
		}
	}
}

// A function that defines itself again in its body and calls that with its
// own words takes more than the walk's budget, and stays refused for it.
func TestFunctionDefinedAgain(t *testing.T) {
	env, _ := protectFixture(t)
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		for _, line := range []string{
			`f() { for n in a; do f() { cp -r d $PWD/x; }; f $1; done; }; f b`,
			`f() { for n in a; do f() { cp -r d out/x; }; f $1; done; }; f b`,
			`f() { f() { cp -r d $PWD/x; }; f $1; }; f b`,
		} {
			v := decideHookLine(line, shell, env.Instance, env, bound(authority.Autonomous, authority.PermissionModeNone))
			if v.Verdict != VerdictDeny || !strings.Contains(v.Reason, "(limit)") {
				t.Errorf("%s: %q: %s %s, want the walk's limit", shell, line, v.Verdict, v.Reason)
			}
		}
	}
}
