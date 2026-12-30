package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// settingsFolderFixture is a workspace, an instance and a home below a folder
// of the given name. The settings files are the instance's own, one of the
// workspace root's that is a link, and one in the home with a second name.
func settingsFolderFixture(t *testing.T, folder string) (env PathEnv, linkedTo, second string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base = filepath.Join(base, folder)
	root := filepath.Join(base, "ws")
	inst := filepath.Join(root, "inst")
	home := filepath.Join(base, "home")
	writeFile(t, filepath.Join(root, ".niwa", "workspace.toml"), "[workspace]\n")
	writeFile(t, filepath.Join(inst, ".niwa", "authority.json"), "{}\n")
	writeFile(t, filepath.Join(inst, ".claude", "settings.json"), "{}\n")
	writeFile(t, filepath.Join(inst, "work", "plain.json"), "{}\n")

	linkedTo = filepath.Join(inst, "work", "shared.json")
	writeFile(t, linkedTo, "{}\n")
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkedTo, filepath.Join(root, ".claude", "settings.local.json")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}

	second = filepath.Join(inst, "work", "second.json")
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), "{}\n")
	if err := os.Link(filepath.Join(home, ".claude", "settings.json"), second); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	return PathEnv{WorkspaceRoot: root, Instance: inst, Home: home, Cwd: inst}, linkedTo, second
}

// Settings files are found whatever the folders above them are called: a link
// protects the place it leads to, and a second name counts as the file.
func TestSettingsFoundInFolderNamed(t *testing.T) {
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, folder := range []string{"plain", "a[b", "a[b]c", "a]b", "a[!b]c", "a*c", "a?c", "a{b,c}"} {
		t.Run(folder, func(t *testing.T) {
			env, linkedTo, second := settingsFolderFixture(t, folder)
			for _, tc := range []struct {
				label, path string
				want        bool
			}{
				{"a settings file", filepath.Join(env.Instance, ".claude", "settings.json"), true},
				{"where a linked one leads", linkedTo, true},
				{"its second name", second, true},
				{"another file", filepath.Join(env.Instance, "work", "plain.json"), false},
				{"a new file", filepath.Join(env.Instance, "work", "new.json"), false},
			} {
				if got := ProtectedWrite(tc.path, env); got != tc.want {
					t.Errorf("%s: ProtectedWrite = %v, want %v", tc.label, got, tc.want)
				}
			}
			for cmd, want := range map[string]string{
				"echo x > work/shared.json": VerdictDeny,
				"echo x > work/second.json": VerdictDeny,
				"echo x > work/plain.json":  VerdictNone,
				"echo x > work/new.json":    VerdictNone,
			} {
				wantVerdict(t, cmd, decideTakes(cmd, "/bin/bash", env.Instance, env, b), want)
			}
		})
	}
}

// The links followed are those of every name the gate takes for a settings
// file.
func TestSettingsLinkFollowedByName(t *testing.T) {
	for name, want := range map[string]bool{
		"settings.json": true, "settings.dev.json": true, "remote-settings.json": true, "Settings.json": true,
		"notes.json": false, "settings.txt": false,
	} {
		env, _ := protectFixture(t)
		to := filepath.Join(env.Instance, "repo", "target.txt")
		writeFile(t, to, "x")
		link := filepath.Join(env.WorkspaceRoot, ".claude", name)
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, link); err != nil {
			t.Skipf("symbolic links unavailable: %v", err)
		}
		if got := ProtectedWrite(to, env); got != want {
			t.Errorf("%s: ProtectedWrite of the file it leads to = %v, want %v", name, got, want)
		}
	}
}

