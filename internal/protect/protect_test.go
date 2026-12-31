package protect

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

var (
	person  = attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"}
	unknown = attribution.Attribution{Kind: attribution.Unknown, Evidence: "no terminal"}
	agentA  = attribution.Attribution{Kind: attribution.Agent, Session: "aaaa", Evidence: "caller key"}
	agentB  = attribution.Attribution{Kind: attribution.Agent, Session: "bbbb", Evidence: "caller key"}
	noon    = time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)
)

// madeWorkspace is a home and a workspace root in it.
func madeWorkspace(t *testing.T) (home, root string) {
	t.Helper()
	home = t.TempDir()
	root = filepath.Join(home, "work+space")
	if err := os.MkdirAll(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home, root
}

func inst(n int) Facts {
	name := fmt.Sprintf("work+space-%d", n)
	return Facts{Folder: name, Name: name, Created: noon.Add(time.Duration(n) * time.Minute), Readable: true}
}

func entryFor(f Facts, by attribution.Attribution) Entry {
	return Entry{Instance: f.Folder, Name: f.Name, Created: f.Created, By: by, At: noon, Reason: "holds the only copy"}
}

func add(t *testing.T, home, root string, f Facts, by attribution.Attribution) {
	t.Helper()
	if _, err := Add(home, root, f, entryFor(f, by)); err != nil {
		t.Fatal(err)
	}
}

func read(home, root string) List {
	return Read(home, root, func() map[string]bool { return nil })
}

func these(f ...Facts) func() ([]Facts, error) {
	return func() ([]Facts, error) { return f, nil }
}

func wantKept(t *testing.T, err error, words ...string) {
	t.Helper()
	if !errors.Is(err, ErrProtected) {
		t.Fatalf("err = %v, want a protected refusal", err)
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal lacks %q: %v", w, err)
		}
	}
}

func TestNoListProtectsNothing(t *testing.T) {
	home, root := madeWorkspace(t)
	l := read(home, root)
	if got := l.State(nil); got != StateNone {
		t.Errorf("state = %q", got)
	}
	if err := l.Check(Facts{Folder: "x"}, func() ([]Facts, error) { t.Error("the instances were listed"); return nil, nil }); err != nil {
		t.Error(err)
	}
}

func TestAddCheckWithdraw(t *testing.T) {
	home, root := madeWorkspace(t)
	add(t, home, root, inst(1), person)
	l := read(home, root)
	if l.State(nil) != StateReadable {
		t.Fatalf("state = %q, %v", l.State(nil), l.Err)
	}
	err := l.Check(inst(1), these(inst(1), inst(2)))
	wantKept(t, err, inst(1).Folder, "a person", "2030-01-02", "holds the only copy", "ask a person")
	if strings.Contains(err.Error(), "unprotect") {
		t.Errorf("the refusal names the command that lifts it: %v", err)
	}
	if err := l.Check(inst(2), these(inst(1), inst(2))); err != nil {
		t.Errorf("another instance is kept: %v", err)
	}
	info, err := os.Stat(l.Path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the list's mode: %v, %v", info, err)
	}

	matches := func(e Entry) bool { return e.Matches(inst(1)) }
	never := func(Entry) bool { return false }
	always := func(Entry) bool { return true }
	w := Withdrawal{By: person, At: noon, Reason: "copied away"}
	if off, stayed, err := Withdraw(home, root, matches, never, w); err != nil || len(off) != 0 || len(stayed) != 1 {
		t.Fatalf("a refused withdrawal: %v, %v, %v", off, stayed, err)
	}
	if off, _, err := Withdraw(home, root, matches, always, w); err != nil || len(off) != 1 {
		t.Fatalf("withdrawal: %v, %v", off, err)
	}
	l = read(home, root)
	if l.State(nil) != StateEmpty || l.Check(inst(1), these(inst(1))) != nil {
		t.Errorf("after the withdrawal: %q", l.State(nil))
	}
	f, _, err := load(l.Path)
	if err != nil || len(f.Withdrawn) != 1 || f.Withdrawn[0].Reason != "copied away" || f.Withdrawn[0].Entry.Instance != inst(1).Folder {
		t.Errorf("the withdrawal isn't recorded: %+v, %v", f.Withdrawn, err)
	}
}

