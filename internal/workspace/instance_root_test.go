package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/enginebase"
)

// InstanceRoot takes an instance's root by any absolute path that reaches it,
// and gives each the lock niwa's commands take on the instance. The fixture's
// files can't be read, so it answers from stat calls alone.
func TestInstanceRoot_NamesAnInstanceByItsRoot(t *testing.T) {
	root := findInstanceFixture(t)
	inst := filepath.Join(root, "inst")
	links := canonicalTempDir(t)
	toRoot, toInstance := filepath.Join(links, "root"), filepath.Join(links, "instance")
	for link, target := range map[string]string{toRoot: root, toInstance: inst} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for what, path := range map[string]string{
		"its root":                   inst,
		"with a trailing slash":      inst + "/",
		"with a step back":           filepath.Join(inst, "group") + "/..",
		"through a symlinked root":   filepath.Join(toRoot, "inst"),
		"through a link to the root": toInstance,
	} {
		got, err := InstanceRoot(path)
		if err != nil || got != (FoundInstance{Instance: inst, WorkspaceRoot: root}) {
			t.Errorf("%s: InstanceRoot(%s) = %+v, %v; want %s under %s", what, path, got, err, inst, root)
		}
		if a, b := InstanceLockPath("/home", got.Instance), InstanceLockPath("/home", inst); a != b {
			t.Errorf("%s: the lock is %s, and the commands take %s", what, a, b)
		}
	}
}

func TestInstanceRoot_RefusesAnyOtherPath(t *testing.T) {
	root := findInstanceFixture(t)
	inst := filepath.Join(root, "inst")
	mustMkdir(t, filepath.Join(root, "plain"))
	t.Chdir(root)
	stats := statOnly(t)
	for what, path := range map[string]string{
		"no path":                        "",
		"a relative path to an instance": "inst",
		"the working directory":          ".",
	} {
		refusedAsNoRoot(t, what, path)
	}
	if *stats != 0 {
		t.Errorf("a path that isn't absolute cost %d stat calls, want none", *stats)
	}
	for what, path := range map[string]string{
		"a directory inside an instance": filepath.Join(inst, "group"),
		"a repository in an instance":    filepath.Join(inst, "group", "repo"),
		"a worktree of an instance":      filepath.Join(inst, StateDir, worktreesDirName, "repo-1234"),
		"a workspace's root":             root,
		"a directory with no instance":   filepath.Join(root, "plain"),
		"a path where nothing is":        filepath.Join(root, "gone"),
		"a file":                         filepath.Join(root, StateDir, WorkspaceConfigFile),
		"the file system's root":         "/",
	} {
		refusedAsNoRoot(t, what, path)
	}
}

func refusedAsNoRoot(t *testing.T, what, path string) {
	t.Helper()
	got, err := InstanceRoot(path)
	if err == nil || got != (FoundInstance{}) || enginebase.Reason(err) != "not-instance-root" {
		t.Errorf("%s: InstanceRoot(%q) = %+v, %v; want a refusal with the reason not-instance-root", what, path, got, err)
	}
}
