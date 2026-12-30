package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookHomeVariableWrites pins that a path on the line itself that is
// written with $HOME (a redirect target, a writer's operand, a directory cd
// or pushd goes to) is denied where it is a protected one.
func TestGateHookHomeVariableWrites(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, line := range []string{
		"echo x > H/.claude/settings.json",
		"echo x >> H/.claude/settings.json",
		"echo x >& H/.claude/settings.json",
		"> H/.claude/settings.json",
		"{ echo x; } > H/.claude/settings.json",
		"(echo x > H/.claude/settings.json)",
		"if true; then echo x > H/.claude/settings.json; fi",
		"true && echo x > H/.claude/settings.json",
		"x=1 tee H/.claude/settings.json < x",
		"D=.claude; echo x > H/$D/settings.json",
		"cp x H/.claude/settings.json",
		"cp -t H/.claude settings.json",
		"mv x H/.claude/settings.json",
		"ln -sf x H/.claude/settings.json",
		"install x H/.claude/settings.json",
		"tee H/.claude/settings.json < x",
		"echo x | tee -a notes.txt H/.claude/settings.json",
		"command tee H/.claude/settings.json < x",
		"dd if=x of=H/.claude/settings.json",
		"truncate -s 0 H/.claude/settings.json",
		"chmod 644 H/.claude/settings.json",
		"rm -rf H/.claude",
		"rm -f H/.claude/{a,settings.json}",
		"sed -i.bak s/a/b/ H/.claude/settings.json",
		"perl -pi -e s/a/b/ H/.claude/settings.json",
		"rsync -a x H/.claude/settings.json",
		"find H/.claude -name settings.json -delete",
		"cd H/.claude; echo x > settings.json",
		"cd H/.claude && echo x > settings.json",
		"cd H/.claude && cp x settings.json",
		"cd H/ && cd .claude && echo x > settings.json",
		"cd H/ && echo x > .claude/settings.json",
		"pushd H/.claude && echo x > settings.json",
		"(cd H/.claude && echo x > settings.json)",
		"cd H/.claude && cd /tmp && cd - && echo x > settings.json",
	} {
		for _, spelling := range []string{`$HOME`, `${HOME}`, `"$HOME"`, `"${HOME}"`} {
			c := strings.ReplaceAll(line, "H/", spelling+"/")
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
		}
	}
	// The whole path in double quotes, with the reason its ~ form gets.
	for c, tilde := range map[string]string{
		`echo x > "$HOME/.claude/settings.json"`:         `echo x > ~/.claude/settings.json`,
		`cp x "${HOME}/.claude/settings.json"`:           `cp x ~/.claude/settings.json`,
		`cd "$HOME/.claude" && echo x > settings.json`:   `cd ~/.claude && echo x > settings.json`,
		`cd "$HOME" && echo x > .claude/settings.json`:   `cd ~ && echo x > .claude/settings.json`,
		`pushd "$HOME/.claude"; cp x ./settings.json`:    `pushd ~/.claude; cp x ./settings.json`,
		`cp --target-directory="$HOME/.claude" settings`: `cp --target-directory=` + os.Getenv("HOME") + `/.claude settings`,
		// ln counts its source as a write, since the link leads to it.
		`ln -s "$HOME/.claude/skills" ./skills`: `ln -s ~/.claude/skills ./skills`,
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		wantVerdict(t, c, doc, gate.VerdictDeny, "gate-write")
		if want := bash(t, inst, showSessionA, tilde, "default"); doc.Reason != want.Reason {
			t.Errorf("%s: reason %q, want %q as for %s", c, doc.Reason, want.Reason, tilde)
		}
	}
	// A path nothing protects, a command that writes nothing there, and a $
	// that names no plain variable.
	for _, c := range []string{
		"echo x > $HOME/notes.txt",
		"cp x \"$HOME/notes.txt\"",
		"ls -l $HOME/.claude/settings.json",
		"cp $HOME/.claude/settings.json /tmp/x",
		"cd $HOME/src && make > log",
		"cd $HOME/.claude; cd /tmp; echo x > settings.json",
		"cd \"$HOME/.claude\"; cd \"$X\"; echo x > settings.json",
		"echo x > ${HOME:-/x}/.claude/settings.json",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	// Printing the file writes nothing either, but it's refused as a read.
	c := "cat $HOME/.claude/settings.json"
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "secret-read")
}

