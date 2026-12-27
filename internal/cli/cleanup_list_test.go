package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// shownLines are the names the prompt of a confirmed cleanup lists, one a
// line, with the code typed and the session removed.
func shownLines(t *testing.T, f *confirmCleanupFixture) []string {
	t.Helper()
	tty := withTerminal("abcd2345\n")
	f.removed(t, confirmDiscardFlags...)
	shown := tty.shown.String()
	t.Logf("the prompt:\n%s", shown)
	if strings.Contains(shown, " more") || strings.Contains(shown, "[redacted") {
		t.Error("the prompt leaves something out")
	}
	var names []string
	for _, line := range strings.Split(shown, "\n") {
		if name, ok := strings.CutPrefix(line, "    "); ok {
			names = append(names, name)
		}
	}
	return names
}

// listedOnce checks that names has each of want exactly once.
func listedOnce(t *testing.T, names, want []string) {
	t.Helper()
	for _, w := range want {
		n := 0
		for _, name := range names {
			if name == w {
				n++
			}
		}
		if n != 1 {
			t.Errorf("the prompt lists %q %d times, want once", w, n)
		}
	}
}

// commitFile commits a line more in dir's work.txt and returns the line the
// prompt names the commit by.
func commitFile(t *testing.T, dir, subject string) string {
	t.Helper()
	path := filepath.Join(dir, "work.txt")
	before, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	writeTestFile(t, path, string(before)+subject+"\n")
	passGit(t, dir, "add", "work.txt")
	passGit(t, dir, "commit", "-q", "--allow-empty-message", "-m", subject)
	return fmt.Sprintf("commit %s %q", gitSays(t, dir, "rev-parse", "HEAD")[:12], subject)
}

// Every commit is listed, not only the newest of its line, wherever the only
// ref to it is: a branch, a tag, a worktree's or a job repository's HEAD, a
// stash, a log.
func TestCleanupList_EveryCommit(t *testing.T) {
	f, p := newDiscardCleanup(t)
	want := []string{fmt.Sprintf("commit %s %q", gitSays(t, p.worktree, "rev-parse", "side")[:12], "only here"), "branch side (isn't pushed)"}
	three := func(dir, subject string) {
		for i := range 3 {
			want = append(want, commitFile(t, dir, fmt.Sprintf("%s %d", subject, i)))
		}
		// git writes no line for the subject of these.
		want = append(want, commitFile(t, dir, ""), commitFile(t, dir, ""))
	}
	for where, dir := range map[string]string{"clone": p.clone, "job": p.scratch} {
		main := gitSays(t, dir, "rev-parse", "HEAD")
		passGit(t, dir, "checkout", "-q", "-b", where+"-branch")
		three(dir, where+" branch")
		want = append(want, "branch "+where+"-branch (isn't pushed)")

		passGit(t, dir, "checkout", "-q", "--detach", main)
		three(dir, where+" tag")
		passGit(t, dir, "tag", where+"-tag")
		want = append(want, "tag "+where+"-tag")

		passGit(t, dir, "checkout", "-q", "--detach", main)
		three(dir, where+" stash")
		writeTestFile(t, filepath.Join(dir, "work.txt"), "stashed\n")
		passGit(t, dir, "stash", "push", "-q", "-m", "kept \"aside\"", "--", "work.txt")
		want = append(want, `stash@{0} "On (no branch): kept \"aside\""`)

		passGit(t, dir, "checkout", "-q", "--detach", main)
		three(dir, where+" log")
		passGit(t, dir, "checkout", "-q", "--detach", main)
		three(dir, where+" HEAD")
		want = append(want, "HEAD at commit "+gitSays(t, dir, "rev-parse", "HEAD")[:12])
	}
	// Both clones have a stash of the same name and message.
	stash := `stash@{0} "On (no branch): kept \"aside\""`
	names := shownLines(t, f)
	if i := slices.Index(names, stash); i >= 0 {
		names = slices.Delete(names, i, i+1)
	}
	listedOnce(t, names, slices.Compact(slices.Sorted(slices.Values(want))))
	for _, name := range names {
		if strings.Contains(name, "on the remote") {
			t.Errorf("the prompt lists a commit the remote has: %s", name)
		}
	}
}

