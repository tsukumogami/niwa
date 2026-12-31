package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// setStateName writes name into the state of the instance at dir, as niwa apply
// does after the folder was renamed.
func setStateName(t *testing.T, dir, name string) {
	t.Helper()
	st, err := workspace.LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.InstanceName = name
	if err := workspace.SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
}

func renameInstance(t *testing.T, root, from, to string) string {
	t.Helper()
	dir := filepath.Join(root, to)
	if err := os.Rename(filepath.Join(root, from), dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// ws+a was renamed to ws+c, and its state still says ws+a, which is a new
// instance by now. The new one's entry matches ws+c only until the next apply,
// so ws+c needs an entry of its own.
func TestProtect_AnotherInstancesEntryIsNotItsOwn(t *testing.T) {
	home, root := protectFixture(t)
	c := renameInstance(t, root, "ws+a", "ws+c")
	setStateName(t, renameInstance(t, root, "ws+b", "ws+a"), "ws+a")
	mustProtect(t, suitePerson, "ws+a")

	release, err := workspace.TryFileLock(workspace.InstanceLockPath(home, c), "apply")
	if err != nil {
		t.Fatal(err)
	}
	_, err = protectAs(t, suitePerson, "protect", "ws+c", "--reason", "x")
	if err == nil || strings.Contains(err.Error(), "protected already") || !strings.Contains(err.Error(), "the entry ws+a") {
		t.Errorf("a failed protect claims too much: %v", err)
	}
	release()

	mustProtect(t, suitePerson, "ws+c")
	setStateName(t, c, "ws+c")
	if err := workspace.CheckProtected(root, c); !errors.Is(err, protect.ErrProtected) {
		t.Errorf("ws+c after apply wrote its name: %v", err)
	}
	if got := protectedNames(root); len(got) != 2 {
		t.Errorf("entries = %v", got)
	}
}

// An entry made while the state couldn't be read holds the folder's name alone.
// Protecting the instance again once it can be read adds one that holds it all.
func TestProtect_AgainOnceTheStateCanBeRead(t *testing.T) {
	_, root := protectFixture(t)
	a := filepath.Join(root, "ws+a")
	st, err := workspace.LoadState(a)
	if err != nil {
		t.Fatal(err)
	}
	damageState(t, a)
	mustProtect(t, suitePerson, "ws+a")
	if err := workspace.SaveState(a, st); err != nil {
		t.Fatal(err)
	}
	mustProtect(t, suitePerson, "ws+a")
	mustProtect(t, suitePerson, "ws+a")
	if got := protectedNames(root); len(got) != 2 {
		t.Errorf("entries = %v", got)
	}
	c := renameInstance(t, root, "ws+a", "ws+c")
	setStateName(t, c, "ws+c")
	if err := workspace.CheckProtected(root, c); !errors.Is(err, protect.ErrProtected) {
		t.Errorf("renamed and applied: %v", err)
	}
}

// reset makes the instance again under the name in its state. With another
// folder of that name it stops before it removes anything, forced or not.
func TestReset_RefusesANameThatIsAnotherFolder(t *testing.T) {
	root, inst, _ := resetCheckInstance(t, nil)
	reset := func(name string) error {
		cmd := &cobra.Command{}
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetContext(t.Context())
		return runReset(cmd, []string{name})
	}
	setStateName(t, inst, "free")
	for _, force := range []bool{false, true} {
		resetForce = force
		err := reset("free")
		if err == nil || errors.Is(err, errResetSeam) {
			t.Fatalf("force %v: reset went ahead: %v", force, err)
		}
		for _, want := range []string{inst, filepath.Join(root, "free"), "nothing was reset"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("force %v: the refusal lacks %q: %v", force, want, err)
			}
		}
		assertInstancesExist(t, root, "alpha", "free")
	}
	resetForce = false
	setStateName(t, inst, "earlier")
	if err := reset("earlier"); !errors.Is(err, errResetSeam) {
		t.Errorf("with a name nothing has: %v", err)
	}
}

// Something can come to the target while reset removes the instance. By then the
// old folder is gone, so reset says that, and leaves alone what is there.
func TestReset_DoesNotBuildOverWhatCameMeanwhile(t *testing.T) {
	for _, name := range []string{"alpha", "earlier"} {
		root, inst, _ := resetCheckInstance(t, nil)
		setStateName(t, inst, name)
		resetForce = true
		target := filepath.Join(root, name)
		resetBetweenDestroyAndCreate = func(string) error {
			writeTestFile(t, filepath.Join(target, "notes.txt"), "mine\n")
			return nil
		}
		cmd := &cobra.Command{}
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetContext(t.Context())
		err := runReset(cmd, []string{name})
		if err == nil {
			t.Fatalf("%s: reset built over what was there", name)
		}
		for _, want := range []string{inst + " was removed", "not made again", target} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the message lacks %q: %v", name, want, err)
			}
		}
		left, err := os.ReadDir(target)
		if err != nil || len(left) != 1 || left[0].Name() != "notes.txt" {
			t.Errorf("%s: the folder that was there: %v, %v", name, left, err)
		}
	}
}

