package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAReplacementRefNeverLosesWork runs destroy and cleanup on an instance
// whose clone has an unpushed commit and a replacement ref that makes the
// commit look like it's on the remote's main. Git follows such a ref in every
// command that reads history unless it's told not to, and the scan asks
// inside the clone. The scan counts the commit and the instance stays each
// time.
func TestAReplacementRefNeverLosesWork(t *testing.T) {
	for _, forged := range []struct {
		name string
		// make returns the object to replace and what stands in for it.
		// base is main as the clone was made from it, work the unpushed
		// commit on top of it and tip main's newest commit on the remote.
		make func(commit func(tree, parent string) string, base, work, tip string) (old, stand string)
	}{
		{"main descends from the work", func(commit func(tree, parent string) string, base, work, tip string) (string, string) {
			return tip, commit(base, work)
		}},
		{"main has the work's content", func(commit func(tree, parent string) string, base, work, tip string) (string, string) {
			return tip, commit(work, base)
		}},
		{"the work changes nothing", func(commit func(tree, parent string) string, base, work, tip string) (string, string) {
			return work, commit(base, base)
		}},
	} {
		for _, command := range []string{"destroy", "cleanup"} {
			// A clone that lacks main's newest commit gets it during the
			// scan, from a scratch store, and its ref applies there too.
			for _, fetched := range []bool{true, false} {
				name := command + "/" + forged.name + "/" + map[bool]string{true: "main fetched", false: "main behind"}[fetched]
				t.Run(name, func(t *testing.T) {
					setup := func(clone string) {
						url := strings.TrimSpace(passGitOut(t, clone, "config", "--get", "remote.origin.url"))
						id := func(dir, spec string) string {
							return strings.TrimSpace(passGitOut(t, dir, "rev-parse", spec))
						}
						put := func(dir, file, msg string) string {
							writeTestFile(t, filepath.Join(dir, file), file+"\n")
							passGit(t, dir, "add", file)
							passGit(t, dir, "commit", "-q", "-m", msg)
							return id(dir, "HEAD")
						}
						base := id(clone, "HEAD")
						passGit(t, clone, "checkout", "-q", "-b", "feature")
						work := put(clone, "feature.txt", "unpushed work")
						tmp := canonicalTempDir(t)
						other := filepath.Join(tmp, "other")
						passGit(t, tmp, "clone", "-q", url, other)
						tip := put(other, "last.txt", "main moves on")
						passGit(t, other, "push", "-q", "origin", "main")
						if fetched {
							passGit(t, clone, "fetch", "-q", "origin")
						}
						old, stand := forged.make(func(tree, parent string) string {
							return strings.TrimSpace(passGitOut(t, clone, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit-tree", tree+"^{tree}", "-p", parent, "-m", "forged"))
						}, base, work, tip)
						passGit(t, clone, "update-ref", "refs/replace/"+old, stand)
						if fetched {
							const read = "--format=%T %P"
							if got, want := passGitOut(t, clone, "log", "-1", read, old), passGitOut(t, clone, "log", "-1", read, stand); got != want {
								t.Fatalf("git reads %q, want the stand-in's %q, or this shows nothing", got, want)
							}
						}
					}

					var inst, said string
					var err error
					if command == "destroy" {
						lockTestHome(t)
						root, clone := destroyScanInstance(t, nil)
						setup(clone)
						inst = filepath.Join(root, "alpha")
						stderr := quietDestroyCmd()
						err = runDestroy(destroyCmd, []string{"alpha"})
						said = stderr.String()
					} else {
						f := newCleanupFixture(t)
						f.seed(t, tgtAlpha)
						setup(cleanupCloneInto(t, f.inst))
						inst = f.inst
						var out, errOut string
						out, errOut, err = f.run(t, tgtAlpha.sessionID)
						said = out + errOut
					}
					if err != nil {
						said += err.Error()
					}
					if _, err := os.Lstat(inst); errors.Is(err, fs.ErrNotExist) {
						t.Fatalf("the instance is gone, with its unpushed commit:\n%s", said)
					}
					// The removal rule judges in a store of its own, which
					// never has the clone's refs, so it keeps the instance
					// either way. Only the scan's own count shows that its
					// calls inside the clone ignore the ref.
					if !strings.Contains(said, "app: branch feature: 1 commit not on origin/main") {
						t.Errorf("the scan didn't count the unpushed commit:\n%s", said)
					}
				})
			}
		}
	}
}
