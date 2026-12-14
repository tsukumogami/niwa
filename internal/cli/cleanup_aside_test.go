package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
)

// asideInstance is a directory standing in for an instance, with a .niwa
// directory holding worktrees/<name> for each name, each with one file.
func asideInstance(t *testing.T, names ...string) (string, []removal.Worktree) {
	t.Helper()
	inst := canonicalTempDir(t)
	var wts []removal.Worktree
	for _, n := range names {
		dir := filepath.Join(inst, ".niwa", "worktrees", n)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dir, "file"), n+"\n")
		wts = append(wts, removal.Worktree{Rel: filepath.Join(".niwa", "worktrees", n), WorkTree: dir})
	}
	return inst, wts
}

func TestCleanupAsideNumberAcceptsOnlyTheSuffixesCleanupWrites(t *testing.T) {
	for name, want := range map[string]int{
		"wt.cleanup-aside":     1,
		"wt.cleanup-aside-2":   2,
		"wt.cleanup-aside-99":  99,
		"wt.cleanup-aside-1":   0,
		"wt.cleanup-aside-100": 0,
		"wt.cleanup-aside-02":  0,
		"wt.cleanup-aside-x":   0,
		"wt.cleanup-asidex":    0,
		"other.cleanup-aside":  0,
		"wt":                   0,
	} {
		n, ok := asideNumber("wt", name)
		if ok != (want != 0) || n != want {
			t.Errorf("asideNumber(wt, %s) = %d, %v; want %d", name, n, ok, want)
		}
	}
}

// planAside skips a name a regular file or a symbolic link already takes,
// and moveAside never replaces it.
func TestCleanupAsidePlanSkipsATakenName(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			inst, wts := asideInstance(t, "wt")
			wt := wts[0].WorkTree
			taken := wt + asideSuffix
			if kind == "file" {
				writeTestFile(t, taken, "kept\n")
			} else if err := os.Symlink(filepath.Join(inst, "nowhere"), taken); err != nil {
				t.Fatal(err)
			}
			s, err := planAside(inst, wts)
			if err != nil {
				t.Fatal(err)
			}
			if s.pairs[0].Aside != wt+asideSuffix+"-2" {
				t.Fatalf("aside = %s, want the -2 name", s.pairs[0].Aside)
			}
			if err := s.moveAside(); err != nil {
				t.Fatal(err)
			}
			assertCleanupPath(t, filepath.Join(wt+asideSuffix+"-2", "file"), true)
			if notBack, err := s.restore(); len(notBack) != 0 || err != nil {
				t.Fatalf("restore = %v, %v", notBack, err)
			}
			assertCleanupPath(t, filepath.Join(wt, "file"), true)
			if kind == "file" {
				if data, _ := os.ReadFile(taken); string(data) != "kept\n" {
					t.Errorf("the file at the taken name = %q", data)
				}
			} else if _, err := os.Readlink(taken); err != nil {
				t.Errorf("the link at the taken name: %v", err)
			}
		})
	}
}

// A name something takes between planAside and the move gets the next free
// one, and the journal is rewritten to say so before the rename.
func TestCleanupAsideMoveTakesTheNextNameWhenOneAppears(t *testing.T) {
	inst, wts := asideInstance(t, "wt")
	wt := wts[0].WorkTree
	s, err := planAside(inst, wts)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, wt+asideSuffix, "appeared\n")
	if err := s.moveAside(); err != nil {
		t.Fatal(err)
	}
	if s.pairs[0].Aside != wt+asideSuffix+"-2" {
		t.Fatalf("aside = %s, want the -2 name", s.pairs[0].Aside)
	}
	data, err := os.ReadFile(asideJournalPath(inst))
	if err != nil || !strings.Contains(string(data), asideSuffix+"-2") {
		t.Errorf("journal = %q, %v; want it to name the -2 path", data, err)
	}
	if notBack, err := s.restore(); len(notBack) != 0 || err != nil {
		t.Fatalf("restore = %v, %v", notBack, err)
	}
	assertCleanupPath(t, asideJournalPath(inst), false)
}

// Every name taken is a move failure: nothing moves and no journal is left.
func TestCleanupAsidePlanRunsOutOfNames(t *testing.T) {
	inst, wts := asideInstance(t, "wt")
	wt := wts[0].WorkTree
	for n := 1; n <= asideMaxSuffix; n++ {
		writeTestFile(t, filepath.Join(filepath.Dir(wt), asideName("wt", n)), "x")
	}
	if _, err := planAside(inst, wts); err == nil {
		t.Fatal("planAside found a name with all of them taken")
	}
}