// A folder that goes whole is listed by its files, each once however many
// checks found it.
func TestCleanupList_EveryFileOnce(t *testing.T) {
	f, p := newDiscardCleanup(t)
	path := sessionlist.WorkspaceConfigPath(f.root)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	setting := `confirm_session = "koto"`
	writeTestFile(t, path, strings.Replace(string(data), setting, setting+"\nignored_files = \"unique\"\njob_scratch = \"unique\"\n[[session.removal.unique]]\npattern = \"results/\"\nreview = \"kept\"", 1))
	writeTestFile(t, filepath.Join(p.clone, ".git", "info", "exclude"), "data/\n")
	rel, err := filepath.Rel(p.inst, p.clone)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, name := range []string{
		filepath.Join(rel, "data", "set-a.csv"),
		filepath.Join(rel, "data", "deep", "set-b.csv"),
		filepath.Join(rel, "results", "one.txt"),
		filepath.Join(rel, "new", "folder", "two.txt"),
		filepath.Join(".niwa", "notes", "plan-a.txt"),
		filepath.Join(".niwa", "notes", "plan-b.txt"),
	} {
		writeTestFile(t, filepath.Join(p.inst, name), "x\n")
		want = append(want, name)
	}
	for _, name := range []string{"tmp/deep/three.txt", "results/four.txt"} {
		writeTestFile(t, filepath.Join(p.jobDir, name), "x\n")
		want = append(want, filepath.Join(p.jobDir, name))
	}
	// A tracked file that changed, and one that is gone.
	passGit(t, p.worktree, "rm", "-q", "side.txt")
	writeTestFile(t, filepath.Join(p.clone, "pushed.txt"), "changed\n")
	want = append(want, filepath.Join("linked", "side.txt"), filepath.Join(rel, "pushed.txt"))
	for _, dir := range []string{rel, "linked", ".", "loose"} {
		want = append(want, filepath.Join(dir, "seen.txt"))
	}
	want = append(want, filepath.Join(p.scratch, "seen.txt"))
	listedOnce(t, shownLines(t, f), want)
}

// Names are shown as they are, though a refusal hides what may be a secret,
// and one that could change what the terminal shows is quoted.
func TestCleanupList_NamesAsTheyAre(t *testing.T) {
	f, p := newDiscardCleanup(t)
	var want []string
	for _, n := range []string{"2", "3"} {
		file := "UserAuthenticationServiceV" + n + "IntegrationTest.java"
		branch := "feature/PROJ" + n + "AddRetryLogicToTheUploaderService"
		writeTestFile(t, filepath.Join(p.inst, file), "x\n")
		passGit(t, p.clone, "checkout", "-q", "--no-track", "-b", branch, "origin/main")
		want = append(want, file, "branch "+branch+" (isn't pushed)", commitFile(t, p.clone, "Token011CUxYz8KpQvR3nTqWm"+n))
	}
	writeTestFile(t, filepath.Join(p.inst, "a\x1b[2Kb.txt"), "x\n")
	writeTestFile(t, filepath.Join(p.inst, "a\u202eb.txt"), "x\n")
	writeTestFile(t, filepath.Join(p.inst, "a\n    b.txt"), "x\n")
	want = append(want, `"a\x1b[2Kb.txt"`, `"a\u202eb.txt"`, `"a\n    b.txt"`)

	// The same in a branch, a tag, a commit's subject and a stash's message.
	passGit(t, p.clone, "checkout", "-q", "--no-track", "-b", "a\u202eb", "origin/main")
	commitFile(t, p.clone, "sub\x1b[2Aject\r\u202e")
	want = append(want, `"branch a\u202eb (isn't pushed)"`,
		"commit "+gitSays(t, p.clone, "rev-parse", "HEAD")[:12]+` "sub\x1b[2Aject\r\u202e"`)
	passGit(t, p.clone, "tag", "t\u202eg")
	want = append(want, `"tag t\u202eg"`)
	writeTestFile(t, filepath.Join(p.clone, "work.txt"), "stashed\n")
	passGit(t, p.clone, "stash", "push", "-q", "-m", "me\x1b[2Ass", "--", "work.txt")
	names := shownLines(t, f)
	listedOnce(t, names, want)
	if !slices.ContainsFunc(names, func(n string) bool {
		return strings.HasPrefix(n, "stash@{0} ") && strings.Contains(n, `me\x1b[2Ass`)
	}) {
		t.Error("the prompt doesn't spell out the escape sequence in the stash's message")
	}
}

// However long the list is, all of it is written, and how many of each kind
// it holds stands right above the code.
func TestCleanupList_ALongListIsCountedAboveTheCode(t *testing.T) {
	f, p := newDiscardCleanup(t)
	const files, commits = 3000, 200
	var want []string
	for i := range files {
		name := fmt.Sprintf("many/%04d.txt", i)
		writeTestFile(t, filepath.Join(p.inst, name), "x\n")
		want = append(want, name)
	}
	passGit(t, p.clone, "checkout", "-q", "--no-track", "-b", "long", "origin/main")
	for i := range commits {
		want = append(want, commitFile(t, p.clone, fmt.Sprintf("number %d", i)))
	}
	tty := withTerminal("abcd2345\n")
	f.removed(t, confirmDiscardFlags...)
	lines := strings.Split(tty.shown.String(), "\n")
	var names []string
	for _, line := range lines {
		names = append(names, strings.TrimPrefix(line, "    "))
	}
	listedOnce(t, names, want)
	// The fixture has a branch with a commit, and seven files, of its own; the
	// one it staged in the clone went into the first commit here.
	sum := fmt.Sprintf("In all this deletes 2 branches, %d commits, %d files.", commits+1, files+7)
	if n := len(lines); n < 2 || !strings.HasPrefix(lines[n-2], sum) || !strings.HasPrefix(lines[n-1], "type abcd2345") {
		t.Errorf("the prompt ends with %q, want %q and the code", lines[max(0, len(lines)-2):], sum)
	}
}