// After a rename, the sessions recorded under the instance's earlier name still
// count: an agent needs the right to those too. A name nothing records asks for
// nothing.
func TestUnprotect_CountsTheSessionsUnderTheEntrysOwnNames(t *testing.T) {
	for _, tc := range []struct {
		inst    string
		allowed bool
	}{{destroySibInst, false}, {destroyOwnInst, true}, {destroyBareInst, true}} {
		t.Run(tc.inst, func(t *testing.T) {
			lockTestHome(t)
			root, _ := destroyCallerFixture(t)
			createdApart(t, root, destroyOwnInst, destroySibInst, destroyReapInst, destroyBareInst)
			mustProtect(t, agentPlace(protectMaker), tc.inst)
			setStateName(t, renameInstance(t, root, tc.inst, "w-renamed"), "w-renamed")
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID: "e4e4e4e4-0000-4000-8000-000000000004", InstanceName: "w-renamed", InstancePath: filepath.Join(root, "w-renamed"),
				Agent: "claude", Ephemeral: true, Origin: workspace.MappingOriginDispatch, DispatchID: destroyOwnDispatch,
			}); err != nil {
				t.Fatal(err)
			}
			out, err := protectAs(t, destroyManagerA, "unprotect", "w-renamed", "--reason", "done")
			if tc.allowed {
				if err != nil {
					t.Errorf("refused: %v, %q", err, out)
				}
				return
			}
			if err == nil {
				t.Fatal("an agent took off the entry of an instance another manager's session has")
			}
			if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(clidoc.ReasonSessionContext) {
				t.Errorf("reason %q: %v", got, err)
			}
			if got := protectedNames(root); len(got) != 1 {
				t.Errorf("entries = %v", got)
			}
		})
	}
}

// A folder renamed twice, with an apply in between, leaves a name that only its
// state has. A session recorded under that one counts as well.
func TestUnprotect_CountsTheSessionsUnderTheStatesName(t *testing.T) {
	for _, tc := range []struct {
		dispatch string
		allowed  bool
	}{{destroySibDispatch, false}, {destroyOwnDispatch, true}} {
		t.Run(tc.dispatch, func(t *testing.T) {
			lockTestHome(t)
			root, _ := destroyCallerFixture(t)
			createdApart(t, root, destroyOwnInst, destroySibInst, destroyReapInst, destroyBareInst)
			mustProtect(t, agentPlace(protectMaker), destroyBareInst)
			record := func(session, name, dispatch string) {
				if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
					SessionID: session, InstanceName: name, InstancePath: filepath.Join(root, name),
					Agent: "claude", Ephemeral: true, Origin: workspace.MappingOriginDispatch, DispatchID: dispatch,
				}); err != nil {
					t.Fatal(err)
				}
			}
			setStateName(t, renameInstance(t, root, destroyBareInst, "w-b"), "w-b")
			record("e5e5e5e5-0000-4000-8000-000000000005", "w-b", tc.dispatch)
			renameInstance(t, root, "w-b", "w-c")
			record("e6e6e6e6-0000-4000-8000-000000000006", "w-c", destroyOwnDispatch)

			_, err := protectAs(t, destroyManagerA, "unprotect", "w-c", "--reason", "done")
			if tc.allowed {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("an agent took off the entry of an instance another manager's session has")
			}
			if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(clidoc.ReasonSessionContext) {
				t.Errorf("reason %q: %v", got, err)
			}
			if got := protectedNames(root); len(got) != 1 {
				t.Errorf("entries = %v", got)
			}
		})
	}
}

