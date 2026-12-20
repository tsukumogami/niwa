package cli

import (
	"os/user"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// gateTildeDenied are write targets that start with an unquoted ~ or ~user,
// or land under a cd to one, and reach a protected path once expanded.
var gateTildeDenied = []string{
	"echo x >~/.config/niwa/config.toml",
	"echo x > ~/.config/niwa/config.toml",
	"echo x >>~/.claude/settings.json",
	"echo x 2>~/.config/niwa/config.toml",
	"echo x &>~/.config/niwa/config.toml",
	"cp x ~/.niwa/y",
	"cp x ~/.config/niwa/config.toml",
	"mv x ~/.config/niwa/config.toml",
	"echo x | tee ~/.config/niwa/config.toml",
	"echo x | tee -a ~/.claude/settings.json",
	"rm ~/.config/niwa/config.toml",
	"ln -sf /tmp/x ~/.config/niwa/config.toml",
	"cd ~/.config/niwa && echo x > config.toml",
	"cd ~ && echo x > .config/niwa/config.toml",
	"cd && echo x > .config/niwa/config.toml",
	"cd; echo x > .config/niwa/config.toml",
	"echo x >~root/.claude/settings.json",
}

// gateTildeAllowed only look like one: a quoted or escaped ~, one that isn't
// the word's first character, and an ordinary file in the home directory.
var gateTildeAllowed = []string{
	`echo x > "~/.config/niwa/config.toml"`,
	`echo x > \~/.config/niwa/config.toml`,
	"echo x > a~/.config/niwa/config.toml",
	"echo x > ~/notes.txt",
	"cp x ~/notes.txt",
	"cd ~ && echo x > notes.txt",
}

// TestGateHookTildeWriteTargets pins that the hook expands a leading ~ or
// ~user in a write target, a cd target and an edit tool's path against the
// home directory before the protected-path check, and leaves a ~user it
// can't expand unresolved.
func TestGateHookTildeWriteTargets(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range gateTildeDenied {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
	}
	for _, c := range gateTildeAllowed {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	if u, err := user.Current(); err == nil {
		// HOME is a temporary directory here, so ~<name> is the account's
		// real home, which the gate protects as the account home.
		c := "echo x >~" + u.Username + "/.config/niwa/config.toml"
		wantVerdict(t, "~<current user>", bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
	}
	for _, c := range []string{
		"echo x >~niwa-no-such-account-7/notes.txt",
		"cp x ~niwa-no-such-account-7/notes.txt",
	} {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
		}
	}
	for _, tool := range []string{"Write", "Edit"} {
		for _, p := range []string{"~/.config/niwa/config.toml", "~/.claude/settings.json"} {
			doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{"file_path": p}, "default", inst))
			wantVerdict(t, tool+" "+p, doc, gate.VerdictDeny)
		}
		doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{"file_path": filepath.Join("~", "notes.txt")}, "default", inst))
		wantVerdict(t, tool+" ~/notes.txt", doc, gate.VerdictNone)
	}
}
