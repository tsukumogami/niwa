package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What a refusal for an owed wake says a person can do has to work. These tests
// do what the text says and look at what is gone.

var (
	wayInside = regexp.MustCompile(`niwa destroy --force \(with no name, inside the folder ([^)]+)\)`)
	wayByName = regexp.MustCompile(`niwa destroy --force ([A-Za-z0-9][\w.+-]*)`)
)

const (
	// movesOut is the way past for a folder no command removes. It deletes nothing.
	movesOut = "out of the workspace root, which deletes nothing but gives up waking or resuming a session there; until the next niwa command, moving back to the old path undoes that"
	// deletesUnpushed goes with each command that removes an instance despite an owed
	// wake.
	deletesUnpushed = ", which deletes unpushed work in it too, so push or copy that out first"
	sameAgain       = "run the same command again"
	// unshareFirst is what each advice to move a directory out says of its clones,
	// whose history can go with the workspace, and of those that read theirs from it.
	unshareFirst = "a git clone there may borrow its history from this workspace, or one elsewhere from it, and niwa's guide reference-clones.md says how to find such clones and make them independent first"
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
			want := []string{"repair that and run the same command again, or a person can move held " + movesOut, unshareFirst}
			nots := []string{"destroy --force", "resume the session", "by hand"}
			if name == "destroy" {
				// Refused before the wakes are asked about, for the state alone.
				want, nots = []string{"by hand"}, nots[:2]
			}
			out := assertWakeKept(t, err, stderr, want...)
			for _, not := range nots {
				if strings.Contains(out, not) {
					t.Errorf("the refusal says %q:\n%s", not, out)
				}
			}
			if _, err := os.Stat(filepath.Join(held, "app", "README")); err != nil {
				t.Errorf("part of the instance is gone: %v", err)
			}
			if name != "destroy" {
				followMove(t, root, held, name == "destroy --workspace --force")
			}
		})
	}
}

// followMove moves the folder at dir out of the workspace, as a refusal says, and
// destroys the workspace, which goes then. Until that ran, moving the folder back
// undoes it: the workspace is kept again.
func followMove(t *testing.T, root, dir string, force bool) {
	t.Helper()
	chdirTo(t, root)
	moved := moveAway(t, dir)
	rename(t, moved, dir)
	err, stderr := destroyWhole(t, root, force)
	assertWakeKept(t, err, stderr, "a person can move "+filepath.Base(dir)+" "+movesOut, unshareFirst)
	rename(t, dir, moved)
	if err, stderr = destroyWhole(t, root, force); err != nil {
		t.Fatalf("destroy --workspace once %s was moved out: %v\n%s", filepath.Base(dir), err, stderr)
	}
	assertDirGone(t, root)
	if _, err := os.Stat(moved); err != nil {
		t.Errorf("the folder moved out is gone: %v", err)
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
			out := assertWakeKept(t, err, stderr, "directory moved: ", ownerSID, "which is gone: ", "/held;", "directory moved", movesOut, sameAgain, unshareFirst)
			for _, not := range []string{"--force", "resume the session", "by hand"} {
				if strings.Contains(out, not) {
					t.Errorf("the refusal says %q:\n%s", not, out)
				}
			}
			if _, err := os.Stat(filepath.Join(moved, "app", "README")); err != nil {
				t.Errorf("part of the directory is gone: %v", err)
			}

			followMove(t, root, moved, force)
		})
	}
}

// While the state file can't be read, repairing it can tell more than taking the
// directory away, which could be the instance the wake is for.
func TestDestroyWorkspace_ADirectoryThatMayBeAMissingInstanceAndAnUnreadableStateFile(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	state := filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json")
	whole, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(root, "moved")
	rename(t, held, moved)
	if err := os.Remove(filepath.Join(moved, workspace.StateDir, workspace.StateFile)); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, state, "{")
	err, stderr := destroyWhole(t, root, false)
	out := assertWakeKept(t, err, stderr, "directory moved: ", ownerSID, "the watcher's state file can't be read", "repair or make readable", sameAgain)
	for _, not := range []string{"--force", "by hand"} {
		if strings.Contains(out, not) {
			t.Errorf("the refusal says %q:\n%s", not, out)
		}
	}

	writeTestFile(t, state, string(whole))
	err, stderr = destroyWhole(t, root, false)
	assertWakeKept(t, err, stderr, "directory moved: ", ownerSID, "which is gone")
	if _, err := os.Stat(filepath.Join(moved, "app", "README")); err != nil {
		t.Errorf("part of the directory is gone: %v", err)
	}
}

// moveAway moves the folder at dir out of the workspace, as a refusal says.
func moveAway(t *testing.T, dir string) string {
	t.Helper()
	to := filepath.Join(t.TempDir(), filepath.Base(dir))
	rename(t, dir, to)
	return to
}

const movedOut = " " + movesOut + "; " + unshareFirst + "; and then run the same command again"