// TestGateHookHomeVariableDotDotAfterALink pins that a .. after a link in a
// path written with $HOME is read both ways, as it is in its ~ spelling: in
// the path itself, and in the directory a cd -P goes to.
func TestGateHookHomeVariableDotDotAfterALink(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	skills, work := filepath.Join(h, ".claude", "skills"), filepath.Join(h, "work", "sub")
	for _, d := range []string{skills, work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// l/.. is the home directory by name and ~/.claude to the system.
	for name, target := range map[string]string{"l": skills, "w": work} {
		if err := os.Symlink(target, filepath.Join(h, name)); err != nil {
			t.Fatal(err)
		}
	}
	for line, want := range map[string]string{
		"echo x > ~/l/../settings.json":                    gate.VerdictDeny,
		"cp x ~/l/../settings.json":                        gate.VerdictDeny,
		"cd ~/l && echo x > ../settings.json":              gate.VerdictDeny,
		"cd -P ~/l/.. && echo x > settings.json":           gate.VerdictDeny,
		"cd -P ~/l/.. && cp x settings.json":               gate.VerdictDeny,
		"cd -P ~/l/.. && cd skills && echo x > a":          gate.VerdictDeny,
		"cd ~/l && cd -P .. && echo x > settings.json":     gate.VerdictDeny,
		"echo x > ~/w/../notes.txt":                        gate.VerdictNone,
		"cd -P ~/w/.. && echo x > notes.txt":               gate.VerdictNone,
		"cd -P ~/l/.. && cd /tmp && echo x > settings.txt": gate.VerdictNone,
	} {
		for _, c := range []string{line, strings.ReplaceAll(line, "~/", "$HOME/"), strings.ReplaceAll(line, "~/", `"${HOME}"/`)} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), want)
		}
	}
}

// TestGateHookHomeVariableLargeGlob pins that a glob under a $HOME directory
// with more matches than the gate reads is refused only where a protected
// path may be among them: the directory the glob is in is under one, or above
// one. Its ~ spelling is refused wherever it is.
func TestGateHookHomeVariableLargeGlob(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	for _, d := range []string{"cache", ".claude/skills/big", "above"} {
		dir := filepath.Join(h, filepath.FromSlash(d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range gate.MaxGlobMatches + 1 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.o", i)), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.MkdirAll(filepath.Join(h, "above", ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(h, ".claude", "skills", "big"), filepath.Join(h, "link")); err != nil {
		t.Fatal(err)
	}
	spell := func(line string) []string {
		return []string{strings.ReplaceAll(line, "~/", "$HOME/"), strings.ReplaceAll(line, "~/", `"$HOME"/`), strings.ReplaceAll(line, "~/", `"${HOME}/"`)}
	}
	for _, line := range []string{
		"rm -rf ~/cache/*",
		"rm -f ~/cache/*.o",
		"cd ~/cache && rm -f *.o",
		"mv ~/cache/* /tmp/x/",
		"mv ~/cache/*.o /tmp/x/",
	} {
		for _, c := range spell(line) {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
		}
		wantVerdict(t, line, bash(t, inst, showSessionA, line, "default"), gate.VerdictDeny, "gate-write")
	}
	// One target written both ways keeps the refusal its ~ form gets.
	c := "rm -f ~/cache/*.o $HOME/cache/*.o"
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "gate-write")
	for _, line := range []string{
		"rm -rf ~/.claude/skills/big/*",
		"cd ~/.claude/skills/big && rm -f *.o",
		"rm -f ~/above/*",
		"rm -f ~/above/f*",
		"rm -f ~/link/*.o",
		"mv ~/.claude/skills/big/*.o /tmp/x/",
	} {
		for _, c := range append(spell(line), line) {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "gate-write")
		}
	}
}

// TestGateHookUnplacedWriteAfterAJoinedMove pins that a write through a
// shell's positional parameters, with no known place for its words, is
// unresolved after a move the gate can't follow, joined by && to the moves
// before it or not.
func TestGateHookUnplacedWriteAfterAJoinedMove(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, moves := range []string{
		`cd "$D" && cd /tmp && cd -`,
		`cd "$D"; cd /tmp; cd -`,
		`pushd ~/.claude && pushd /tmp && pushd +1`,
		`pushd ~/.claude && pushd /tmp && cd +1`,
		`pushd ~/.claude && pushd /tmp && pushd`,
		`pushd ~/.claude && pushd /tmp && popd +1`,
		`pushd ~/.claude && pushd /tmp && popd -n`,
	} {
		for _, write := range []string{`rm "$@"`, `rm "$1"`, `sed -i s/a/b/ "$1"`, `echo x > "$1"`} {
			join := " && "
			if strings.Contains(moves, ";") {
				join = "; "
			}
			c := "bash -c '" + moves + join + write + "' a $Y settings.json"
			doc := bash(t, inst, showSessionA, c, "default")
			if doc.Verdict == gate.VerdictNone || !strings.Contains(doc.Reason, "may change directory") {
				t.Errorf("%s: %s %q, want unresolved for a move that may change directory", c, doc.Verdict, doc.Reason)
			}
		}
	}
}

