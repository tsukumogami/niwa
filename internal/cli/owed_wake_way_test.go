package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// What a refusal for an owed wake says a person can do has to work. These tests
// do what the text says and look at what is gone.

var (
	wayInside = regexp.MustCompile(`niwa destroy --force \(with no name, inside the folder ([^)]+)\)`)
	wayByName = regexp.MustCompile(`niwa destroy --force ([A-Za-z0-9][\w.+-]*)`)
)

// destroyInside runs niwa destroy with no name inside dir.
func destroyInside(t *testing.T, dir string, force bool) (error, string) {
	t.Helper()
	back, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(back) }()
	setDestroyFlags(t, force, false, "")
	stderr := quietDestroyCmd()
	err = runDestroy(destroyCmd, nil)
	return err, stderr.String()
}

// destroyWhole runs niwa destroy --workspace.
func destroyWhole(t *testing.T, root string, force bool) (error, string) {
	t.Helper()
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
	setDestroyFlags(t, force, true, "testws")
	stderr := quietDestroyCmd()
	err := runDestroy(destroyCmd, nil)
	return err, stderr.String()
}

// follow runs each command out names, the way out names it, and gives the
// folders it was told to run one in.
func follow(t *testing.T, root, out string) (inside []string) {
	t.Helper()
	ran := map[string]bool{}
	for _, m := range wayInside.FindAllStringSubmatch(out, -1) {
		if dir := filepath.Join(root, m[1]); !ran[dir] {
			ran[dir], inside = true, append(inside, m[1])
			if err, stderr := destroyInside(t, dir, true); err != nil {
				t.Fatalf("destroy --force inside %s, as the refusal says: %v\n%s", m[1], err, stderr)
			}
		}
	}
	for _, m := range wayByName.FindAllStringSubmatch(out, -1) {
		if !ran[m[1]] {
			ran[m[1]] = true
			setDestroyFlags(t, true, false, "")
			stderr := quietDestroyCmd()
			if err := runDestroy(destroyCmd, []string{m[1]}); err != nil {
				t.Fatalf("destroy --force %s, as the refusal says: %v\n%s", m[1], err, stderr)
			}
		}
	}
	if len(ran) == 0 {
		t.Fatalf("the refusal names no command:\n%s", out)
	}
	return inside
}

// assertWakeKept checks that a command refused, and gives all it said.
func assertWakeKept(t *testing.T, err error, stderr string, want ...string) string {
	t.Helper()
	if err == nil {
		t.Fatalf("nothing refused:\n%s", stderr)
	}
	out := stderr + "\n" + err.Error()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("the refusal doesn't say %q:\n%s", w, out)
		}
	}
	return out
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// A copy of an instance holds the original's name in its state, and niwa destroy
// takes the first instance that holds a name. So the refusal for either names no
// command with the name in it.
func TestOwedWake_TheWayOutBesideACopy(t *testing.T) {
	root, held := owedPair(t)
	twin := filepath.Join(root, "a-copy")
	if err := os.CopyFS(twin, os.DirFS(held)); err != nil {
		t.Fatal(err)
	}
	unpushed := filepath.Join(twin, "app", "unpushed.txt")
	writeTestFile(t, unpushed, "work")
	oweWake(t, held, ownerSID)

	err, stderr := destroyInside(t, held, false)
	out := assertWakeKept(t, err, stderr, owedText, "inside the folder held")
	if inside := follow(t, root, out); len(inside) != 1 {
		t.Errorf("ran niwa destroy --force inside %q, want held alone", inside)
	}
	assertDirGone(t, held)
	if _, err := os.Stat(unpushed); err != nil {
		t.Errorf("the copy's unpushed work is gone: %v", err)
	}
}

// --workspace names both of them, each by its folder.
func TestDestroyWorkspace_AnOwedWakeBesideACopy(t *testing.T) {
	root, held := owedPair(t)
	twin := filepath.Join(root, "a-copy")
	if err := os.CopyFS(twin, os.DirFS(held)); err != nil {
		t.Fatal(err)
	}
	oweWake(t, held, ownerSID)

	err, stderr := destroyWhole(t, root, true)
	out := assertWakeKept(t, err, stderr, owedText, "inside the folder held", "inside the folder a-copy")
	if strings.Contains(out, "niwa destroy --force held") {
		t.Errorf("the refusal gives a name two instances hold:\n%s", out)
	}
	follow(t, root, out)
	assertDirGone(t, held)
	assertDirGone(t, twin)
	assertInstancesExist(t, root, "free")
}