// A second entry by another agent has to be withdrawn too, and a person's entry
// on top of an agent's is what the refusal names.
func TestAddTwice(t *testing.T) {
	home, root := madeWorkspace(t)
	add(t, home, root, inst(1), agentA)
	if have, err := Add(home, root, inst(1), entryFor(inst(1), agentA)); err != nil || have == nil {
		t.Errorf("the same maker again: %v, %v", have, err)
	}
	add(t, home, root, inst(1), agentB)
	add(t, home, root, inst(1), person)
	if have, err := Add(home, root, inst(1), entryFor(inst(1), agentA)); err != nil || have == nil {
		t.Errorf("an agent after a person: %v, %v", have, err)
	}
	l := read(home, root)
	if len(l.Entries) != 3 {
		t.Fatalf("%d entries", len(l.Entries))
	}
	if e, ok := l.Entry(inst(1)); !ok || !e.By.IsPerson() {
		t.Errorf("the entry that counts is %+v", e)
	}
}

func TestConcurrentWritersLoseNothing(t *testing.T) {
	home, root := madeWorkspace(t)
	const n = 24
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Add(home, root, inst(i), entryFor(inst(i), agentA)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := len(read(home, root).Entries); got != n {
		t.Errorf("%d entries of %d", got, n)
	}
}

func TestRenamedFolder(t *testing.T) {
	home, root := madeWorkspace(t)
	add(t, home, root, inst(1), person)
	l := read(home, root)

	renamed := inst(1)
	renamed.Folder = "elsewhere"
	wantKept(t, l.Check(renamed, these(renamed)), "elsewhere")
	// apply writes the new name into the state, but not a new creation time.
	renamed.Name = "elsewhere"
	wantKept(t, l.Check(renamed, these(renamed)))

	unreadable := Facts{Folder: "elsewhere"}
	wantKept(t, l.Check(unreadable, these(unreadable)), inst(1).Folder, "matches no instance")
	if got := l.Unmatched([]Facts{unreadable}); len(got) != 1 {
		t.Errorf("unmatched = %v", got)
	}
	// With the protected instance found, the unreadable one is some other.
	if err := l.Check(unreadable, these(unreadable, inst(1))); err != nil {
		t.Error(err)
	}
	wantKept(t, l.Check(unreadable, func() ([]Facts, error) { return nil, errors.New("no listing") }), "no listing")
}

func TestUnreadableListKeepsEverything(t *testing.T) {
	good := func(root string) string {
		return `{"schema":"niwa.protect/v1","root":"` + root + `","entries":[]}`
	}
	// repair is what the message tells a person to do, by the kind of damage.
	repair := map[string]string{
		"later schema":   "run the niwa version that wrote it, or a later one",
		"open to others": "chmod 600 ",
		"no access":      "chmod 600 ",
		"a link":         "a regular file there, not a link",
		"a directory":    "a regular file there, not a link",
	}
	for name, damage := range map[string]func(t *testing.T, p, root string){
		"no access": func(t *testing.T, p, root string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads every file")
			}
			put(t, p, good(root), 0)
		},
		"no entries": func(t *testing.T, p, root string) {
			put(t, p, strings.Replace(good(root), `,"entries":[]`, "", 1), 0o600)
		},
		"null entries": func(t *testing.T, p, root string) { put(t, p, strings.Replace(good(root), "[]", "null", 1), 0o600) },
		"entries twice": func(t *testing.T, p, root string) {
			put(t, p, strings.Replace(good(root), `"entries":[]`, `"entries":[{}],"Entries":[]`, 1), 0o600)
		},
		"empty":   func(t *testing.T, p, root string) { put(t, p, "", 0o600) },
		"cut off": func(t *testing.T, p, root string) { put(t, p, good(root)[:40], 0o600) },
		"unknown field": func(t *testing.T, p, root string) {
			put(t, p, strings.Replace(good(root), `"entries"`, `"more":1,"entries"`, 1), 0o600)
		},
		"later schema":   func(t *testing.T, p, root string) { put(t, p, strings.Replace(good(root), "/v1", "/v2", 1), 0o600) },
		"two documents":  func(t *testing.T, p, root string) { put(t, p, good(root)+good(root), 0o600) },
		"entry unnamed":  func(t *testing.T, p, root string) { put(t, p, strings.Replace(good(root), "[]", "[{}]", 1), 0o600) },
		"open to others": func(t *testing.T, p, root string) { put(t, p, good(root), 0o644) },
		"a link": func(t *testing.T, p, root string) {
			put(t, p+".real", good(root), 0o600)
			if err := os.Symlink(p+".real", p); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(t *testing.T, p, root string) {
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, root := madeWorkspace(t)
			p := path(home, hostdir.WorkspaceKey(root))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			damage(t, p, root)
			l := read(home, root)
			if l.State(nil) != StateUnreadable {
				t.Fatalf("state = %q", l.State(nil))
			}
			step := repair[name]
			if step == "" {
				step = "correct that in the file, or move the file aside and put the instances on the list again with niwa protect. In between, nothing is protected"
			}
			wantKept(t, l.Check(inst(7), these(inst(7))), p, "Repairing the list", step)
			if _, err := Add(home, root, inst(1), entryFor(inst(1), person)); err == nil {
				t.Error("an entry was added to a list that can't be read")
			} else if !strings.Contains(err.Error(), step) {
				t.Errorf("a refused protect lacks %q: %v", step, err)
			}
		})
	}
	t.Run("no home", func(t *testing.T) {
		_, root := madeWorkspace(t)
		wantKept(t, read("", root).Check(inst(1), these()))
	})
}

