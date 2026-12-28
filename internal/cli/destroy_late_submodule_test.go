package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A submodule can be checked out while a destroy of the whole workspace runs. The
// last two looks search for no repositories, so they have to see it where the
// submodule's folder was empty.
func TestDestroyWorkspace_ARepositoryInASubmodulesEmptyFolderKeepsTheInstance(t *testing.T) {
	for _, a := range []struct {
		name string
		// left is what has to be there still, in the submodule's folder.
		left string
		put  func(t *testing.T, clone string)
	}{
		{"nothing", "", nil},
		{"checked out, and a commit", "work.txt", func(t *testing.T, clone string) {
			passGit(t, clone, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
			commitScanWork(t, filepath.Join(clone, "sub"))
		}},
		{"checked out, and a new file", "new.txt", func(t *testing.T, clone string) {
			passGit(t, clone, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
			writeTestFile(t, filepath.Join(clone, "sub", "new.txt"), "new\n")
		}},
		{"git init, and a commit", "work.txt", func(t *testing.T, clone string) {
			passGit(t, filepath.Join(clone, "sub"), "init", "-q", "-b", "main")
			commitScanWork(t, filepath.Join(clone, "sub"))
		}},
	} {
		for _, when := range []string{"after the second look", "right before the instance goes"} {
			t.Run(a.name+"/"+when, func(t *testing.T) {
				lockTestHome(t)
				sub := filepath.Join(canonicalTempDir(t), "sub")
				resetCheckRepo(t, sub)
				root, clone := destroyScanInstance(t, func(src string) {
					passGit(t, src, "-c", "protocol.file.allow=always", "submodule", "add", "-q", "file://"+sub, "sub")
				})
				ran := false
				put := func() {
					if ran = true; a.put != nil {
						a.put(t, clone)
					}
				}
				if when == "after the second look" {
					prev := afterDestroyLook
					afterDestroyLook = func(string) { put() }
					t.Cleanup(func() { afterDestroyLook = prev })
				} else {
					prev := beforeInstanceGoes
					beforeInstanceGoes = func(string) { put() }
					t.Cleanup(func() { beforeInstanceGoes = prev })
				}

				err, stderr := runWorkspaceDestroy(t, root)
				if !ran {
					t.Fatalf("destroy --workspace = %v; it stopped before the look\n%s", err, stderr)
				}
				if a.put == nil {
					if _, statErr := os.Lstat(root); err != nil || !os.IsNotExist(statErr) {
						t.Fatalf("destroy --workspace = %v; want the workspace gone\n%s", err, stderr)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), "app/sub (new repository)") {
					t.Errorf("destroy --workspace = %v; want a refusal naming app/sub (new repository)\n%s", err, stderr)
				}
				if _, err := os.Lstat(filepath.Join(clone, "sub", a.left)); err != nil {
					t.Errorf("the work is gone: %v", err)
				}
			})
		}
	}
}
