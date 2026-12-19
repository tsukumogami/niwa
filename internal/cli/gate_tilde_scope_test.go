package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookTildeAfterHomeSetOutOfSight pins that a HOME, PWD or working
// directory the line changes where the walker doesn't follow the value (eval
// text, a trap, a function run under a HOME= prefix, a sourced file, unset)
// leaves a later ~, ~+ or bare cd unresolved rather than read against the
// old value, and that a cd to a known directory after the walker lost track
// of it is followed again.
func TestGateHookTildeAfterHomeSetOutOfSight(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	if h == "" {
		t.Fatal("HOME is empty under gateTestEnv")
	}
	set := "HOME=" + h + "/.claude"
	notNone := []string{
		"eval " + set + "; echo x >~/settings.json",
		"eval '" + set + "'; echo x >~/settings.json",
		"builtin eval " + set + "; echo x >~/settings.json",
		"command eval " + set + "; echo x >~/settings.json",
		"x=1 eval " + set + "; echo x >~/settings.json",
		"eval " + set + "; cd; echo x > settings.json",
		"trap '" + set + "' DEBUG; echo x >~/settings.json",
		"trap '" + set + "' EXIT; echo x >~/settings.json",
		"h2() { echo x >~/settings.json; }; " + set + " h2",
		"h2() { cd; echo x > settings.json; }; " + set + " h2",
		"source f; echo x >~/settings.json",
		"source f; cd; echo x > settings.json",
		". f; echo x >~/settings.json",
		"PWD=" + h + "/.claude; echo x >~+/settings.json",
		"PWD=" + h + "/.claude; cd ~+ && echo x > settings.json",
		"HOME=/tmp/elsewhere; unset HOME; echo x >~/.claude/settings.json",
	}
	for _, c := range notNone {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want a deny or the unresolved rule's verdict", c)
		}
	}
	for _, c := range []string{
		`cd "$X"; cd ` + h + `/.claude; echo x > settings.json`,
		`cd "$X"; cd; echo x > .claude/settings.json`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
	}
	for _, c := range []string{
		"eval echo hi; echo x > notes.txt",
		"h2() { echo x > notes.txt; }; h2",
		`cd "$X"; cd /tmp; echo x > notes.txt`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}

// TestGateHookRelativeWriteAfterSource pins that a sourced file, which may
// change directory (cd ~/.claude), leaves a later relative write target
// unresolved with a reason that names the way out, while an absolute target,
// or a relative one after a cd to a known directory, is checked as usual.
func TestGateHookRelativeWriteAfterSource(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"source f; echo x > settings.json",
		". f; echo x > settings.json",
		"source .venv/bin/activate.sh && cmd > out",
		"source activate && cmd > out",
		"source ~/.cargo/env2; echo x > settings.json",
		"source f; cp x settings.json",
		"source f; cd sub; echo x > settings.json",
		// A pipeline's last command runs in this shell and keeps its reason.
		"true | source x; echo x > settings.json",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
			continue
		}
		if !strings.Contains(doc.Reason, "a sourced file may change directory") ||
			!strings.Contains(doc.Reason, "a separate command starts in the same directory") ||
			!strings.Contains(doc.Reason, "[gate] sourced_keeps_dir") || strings.Contains(doc.Reason, "as its own command") {
			t.Errorf("%s: reason %q, want one naming the sourced file, the way out and the key that lifts it", c, doc.Reason)
		}
	}
	for _, c := range []string{
		"source f; echo x > /tmp/out",
		"source f; cd /tmp; echo x > out",
		"source f; cat notes.txt",
		// A virtual environment's activate script and the common
		// toolchain environment scripts only set variables.
		". ./venv/bin/activate && pip freeze > requirements.txt",
		"source .venv/bin/activate && pytest > out.txt",
		"source /opt/py/env/bin/activate; echo x > out.txt",
		"source ~/.cargo/env && cargo build > log.txt",
		". ~/.nvm/nvm.sh; nvm use > out.txt",
		"source ~/.sdkman/bin/sdkman-init.sh; echo x > out.txt",
		"source ~/.ghcup/env; echo x > out.txt",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	// An activate script the line wrote is whatever the line put there, and
	// a HOME the line wrote moves ~ off the hook's home.
	for _, c := range []string{
		"echo 'cd ~/.claude' > venv/bin/activate; source venv/bin/activate; echo x > settings.json",
		"HOME=/tmp/h; source ~/.cargo/env; echo x > settings.json",
	} {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want a deny or the unresolved rule's verdict", c)
		}
	}
}