// The list knows an instance by its name also when no folder is there, so the file
// its session was launched with stays then too.
func TestRemoveLaunchSettings_AsksTheListWithoutTheFolder(t *testing.T) {
	f := setupDecide(t)
	name := filepath.Base(f.inst)
	mustProtect(t, suitePerson, name)
	settings := launchSettingsOf(t, f.inst)
	writeTestFile(t, settings, "{}")
	if err := os.Rename(f.inst, filepath.Join(t.TempDir(), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	removeLaunchSettings(f.inst)
	if _, err := os.Lstat(settings); err != nil {
		t.Errorf("while protected: %v", err)
	}
	if out, err := protectAs(t, suitePerson, "unprotect", name, "--reason", "done"); err != nil {
		t.Fatalf("unprotect: %v, %q", err, out)
	}
	removeLaunchSettings(f.inst)
	if _, err := os.Lstat(settings); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("once it's off the list: %v", err)
	}
}

// A session record niwa can't read may be another session's claim to the
// instance. It stops an agent from taking off an entry another session made. The
// maker and a person take it off all the same.
func TestUnprotect_WithDamagedSessionRecords(t *testing.T) {
	const session, dispatch = "e3e3e3e3-0000-4000-8000-000000000003", "0b9a3c1e-5f2d-4a7b-8c6e-1d2f3a4b5c6d"
	mapping := func(root string) string { return filepath.Join(workspace.SessionsDir(root), session+".json") }
	entry := func(root string) string { return filepath.Join(workspace.LineageDir(root), dispatch+".json") }
	for name, tc := range map[string]struct {
		files   []func(root string) string
		content string
	}{
		"mapping":            {[]func(string) string{mapping}, "{"},
		"mapping, no path":   {[]func(string) string{mapping}, `{"session_id":"` + session + `","instance_name":"x"}`},
		"lineage entry":      {[]func(string) string{entry}, "{"},
		"later lineage":      {[]func(string) string{entry}, `{"schema":"niwa.lineage.entry/v9","dispatch_id":"` + dispatch + `"}`},
		"mapping and entry":  {[]func(string) string{mapping, entry}, "{"},
		"nothing is damaged": {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			lockTestHome(t)
			root, _ := destroyCallerFixture(t)
			createdApart(t, root, destroyOwnInst, destroySibInst, destroyReapInst, destroyBareInst)
			for _, f := range tc.files {
				writeTestFile(t, f(root), tc.content)
			}

			mustProtect(t, agentPlace(protectMaker), destroyOwnInst)
			_, err := protectAs(t, destroyManagerA, "unprotect", destroyOwnInst, "--reason", "done")
			if len(tc.files) == 0 {
				if err != nil {
					t.Fatalf("with every record readable: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("another session took the entry off")
			}
			if !strings.Contains(err.Error(), tc.files[0](root)) || !strings.Contains(err.Error(), "nothing was unprotected") {
				t.Errorf("the refusal: %v", err)
			}
			if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(clidoc.ReasonStateUnknown) {
				t.Errorf("reason %q", got)
			}
			if out, err := protectAs(t, agentPlace(protectMaker), "unprotect", destroyOwnInst, "--reason", "done"); err != nil {
				t.Errorf("the maker: %v, %q", err, out)
			}
			mustProtect(t, agentPlace(protectMaker), destroyOwnInst)
			if out, err := protectAs(t, suitePerson, "unprotect", destroyOwnInst, "--reason", "done"); err != nil {
				t.Errorf("a person: %v, %q", err, out)
			}
		})
	}
}

// A decision on a protected review goes through, and the file its session was
// launched with stays, as the sweep of those files leaves it.
func TestWatchDecide_KeepsTheLaunchSettingsOfAProtectedInstance(t *testing.T) {
	for _, protected := range []bool{true, false} {
		f := setupDecide(t)
		if protected {
			mustProtect(t, suitePerson, filepath.Base(f.inst))
		}
		settings := launchSettingsOf(t, f.inst)
		writeTestFile(t, settings, "{}")
		if _, stderr, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
			t.Fatalf("protected %v: %v\n%s", protected, err, stderr)
		}
		if f.loadRec(t).Decided == nil {
			t.Errorf("protected %v: nothing was decided", protected)
		}
		if _, err := os.Lstat(settings); (err == nil) != protected {
			t.Errorf("protected %v: the settings file: %v", protected, err)
		}
	}
}

// Files a removal moved into the kept set before it failed still belong to the
// instance. While that one is protected they stay past their due date, whichever
// way they would go.
func TestKeptClear_LeavesTheFilesOfAProtectedInstance(t *testing.T) {
	f := newKeptClearFixture(t)
	withTerminal("abcd2345\n")
	created := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	src := t.TempDir()
	writeTestFile(t, filepath.Join(src, "r.txt"), "r\n")
	const inst = "ws-2"
	dir, err := f.ks.Move(t.Context(), removal.KeptMove{Base: removal.Base{Instance: src}, Instance: inst, Created: created,
		Files: []removal.KeepFile{{Path: "r.txt", SHA256: keptSum("r\n")}}, Now: f.moved, Window: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	entry := inst + "/" + filepath.Base(dir)
	_, err = protect.Add(enginebase.HomeDir(), f.root, protect.Facts{Folder: "renamed", Name: "renamed", Created: created, Readable: true},
		protect.Entry{Instance: "renamed", Name: "renamed", Created: created, By: suitePerson, At: time.Now(), Reason: "only copy"})
	if err != nil {
		t.Fatal(err)
	}
	late := f.moved.Add(72 * time.Hour)
	keptClearNow = func() time.Time { return late }

	for _, args := range [][]string{{"--due"}, {entry}} {
		out, err := f.clear(t, args...)
		if err != nil || !strings.Contains(out, "kept "+entry+"/files: ") || !strings.Contains(out, "protected") {
			t.Errorf("clear %q: %v, %q", args, err, out)
		}
	}
	for _, at := range []time.Time{late, late.Add(48 * time.Hour)} {
		if res, err := f.ks.Expire(t.Context(), at); err != nil || len(res.Removed) != 0 {
			t.Errorf("the pass: %+v, %v", res, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "files", "r.txt")); err != nil {
		t.Fatalf("the kept file: %v", err)
	}
	// The other entry, whose instance no entry names, went.
	if f.entryThere(t) {
		t.Error("an unprotected instance's entry stayed")
	}

	if out, err := protectAs(t, suitePerson, "unprotect", "renamed", "--reason", "done", "--workspace", f.root); err != nil {
		t.Fatalf("unprotect: %v, %q", err, out)
	}
	// A later instance of the same name keeps nothing of this one.
	later := created.Add(time.Hour)
	_, err = protect.Add(enginebase.HomeDir(), f.root, protect.Facts{Folder: inst, Name: inst, Created: later, Readable: true},
		protect.Entry{Instance: inst, Name: inst, Created: later, By: suitePerson, At: time.Now(), Reason: "another one"})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := f.clear(t, "--due"); err != nil || !strings.Contains(out, "removed "+entry+"/files") {
		t.Errorf("once it's off the list: %v, %q", err, out)
	}
}
