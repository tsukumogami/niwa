package cli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// gapSetup puts a pushed branch in clone, squash-merges it (or not) into the
// remote's main between other commits, deletes the remote's branch, and makes
// the workspace's mirror of the remote, which lacks the object spec names and
// which the clone borrows from. A broken server still lists its refs but
// can't pack main.
func gapSetup(t *testing.T, root, clone, spec string, merged, serverBroken bool) {
	t.Helper()
	url := strings.TrimSpace(passGitOut(t, clone, "config", "--get", "remote.origin.url"))
	remote := strings.TrimPrefix(url, "file://")
	tmp := canonicalTempDir(t)
	other := filepath.Join(tmp, "other")
	passGit(t, tmp, "clone", "-q", url, other)
	put := func(dir, name, body, msg string) {
		writeTestFile(t, filepath.Join(dir, name), body)
		passGit(t, dir, "add", name)
		passGit(t, dir, "commit", "-q", "-m", msg)
	}
	passGit(t, clone, "checkout", "-q", "-b", "feature")
	put(clone, "feature.txt", "one\n", "feature a")
	put(clone, "feature.txt", "one\ntwo\n", "feature b")
	passGit(t, clone, "push", "-q", "origin", "feature")
	put(other, "notes.txt", "old\n", "older main work")
	put(other, "notes.txt", "new\n", "newer main work")
	passGit(t, other, "fetch", "-q", "origin")
	if merged {
		passGit(t, other, "merge", "-q", "--squash", "origin/feature")
		passGit(t, other, "commit", "-q", "-m", "feature (#1)")
	} else {
		put(other, "feature.txt", "something else\n", "unrelated feature file")
	}
	put(other, "last.txt", "last\n", "main moves on")
	passGit(t, other, "push", "-q", "origin", "main", ":feature")

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	stable := mirror.StablePath(home, root, "app")
	const store = ".store/app-20260101T000000Z-0123abcd"
	if err := os.MkdirAll(filepath.Join(filepath.Dir(stable), ".store"), 0o700); err != nil {
		t.Fatal(err)
	}
	passGit(t, tmp, "clone", "-q", "--mirror", url, filepath.Join(filepath.Dir(stable), store))
	if err := os.Symlink(store, stable); err != nil {
		t.Fatal(err)
	}
	if spec != "" {
		dropGapObject(t, stable, spec)
	}
	if serverBroken {
		dropGapObject(t, remote, "main:last.txt")
	}
	alt := filepath.Join(clone, ".git", "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, alt, filepath.Join(stable, "objects")+"\n")
}

// dropGapObject unpacks repo's packs and deletes the object spec names.
func dropGapObject(t *testing.T, repo, spec string) {
	t.Helper()
	id := strings.TrimSpace(passGitOut(t, repo, "rev-parse", spec))
	packs, err := filepath.Glob(filepath.Join(repo, "objects", "pack", "*.pack"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packs {
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, ext := range []string{".pack", ".idx", ".rev"} {
			_ = os.Remove(strings.TrimSuffix(p, ".pack") + ext)
		}
		cmd := exec.Command("git", "unpack-objects", "-q")
		cmd.Dir, cmd.Stdin = repo, bytes.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("unpack-objects: %v %s", err, out)
		}
	}
	if err := os.Remove(filepath.Join(repo, "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
}

// TestAMirrorWithAGapNeverLosesWork runs destroy and cleanup on an instance
// whose clone borrows from the workspace's mirror, with an object missing
// from the mirror and with a remote that can't send it again. Work that isn't
// on the remote's main keeps the instance in every case. Merged work lets it
// go only when the check saw main's whole history.
func TestAMirrorWithAGapNeverLosesWork(t *testing.T) {
	for _, gap := range []struct {
		name, spec string
		// goes and goesBroken say whether an instance whose work is merged
		// goes, with a remote that can send main and with one that can't.
		goes, goesBroken bool
		// why says what decides. says and saysBroken are in the message of a
		// merged instance that stays, by the same two remotes.
		why, says, saysBroken string
	}{
		{
			name: "none", goes: true, goesBroken: true,
			why: "the remote names main's newest commit and the mirror holds all of its history, so nothing has to be sent",
		},
		{
			name: "an old file of main", spec: "main~3:notes.txt", goes: true,
			why:        "the walk finds the gap and main is fetched whole; only a remote that can't send it leaves the question open",
			saysBroken: "fetching its default branch",
		},
		{
			name: "the merged file", spec: "main~1:feature.txt", goes: true,
			why:        "the file the comparison by content needs is missing, so main is fetched whole or the question stays open",
			saysBroken: "fetching its default branch",
		},
		{
			name: "a commit in the history", spec: "main~3",
			why:  "the clone borrows that commit, so its own history can't be read either, whatever the remote sends",
			says: "not on origin/main", saysBroken: "fetching its history",
		},
		{
			name: "the newest tree", spec: "main^{tree}",
			why:  "the clone borrows that tree, so its own comparison with main can't be made, whatever the remote sends",
			says: "not on origin/main", saysBroken: "fetching its history",
		},
	} {
		for _, command := range []string{"destroy", "cleanup"} {
			for _, merged := range []bool{true, false} {
				for _, broken := range []bool{false, true} {
					name := command + "/" + map[bool]string{true: "merged", false: "unmerged"}[merged] + "/" +
						map[bool]string{true: "remote can't send", false: "remote fine"}[broken] + "/" + gap.name
					want, says, why := false, "branch feature", "the work is nowhere on the remote"
					if merged {
						want, says, why = gap.goes, gap.says, gap.why
						if broken {
							want, says = gap.goesBroken, gap.saysBroken
						}
					}
					t.Run(name, func(t *testing.T) {
						gone, said := runWithGap(t, command, gap.spec, merged, broken)
						if gone != want {
							t.Fatalf("instance gone = %v, want %v: %s\n%s", gone, want, why, said)
						}
						if !gone && !strings.Contains(said, says) {
							t.Errorf("the message doesn't say %q:\n%s", says, said)
						}
					})
				}
			}
		}
	}
}

// runWithGap runs command, destroy or cleanup, on an instance gapSetup
// prepared, and returns whether the instance is gone and what was said.
func runWithGap(t *testing.T, command, spec string, merged, broken bool) (gone bool, said string) {
	t.Helper()
	var inst string
	var err error
	if command == "destroy" {
		lockTestHome(t)
		root, clone := destroyScanInstance(t, nil)
		gapSetup(t, root, clone, spec, merged, broken)
		inst = filepath.Join(root, "alpha")
		stderr := quietDestroyCmd()
		err = runDestroy(destroyCmd, []string{"alpha"})
		said = stderr.String()
	} else {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		clone := cleanupCloneInto(t, f.inst)
		gapSetup(t, f.root, clone, spec, merged, broken)
		inst = f.inst
		var out, errOut string
		out, errOut, err = f.run(t, tgtAlpha.sessionID)
		said = out + errOut
	}
	if err != nil {
		said += err.Error()
	}
	_, err = os.Lstat(inst)
	return errors.Is(err, fs.ErrNotExist), said
}