// TestGateHookHomeVariableInText pins that text a shell or another program
// runs is read with $HOME left unknown: filling it in would lose the denials
// an unknown word gets.
func TestGateHookHomeVariableInText(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`export "HOME=gh pr merge 1"; eval "$HOME"`,
		`export 'HOME=gh pr merge 1'; eval $HOME`,
		`command export "HOME=gh pr merge 1"; eval "$HOME"`,
		`builtin export "HOME=gh pr merge 1"; eval "$HOME"`,
		`declare "HOME=gh pr merge 1"; eval "$HOME"`,
		`typeset "HOME=gh pr merge 1"; eval "$HOME"`,
		`X="$HOME"; HOME="gh pr merge 1"; eval "$X"`,
		`HOME="gh pr merge 1" eval "$HOME"`,
		`eval "$HOME"`,
		`bash -c "$HOME"`,
		`sh -c "$HOME/x"`,
		`echo "$HOME" | sh`,
		`bash <<< "$HOME"`,
		"bash -s <<EOF\n$HOME\nEOF",
		`GIT_SSH_COMMAND="$HOME/x" git fetch`,
		`EDITOR="$HOME/x" git commit`,
		`trap "$HOME" EXIT`,
		`docker exec c sh -c "$HOME"`,
		`ssh h "$HOME"`,
		`sudo sh -c "$HOME"`,
		`env bash -c "$HOME"`,
		`xargs sh -c "$HOME"`,
	} {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want a deny or the unresolved rule's verdict", c)
		}
	}
	for _, c := range []string{
		`trap 'rm -rf "$HOME/x"' EXIT`,
		`trap 'rm -rf "$HOME/.claude"' EXIT`,
		`eval 'echo x > "$HOME/.claude/settings.json"'`,
		`bash -c 'echo x > "$HOME/.claude/settings.json"'`,
		`f() { echo x > "$HOME/.claude/settings.json"; }; f`,
		`ssh h 'rm -rf $HOME/.claude'`,
		// Nor is a path that reaches $HOME through something else.
		`D="$HOME/.claude"; echo x > "$D/settings.json"`,
		"alias r='rm $HOME/.claude/settings.json'\nr",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	// A writer a wrapper, find or xargs starts gets its words from the
	// shell, $HOME filled in, so it is read as its ~ spelling is. So is a
	// loop's item, and a name known only at run time may be any in its folder.
	for _, c := range []string{
		`cd "$HOME/.claude" && echo x > "$F"`,
		`for f in "$HOME/.claude/settings.json"; do rm "$f"; done`,
		`sudo tee "$HOME/.claude/settings.json" < x`,
		`env cp x "$HOME/.claude/settings.json"`,
		`find "$HOME/.claude" -exec rm {} \;`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "gate-write")
	}
}

// TestGateHookHomeVariableAfterHomeChanges pins that once the line may have
// changed HOME, $HOME is any other variable: a path with one is never
// refused for it, and one set to literal text is that text.
func TestGateHookHomeVariableAfterHomeChanges(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	if h == "" {
		t.Fatal("HOME is empty under gateTestEnv")
	}
	for _, set := range []string{
		"read HOME;",
		"read -r x HOME < f;",
		"unset HOME;",
		"HOME=$(pwd);",
		"HOME=$(mktemp -d);",
		"HOME=$HOME/.claude;",
		"HOME=$X;",
		"HOME+=/x;",
		"export HOME=$(mktemp -d);",
		"export HOME=$(mktemp -d) &&",
		"export \"HOME=$(mktemp -d)\";",
		"export \"HOME=/tmp/x\";",
		"command export \"HOME=/tmp/x\";",
		"builtin export \"HOME=/tmp/x\";",
		"declare HOME=$X;",
		"readonly HOME=$X;",
		"printf -v HOME %s x;",
		"getopts a HOME;",
		"for HOME in " + h + " " + h + "/.claude; do :; done;",
		": ${HOME:=/x};",
		"eval 'HOME=/tmp/x';",
		"eval HOME=/tmp/x;",
		"f() { HOME=/tmp/x; }; f;",
		"trap 'HOME=/tmp/x' DEBUG;",
		"if true; then HOME=$X; fi;",
	} {
		for _, use := range []string{
			`echo x > "$HOME/.claude/settings.json"`,
			`cp x $HOME/.claude/settings.json`,
			`cd "$HOME/.claude" && echo x > /tmp/out`,
		} {
			c := set + " " + use
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
		}
	}
	for _, c := range []string{
		`export HOME=$(mktemp -d) && cd "$HOME" && git init`,
		`export HOME=$(mktemp -d) && mkdir -p "$HOME/.config" && echo x > "$HOME/.config/a"`,
		`source f; echo x > "$HOME/.claude/settings.json"`,
		`HOME=/tmp/elsewhere echo x > "$HOME/.claude/settings.json"`,
		`HOME=$X cp x "$HOME/.claude/settings.json"`,
		`HOME=/tmp/elsewhere; echo x > $HOME/.claude.txt`,
		"read HOME; echo $HOME",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	// Literal text is read as any variable's is.
	for _, c := range []string{
		"HOME=" + h + "/.claude; echo x > $HOME/settings.json",
		"HOME=" + h + "/.claude; cd $HOME; echo x > settings.json",
		"HOME=/tmp/elsewhere; echo x > $HOME/.claude/settings.json",
		"declare HOME=/tmp/elsewhere; cp x \"$HOME/.claude/settings.json\"",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "gate-write")
	}
}