func put(t *testing.T, p, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func TestMovedWorkspace(t *testing.T) {
	home, old := madeWorkspace(t)
	add(t, home, old, inst(1), agentA)
	oldPath := path(home, hostdir.WorkspaceKey(old))
	root := filepath.Join(home, "new place")
	if err := os.Rename(old, root); err != nil {
		t.Fatal(err)
	}

	l := read(home, root)
	here := these(inst(1), inst(2))
	wantKept(t, l.Check(inst(2), here), oldPath, old, "--take-over")
	if moved, _ := l.Moved(here); l.State(moved) != StateMoved {
		t.Errorf("state = %q", l.State(moved))
	}
	// A workspace none of whose instances it names isn't the one that moved.
	if err := l.Check(inst(3), these(inst(3))); err != nil {
		t.Error(err)
	}
	// One whose state can't be read may be the one named like it.
	wantKept(t, l.Check(inst(3), these(inst(3), Facts{Folder: inst(1).Folder})))
	wantKept(t, l.Check(inst(3), func() ([]Facts, error) { return nil, errors.New("no listing") }), "no listing")

	// A list of its own doesn't hide the older one.
	add(t, home, root, inst(2), person)
	wantKept(t, read(home, root).Check(inst(3), these(inst(1), inst(3))), oldPath)

	copied, err := TakeOver(home, root, oldPath, person, noon)
	if err != nil || len(copied) != 1 || copied[0] != entryFor(inst(1), agentA) {
		t.Fatalf("take over: %+v, %v", copied, err)
	}
	l = read(home, root)
	if len(l.Older) != 0 {
		t.Errorf("still older: %+v", l.Older)
	}
	wantKept(t, l.Check(inst(1), here), "aaaa")
	if err := l.Check(inst(3), here); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(oldPath); err != nil {
		t.Errorf("the older list is gone: %v", err)
	}
	if copied, err := TakeOver(home, root, oldPath, person, noon); err != nil || len(copied) != 0 {
		t.Errorf("a second take over: %v, %v", copied, err)
	}
}

func TestTakeOverRefusals(t *testing.T) {
	home, root := madeWorkspace(t)
	add(t, home, root, inst(1), person)
	other := filepath.Join(home, "other")
	if err := os.MkdirAll(filepath.Join(other, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, from := range map[string]string{
		"a workspace still there": path(home, hostdir.WorkspaceKey(root)),
		"its own list":            path(home, hostdir.WorkspaceKey(other)),
		"any other file":          filepath.Join(home, "protected.json"),
	} {
		if _, err := TakeOver(home, other, from, person, noon); err == nil {
			t.Errorf("%s was taken over", name)
		}
	}
}

// An entry made while the instance's state couldn't be read has no creation time.
// A list of only such entries still counts as this workspace's after a move.
func TestMovedWorkspaceWithoutCreationTimes(t *testing.T) {
	home, old := madeWorkspace(t)
	unread := Facts{Folder: inst(1).Folder}
	add(t, home, old, unread, person)
	oldPath := path(home, hostdir.WorkspaceKey(old))
	root := filepath.Join(home, "new place")
	if err := os.Rename(old, root); err != nil {
		t.Fatal(err)
	}
	l := read(home, root)
	wantKept(t, l.Check(inst(2), these(inst(1), inst(2))), oldPath, "--take-over")
	if err := l.Check(inst(2), these(inst(2))); err != nil {
		t.Errorf("a workspace the list names nothing in: %v", err)
	}
}

// Another workspace's list that can't be read stops removals only while niwa
// can't tell that it's another's.
func TestAnotherWorkspacesDamagedList(t *testing.T) {
	home, root := madeWorkspace(t)
	key := hostdir.WorkspaceKey(filepath.Join(home, "other"))
	p := path(home, key)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, p, "{", 0o600)
	wantKept(t, read(home, root).Check(inst(1), these(inst(1))), p)
	owned := func() map[string]bool { return map[string]bool{key: true} }
	if err := Read(home, root, owned).Check(inst(1), these(inst(1))); err != nil {
		t.Error(err)
	}
}

func TestCheckReason(t *testing.T) {
	for _, r := range []string{"", "  ", "a\nb", "a\u202eb", "\xff", strings.Repeat("a", maxReason+1)} {
		if CheckReason(r) == nil {
			t.Errorf("%q passed", r)
		}
	}
	if err := CheckReason("só cópia, wait for review"); err != nil {
		t.Error(err)
	}
}

// The example a person repairs a list by has to be one niwa reads.
func TestTheGuidesExampleIsAList(t *testing.T) {
	guide, err := os.ReadFile("../../docs/guides/protected-instances.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(guide), "\n## Repairing the list\n")
	_, example, fenced := strings.Cut(section, "```json\n")
	example, _, closed := strings.Cut(example, "```")
	if !found || !fenced || !closed {
		t.Fatal("the guide has no example under Repairing the list")
	}
	f, err := parse([]byte(example))
	if err != nil || len(f.Entries) != 1 {
		t.Fatalf("%d entries, %v", len(f.Entries), err)
	}
	// Each field the guide calls required is, and the others can go.
	for field, required := range map[string]bool{
		"schema": true, "root": true, "entries": true, "instance": true, "by": true, "at": true, "reason": true,
		"name": false, "created": false,
	} {
		var list map[string]any
		if err := json.Unmarshal([]byte(example), &list); err != nil {
			t.Fatal(err)
		}
		delete(list, field)
		if entries, _ := list["entries"].([]any); len(entries) == 1 {
			delete(entries[0].(map[string]any), field)
		}
		data, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parse(data); (err != nil) != required {
			t.Errorf("without %s: %v", field, err)
		}
	}
}

func TestAFailedWriteLeavesTheList(t *testing.T) {
	home, root := madeWorkspace(t)
	add(t, home, root, inst(1), person)
	p := path(home, hostdir.WorkspaceKey(root))
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	full := errors.New("no space left on device")
	prev := syncFile
	t.Cleanup(func() { syncFile = prev })
	syncFile = func(*os.File) error { return full }
	if _, err := Add(home, root, inst(2), entryFor(inst(2), person)); !errors.Is(err, full) {
		t.Errorf("err = %v", err)
	}
	if after, err := os.ReadFile(p); err != nil || string(after) != string(before) {
		t.Errorf("the list changed: %v\n%s", err, after)
	}
	files, err := os.ReadDir(filepath.Dir(p))
	if err != nil || len(files) != 1 {
		t.Errorf("the write left files behind: %v, %v", files, err)
	}
}

// An entry taken off after one move doesn't come back with the next: the first
// list, which still has it, stays taken over.
func TestMovedTwice(t *testing.T) {
	home, first := madeWorkspace(t)
	add(t, home, first, inst(1), person)
	add(t, home, first, inst(2), person)
	move := func(from, name string) string {
		to := filepath.Join(home, name)
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
		if _, err := TakeOver(home, to, path(home, hostdir.WorkspaceKey(from)), person, noon); err != nil {
			t.Fatal(err)
		}
		return to
	}
	second := move(first, "second")
	always := func(Entry) bool { return true }
	off, _, err := Withdraw(home, second, func(e Entry) bool { return e.Matches(inst(1)) }, always, Withdrawal{By: person, At: noon, Reason: "done"})
	if err != nil || len(off) != 1 {
		t.Fatalf("withdrawal: %v, %v", off, err)
	}
	third := move(second, "third")
	here := these(inst(1), inst(2))
	l := read(home, third)
	if err := l.Check(inst(1), here); err != nil {
		t.Errorf("the entry came back: %v", err)
	}
	wantKept(t, l.Check(inst(2), here), inst(2).Folder)
}