// The journal is written with mode 0600 and lists every pair.
func TestCleanupAsideJournalIsPrivate(t *testing.T) {
	inst, wts := asideInstance(t, "a", "b")
	s, err := planAside(inst, wts)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.moveAside(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(asideJournalPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("journal mode = %v, want 0600", info.Mode().Perm())
	}
	if notBack, err := s.restore(); len(notBack) != 0 || err != nil {
		t.Fatalf("restore = %v, %v", notBack, err)
	}
	assertCleanupPath(t, asideJournalPath(inst), false)
}

// restore tries every pair even when an earlier one can't go back, and the
// journal then lists only the pairs not back.
func TestCleanupAsideRestoreTriesEveryPair(t *testing.T) {
	inst, wts := asideInstance(t, "a", "b")
	s, err := planAside(inst, wts)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.moveAside(); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, wts[0].WorkTree, "in the way\n")
	notBack, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if len(notBack) != 1 || notBack[0].Original != wts[0].WorkTree {
		t.Fatalf("notBack = %+v, want only a", notBack)
	}
	assertCleanupPath(t, filepath.Join(wts[1].WorkTree, "file"), true)
	var j asideJournal
	data, _ := os.ReadFile(asideJournalPath(inst))
	if err := json.Unmarshal(data, &j); err != nil || len(j.Pairs) != 1 || j.Pairs[0] != notBack[0] {
		t.Errorf("journal = %q, %v; want only a's pair", data, err)
	}
}

// A move that fails puts back the worktrees already moved and says so.
func TestCleanupAsideMoveFailurePutsBackWhatMoved(t *testing.T) {
	inst, wts := asideInstance(t, "a", "b")
	s, err := planAside(inst, wts)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	prev := asideRenameFunc
	asideRenameFunc = func(fromDir int, from string, toDir int, to string) error {
		calls++
		if calls == 2 {
			return errors.New("injected")
		}
		return prev(fromDir, from, toDir, to)
	}
	t.Cleanup(func() { asideRenameFunc = prev })
	err = s.moveAside()
	var me *asideMoveError
	if !errors.As(err, &me) || len(me.notBack) != 0 {
		t.Fatalf("moveAside = %v, want a move error with every worktree back", err)
	}
	for _, w := range wts {
		assertCleanupPath(t, filepath.Join(w.WorkTree, "file"), true)
	}
	assertCleanupPath(t, asideJournalPath(inst), false)
}

// recoverAside refuses a journal it won't act on, naming only the journal,
// and moves nothing.
func TestCleanupAsideRecoverRefusesAJournalItWontTrust(t *testing.T) {
	inst, wts := asideInstance(t, "wt")
	wt := wts[0].WorkTree
	pair := func(o, a string) string {
		return fmt.Sprintf(`{"version":1,"pairs":[{"original":%q,"aside":%q}]}`, o, a)
	}
	many := `{"version":1,"pairs":[` + strings.TrimSuffix(strings.Repeat(fmt.Sprintf(`{"original":%q,"aside":%q},`, wt, wt+asideSuffix), asideJournalMaxPairs+1), ",") + `]}`
	for name, body := range map[string]string{
		"version 2":       fmt.Sprintf(`{"version":2,"pairs":[{"original":%q,"aside":%q}]}`, wt, wt+asideSuffix),
		"too many pairs":  many,
		"too big":         `{"version":1,"pairs":[],"pad":"` + strings.Repeat("x", asideJournalMaxBytes) + `"}`,
		"relative":        pair("wt", "wt"+asideSuffix),
		"other parent":    pair(wt, filepath.Join(inst, "wt"+asideSuffix)),
		"wrong aside":     pair(wt, wt+".other"),
		"bad number":      pair(wt, wt+asideSuffix+"-1"),
		"instance itself": pair(inst, inst+asideSuffix),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.Rename(wt, wt+asideSuffix); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Rename(wt+asideSuffix, wt) })
			writeTestFile(t, asideJournalPath(inst), body)
			err := recoverAside(inst)
			var re *asideRecoverError
			if !errors.As(err, &re) || !strings.Contains(re.detail, asideShow(asideJournalPath(inst))) {
				t.Fatalf("recoverAside = %v, want a refusal naming the journal", err)
			}
			assertCleanupPath(t, wt+asideSuffix, true)
		})
	}
}

// A journal that is a symbolic link isn't read.
func TestCleanupAsideRecoverRefusesAJournalLink(t *testing.T) {
	inst, wts := asideInstance(t, "wt")
	wt := wts[0].WorkTree
	real := filepath.Join(inst, "real.json")
	writeTestFile(t, real, fmt.Sprintf(`{"version":1,"pairs":[{"original":%q,"aside":%q}]}`, wt, wt+asideSuffix))
	if err := os.Symlink(real, asideJournalPath(inst)); err != nil {
		t.Fatal(err)
	}
	var re *asideRecoverError
	if err := recoverAside(inst); !errors.As(err, &re) {
		t.Fatalf("recoverAside = %v, want a refusal", err)
	}
}

// With no journal and nothing moved aside, recovery does nothing; a file
// with a moved-aside name isn't a moved worktree.
func TestCleanupAsideRecoverWithNothingToDo(t *testing.T) {
	inst, wts := asideInstance(t, "wt")
	writeTestFile(t, wts[0].WorkTree+asideSuffix, "a file\n")
	if err := recoverAside(inst); err != nil {
		t.Fatalf("recoverAside = %v", err)
	}
	if _, err := os.Lstat(asideJournalPath(inst)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a journal appeared: %v", err)
	}
}