// Without a .claude folder, or with a file of that name, there are no settings
// files to find.
func TestSettingsNoFolder(t *testing.T) {
	for _, asFile := range []bool{false, true} {
		env, inst := protectFixture(t)
		if asFile {
			writeFile(t, filepath.Join(env.WorkspaceRoot, ".claude"), "x")
			writeFile(t, filepath.Join(env.Home, ".claude"), "x")
		}
		one, two := filepath.Join(inst, "repo", "one.txt"), filepath.Join(inst, "repo", "two.txt")
		writeFile(t, one, "x")
		if err := os.Link(one, two); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		for _, p := range []string{one, two, filepath.Join(inst, "repo", "settings.json")} {
			if ProtectedWrite(p, env) {
				t.Errorf(".claude as a file %v: %s counts as protected", asFile, filepath.Base(p))
			}
		}
	}
}

// Where a .claude folder can't be listed, a file with a second name may be one
// of its settings files, and a file with a settings file's name may be where a
// link in it leads. Everything else is judged as it is with the folder open.
func TestSettingsFolderUnlisted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists every folder")
	}
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, mode := range []os.FileMode{0, 0o311} {
		for _, at := range []string{"instance", "workspace root", "home"} {
			t.Run(at+" "+mode.String(), func(t *testing.T) {
				env, inst := protectFixture(t)
				dir := filepath.Join(map[string]string{"instance": inst, "workspace root": env.WorkspaceRoot, "home": env.Home}[at], ".claude")
				writeFile(t, filepath.Join(dir, "settings.json"), "{}")
				one := filepath.Join(inst, "repo", "one.txt")
				writeFile(t, one, "x")
				writeFile(t, filepath.Join(inst, "repo", ".vscode", "settings.json"), "{}")
				if err := os.Link(one, filepath.Join(inst, "repo", "two.txt")); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
				lines := []struct {
					cmd    string
					unread bool // refused while the folder can't be listed
				}{
					{"echo x > repo/two.txt", true},
					{"echo x > repo/.vscode/settings.json", at != "home"},
					{"echo x > repo/settings.dev.json", at != "home"},
					{"echo x > repo/main.go", false},
					{"echo x > repo/new.txt", false},
					{"rm repo/two.txt", false},
					{"mkdir -p repo/build", false},
				}
				for _, tc := range lines {
					wantVerdict(t, "listed: "+tc.cmd, decideTakes(tc.cmd, "/bin/bash", inst, env, b), VerdictNone)
				}
				if err := os.Chmod(dir, mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(dir, 0o755) })
				for _, tc := range lines {
					want, says := VerdictNone, []string(nil)
					if tc.unread {
						want, says = VerdictDeny, []string{"has the name of a settings file, and niwa can't list a .claude folder"}
						if tc.cmd == lines[0].cmd {
							says = []string{"has another name (a hard link), and niwa can't tell"}
						}
					}
					wantVerdict(t, "unlisted: "+tc.cmd, decideTakes(tc.cmd, "/bin/bash", inst, env, b), want, says...)
				}
				// What is known to be protected keeps its own reason.
				wantVerdict(t, "the record", decideTakes("echo x > .niwa/authority.json", "/bin/bash", inst, env, b), VerdictDeny, "is a file or folder the gate protects")
				wantVerdict(t, "a settings file", decideTakes("echo x > .claude/settings.json", "/bin/bash", inst, env, b), VerdictDeny, "is a file or folder the gate protects")
			})
		}
	}
}

// In a folder that can be entered but not listed, the usual settings files are
// still looked up by name, so a link of theirs is followed.
func TestSettingsFolderEnteredByName(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists every folder")
	}
	for _, name := range []string{"settings.json", "settings.local.json", "remote-settings.json"} {
		env, inst := protectFixture(t)
		to := filepath.Join(inst, "repo", "target.txt")
		writeFile(t, to, "x")
		dir := filepath.Join(env.WorkspaceRoot, ".claude")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, filepath.Join(dir, name)); err != nil {
			t.Skipf("symbolic links unavailable: %v", err)
		}
		if err := os.Chmod(dir, 0o311); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o755) })
		if !ProtectedWrite(to, env) {
			t.Errorf("%s: the file it leads to isn't protected", name)
		}
	}
}