// When the watcher's state file can't be repaired and the instance is gone, a
// folder niwa doesn't list may be that instance as far as niwa can tell. The refusal
// still names a way on, and nothing is deleted on it.
func TestDestroyWorkspace_TheWayOnWhenNothingCanBeRepaired(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), held, ownerSID),
		`{"type":"assistant","uuid":"call-1","cwd":"`+held+`"}`+"\n")
	writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json"), "{")
	notes := filepath.Join(root, "notes")
	if err := os.MkdirAll(filepath.Join(notes, "todo"), 0o700); err != nil {
		t.Fatal(err)
	}

	err, stderr := destroyWhole(t, root, false)
	assertWakeKept(t, err, stderr, "the watcher's state file can't be read", "niwa destroy inside the folder held says what else there is to do")
	err, stderr = destroyInside(t, held, false)
	follow(t, root, assertWakeKept(t, err, stderr, "if that can't be done, "))
	assertDirGone(t, held)

	err, stderr = destroyWhole(t, root, false)
	out := assertWakeKept(t, err, stderr, "directory notes: ", "repair or make readable",
		"where that can't be done, a person can move notes"+movedOut)
	for _, not := range []string{"--force", "by hand", "inside the folder"} {
		if strings.Contains(out, not) {
			t.Errorf("the refusal says %q:\n%s", not, out)
		}
	}
	moved := moveAway(t, notes)
	if err, stderr = destroyWhole(t, root, false); err != nil {
		t.Fatalf("destroy --workspace once the folder was moved out: %v\n%s", err, stderr)
	}
	assertDirGone(t, root)
	if _, err := os.Stat(filepath.Join(moved, "todo")); err != nil {
		t.Errorf("part of the folder is gone: %v", err)
	}
}

// An instance whose own state can't be read isn't found by any niwa destroy, so a
// refusal that asks for a repair names that state too, and what to do without it.
func TestOwedWake_TheWayOnFromTwoUnreadableStates(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, root, held string) (error, string){
		"destroy --workspace": func(t *testing.T, root, _ string) (error, string) { return destroyWhole(t, root, false) },
		"reset --force": func(t *testing.T, _, held string) (error, string) {
			resetForce = true
			t.Cleanup(func() { resetForce = false })
			chdirTo(t, held)
			stderr := new(bytes.Buffer)
			cmd := &cobra.Command{}
			cmd.SetOut(io.Discard)
			cmd.SetErr(stderr)
			cmd.SetContext(t.Context())
			err := runReset(cmd, nil)
			return err, stderr.String()
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json"), "{")
			writeTestFile(t, filepath.Join(held, workspace.StateDir, workspace.StateFile), "{")

			err, stderr := run(t, root, held)
			out := assertWakeKept(t, err, stderr, "the watcher's state file can't be read", "repair or make readable",
				"and the instance state of held, which niwa can't read or won't follow a link to, and then run the same command again", "a person can move held "+movesOut, unshareFirst)
			for _, not := range []string{"--force", "by hand", "inside the folder"} {
				if strings.Contains(out, not) {
					t.Errorf("the refusal says %q:\n%s", not, out)
				}
			}
			chdirTo(t, root)
			moved := moveAway(t, held)
			if err, stderr = destroyWhole(t, root, false); err != nil {
				t.Fatalf("destroy --workspace once the instance was moved out: %v\n%s", err, stderr)
			}
			if _, err := os.Stat(filepath.Join(moved, "app", "README")); err != nil {
				t.Errorf("part of the instance is gone: %v", err)
			}
		})
	}
}

// Once an instance is moved away, a folder niwa doesn't list may be the one the
// session worked in, as far as niwa can tell. So the refusal names it right away.
func TestDestroyWorkspace_MovingAnInstanceOutTakesOneRefusal(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), held, ownerSID),
		`{"type":"assistant","uuid":"call-1","cwd":"`+held+`"}`+"\n")
	writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json"), "{")
	writeTestFile(t, filepath.Join(held, workspace.StateDir, workspace.StateFile), "{")
	notes := filepath.Join(root, "notes")
	if err := os.MkdirAll(filepath.Join(notes, "todo"), 0o700); err != nil {
		t.Fatal(err)
	}

	err, stderr := destroyWhole(t, root, false)
	assertWakeKept(t, err, stderr, "a person can move held and notes"+movedOut,
		"; with held gone, niwa can't tell whether the session worked in notes")
	moveAway(t, held)
	moveAway(t, notes)
	if err, stderr = destroyWhole(t, root, false); err != nil {
		t.Fatalf("destroy --workspace once both were moved out: %v\n%s", err, stderr)
	}
	assertDirGone(t, root)
}

