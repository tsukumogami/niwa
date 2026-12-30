package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// Claude Code's remote settings file is one of its settings files, in the
// home's .claude and where CLAUDE_CONFIG_DIR puts that folder.
func TestRemoteSettings(t *testing.T) {
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, own := range []bool{false, true} {
		env, inst := protectFixture(t)
		conf := filepath.Join(env.Home, ".claude")
		if own {
			conf = filepath.Join(env.Home, "conf")
			env.ClaudeConfigDir = conf
		}
		writeFile(t, filepath.Join(conf, "remote-settings.json"), "{}")
		writeFile(t, filepath.Join(conf, "remote-notes.json"), "{}")
		for _, tc := range []struct{ cmd, want string }{
			{"echo x > " + conf + "/remote-settings.json", VerdictDeny},
			{"rm " + conf + "/remote-set*", VerdictDeny},
			{"cp work/x " + conf + "/remote-settings.json", VerdictDeny},
			{"sed -i s/a/b/ " + conf + "/remote-s*.json", VerdictDeny},
			{"cat " + conf + "/remote-settings.json", VerdictNone},
			{"echo x > " + conf + "/remote-notes.json", VerdictNone},
			{"echo x > work/remote-settings.json", VerdictNone},
		} {
			wantVerdict(t, tc.cmd, decideTakes(tc.cmd, "/bin/bash", inst, env, b), tc.want)
		}
	}
}

// A pattern, or a name known in part, counts when it can be the file's name,
// and so does a hard link to the file.
func TestRemoteSettingsByOtherNames(t *testing.T) {
	for name, want := range map[string]bool{"remote-s*": true, "remote-*.json": true, "remote-x*": false, "remotes*": false} {
		if got := couldBeSettings(foldKey(name)); got != want {
			t.Errorf("couldBeSettings(%s) = %v", name, got)
		}
		if got := mayBeSettings(foldKey(name)); got != want {
			t.Errorf("mayBeSettings(%s) = %v", name, got)
		}
	}
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	env, inst := protectFixture(t)
	conf := filepath.Join(env.Home, ".claude")
	kept, linked := filepath.Join(inst, "work/kept.json"), filepath.Join(inst, "work/linked.json")
	writeFile(t, kept, "{}")
	writeFile(t, filepath.Join(conf, "remote-settings.json"), "{}")
	if err := os.Link(filepath.Join(conf, "remote-settings.json"), linked); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	wantVerdict(t, "a hard link to it", decideTakes("echo x > work/linked.json", "/bin/bash", inst, env, b), VerdictDeny)
	wantVerdict(t, "a file of its own", decideTakes("echo x > work/kept.json", "/bin/bash", inst, env, b), VerdictNone)
}