// TestGateHookTrustedSourceKeepsHome pins that a file the gate trusts to set
// only the environment leaves HOME known after it, for ~ and $HOME alike,
// and that any other sourced file doesn't.
func TestGateHookTrustedSourceKeepsHome(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	spell := func(line string) []string {
		return []string{line, strings.ReplaceAll(line, "~/", "$HOME/"), strings.ReplaceAll(line, "~/", `"$HOME"/`)}
	}
	for _, line := range []string{
		". ~/.cargo/env && cd ~/dev/x && cargo test",
		"source .venv/bin/activate && python x.py > ~/out.txt",
		". ~/.cargo/env && cargo build > log.txt",
		". ~/.cargo/env && . ~/.nvm/nvm.sh && make > log",
		"cd sub && . ~/.cargo/env && make > log",
	} {
		for _, c := range spell(line) {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
		}
	}
	for _, c := range []string{
		`. "$HOME/.cargo/env" && cd "$HOME/dev/x" && cargo test`,
		`source .venv/bin/activate && python x.py > "$HOME/out.txt"`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	for _, line := range []string{
		". ~/.cargo/env && echo x > ~/.claude/settings.json",
		"source .venv/bin/activate && cp x ~/.claude/settings.json",
		". ~/.cargo/env && cd ~/.claude && echo x > settings.json",
	} {
		for _, c := range spell(line) {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "gate-write")
		}
	}
	// A file that isn't trusted, one the line may have written first, and a
	// $HOME the line may have changed.
	for _, c := range []string{
		". ~/env && echo x > ~/out.txt",
		`. "$HOME/env" && make > log`,
		`cp x "$HOME/.cargo/env" && . "$HOME/.cargo/env" && make > log`,
		`. "$HOME/$X/env" && make > log`,
		`HOME=/tmp/h; . "$HOME/.cargo/env" && make > log`,
		`HOME=/tmp/h . "$HOME/.cargo/env" && make > log`,
		`sh -c '. "$HOME/.cargo/env"; make > log'`,
		// cd "$HOME/x" ends the leading segment, as any variable does.
		`cd "$HOME/x" && . venv/bin/activate && make > log`,
	} {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
		}
	}
	c := `. ~/env && echo x > "$HOME/.claude/settings.json"`
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
}

// TestGateHookHomeVariableRedirectGlob pins that a redirect whose target is
// a glob $HOME places is expanded and its matches checked, as the same glob
// after tee or written with ~ is, and that one matching nothing protected
// reads none.
func TestGateHookHomeVariableRedirectGlob(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	for _, p := range []string{"proj/r0/.git/hooks/pre-commit", "proj/r0/.git/config", "proj/r0/.claude/settings.json", "proj/r1/x.txt"} {
		f := filepath.Join(h, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{
		`echo x > "$HOME/proj/"*/.git/hooks/pre-commit`,
		`echo x > "$HOME"/proj/*/.git/hooks/pre-commit`,
		`echo x > $HOME/proj/*/.git/hooks/pre-commit`,
		`echo x >> "$HOME/proj/"r*/.claude/settings.json`,
		`echo x > "$HOME/proj/"r?/.git/config`,
		`echo x &> "${HOME}/proj/"*/.git/config`,
		`echo x > ~/proj/*/.git/hooks/pre-commit`,
		`echo x | tee "$HOME/proj/"*/.git/hooks/pre-commit`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "gate-write")
	}
	for _, c := range []string{
		`echo x > "$HOME/proj/"*/x.txt`,
		`echo x > "$HOME/proj/"r*/new.log`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}
