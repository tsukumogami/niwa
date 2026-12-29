package mirror

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// byHandSection is what the guide says about making one clone independent by hand.
func byHandSection(t *testing.T) string {
	t.Helper()
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "reference-clones.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(guide), "\n### Making one clone independent by hand\n")
	if !ok {
		t.Fatal("the guide has no section on making one clone independent by hand")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

// byHandBlock is the one block of commands in the section that contains word, so
// what the guide says is what these tests run.
func byHandBlock(t *testing.T, word string) string {
	t.Helper()
	var found []string
	rest := byHandSection(t)
	for {
		_, after, ok := strings.Cut(rest, "\n```sh\n")
		if !ok {
			break
		}
		block, tail, ok := strings.Cut(after, "\n```\n")
		if !ok {
			t.Fatal("a block of commands in the section doesn't end")
		}
		if strings.Contains(block, word) {
			found = append(found, block)
		}
		rest = "\n" + tail
	}
	if len(found) != 1 {
		t.Fatalf("the section has %d blocks of commands with %q, want 1", len(found), word)
	}
	return found[0]
}

// byHandSteps is the commands that make a clone independent.
func byHandSteps(t *testing.T) string {
	t.Helper()
	return byHandBlock(t, "repack")
}

// runByHand runs steps in clone as a person would in a shell, with before put in
// front of them.
func runByHand(t *testing.T, clone, before, steps string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", "-c", before+steps)
	cmd.Dir = clone
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	cmd.Env = append(cmd.Env, noMaintenanceEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// requireStillBorrows checks that clone has its alternates file under its own name
// and reads its whole history.
func requireStillBorrows(t *testing.T, clone string) {
	t.Helper()
	info := filepath.Join(clone, ".git", "objects", "info")
	if _, err := os.Stat(filepath.Join(info, "alternates")); err != nil {
		t.Errorf("the alternates file isn't there: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(info, hostdir.AlternatesAside)); err == nil {
		t.Errorf("%s was left behind", hostdir.AlternatesAside)
	}
	requireReadsAll(t, clone)
}

// A clone made independent by hand reads its history, unpushed work included,
// once it's copied away and the workspace's mirrors are gone.
func TestByHand_ACopiedCloneOutlivesTheMirrors(t *testing.T) {
	f := newDissociateFixture(t)
	clone := f.clones[0]
	requireBorrowsOnly(t, clone)
	writeFile(t, filepath.Join(clone, "mine.txt"), "unpushed\n")
	testGit(t, clone, "add", "mine.txt")
	testGit(t, clone, "commit", "--quiet", "-m", "unpushed")

	if out, err := runByHand(t, clone, "", byHandSteps(t)); err != nil {
		t.Fatalf("the guide's commands: %v\n%s", err, out)
	}
	requireNoAlternatesFiles(t, clone)
	away := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(away, os.DirFS(clone)); err != nil {
		t.Fatal(err)
	}
	f.deleteMirrors(t)
	requireReadsAll(t, away)
	if got := testGit(t, away, "log", "--format=%s"); got != "unpushed\nb.txt\na.txt" {
		t.Errorf("the copy's history is %q", got)
	}
}

// A repack that can't write leaves the clone borrowing and readable.
func TestByHand_AFailedRepackLeavesTheCloneReadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only folder")
	}
	f := newDissociateFixture(t)
	clone := f.clones[0]
	pack := filepath.Join(clone, ".git", "objects", "pack")
	if err := os.Chmod(pack, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(pack, 0o755) })

	if out, err := runByHand(t, clone, "", byHandSteps(t)); err == nil {
		t.Errorf("the commands say they worked:\n%s", out)
	}
	requireStillBorrows(t, clone)
}

// A repack that left something out fails the check, and the alternates file goes
// back.
func TestByHand_AFailedCheckPutsTheFileBack(t *testing.T) {
	f := newDissociateFixture(t)
	clone := f.clones[0]
	// The shell's own git stands in for a repack that copies nothing.
	const noRepack = `git() { [ "$1" = repack ] || command git "$@"; }` + "\n"
	if out, err := runByHand(t, clone, noRepack, byHandSteps(t)); err == nil {
		t.Errorf("the commands say they worked:\n%s", out)
	}
	requireStillBorrows(t, clone)
}

// When the commands stopped after the alternates file was set aside, the part the
// guide names finishes them: the file goes if the check passes, and else goes back.
func TestByHand_FinishesAfterAnInterruption(t *testing.T) {
	const from, to = "if git fsck", "fi"
	if says := "run only the\npart from `" + from + "` to `" + to + "`"; !strings.Contains(byHandSection(t), says) {
		t.Fatalf("the guide doesn't say %q", says)
	}
	steps := byHandSteps(t)
	first, part, ok := strings.Cut(steps, "\n"+from)
	if part = from + part; !ok || !strings.HasSuffix(part, "\n"+to) {
		t.Fatalf("the guide's commands have no part from %q to %q:\n%s", from, to, steps)
	}
	copied := strings.TrimSuffix(first, "&&")
	_, moveOnly, ok := strings.Cut(copied, "&&\n")
	if !ok || !strings.HasPrefix(moveOnly, "mv ") {
		t.Fatalf("the guide's commands don't set the file aside right before the check:\n%s", steps)
	}

	t.Run("the check passes", func(t *testing.T) {
		f := newDissociateFixture(t)
		clone := f.clones[0]
		if out, err := runByHand(t, clone, "", copied); err != nil {
			t.Fatalf("the commands before the check: %v\n%s", err, out)
		}
		if out, err := runByHand(t, clone, "", part); err != nil {
			t.Fatalf("the part from the check on: %v\n%s", err, out)
		}
		requireNoAlternatesFiles(t, clone)
		f.deleteMirrors(t)
		requireReadsAll(t, clone)
	})
	t.Run("the check fails", func(t *testing.T) {
		f := newDissociateFixture(t)
		clone := f.clones[0]
		if out, err := runByHand(t, clone, "", moveOnly); err != nil {
			t.Fatalf("setting the file aside: %v\n%s", err, out)
		}
		if out, err := runByHand(t, clone, "", part); err == nil {
			t.Errorf("the part from the check on says it worked:\n%s", out)
		}
		requireStillBorrows(t, clone)
	})
}

// The copy of a clone holds the unpushed commits of its linked worktrees, that of one
// on a detached HEAD once it got a branch, and still does when git has dropped the
// entries of worktrees it can't find. The guide has the branch come before the copy.
func TestByHand_ACopiedCloneKeepsItsWorktreesCommits(t *testing.T) {
	section := byHandSection(t)
	rest := section
	for _, says := range []string{"first run\n`git branch <name>` in it", "copy it too", "`git rev-parse --git-common-dir`"} {
		var ok bool
		if _, rest, ok = strings.Cut(rest, says); !ok {
			t.Fatalf("the guide doesn't say %q, or not in this order", says)
		}
	}
	f := newDissociateFixture(t)
	clone := f.clones[0]
	trees := t.TempDir()
	onBranch, detached := filepath.Join(trees, "on-branch"), filepath.Join(trees, "detached")
	testGit(t, clone, "worktree", "add", "--quiet", "-b", "topic", onBranch)
	testGit(t, clone, "worktree", "add", "--quiet", "--detach", detached)
	var commits []string
	for _, dir := range []string{onBranch, detached} {
		name := filepath.Base(dir)
		writeFile(t, filepath.Join(dir, name+".txt"), name+"\n")
		testGit(t, dir, "add", name+".txt")
		testGit(t, dir, "commit", "--quiet", "-m", name)
		commits = append(commits, testGit(t, dir, "rev-parse", "HEAD"))
		if got, want := testGit(t, dir, "rev-parse", "--path-format=absolute", "--git-common-dir"), testGit(t, clone, "rev-parse", "--absolute-git-dir"); got != want {
			t.Fatalf("the common git directory of %s is %s, want %s", name, got, want)
		}
	}
	testGit(t, detached, "branch", "kept")

	if out, err := runByHand(t, clone, "", byHandSteps(t)); err != nil {
		t.Fatalf("the guide's commands: %v\n%s", err, out)
	}
	away := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(away, os.DirFS(clone)); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{clone, trees} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	f.deleteMirrors(t)
	testGit(t, away, "worktree", "prune", "--expire", "now")
	testGit(t, away, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	testGit(t, away, "gc", "--quiet", "--prune=now")
	for _, c := range commits {
		testGit(t, away, "cat-file", "-e", c+"^{commit}")
	}
	requireReadsAll(t, away)
}

// The guide's search lists a clone elsewhere that borrows from one in the directory,
// and no other. Made independent the same way, that clone outlives the move.
func TestByHand_TheSearchFindsAClonesBorrower(t *testing.T) {
	const placeholder = "<directory name>"
	search := byHandBlock(t, "find ")
	if !strings.Contains(search, placeholder) {
		t.Fatalf("the guide's search has no %q to fill in:\n%s", placeholder, search)
	}
	f := newDissociateFixture(t)
	home := t.TempDir()
	dir := filepath.Join(home, "ws", "to-move")
	inner := filepath.Join(dir, "app")
	if err := os.CopyFS(inner, os.DirFS(f.clones[0])); err != nil {
		t.Fatal(err)
	}
	requireStillBorrows(t, inner)
	borrower := filepath.Join(home, "else where", "borrower")
	if err := os.MkdirAll(filepath.Dir(borrower), 0o755); err != nil {
		t.Fatal(err)
	}
	testGit(t, home, "clone", "--quiet", "--shared", inner, borrower)

	out, err := runByHand(t, home, "HOME='"+home+"'\n", strings.ReplaceAll(search, placeholder, filepath.Base(dir)))
	if err != nil {
		t.Fatalf("the guide's search: %v\n%s", err, out)
	}
	if want := filepath.Join(borrower, ".git", "objects", "info", "alternates"); strings.TrimSpace(out) != want {
		t.Errorf("the search lists\n%s\nwant only %s", out, want)
	}
	if out, err := runByHand(t, borrower, "", byHandSteps(t)); err != nil {
		t.Fatalf("the guide's commands: %v\n%s", err, out)
	}
	if err := os.Rename(dir, filepath.Join(t.TempDir(), "moved")); err != nil {
		t.Fatal(err)
	}
	requireReadsAll(t, borrower)
}

// The guide's search finds a borrowing clone where the home directory is a symbolic
// link. find doesn't follow one it is given to start at, and then lists nothing.
func TestByHand_TheSearchFindsABorrowerBelowALinkedHome(t *testing.T) {
	search := byHandBlock(t, "find ")
	f := newDissociateFixture(t)
	inner := f.clones[0]
	base := t.TempDir()
	mkdir(t, filepath.Join(base, "disk"))
	testGit(t, base, "clone", "--quiet", "--shared", inner, filepath.Join(base, "disk", "borrower"))
	home := filepath.Join(base, "home")
	if err := os.Symlink(filepath.Join(base, "disk"), home); err != nil {
		t.Fatal(err)
	}
	lists := func(search string) string {
		t.Helper()
		out, err := runByHand(t, base, "HOME='"+home+"'\n", strings.ReplaceAll(search, "<directory name>", filepath.Base(inner)))
		if err != nil {
			t.Fatalf("the search: %v\n%s", err, out)
		}
		return strings.TrimSpace(out)
	}
	want := filepath.Join(home, "borrower", ".git", "objects", "info", "alternates")
	if got := lists(search); got != want {
		t.Errorf("where the home directory is a symbolic link, the guide's search lists %q, want %q", got, want)
	}
	if got := lists(strings.Replace(search, "find ~/ ", "find ~ ", 1)); got != "" {
		t.Errorf("without the slash the search lists %q, so the guide's reason for it is wrong", got)
	}
}

// deletedBranchBorrower makes a clone elsewhere that borrows from clone and whose
// branch needs a commit clone's own branches, tags and reflogs no longer hold.
func deletedBranchBorrower(t *testing.T, clone string) (borrower string) {
	t.Helper()
	first := testGit(t, clone, "rev-parse", "--abbrev-ref", "HEAD")
	testGit(t, clone, "switch", "--quiet", "-c", "side")
	writeFile(t, filepath.Join(clone, "side.txt"), "side\n")
	testGit(t, clone, "add", "side.txt")
	testGit(t, clone, "commit", "--quiet", "-m", "side")
	borrower = filepath.Join(t.TempDir(), "borrower")
	testGit(t, clone, "clone", "--quiet", "--shared", clone, borrower)
	testGit(t, clone, "switch", "--quiet", first)
	testGit(t, clone, "repack", "--quiet", "-a", "-d", "-l")
	testGit(t, clone, "branch", "--quiet", "-D", "side")
	testGit(t, clone, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	requireReadsAll(t, borrower)
	return borrower
}

// A clone elsewhere that needs a commit of a deleted branch of the clone it borrows
// from keeps its whole history in the guide's order, and loses it in the other one
// and when niwa dissociate runs first.
func TestByHand_ClonesElsewhereComeFirst(t *testing.T) {
	steps := byHandSteps(t)
	run := func(t *testing.T, clone string) {
		t.Helper()
		if out, err := runByHand(t, clone, "", steps); err != nil {
			t.Fatalf("the guide's commands in %s: %v\n%s", clone, err, out)
		}
	}
	requireLost := func(t *testing.T, borrower string) {
		t.Helper()
		if out, err := runByHand(t, borrower, "", "git log --oneline"); err == nil {
			t.Errorf("the clone elsewhere still reads its history, so the guide's reason for the order is wrong:\n%s", out)
		}
		if out, err := runByHand(t, borrower, "", steps); err == nil {
			t.Errorf("the clone elsewhere can still be made independent:\n%s", out)
		}
	}

	t.Run("the guide's order", func(t *testing.T) {
		f := newDissociateFixture(t)
		borrower := deletedBranchBorrower(t, f.clones[0])
		run(t, borrower)
		run(t, f.clones[0])
		requireNoAlternatesFiles(t, borrower)
		requireReadsAll(t, borrower)
		if got := testGit(t, borrower, "log", "--format=%s"); got != "side\nb.txt\na.txt" {
			t.Errorf("the history of the clone elsewhere is %q", got)
		}
	})
	t.Run("the other order", func(t *testing.T) {
		f := newDissociateFixture(t)
		borrower := deletedBranchBorrower(t, f.clones[0])
		run(t, f.clones[0])
		requireLost(t, borrower)
	})
	// One borrows from the clone in the directory, and a second one from that one. The
	// guide's search for the directory's name finds only the one.
	chain := func(t *testing.T) (inside, one, second string) {
		t.Helper()
		inside = newDissociateFixture(t).clones[0]
		one = filepath.Join(t.TempDir(), "one")
		testGit(t, inside, "clone", "--quiet", "--shared", inside, one)
		second = deletedBranchBorrower(t, one)
		names, err := os.ReadFile(filepath.Join(second, ".git", "objects", "info", "alternates"))
		if err != nil || strings.Contains(string(names), inside) || !strings.Contains(string(names), one) {
			t.Fatalf("the second clone's file names %q (%v), want only %s", names, err, one)
		}
		return inside, one, second
	}
	t.Run("the guide's order in a chain", func(t *testing.T) {
		inside, one, second := chain(t)
		run(t, second)
		run(t, one)
		run(t, inside)
		requireReadsAll(t, one)
		requireReadsAll(t, second)
	})
	t.Run("a chain without its last clone first", func(t *testing.T) {
		_, one, second := chain(t)
		run(t, one)
		requireLost(t, second)
	})
	t.Run("niwa dissociate first", func(t *testing.T) {
		f := newDissociateFixture(t)
		borrower := deletedBranchBorrower(t, f.clones[0])
		if _, err := f.run(t); err != nil {
			t.Fatal(err)
		}
		requireLost(t, borrower)
	})
}

// Each guide that sends a person to these commands says which clones come first.
func TestByHand_TheGuidesSayTheOrder(t *testing.T) {
	for file, all := range map[string][]string{
		"reference-clones.md": {
			"Before you run it, look for clones elsewhere that borrow from one in the instance, and make those independent first",
			"Make each of them independent first, before you run the commands below in the clone it borrows from.",
			"search for that one's directory name in the same way, and begin with the clone no other borrows from.",
		},
		"half-made-and-half-removed.md":  {"Before you move it, make the git clones elsewhere that borrow from one in it independent, and only then its own"},
		"ephemeral-session-instances.md": {"before you move it, those elsewhere first."},
	} {
		guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", file))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(guide)), " ")
		for _, says := range all {
			if !strings.Contains(text, says) {
				t.Errorf("%s doesn't say %q", file, says)
			}
		}
	}
}