// TestGateHookRelativeWriteAfterAMoveTheWalkerDoesntFollow pins that the
// directory a sourced file may have moved to comes back with cd -, ~-, popd
// and a rotating pushd after a cd to a known directory, that standard input
// a source reads counts as a sourced file, and that eval text, a trap
// handler or a function body that changes directory or sources a file leaves
// a later relative write target unresolved at its caller, while one that
// does neither leaves it as before.
func TestGateHookRelativeWriteAfterAMoveTheWalkerDoesntFollow(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"source ./f; cd /tmp; cd -; echo x > settings.json",
		"source ./f; cd /tmp; cd ~-; echo x > settings.json",
		"source ./f; pushd /tmp; popd; echo x > settings.json",
		"source ./f; pushd /tmp; pushd; echo x > settings.json",
		"source ./f; pushd /tmp; pushd +1; echo x > settings.json",
		"source ./f; pushd /tmp; pushd -0; echo x > settings.json",
		"source ./f; cd /tmp; OLDPWD=/y; cd -; echo x > settings.json",
		"source /dev/stdin <<< 'cd ~/.claude'; echo x > settings.json",
		"eval \"cd ~/.claude\"; echo x > settings.json",
		"eval \"source g\"; echo x > settings.json",
		"eval \"source g\"; cd /tmp; cd -; echo x > settings.json",
		"f() { cd /etc; }; f; echo x > settings.json",
		"f() { source g; }; f; cp x settings.json",
		"trap 'cd /etc' DEBUG; echo x > settings.json",
		// A function that calls one the line defines later passes the
		// callee's move back, at any depth.
		"f() { g; }; g() { cd $HOME/.claude; }; f; echo x > settings.json",
		"f() { g; }; g() { k; }; k() { cd $HOME/.claude; }; f; echo x > settings.json",
		"f() { g; }; g() { k; }; k() { source x; }; f; echo x > settings.json",
		"f() { g; }; g() { h; }; h() { k; }; k() { cd $HOME/.claude; }; f; echo x > settings.json",
		// Alias text runs in this shell.
		"alias g='cd $HOME/.claude'\ng\necho x > settings.json",
		"alias g='source x'\ng\necho x > settings.json",
		"alias g='eval cd /tmp'\ng\necho x > settings.json",
		// zsh runs a pipeline's last command in this shell.
		"true | cd $HOME/.claude; echo x > settings.json",
		"true | { cd $HOME/.claude; }; echo x > settings.json",
		"true | eval 'cd /tmp'; echo x > settings.json",
		// A move past what the line itself went through: a previous
		// directory or a stack entry the walker doesn't know.
		"cd $HOME/.claude; cd /tmp; cd -; echo x > settings.json",
		"cd $HOME/.claude; cd /tmp; cd ~-; echo x > settings.json",
		"cd /tmp; OLDPWD=$HOME/.claude; cd -; echo x > settings.json",
		"OLDPWD=/x; cd /tmp; cd -; echo x > notes.txt",
		"cd /tmp; OLDPWD=/x cd -; echo x > notes.txt",
		"cd -; echo x > notes.txt",
		"pushd $HOME/.claude; pushd /tmp; popd; echo x > settings.json",
		"pushd $HOME/.claude; pushd /tmp; pushd; echo x > settings.json",
		"pushd $HOME/.claude; pushd /tmp; pushd +1; echo x > settings.json",
		"pushd /tmp; popd; popd; echo x > notes.txt",
		"popd; echo x > notes.txt",
		"pushd /tmp; cd /etc; popd; echo x > notes.txt",
		"pushd /tmp; popd +1; echo x > notes.txt",
		// zsh's cd +N and -N, and chdir, go to a stack entry.
		"cd ~/.claude; pushd /tmp; cd +1; echo x > settings.json",
		"cd ~/.claude; pushd /tmp; cd -1; echo x > settings.json",
		"cd ~/.claude; pushd /tmp; chdir +1; echo x > settings.json",
		"cd /tmp; cd +0; echo x > notes.txt",
		// A cd that fails leaves OLDPWD and the stack alone, so cd - and
		// popd are followed only through moves known to have succeeded:
		// joined by && to what follows, or under set -e.
		"cd ~/.claude; cd /tmp; cd /nope; cd -; echo x > settings.json",
		"cd ~/.claude && cd /tmp && cd /nope || true; cd -; echo x > settings.json",
		"cd ~/.claude && cd /tmp && ! cd /nope && cd - && echo x > settings.json",
		"set -e; cd ~/.claude; cd /tmp; if cd /nope; then :; fi; cd -; echo x > settings.json",
		"pushd ~/.claude; pushd /tmp; pushd /nope; popd; echo x > settings.json",
		"pushd ~/.claude && pushd /tmp; pushd /nope; popd; echo x > settings.json",
		"cd ~/.claude; cd /tmp; cd -; echo x > settings.json",
		"cd ~/.claude; cd /tmp; cd ~-; echo x > settings.json",
		"pushd ~/.claude; pushd /tmp; popd; echo x > settings.json",
		"cd /tmp; cd -; echo x > notes.txt",
		"pushd /tmp; popd; echo x > notes.txt",
		"cd /tmp; cd ~-; echo x > notes.txt",
		"pushd a; pushd b; popd; popd; echo x > notes.txt",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
			continue
		}
		if !strings.Contains(doc.Reason, "may change directory") || !strings.Contains(doc.Reason, "absolute path") {
			t.Errorf("%s: reason %q, want one saying the directory may have changed and naming the way out", c, doc.Reason)
		}
		// A separate command starts in the directory this one left, so the
		// way out is the absolute path, not running the move on its own.
		if strings.Contains(doc.Reason, "as its own command") || !strings.Contains(doc.Reason, "a separate command starts in the same directory") {
			t.Errorf("%s: reason %q, want the absolute path first and no advice to run the move on its own", c, doc.Reason)
		}
	}
	for _, c := range []string{
		"cd ~/.claude; cd /tmp; cd +1; echo x > notes.txt",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if !strings.Contains(doc.Reason, "cd +N") {
			t.Errorf("%s: reason %q, want one naming cd +N", c, doc.Reason)
		}
	}
	// The previous directory after a known cd, and a stack the line builds,
	// are followed through moves known to have succeeded: going back to a
	// protected directory is a plain gate-write.
	for _, c := range []string{
		"cd ~/.claude && cd /tmp && cd - && echo x > settings.json",
		"cd ~/.claude && cd /tmp && cd ~- && echo x > settings.json",
		"cd ~/.claude && cd /tmp && cd - && cd - && cd - && echo x > settings.json",
		"cd ~/.claude && cd /tmp && cd ~-/ && echo x > settings.json",
		"pushd ~/.claude && pushd /tmp && popd && echo x > settings.json",
		"cd ~/.claude && pushd /tmp && popd && echo x > settings.json",
		"cd ~/.claude && pushd /tmp && pushd /etc && popd && popd && echo x > settings.json",
		"set -e; cd ~/.claude; cd /tmp; cd -; echo x > settings.json",
		"set -o errexit; cd ~/.claude; cd /tmp; cd -; echo x > settings.json",
		"set -e; pushd ~/.claude; pushd /tmp; popd; echo x > settings.json",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "gate-write")
	}
	for _, c := range []string{
		"eval echo hi; echo x > notes.txt",
		"f() { echo hi; }; f; echo x > notes.txt",
		"eval \"cd /tmp\"; echo x > /tmp/out",
		"f() { g; }; g() { echo hi; }; f; echo x > notes.txt",
		"alias ll='ls -la'\nll\necho x > notes.txt",
		"true | echo hi; echo x > notes.txt",
		// Going back to where the line was, through what it built.
		"pushd x && make && popd && echo done > status.txt",
		"cd build && make && cd - && echo ok > status.txt",
		"cd build && make; cd - && echo ok > status.txt",
		"pushd a && pushd b && popd && popd && echo x > notes.txt",
		"set -e; cd build; make; cd -; echo ok > status.txt",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}

// TestGateHookSourcedKeepsDir pins the base config's [gate]
// sourced_keeps_dir: a file it lists keeps the directory when sourced, one
// it doesn't is unresolved as before, and an overlay can't add to it.
func TestGateHookSourcedKeepsDir(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+"\n[gate]\nsourced_keeps_dir = [\"/opt/tools/env.sh\", \"~/.config/dev-env.sh\"]\n")
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	for _, c := range []string{
		"source /opt/tools/env.sh; echo x > notes.txt",
		". /opt/tools/env.sh && make > log.txt",
		"source ~/.config/dev-env.sh; echo x > notes.txt",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	for _, c := range []string{
		"source /opt/tools/other.sh; echo x > notes.txt",
		"source /opt/tools/env.sh.bak; echo x > notes.txt",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict == gate.VerdictNone || !strings.Contains(doc.Reason, "[gate] sourced_keeps_dir") {
			t.Errorf("%s: verdict %q reason %q, want unresolved naming the key", c, doc.Verdict, doc.Reason)
		}
	}
}