// What niwa can't read it can't list, so nobody is asked for a code: a
// repository whose configuration names a program, a worktree outside the
// instance, and what was staged in a worktree whose folder is gone.
func TestCleanupList_WhatNothingReadsStops(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, p discardPlaces){
		"a program in the configuration": func(t *testing.T, p discardPlaces) {
			passGit(t, p.scratch, "config", "core.fsmonitor", "/bin/false")
		},
		"a worktree outside the instance": func(t *testing.T, p discardPlaces) {
			passGit(t, p.clone, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "elsewhere"))
		},
		"a worktree whose folder is gone": func(t *testing.T, p discardPlaces) {
			gone := filepath.Join(p.inst, "gone")
			passGit(t, p.clone, "worktree", "add", "-q", "--detach", gone)
			writeTestFile(t, filepath.Join(gone, "staged.txt"), "x\n")
			passGit(t, gone, "add", "staged.txt")
			if err := os.RemoveAll(gone); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, p := newDiscardCleanup(t)
			spoil(t, p)
			openTerminalFunc = func() (io.ReadWriteCloser, error) {
				t.Error("a code was asked for")
				return nil, errors.New("no terminal in this test")
			}
			out, _, err := f.run(t, append([]string{"--json"}, append(confirmDiscardFlags, tgtAlpha.handle)...)...)
			if err == nil {
				t.Fatalf("cleanup went through: %s", out)
			}
			if detail := refusalDetail(t, out); !strings.Contains(detail, "it can't list") {
				t.Errorf("detail = %s", detail)
			}
			assertUnitKept(t, f.cleanupFixture, tgtAlpha)
		})
	}
}

// A finding of the scan is shown only for what no check before it named.
func TestCleanupList_ScanFindings(t *testing.T) {
	commit := func(id, subject string) workspace.Commit {
		return workspace.Commit{ID: strings.Repeat(id, 40), Subject: subject}
	}
	r := newHandRefusal("alpha", workspace.InstanceScan{Repos: []workspace.RepoScan{{Name: "public/app", Losses: []workspace.Loss{
		{Kind: workspace.LossUnlanded, Branch: "known", Detail: "1 commit not on origin/main", Commits: []workspace.Commit{commit("a", "first")}},
		{Kind: workspace.LossUnlanded, Branch: "merged", Detail: "2 commits not on origin/main", Commits: []workspace.Commit{commit("b", "second"), commit("a", "first")}},
		{Kind: workspace.LossDetachedOrphan, Path: "linked", Detail: "1 commit not on origin/main", Commits: []workspace.Commit{commit("c", "third")}},
		{Kind: workspace.LossStash, Detail: "2 stash entries"},
	}}}}, removal.Verdict{Checks: []removal.Check{{
		Name: removal.CheckRepository, Class: removal.KeepHeld, Paths: []string{"public/app"},
		Evidence: "public/app: commits the clone URL does not show: branch known", What: "public/app: commits the clone URL does not show",
		Listed: []removal.Listed{
			{Key: removal.RefKey("public/app", "refs/heads/known"), Text: "branch known"},
			{Key: removal.CommitKey(strings.Repeat("a", 40)), Text: "commit aaaaaaaaaaaa \"first\""},
			{Key: removal.StashKey("public/app", "stash@{0}"), Text: "stash@{0} \"one\""},
		},
	}}})
	s := &cleanupSeen{dir: "/inst", waived: append(r.waivedItems(), waivedItem{Waived: release.Waived{Check: "hold"}, what: "a hold marker", paths: []string{".niwa/dispatch-retain"}})}
	_, got, _ := strings.Cut(s.lines(), ":\n")
	want := `  repository check: public/app: commits the clone URL does not show
    branch known
    commit aaaaaaaaaaaa "first"
    stash@{0} "one"
  repository check: public/app: 2 commits not on origin/main
    branch merged
    commit bbbbbbbbbbbb "second"
  repository check: linked: detached HEAD: 1 commit not on origin/main
    commit cccccccccccc "third"
  hold check: a hold marker
    .niwa/dispatch-retain
In all this deletes 2 branches, 1 stash, 3 commits, 1 other item. Every one is listed above: scroll up to read them. Anything but the code removes nothing.
`
	if got != want {
		t.Errorf("the list is\n%swant\n%s", got, want)
	}
}

// Work that arrives while a cleanup runs that had nothing to list isn't
// promised to go unseen.
func TestCleanupList_LateWorkWithNothingListed(t *testing.T) {
	f := newConfirmCleanup(t)
	f.answer(t, "printf '%s' '"+kotoAnchorWithRun+"'")
	atTheFlip(t, func() { putLate(t, filepath.Join(f.inst, "loose.txt")) })
	out, _, err := f.run(t, append([]string{"--json"}, append(confirmDiscardFlags, tgtAlpha.handle)...)...)
	if err == nil {
		t.Fatalf("cleanup went through: %s", out)
	}
	if detail := refusalDetail(t, out); !strings.Contains(detail, cleanupLateUnlistedWayOut) {
		t.Errorf("detail = %s", detail)
	}
	assertUnitKept(t, f.cleanupFixture, tgtAlpha)
}