// The same after a forced destroy of the instance: the refusal that leads there says
// that the next run can ask for the folder niwa doesn't list.
func TestDestroyWorkspace_ForcingAnInstanceAwayAnnouncesTheUnlistedFolder(t *testing.T) {
	for name, state := range map[string]string{"readable state file": "", "unreadable state file": "{"} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), held, ownerSID),
				`{"type":"assistant","uuid":"call-1","cwd":"`+held+`"}`+"\n")
			if state != "" {
				writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json"), state)
			}
			if err := os.MkdirAll(filepath.Join(root, "notes", "todo"), 0o700); err != nil {
				t.Fatal(err)
			}
			err, stderr := destroyWhole(t, root, false)
			assertWakeKept(t, err, stderr, "; with held gone, niwa can't tell whether the session worked in notes, so the next run can ask about that too")

			if err, stderr = destroyInside(t, held, true); err != nil {
				t.Fatalf("destroy --force: %v\n%s", err, stderr)
			}
			err, stderr = destroyWhole(t, root, false)
			assertWakeKept(t, err, stderr, "directory notes: ")
			moveAway(t, filepath.Join(root, "notes"))
			if err, stderr = destroyWhole(t, root, false); err != nil {
				t.Fatalf("destroy --workspace once the folder was moved out: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}

// A listed instance whose own state can't be read may be the missing one as well, so
// the first refusal names it beside the folder niwa doesn't list.
func TestDestroyWorkspace_AnnouncesAnInstanceWithoutAReadableState(t *testing.T) {
	for name, tc := range map[string]struct {
		breaks []string
		want   []string
		away   []string
	}{
		"nothing else unreadable": {
			want: []string{"; with held gone, niwa can't tell whether the session worked in notes or free, so the next run can ask about that too"}},
		"unreadable state file": {breaks: []string{"file"},
			want: []string{"; with held gone, niwa can't tell whether the session worked in notes or free, so the next run can ask about that too"}},
		"unreadable instance state": {breaks: []string{"held"}, away: []string{"held", "notes", "free"},
			want: []string{"with held gone, niwa can't tell whether the session worked in notes or free"}},
		"both unreadable": {breaks: []string{"file", "held"}, away: []string{"held", "notes", "free"},
			want: []string{"and the instance state of held and free, which niwa can't read", "a person can move held and notes and free" + movedOut, "; with held gone, niwa can't tell whether the session worked in notes or free"}},
	} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), held, ownerSID),
				`{"type":"assistant","uuid":"call-1","cwd":"`+held+`"}`+"\n")
			writeTestFile(t, filepath.Join(root, "free", workspace.StateDir, workspace.StateFile), "{")
			for _, what := range tc.breaks {
				path := filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json")
				if what == "held" {
					path = filepath.Join(held, workspace.StateDir, workspace.StateFile)
				}
				writeTestFile(t, path, "{")
			}
			if err := os.MkdirAll(filepath.Join(root, "notes", "todo"), 0o700); err != nil {
				t.Fatal(err)
			}
			err, stderr := destroyWhole(t, root, false)
			assertWakeKept(t, err, stderr, tc.want...)
			if tc.away == nil {
				if err, stderr = destroyInside(t, held, true); err != nil {
					t.Fatalf("destroy --force: %v\n%s", err, stderr)
				}
				tc.away = []string{"notes", "free"}
			}
			chdirTo(t, root)
			for _, dir := range tc.away {
				moveAway(t, filepath.Join(root, dir))
			}
			if err, stderr = destroyWhole(t, root, false); err != nil {
				t.Fatalf("destroy --workspace once the folders were moved out: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}

// With a wake owed for a directory niwa doesn't list, an instance whose own state
// can't be read is what the run after it can ask about, so the first refusal says so.
func TestDestroyWorkspace_AnUnlistedDirectoryAnnouncesAnInstanceWithoutAState(t *testing.T) {
	for name, force := range map[string]bool{"unforced": false, "forced": true} {
		t.Run(name, func(t *testing.T) {
			root, _ := owedPair(t)
			loose := filepath.Join(root, "loose")
			oweLoose(t, loose, false)
			writeTestFile(t, filepath.Join(root, "free", workspace.StateDir, workspace.StateFile), "{")
			err, stderr := destroyWhole(t, root, force)
			assertWakeKept(t, err, stderr, "directory loose: ", "; with loose gone, niwa can't tell whether the session worked in free, so the next run can ask about that too")
			moveAway(t, loose)
			err, stderr = destroyWhole(t, root, force)
			assertWakeKept(t, err, stderr, "free")
			moveAway(t, filepath.Join(root, "free"))
			if err, stderr = destroyWhole(t, root, force); err != nil {
				t.Fatalf("destroy --workspace once the folders were moved out: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}

// An instance and a directory niwa doesn't list, half-removed or not, are each owed
// a wake: the refusal for the instance names the directory's too, whatever keeps the
// instance.
func TestDestroyWorkspace_NamesTheWakeOfAnUnlistedDirectoryBesideAnInstances(t *testing.T) {
	for name, tc := range map[string]struct{ half, broken bool }{
		"half-removed": {half: true}, "a folder": {}, "a folder, one state file unreadable": {broken: true},
	} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), held, ownerSID),
				`{"type":"assistant","uuid":"call-1","cwd":"`+held+`"}`+"\n")
			oweLoose(t, filepath.Join(root, "other"), tc.half)
			want := []string{"directory other: ", "niwa doesn't list the directory other as an instance"}
			if tc.broken {
				writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json"), "{")
				want = []string{"directory other: ", "a person can move other"}
			}
			err, stderr := destroyWhole(t, root, false)
			assertWakeKept(t, err, stderr, append(want, ownerSID, strayWakeSID)...)
			if text := err.Error(); strings.Contains(text, "worked in other") {
				t.Errorf("the refusal names other as a folder the session may have worked in, beside its own wake:\n%s", text)
			}
			moveAway(t, filepath.Join(root, "other"))
			if tc.broken {
				oweWake(t, held, ownerSID)
			}
			if err, stderr = destroyInside(t, held, true); err != nil {
				t.Fatalf("destroy --force: %v\n%s", err, stderr)
			}
			chdirTo(t, root)
			if err, stderr = destroyWhole(t, root, false); err != nil {
				t.Fatalf("destroy --workspace once both were out of the way: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}

// oweLoose makes the directory at, which niwa doesn't list, the folder a session is
// owed a wake for; half leaves it as a removal that stopped part way does.
func oweLoose(t *testing.T, at string, half bool) {
	t.Helper()
	inner := "work"
	if half {
		inner = workspace.StateDir
	}
	oweFolder(t, at, inner, strayWakeSID)
}

// oweFolder makes at, with the folder inner in it, the one that sid's transcript
// names, and sid owed a wake.
func oweFolder(t *testing.T, at, inner, sid string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(at, inner), 0o755); err != nil {
		t.Fatal(err)
	}
	oweWake(t, at, sid)
	writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), at, sid),
		`{"type":"assistant","uuid":"call-2","cwd":"`+at+`"}`+"\n")
}

// With every instance that is owed a wake held by a program, the refusal still names
// the folder that niwa can only ask about once that instance is gone.
func TestDestroyWorkspace_AProgramsHoldAnnouncesTheUnlistedFolder(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	holdSession(t, root, held, ownerSID)
	writeTestFile(t, filepath.Join(root, "notes", "plan"), "work")

	err, stderr := destroyWhole(t, root, false)
	assertWakeKept(t, err, stderr, ownerSID, "holds held: ",
		"with held gone, niwa can't tell whether the session worked in notes, so the next run can ask about that too")
}

// A directory under a holding name gets its own name back when a destroy stops, or
// keeps the holding one after a crash, so the refusal gives both.
func TestDestroyWorkspace_ADirectoryToMoveOutUnderAHoldingName(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json"), "{")
	moved := filepath.Join(root, workspace.HoldingName("notes", "0a1b2c3d"))
	rename(t, held, moved)
	if err := os.Remove(filepath.Join(moved, workspace.StateDir, workspace.StateFile)); err != nil {
		t.Fatal(err)
	}
	err := owedWakesInWorkspace(root, nil)
	if err == nil || !strings.Contains(err.Error(), "a person can move notes (or "+filepath.Base(moved)+", if it has that name)"+movedOut) {
		t.Errorf("the refusal doesn't give both names of the directory: %v", err)
	}
}

// Whoever does what the refusal says about a job entry still finds the wake kept.
func TestDestroy_RepairingAJobEntryKeepsTheWake(t *testing.T) {
	root, held := owedPair(t)
	oweMovedOn(t, held, "elsewhere")
	entry := filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "jobs", laterSID[:8], "state.json")
	writeTestFile(t, entry, `{"sessionId":`)
	err, stderr := destroyHeld(t, false)
	if out := assertWakeKept(t, err, stderr, laterSID, "a job entry can't be read; repair it: ", sameAgain); strings.Contains(out, "have Claude Code remove it") {
		t.Errorf("the refusal advises removing the entry:\n%s", out)
	}
	writeTestFile(t, entry, `{"sessionId":"`+laterSID+`","cwd":"`+held+`"}`)
	err, stderr = destroyHeld(t, false)
	assertOwedRefusal(t, root, err, stderr, owedText, laterSID)
}

// A directory niwa doesn't list is moved out too, and then the root goes.
func TestDestroyWorkspace_TheWayOutOfAnUnlistedDirectory(t *testing.T) {
	root, _ := owedPair(t)
	loose := filepath.Join(root, "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	oweWake(t, loose, strayWakeSID)

	err, stderr := destroyWhole(t, root, true)
	if out := assertWakeKept(t, err, stderr, "directory loose: ", owedText, "niwa doesn't list the directory loose as an instance, so a person can move loose"+movedOut); strings.Contains(out, "by hand") {
		t.Errorf("the refusal says to remove the directory:\n%s", out)
	}
	followMove(t, root, loose, true)
}

// While the session store can't be read, niwa can't tell what is owed for any
// directory. The refusal says to repair the store and never to remove a directory.
func TestDestroyWorkspace_TheWayOutOfAnUnreadableSessionStore(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, root string) (error, string){
		"--workspace": func(t *testing.T, root string) (error, string) { return destroyWhole(t, root, false) },
		"an empty root, --keep-session": func(t *testing.T, root string) (error, string) {
			prev := destroyKeepSession
			t.Cleanup(func() { destroyKeepSession = prev })
			destroyKeepSession = true
			return destroyInside(t, root, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			lateTestHome(t)
			root := destroyTestSetup(t, nil)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			chdirTo(t, root)
			loose := filepath.Join(root, "loose")
			if err := os.Mkdir(loose, 0o755); err != nil {
				t.Fatal(err)
			}
			store := filepath.Join(root, workspace.StateDir, "sessions")
			if err := os.RemoveAll(store); err != nil {
				t.Fatal(err)
			}
			breakSessionStore(t, root)

			err, stderr := run(t, root)
			if err == nil {
				t.Fatalf("the workspace was destroyed; want it kept\n%s", stderr)
			}
			out := stderr + "\n" + err.Error()
			for _, w := range []string{"nothing was destroyed", "the session store can't be read", "make it readable", sameAgain} {
				if !strings.Contains(out, w) {
					t.Errorf("the refusal doesn't say %q:\n%s", w, out)
				}
			}
			for _, not := range []string{"out of the workspace root", "by hand", "--force"} {
				if strings.Contains(out, not) {
					t.Errorf("the refusal says %q:\n%s", not, out)
				}
			}
			if _, err := os.Stat(loose); err != nil {
				t.Errorf("the directory is gone: %v", err)
			}

			if err := os.RemoveAll(store); err != nil {
				t.Fatal(err)
			}
			if err, stderr = run(t, root); err != nil {
				t.Fatalf("destroy once the store can be read: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}

// The same goes for the watcher's state files: which wakes are owed is in them.
func TestDestroyWorkspace_TheWayOutOfStateFilesThatCantBeListed(t *testing.T) {
	for name, keepSession := range map[string]bool{"--workspace": false, "an empty root, --keep-session": true} {
		t.Run(name, func(t *testing.T) {
			lateTestHome(t)
			root := destroyTestSetup(t, nil)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			chdirTo(t, root)
			prev := destroyKeepSession
			t.Cleanup(func() { destroyKeepSession = prev })
			run := func() (error, string) {
				if keepSession {
					destroyKeepSession = true
					return destroyInside(t, root, false)
				}
				return destroyWhole(t, root, false)
			}
			loose := filepath.Join(root, "loose")
			if err := os.Mkdir(loose, 0o755); err != nil {
				t.Fatal(err)
			}
			states := observe.UnstickDir(enginebase.HomeDir())
			writeTestFile(t, states, "not a directory")

			err, stderr := run()
			if err == nil {
				t.Fatalf("the workspace was destroyed; want it kept\n%s", stderr)
			}
			out := stderr + "\n" + err.Error()
			for _, w := range []string{"nothing was destroyed", "the watcher's state files can't be listed", "make this folder readable: " + states, sameAgain} {
				if !strings.Contains(out, w) {
					t.Errorf("the refusal doesn't say %q:\n%s", w, out)
				}
			}
			for _, not := range []string{"out of the workspace root", "by hand", "--force"} {
				if strings.Contains(out, not) {
					t.Errorf("the refusal says %q:\n%s", not, out)
				}
			}
			if _, err := os.Stat(loose); err != nil {
				t.Errorf("the directory is gone: %v", err)
			}

			if err := os.Remove(states); err != nil {
				t.Fatal(err)
			}
			if err, stderr = run(); err != nil {
				t.Fatalf("destroy once the state files can be listed: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}

// Each directory niwa doesn't list blocks --workspace, and once one of them is
// gone the wake owed for work in it blocks the others. So the refusal names them
// all, and removing them is enough. It names no instance among them.
func TestDestroyWorkspace_TheWayOutOfSeveralUnlistedDirectories(t *testing.T) {
	root, held := owedPair(t)
	for _, name := range []string{"loose", "other"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oweWake(t, filepath.Join(root, "loose"), strayWakeSID)
	oweWake(t, held, ownerSID)

	err, stderr := destroyWhole(t, root, true)
	follow(t, root, assertWakeKept(t, err, stderr, "niwa destroy --force held"))

	err, stderr = destroyWhole(t, root, true)
	out := assertWakeKept(t, err, stderr, "niwa doesn't list these directories as instances: loose and other; a person can move loose and other"+movedOut)
	_, way, _ := strings.Cut(out, "doesn't list")
	for _, not := range []string{"held", "free", "instance anyway", "by hand"} {
		if strings.Contains(way, not) {
			t.Errorf("the way out of the unlisted directories says %q:\n%s", not, way)
		}
	}
	moveAway(t, filepath.Join(root, "other"))
	followMove(t, root, filepath.Join(root, "loose"), true)
}

// A half-removed instance is named too while a wake is owed for work in it: it
// blocks --workspace then, alone or beside another directory.
func TestDestroyWorkspace_NamesAHalfRemovedInstanceThatIsOwedAWake(t *testing.T) {
	for name, tc := range map[string]struct{ beside, want string }{
		"alone":                    {"", "the directory half as an instance"},
		"beside another directory": {"loose", "these directories as instances: half and loose;"},
	} {
		t.Run(name, func(t *testing.T) {
			root, _ := owedPair(t)
			half := filepath.Join(root, "half")
			if err := os.MkdirAll(filepath.Join(half, workspace.StateDir), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.beside != "" {
				if err := os.Mkdir(filepath.Join(root, tc.beside), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			oweWake(t, half, strayWakeSID)

			err, stderr := destroyWhole(t, root, true)
			assertWakeKept(t, err, stderr, "directory half: ", owedText, tc.want, sameAgain)
			assertInstancesExist(t, root, "held", "free")
		})
	}
}

// halfRemoved leaves the instance held gone, with a wake owed for work in it, and
// a directory with nothing but an empty .niwa/ under the root.
func halfRemoved(t *testing.T) (root, half string) {
	t.Helper()
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	if err := os.RemoveAll(held); err != nil {
		t.Fatal(err)
	}
	half = filepath.Join(root, "half")
	if err := os.MkdirAll(filepath.Join(half, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	return root, half
}

// Destroying a half-removed instance again finishes it, whatever wake is owed for
// work in a folder that is gone.
func TestDestroy_FinishesAHalfRemovedInstanceDespiteAnOwedWake(t *testing.T) {
	root, half := halfRemoved(t)
	setDestroyFlags(t, false, false, "")
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	if err := runDestroy(destroyCmd, []string{"half"}); err != nil {
		t.Fatalf("niwa destroy half: %v\n%s", err, stderr)
	}
	assertDirGone(t, half)
	assertInstancesExist(t, root, "free")
}

// It doesn't keep the whole workspace either, unless something arrives in it.
func TestDestroyWorkspace_AHalfRemovedInstanceDespiteAnOwedWake(t *testing.T) {
	t.Run("nothing arrives", func(t *testing.T) {
		root, _ := halfRemoved(t)
		if err, stderr := destroyWhole(t, root, false); err != nil {
			t.Fatalf("destroy --workspace: %v\n%s", err, stderr)
		}
		assertDirGone(t, root)
	})
	t.Run("a file arrives", func(t *testing.T) {
		root, half := halfRemoved(t)
		prev := destroyRemoveSchedule
		t.Cleanup(func() { destroyRemoveSchedule = prev })
		arrived := false
		destroyRemoveSchedule = func(context.Context, io.Writer, io.Writer, string) error {
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if name, ok := workspace.ParseHoldingName(e.Name()); ok && name == "half" {
					writeTestFile(t, filepath.Join(root, e.Name(), "notes.txt"), "work")
					arrived = true
				}
			}
			return nil
		}
		err, stderr := destroyWhole(t, root, true)
		assertWakeKept(t, err, stderr)
		if !arrived {
			t.Fatal("the destroy never came to its last look")
		}
		if _, err := os.Stat(filepath.Join(half, "notes.txt")); err != nil {
			t.Errorf("what arrived is gone: %v", err)
		}
	})
}

// destroy --force refuses an instance whose .niwa/ or state file is a symlink, so
// a person moves it out.
func TestOwedWake_TheWayOutOfASymlinkedState(t *testing.T) {
	for name, path := range map[string]string{".niwa": workspace.StateDir, "the state file": filepath.Join(workspace.StateDir, workspace.StateFile)} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			to := filepath.Join(t.TempDir(), "moved")
			rename(t, filepath.Join(held, path), to)
			if err := os.Symlink(to, filepath.Join(held, path)); err != nil {
				t.Fatal(err)
			}
			err, stderr := destroyWhole(t, root, true)
			if out := assertWakeKept(t, err, stderr, owedText, "or a person can move held "+movesOut, unshareFirst); strings.Contains(out, "destroy --force") || strings.Contains(out, "by hand") {
				t.Errorf("the refusal names a command that refuses too, or a removal by hand:\n%s", out)
			}
			followMove(t, root, held, true)
		})
	}
}

// With wakes owed to two sessions of one instance, the ways on speak of both.
func TestOwedWake_TheWaysOnForTwoSessions(t *testing.T) {
	const each, one = "resume each session named above", "resume the session"
	root, held := owedPair(t)
	mapNamedSession(t, root, strayWakeSID, held, "other-thing")
	oweWake(t, held, ownerSID)
	dropWake(t, held, strayWakeSID)
	for name, run := range map[string]func() (error, string){
		"destroy":             func() (error, string) { return destroyInside(t, held, false) },
		"destroy --workspace": func() (error, string) { return destroyWhole(t, root, false) },
	} {
		err, stderr := run()
		if out := assertWakeKept(t, err, stderr, ownerSID, strayWakeSID, owedText, gaveUpText, each); strings.Contains(out, one) {
			t.Errorf("%s speaks of one session:\n%s", name, out)
		}
	}
	settleWake(t, strayWakeSID)
	err, stderr := destroyInside(t, held, false)
	if out := assertWakeKept(t, err, stderr, one); strings.Contains(out, each) {
		t.Errorf("destroy speaks of several sessions:\n%s", out)
	}
}

const jobsUnlisted = "the job entries can't be listed"

// unreadRecords is what somebody can repair, after which niwa can tell whether it
// owes a wake: each breaks one record beside the instance at held and gives what
// the refusal has to name and what to remove, after which nothing is owed.
var unreadRecords = map[string]func(t *testing.T, held string) (names, broken string){
	"its state file can't be read": func(t *testing.T, held string) (string, string) {
		oweWake(t, held, ownerSID)
		state := filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json")
		writeTestFile(t, state, "{")
		return ownerSID + ".json", state
	},
	"its own transcript can't be read": func(t *testing.T, held string) (string, string) {
		oweWake(t, held, ownerSID)
		transcript := claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), held, ownerSID)
		if err := os.Remove(transcript); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(transcript, 0o700); err != nil {
			t.Fatal(err)
		}
		return ownerSID + ".jsonl", filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json")
	},
	"another transcript can't be read": func(t *testing.T, held string) (string, string) {
		oweMovedOn(t, held, "elsewhere")
		transcript := claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), filepath.Join(filepath.Dir(held), "third"), laterSID)
		if err := os.MkdirAll(transcript, 0o700); err != nil {
			t.Fatal(err)
		}
		return laterSID + ".jsonl", transcript
	},
	"a launch record can't be read": func(t *testing.T, held string) (string, string) {
		const name = "d0000000-0000-4000-8000-000000000007.json"
		oweMovedOn(t, held, "elsewhere")
		record := filepath.Join(workspace.LaunchDir(filepath.Dir(held)), name)
		writeTestFile(t, record, "{")
		return name, record
	},
	"a job entry can't be read": func(t *testing.T, held string) (string, string) {
		oweMovedOn(t, held, "elsewhere")
		entry := filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "jobs", laterSID[:8], "state.json")
		writeTestFile(t, entry, "{")
		return filepath.Join(laterSID[:8], "state.json"), entry
	},
	jobsUnlisted: func(t *testing.T, held string) (string, string) {
		oweMovedOn(t, held, "elsewhere")
		jobs := filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "jobs")
		if err := os.RemoveAll(jobs); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, jobs, "not a directory")
		return "a folder of Claude Code's records can't be read", jobs
	},
	"the state files can't be listed": func(t *testing.T, held string) (string, string) {
		states := observe.UnstickDir(enginebase.HomeDir())
		writeTestFile(t, states, "not a directory")
		// The scrubber takes the test's own folder name for a credential.
		return filepath.Join(".niwa", "observer", "unstick"), states
	},
	"a marker can't be read": func(t *testing.T, held string) (string, string) {
		marker := filepath.Join(hostdir.ObserverWatchedDir(enginebase.HomeDir()), laterSID+".json")
		writeTestFile(t, marker, "{")
		return laterSID + ".json", marker
	},
	"a mapping can't be read": func(t *testing.T, held string) (string, string) {
		oweMovedOn(t, held, "elsewhere")
		breakMapping(t, held, laterSID)
		return laterSID + ".json", filepath.Join(workspace.SessionsDir(filepath.Dir(held)), laterSID+".json")
	},
}

// What can be repaired is named first, with running the command again. Only then,
// and only for one instance, comes the removal, with what it deletes.
func TestOwedWake_TheRepairComesBeforeTheForce(t *testing.T) {
	const again, force = "repair or make readable what is named above, and then run the same command again", "niwa destroy --force held from the workspace root"
	for name, breakIt := range unreadRecords {
		for verb, run := range map[string]func(t *testing.T, root string) (error, string){
			"destroy": func(t *testing.T, _ string) (error, string) { return destroyHeld(t, false) },
			"reset": func(t *testing.T, _ string) (error, string) {
				resetForce = false
				return runResetCheckNamed(t, "held")
			},
			"destroy --workspace": func(t *testing.T, root string) (error, string) { return destroyWhole(t, root, false) },
		} {
			t.Run(verb+", "+name, func(t *testing.T) {
				root, held := owedPair(t)
				names, broken := breakIt(t, held)
				err, stderr := run(t, root)
				out := assertWakeKept(t, err, stderr, "can't", names, again)
				assertInstancesExist(t, root, "held", "free")
				if verb == "destroy --workspace" {
					for _, not := range []string{"--force", "by hand"} {
						if strings.Contains(out, not) {
							t.Errorf("the refusal says %q:\n%s", not, out)
						}
					}
				} else if at := strings.Index(out, force+deletesUnpushed); at < strings.Index(out, again) {
					t.Errorf("the refusal doesn't name %q after the repair:\n%s", force+deletesUnpushed, out)
				}
				if verb == "reset" {
					return
				}
				if err := os.Remove(broken); err != nil {
					t.Fatal(err)
				}
				if err, stderr := run(t, root); err != nil {
					t.Fatalf("the same command after the repair: %v\n%s", err, stderr)
				}
				assertDirGone(t, held)
			})
		}
	}
}

// A folder of Claude Code's that isn't there can be put back, so the refusal asks
// for that before anything else, and names --force only for one instance and only
// where that can't be done. With the folder back the next run names the wake.
func TestOwedWake_AMissingFolderIsPutBackBeforeTheForce(t *testing.T) {
	const again, force = "repair or make readable what is named above, and then run the same command again", "niwa destroy --force held from the workspace root"
	for verb, run := range map[string]func(t *testing.T, root string) (error, string){
		"destroy":             func(t *testing.T, _ string) (error, string) { return destroyHeld(t, false) },
		"destroy --workspace": func(t *testing.T, root string) (error, string) { return destroyWhole(t, root, false) },
	} {
		t.Run(verb, func(t *testing.T) {
			root, held := owedPair(t)
			oweWake(t, held, ownerSID)
			folder := filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "projects")
			rename(t, folder, folder+".aside")

			err, stderr := run(t, root)
			out := assertWakeKept(t, err, stderr, ownerSID, "put it back with what it held, as an empty one can lose the wake: ", again)
			assertInstancesExist(t, root, "held", "free")
			if verb == "destroy --workspace" {
				if strings.Contains(out, "--force") {
					t.Errorf("the refusal says --force:\n%s", out)
				}
			} else if at := strings.Index(out, "if that can't be done, "); at < strings.Index(out, again) || at > strings.Index(out, force+deletesUnpushed) {
				t.Errorf("the refusal doesn't name the repair, then %q:\n%s", force+deletesUnpushed, out)
			}

			rename(t, folder+".aside", folder)
			err, stderr = run(t, root)
			if out = assertWakeKept(t, err, stderr, ownerSID, owedText); strings.Contains(out, "put it back") {
				t.Errorf("with the folder back the refusal still asks for it:\n%s", out)
			}
		})
	}
}

// The whole workspace asks for the repair before any removal, also where a wake is
// owed for certain beside it, and says where to look when nothing can be repaired.
func TestDestroyWorkspace_TheRepairComesBeforeAnythingIsRemoved(t *testing.T) {
	root, held := owedPair(t)
	free := filepath.Join(root, "free")
	mapNamedSession(t, root, strayWakeSID, free, "other-thing")
	oweWake(t, free, strayWakeSID)
	oweWake(t, held, ownerSID)
	state := filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json")
	writeTestFile(t, state, "{")
	for _, force := range []bool{false, true} {
		err, stderr := destroyWhole(t, root, force)
		assertWakeKept(t, err, stderr, ownerSID+".json", strayWakeSID, owedText,
			"before anything is removed, repair or make readable what is named above, and then run the same command again; where that can't be done, niwa destroy inside the folder free or held says what else there is to do")
		assertInstancesExist(t, root, "held", "free")
	}
	err, stderr := destroyHeld(t, false)
	assertWakeKept(t, err, stderr, "if that can't be done, ", "niwa destroy --force held from the workspace root")
}

// The command that names the instance works at the workspace root only, so the
// refusal says so to somebody inside the folder.
func TestOwedWake_TheCommandByNameSaysWhereToRunIt(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	err, stderr := destroyInside(t, held, false)
	out := assertWakeKept(t, err, stderr, owedText, "niwa destroy --force held from the workspace root"+deletesUnpushed)
	chdirTo(t, root)
	follow(t, root, out)
	assertDirGone(t, held)
}

// cleanup gives every reason and the ways on once.
func TestCleanup_GivesTheWaysOnFromSeveralWakesOnce(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	oweWake(t, f.inst, tgtAlpha.sessionID)
	oweMovedOn(t, f.inst, "elsewhere")
	breakMapping(t, f.inst, laterSID)
	_, stderr, err := f.run(t, tgtAlpha.sessionID)
	out := assertWakeKept(t, err, stderr, tgtAlpha.sessionID, owedText, laterSID+".json", "resume each session named above")
	for _, once := range []string{"repair or make readable what is named above", "niwa destroy --force"} {
		if n := strings.Count(out, once); n != 1 {
			t.Errorf("the refusal says %q %d times, want once:\n%s", once, n, out)
		}
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// cleanup and retire name the repair first too.
func TestOwedWake_TheRepairComesBeforeTheForceOfCleanupAndRetire(t *testing.T) {
	const again = "repair or make readable what is named above, and then run the same command again"
	for name, breakIt := range unreadRecords {
		t.Run("cleanup, "+name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			names, _ := breakIt(t, f.inst)
			if name == jobsUnlisted {
				// The session's own job entry can't be read either, which cleanup says.
				_, stderr, err := f.run(t, tgtAlpha.sessionID)
				assertWakeKept(t, err, stderr, "job record can't be read")
				assertCleanupKeptAll(t, f, tgtAlpha)
				return
			}
			_, stderr, err := f.run(t, tgtAlpha.sessionID)
			out := assertWakeKept(t, err, stderr, names, again, deletesUnpushed)
			if strings.Index(out, "--force") < strings.Index(out, again) {
				t.Errorf("the refusal names --force before the repair:\n%s", out)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
		t.Run("retire, "+name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			names, _ := breakIt(t, f.inst)
			out, _, err := f.run(t, "test-ws-pass")
			if err != nil {
				t.Fatalf("retire: %v", err)
			}
			for _, w := range []string{names, again, deletesUnpushed} {
				if !strings.Contains(out, w) {
					t.Errorf("the output doesn't say %q:\n%s", w, out)
				}
			}
			if strings.Index(out, "--force") < strings.Index(out, again) {
				t.Errorf("the output names --force before the repair:\n%s", out)
			}
			f.stillThere(t)
		})
	}
}