// A renamed instance still holds its old name, which is no folder any more.
func TestOwedWake_TheWayOutOfARenamedInstance(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	moved := filepath.Join(root, "moved")
	rename(t, held, moved)

	err, stderr := destroyInside(t, moved, false)
	out := assertWakeKept(t, err, stderr, owedText, "rename the folder moved back to held", "then resume the session", "inside the folder moved")
	if strings.Contains(out, "niwa destroy --force held") {
		t.Errorf("the refusal gives the old name in a command:\n%s", out)
	}
	follow(t, root, out)
	assertDirGone(t, moved)
}

// No command of niwa's removes an instance whose state can't be read, and none
// resumes a session in it.
func TestOwedWake_TheWayOutOfAnUnreadableState(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, root, held string) (error, string){
		"destroy": func(t *testing.T, _, held string) (error, string) { return destroyInside(t, held, false) },
		"reset --force": func(t *testing.T, _, held string) (error, string) {
			prev := resetForce
			t.Cleanup(func() { resetForce = prev })
			resetForce = true
			chdirTo(t, held)
			stderr := new(bytes.Buffer)
			cmd := &cobra.Command{}
			cmd.SetOut(io.Discard)
			cmd.SetErr(stderr)
			cmd.SetContext(t.Context())
			err := runReset(cmd, nil)
			return err, stderr.String()
		},
		"destroy --workspace":         func(t *testing.T, root, _ string) (error, string) { return destroyWhole(t, root, false) },
		"destroy --workspace --force": func(t *testing.T, root, _ string) (error, string) { return destroyWhole(t, root, true) },
	} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			writeTestFile(t, filepath.Join(held, workspace.StateDir, workspace.StateFile), "{")

			err, stderr := run(t, root, held)
			out := assertWakeKept(t, err, stderr, "by hand")
			for _, not := range []string{"destroy --force", "resume the session"} {
				if strings.Contains(out, not) {
					t.Errorf("the refusal says %q:\n%s", not, out)
				}
			}
			if _, err := os.Stat(filepath.Join(held, "app", "README")); err != nil {
				t.Errorf("part of the instance is gone: %v", err)
			}
		})
	}
}

// A renamed instance whose state can't be read either isn't matched to its old
// path, but no command removes it.
func TestDestroyWorkspace_KeepsARenamedInstanceWithAnUnreadableState(t *testing.T) {
	for name, force := range map[string]bool{"unforced": false, "forced": true} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			moved := filepath.Join(root, "moved")
			rename(t, held, moved)
			writeTestFile(t, filepath.Join(moved, workspace.StateDir, workspace.StateFile), "{")

			err, stderr := destroyWhole(t, root, force)
			assertWakeKept(t, err, stderr)
			if _, err := os.Stat(filepath.Join(moved, "app", "README")); err != nil {
				t.Errorf("part of the renamed instance is gone: %v", err)
			}
		})
	}
}

// A renamed instance without any state can't be told from a person's own folder.
// While a wake names a folder that is gone, it may be that one.
func TestDestroyWorkspace_KeepsADirectoryThatMayBeAMissingInstance(t *testing.T) {
	for name, force := range map[string]bool{"unforced": false, "forced": true} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			moved := filepath.Join(root, "moved")
			rename(t, held, moved)
			if err := os.Remove(filepath.Join(moved, workspace.StateDir, workspace.StateFile)); err != nil {
				t.Fatal(err)
			}
			// Its clone's work is all pushed, so nothing else keeps it.
			err, stderr := destroyWhole(t, root, force)
			out := assertWakeKept(t, err, stderr, "directory moved: ", ownerSID, "which is gone: ", "/held;", unlistedNextStep)
			for _, not := range []string{"--force", "resume the session"} {
				if strings.Contains(out, not) {
					t.Errorf("the refusal says %q:\n%s", not, out)
				}
			}
			if _, err := os.Stat(filepath.Join(moved, "app", "README")); err != nil {
				t.Errorf("part of the directory is gone: %v", err)
			}

			if err := os.RemoveAll(moved); err != nil {
				t.Fatal(err)
			}
			if err, stderr = destroyWhole(t, root, force); err != nil {
				t.Fatalf("destroy --workspace once the directory was removed by hand: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}

// A directory niwa doesn't list goes by hand too, and then the root goes.
func TestDestroyWorkspace_TheWayOutOfAnUnlistedDirectory(t *testing.T) {
	root, _ := owedPair(t)
	loose := filepath.Join(root, "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	oweWake(t, loose, strayWakeSID)

	err, stderr := destroyWhole(t, root, true)
	assertWakeKept(t, err, stderr, "directory loose: ", owedText, unlistedNextStep)
	if err := os.RemoveAll(loose); err != nil {
		t.Fatal(err)
	}
	if err, stderr = destroyWhole(t, root, true); err != nil {
		t.Fatalf("destroy --workspace once the directory was removed by hand: %v\n%s", err, stderr)
	}
	assertDirGone(t, root)
}
