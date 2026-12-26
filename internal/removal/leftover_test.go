package removal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// historyHelpers are the shell functions the histories are written with. Each
// starts on a branch topic at the remote's main.
const historyHelpers = `set -e
put() { echo "$2" >"$1"; git add "$1"; }
save() { git push -q -f origin topic; }
advance() { git checkout -q main; put "$1" "$1"; git commit -qm "main $1"; git push -q origin main; git checkout -q topic; }
two() { put a.txt one; git commit -qm one; put a.txt two; put b.txt b; git commit -qm two; }
squash() { git checkout -q main; git merge -q --squash topic >/dev/null; git commit -qm "topic (#1)"; }
drop() { git push -q origin main; git branch -q -D topic; }
others() { git clone -q "$REMOTE" "$OTHER-2"; cd "$OTHER-2"; }
git checkout -q -b topic
`

// history runs script, after historyHelpers, in the clone and returns what it
// printed.
func (h heldFixture) history(t *testing.T, script string) string {
	t.Helper()
	return h.shell(t, historyHelpers+script)
}

func (h heldFixture) shell(t *testing.T, script string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = h.clone
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"REMOTE="+h.remoteURL, "OTHER="+h.other, "CLONE="+h.clone)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func lostSubjects(v Verdict) []string {
	var out []string
	for _, c := range v.Lost {
		out = append(out, c.Subject)
	}
	return out
}

func TestALostCommitKeepsAndARewrittenOneDoesNot(t *testing.T) {
	const dropLine = `GIT_SEQUENCE_EDITOR='f() { grep -v dropped "$1" >"$1.n"; mv "$1.n" "$1"; }; f' `
	// conflict makes topic's commit clash with main.
	const conflict = `put README mine; git commit -qm one
git checkout -q main; put README theirs; git commit -qm edit; git push -q origin main; git checkout -q topic
`
	// amendedApart pushes a commit, amends more work into it and starts a
	// rebase onto the pushed one that stops at a conflict. The held commit
	// has the author, time and subject of the amended one and not its work.
	const amendedApart = `put README mine; git commit -qm one; save; put README better; put b.txt more; git commit -q --amend --no-edit
git rebase -q origin/topic >/dev/null 2>&1 || true
`
	const pushed = `put p.txt p; git commit -qm p; save; `
	// sideReverted merges a branch of two commits, works on, takes the merge
	// back with undo and squashes the result.
	sideReverted := func(undo string) string {
		return pushed + `git checkout -q -b s main; put a.txt a; git commit -qm one; put b.txt b; git commit -qm two; git checkout -q topic; put c.txt c; git commit -qm c; git merge -q --no-edit s; put x.txt x; git commit -qm x
` + undo + ` >/dev/null; git branch -q -D s; git reset -q --soft origin/topic; git commit -qm all; save`
	}
	// mergedByHand pushes topic and s, merges s into topic with extra added in
	// the merge, and pulls somebody else's commit with a rebase that keeps
	// merges.
	mergedByHand := func(extra string) string {
		return `put a.txt a; git commit -qm one; git push -q -u origin topic; git checkout -q -b s main; put b.txt b; git commit -qm two; git push -q origin s; git checkout -q topic; put c.txt c; git commit -qm three
git merge -q --no-commit s >/dev/null 2>&1; ` + extra + `git commit -q --no-edit
(others; git checkout -q topic; put z z; git commit -qm z; git push -q origin topic); git pull -q --rebase=merges; save`
	}
	cases := []struct {
		name, script string
		lost         []string
	}{
		// Work a commit elsewhere carries on.
		{name: "an amended message", script: `put a.txt one; git commit -qm one; git commit -q --amend -m reworded; save`},
		{name: "amended content", script: `put a.txt one; git commit -qm one; put a.txt two; git commit -q --amend --no-edit; save`},
		{name: "an amend that dropped a file", script: `put a.txt one; put b.txt b; git commit -qm one; git rm -q -f b.txt; git commit -q --amend --no-edit; save`},
		{name: "a clean rebase", script: `two; advance m.txt; git rebase -q main; save`},
		{name: "a rebase with a conflict", script: `put README mine; git commit -qm one
git checkout -q main; put README theirs; git commit -qm edit; git push -q origin main; git checkout -q topic
git rebase -q main >/dev/null 2>&1 || true; put README both; git rebase --continue >/dev/null 2>&1; save`},
		{name: "a fixup", script: `put a.txt one; git commit -qm one; put a.txt two; git commit -qm "fixup! one"; git rebase -q -i --autosquash main; save`},
		{name: "a fixup onto a moved base", script: `put a.txt one; git commit -qm one; put a.txt two; git commit -qm "fixup! one"; advance m.txt; git rebase -q -i --autosquash main; save`},
		{name: "a soft reset committed as one", script: `two; git reset -q --soft main; git commit -qm both; save`},
		{name: "a cherry-pick", script: `put a.txt one; git commit -qm one; c=$(git rev-parse HEAD); git checkout -q -b pick main; put z.txt z; git commit -qm z
git cherry-pick "$c" >/dev/null; git push -q origin pick; git branch -q -D topic`},
		{name: "a squash merge", script: `two; squash; drop`},
		{name: "a squash merge, edited later", script: `two; squash; put a.txt later; git commit -qm later; drop`},
		{name: "a squash merge onto a moved base", script: `two; advance o.txt; squash; put a.txt later; git commit -qm later; drop`},
		{name: "a pull with rebase", script: `put a.txt one; git commit -qm one; git push -q -u origin topic
others; git checkout -q topic; put z.txt z; git commit -qm z; git push -q origin topic
cd "$CLONE"; put c.txt c; git commit -qm c; git pull -q --rebase; save`},
		{name: "someone else's branch, looked at and deleted", script: `(others; git checkout -q -b theirs; put t.txt t; git commit -qm theirs; git push -q origin theirs)
git fetch -q; git checkout -q --detach origin/theirs; git checkout -q topic; git push -q origin :theirs; git fetch -q --prune`},
		{name: "a commit the remote's branch holds", script: `put a.txt one; git commit -qm one; git push -q origin topic; git checkout -q main; git branch -q -D topic
git update-ref -d refs/remotes/origin/topic`},
		{name: "a rebase with a conflict, amended after", script: conflict + `git rebase -q main >/dev/null 2>&1 || true; put README both; git rebase --continue >/dev/null 2>&1
put README again; git commit -q --amend --no-edit; save`},
		{name: "a rebase of a branch named from another", script: conflict + `git checkout -q main; git rebase -q main topic >/dev/null 2>&1 || true
put README both; git rebase --continue >/dev/null 2>&1; save`},
		{name: "a merge with nothing added, rebased with its merges", script: mergedByHand("")},
		{name: "a revert that was itself reverted, squashed", script: `put a.txt a; git commit -qm one; git revert --no-edit HEAD >/dev/null; git revert --no-edit HEAD >/dev/null; put b.txt b; git commit -qm two; git reset -q --soft main; git commit -qm both; save`},
		{name: "a revert reverted sixty times over, squashed", script: `put a.txt a; git commit -qm one; for i in $(seq 60); do git revert --no-edit HEAD >/dev/null; done; squash; drop`},
		{name: "a revert reverted after other work, squashed", script: `put a.txt a; git commit -qm one; put b.txt b; git commit -qm b; git revert --no-edit HEAD~1 >/dev/null; put c.txt c; git commit -qm c; git revert --no-edit HEAD~1 >/dev/null; git reset -q --soft main; git commit -qm all; save`},
		{name: "a revert's work picked again, squashed", script: `put a.txt a; git commit -qm one; c=$(git rev-parse HEAD); put b.txt b; git commit -qm b; git revert --no-edit "$c" >/dev/null; put c.txt c; git commit -qm c; git cherry-pick "$c" >/dev/null; git reset -q --soft main; git commit -qm all; save`},
		{name: "a line changed again before a squash merge", script: `put a.txt a; git commit -qm one; put a.txt b; git commit -qm two; put b.txt b; git commit -qm three; put a.txt c; git commit -qm four; squash; drop`},
		{name: "a side branch merged with a conflict, squashed", script: `put README mine; put o.txt o; git commit -qm one; git checkout -q -b s main; put README side; put s.txt s; git commit -qm side; git checkout -q topic
git merge -q s >/dev/null 2>&1 || true; put README both; git commit -q --no-edit; git branch -q -D s; put b.txt b; git commit -qm b; squash; drop`},
		{name: "a line added and one of its lines taken out", script: `printf 'a\nb\nc\n' >a.txt; git add a.txt; git commit -qm one; put b.txt b; git commit -qm b; printf 'a\nc\n' >a.txt; git commit -qam "less of it"; squash; drop`},
		{name: "the default branch merged in before a squash merge", script: `two; advance m.txt; git merge -q --no-edit main; put c.txt c; git commit -qm three; squash; drop`},

		// Work nothing carries on.
		{name: "with a subject that reads like a move", script: `git checkout -q --detach; put a.txt one; git commit -qm "refuse a push that is no fast-forward"; git checkout -q topic`, lost: []string{"refuse a push that is no fast-forward"}},
		{name: "a pick with a subject that reads like a move", script: `(others; git checkout -q -b theirs; put t.txt t; git commit -qm "pull: Fast-forward"; git push -q origin theirs)
git fetch -q; git checkout -q --detach; put z.txt z; git commit -qm z; git cherry-pick origin/theirs >/dev/null; git checkout -q topic; git push -q origin :theirs`, lost: []string{"pull: Fast-forward"}},
		{name: "amended, then a rebase aborted", script: amendedApart + `git rebase --abort; git reset -q --hard origin/topic`, lost: []string{"one"}},
		{name: "amended, then skipped in a rebase", script: amendedApart + `git rebase --skip >/dev/null 2>&1`, lost: []string{"one"}},
		{name: "amended, then a rebase given up", script: amendedApart + `git rebase --quit; git checkout -q -f topic; git reset -q --hard origin/topic`, lost: []string{"one"}},
		{name: "amended, then a rebase aborted and another done", script: amendedApart + `git rebase --abort; git reset -q --hard origin/topic; advance m.txt; git rebase -q main; save`, lost: []string{"one"}},
		{name: "split under one message, then half skipped in a rebase", script: `put README mine; git commit -qm one; git tag -f half; put a.txt a; git commit -q -C half; git tag -d half >/dev/null
git checkout -q main; put README theirs; git commit -qm edit; git push -q origin main; git checkout -q topic
git rebase -q main >/dev/null 2>&1 || true; git rebase --skip >/dev/null 2>&1; save`, lost: []string{"one"}},
		{name: "split under one message, half pushed, then half skipped", script: `put a.txt a; git commit -qm one; save; put README mine; git commit -q -C HEAD
git checkout -q main; put README theirs; git commit -qm edit; git push -q origin main; git checkout -q topic
git rebase -q main >/dev/null 2>&1 || true; git rebase --skip >/dev/null 2>&1; git push -q -f origin topic`, lost: []string{"one"}},
		{name: "amended, then another branch rebased from there", script: `put README mine; git commit -qm one; save; git checkout -q -b mine; put README better; put b.txt more; git commit -q --amend --no-edit
git checkout -q main; put m.txt m; git commit -qm m; git push -q origin main; git checkout -q mine; git rebase -q main topic; save; git branch -q -D mine; git push -q origin topic:refs/heads/kept; git checkout -q main; git branch -q -D topic`, lost: []string{"one"}},
		{name: "left on a detached HEAD", script: `git checkout -q --detach; put a.txt one; git commit -qm mine; git checkout -q topic`, lost: []string{"mine"}},
		{name: "reset away", script: `put a.txt one; git commit -qm mine; git reset -q --hard main`, lost: []string{"mine"}},
		{name: "on a deleted branch", script: `two; git checkout -q main; git branch -q -D topic`, lost: []string{"two"}},
		{name: "amended, then left", script: `git checkout -q --detach; put a.txt one; git commit -qm first; put a.txt two; git commit -q --amend -m mine; git checkout -q topic`, lost: []string{"mine"}},
		{name: "dropped in a rebase", script: `put a.txt one; git commit -qm one; put b.txt b; git commit -qm dropped; ` + dropLine + `git rebase -q -i main; save`, lost: []string{"dropped"}},
		{name: "made after the merge", script: `two; squash; git push -q origin main; git checkout -q topic; put c.txt c; git commit -qm mine; git checkout -q main; git branch -q -D topic`, lost: []string{"mine"}},
		{name: "undone, then left", script: `git checkout -q --detach; put a.txt one; git commit -qm mine; git revert --no-edit HEAD >/dev/null; git checkout -q topic`, lost: []string{"mine"}},
		{name: "made in the same second as a held one", script: `put a.txt one; git commit -qm step; git checkout -q --detach HEAD~1; put b.txt b; git commit -qm step; git checkout -q topic; save`, lost: []string{"step"}},
		{name: "two tries deleted together after other work", script: `put a.txt a; git commit -qm one; put a.txt b; put b.txt b; git commit -qm two; put c.txt c; git commit -qm c; git rm -q a.txt b.txt; git commit -qm clean; git reset -q --soft main; git commit -qm all; save`, lost: []string{"two"}},
		{name: "two commits reverted as one", script: `put a.txt a; git commit -qm one; put b.txt b; git commit -qm two; put c.txt c; git commit -qm c; git revert -n HEAD~1 HEAD~2; git commit -q --no-edit; git reset -q --soft main; git commit -qm all; save`, lost: []string{"two"}},
		{name: "undone together with pushed work", script: pushed + `put a.txt a; git commit -qm mine; git rm -q a.txt p.txt; git commit -qm clean; put c.txt c; git commit -qm c; git reset -q --soft origin/topic; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "reverted, then a like line elsewhere", script: `put a.txt "return nil"; git commit -qm mine; git revert --no-edit HEAD >/dev/null; put b.txt "return nil"; git commit -qm b; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "merged with nothing taken, then a like line elsewhere", script: pushed + `git checkout -q -b s main; put a.txt "return nil"; git commit -qm mine; git checkout -q topic; git merge -q -s ours --no-edit s; git branch -q -D s; put b.txt "return nil"; git commit -qm b; git reset -q --soft origin/topic; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "skipped in a rebase of a branch renamed after", script: conflict + `git rebase -q main >/dev/null 2>&1 || true; git rebase --skip >/dev/null 2>&1; put b.txt b; git commit -qm b; git branch -m topic other; git push -q origin other`, lost: []string{"one"}},
		// Work its own line undid. The pushed commit has the files the line
		// ends with, and nothing of the work.
		{name: "tried, reverted and reset on a pushed branch", script: pushed + `put a.txt a; git commit -qm mine; git revert --no-edit HEAD >/dev/null; git reset -q --hard origin/topic`, lost: []string{"mine"}},
		{name: "tried and reverted on two pushed commits", script: pushed + `put q.txt q; git commit -qm q; save; put a.txt a; git commit -qm mine; git revert --no-edit HEAD >/dev/null; git reset -q --hard origin/topic`, lost: []string{"mine"}},
		{name: "tried and reverted, then squashed with more", script: `put p.txt p; git commit -qm p; put a.txt a; git commit -qm mine; git revert --no-edit HEAD >/dev/null; put b.txt b; git commit -qm b; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "reverted after other work, then squashed", script: `put a.txt a; git commit -qm mine; put b.txt b; git commit -qm b; git revert --no-edit HEAD~1 >/dev/null; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "reverted twice over, then squashed", script: `put a.txt a; git commit -qm mine; put b.txt b; git commit -qm b; git revert --no-edit HEAD~1 >/dev/null; put c.txt c; git commit -qm c; git revert --no-edit HEAD~1 >/dev/null; put d.txt d; git commit -qm d
git revert --no-edit HEAD~1 >/dev/null; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "reverted after a line near it changed, then squashed", script: `seq 1 20 >f; git add f; git commit -qm base; save; sed 's/^10$/10\nwork/' f >f.n; mv f.n f; git commit -qam mine
sed 's/^13$/thirteen/' f >f.n; mv f.n f; git commit -qam near; git revert --no-edit HEAD~1 >/dev/null; git reset -q --soft origin/topic; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "a merge of two commits reverted after other work", script: sideReverted(`git revert --no-edit -m 1 HEAD~1`), lost: []string{"Merge branch 's' into topic"}},
		{name: "a merge of two commits reverted, message and all", script: sideReverted(`git revert -n -m 1 HEAD~1; git commit -qm undo`), lost: []string{"Merge branch 's' into topic"}},
		{name: "a merge of two edits of one line reverted", script: pushed + `git checkout -q -b s main; put a.txt a; git commit -qm one; put a.txt b; git commit -qm two; git checkout -q topic; git merge -q --no-ff --no-edit s; put x.txt x; git commit -qm x
git revert -n -m 1 HEAD~1; git commit -qm undo; git branch -q -D s; git reset -q --soft origin/topic; git commit -qm all; save`, lost: []string{"Merge branch 's' into topic"}},
		{name: "two reverted at once after other work", script: `put a.txt a; git commit -qm one; put b.txt b; git commit -qm two; put c.txt c; git commit -qm c; git revert -n HEAD~1 HEAD~2; git commit -qm undo; git reset -q --soft main; git commit -qm all; save`, lost: []string{"two"}},
		{name: "two tries dropped on a side branch, that merged and squashed", script: `git checkout -q -b s; put a.txt a; git commit -qm one; put a.txt b; git commit -qm two; put x.txt x; git commit -qm x; git rm -q a.txt; git commit -qm drop; git checkout -q topic; git merge -q --no-ff --no-edit s; git branch -q -D s; squash; drop`, lost: []string{"two"}},
		// A side branch from before the work was taken out still has it, and
		// merging that branch brings none of it back.
		{name: "two tries dropped, then an older side branch merged", script: `put a.txt a; git commit -qm one; put a.txt b; git commit -qm two; git branch s; git rm -q a.txt; git commit -qm drop; git checkout -q s; put s.txt s; git commit -qm s; git checkout -q topic; git merge -q --no-ff --no-edit s; git branch -q -D s; squash; drop`, lost: []string{"two"}},
		{name: "two tries dropped on a side branch, with other work on this one", script: `put a.txt a; git commit -qm one; put a.txt b; git commit -qm two; git branch s; put x.txt x; git commit -qm x; git rm -q a.txt; put z.txt z; git commit -qm tidy; git checkout -q s; put s.txt s; git commit -qm s; git rm -q a.txt; git commit -qm drop; git checkout -q topic; git merge -q --no-ff --no-edit s; git branch -q -D s; squash; drop`, lost: []string{"two"}},
		{name: "reverted, an older side branch merged, then other reverts reverted", script: `put f.txt f; git commit -qm w; put g.txt g; git commit -qm try; git branch s; git revert --no-edit HEAD >/dev/null; git revert --no-edit HEAD~2 >/dev/null; r=$(git rev-parse HEAD); git checkout -q s; put s.txt s; git commit -qm s; git checkout -q topic; git merge -q --no-ff --no-edit s
git revert --no-edit "$r" >/dev/null; git revert --no-edit HEAD >/dev/null; git revert --no-edit HEAD >/dev/null; git branch -q -D s; squash; drop`, lost: []string{"try"}},
		{name: "reverted, then a side branch merged that changed the file's mode and back", script: `put a.txt a; git commit -qm mine; git branch s; git revert --no-edit HEAD >/dev/null; git checkout -q s; chmod +x a.txt; git commit -qam exec; chmod -x a.txt; git add a.txt; put s.txt s; git commit -qm unexec; git checkout -q topic; git merge -q --no-ff --no-edit s; git branch -q -D s; squash; drop`, lost: []string{"mine"}},
		{name: "a like line amended into a revert, that reverted with more", script: `printf 'one\noff\na\nb\nc\nd\nthree\non\n' >f; git add f; git commit -qm base; save; printf 'one\non\na\nb\nc\nd\nthree\non\n' >f; git commit -qam mine
git revert --no-edit HEAD >/dev/null; printf 'one\noff\na\nb\nc\nd\nthree\noff\n' >f; git commit -qa --amend --no-edit; git revert --no-edit HEAD >/dev/null; put z.txt z; git commit -q --amend --no-edit; git reset -q --soft origin/topic; git commit -qm all; save`, lost: []string{`Revert "mine"`}},
		{name: "reverted, brought back, and that reverted with more amended in", script: `put a.txt a; git commit -qm mine; git revert --no-edit HEAD >/dev/null; git revert --no-edit HEAD >/dev/null; git revert --no-edit HEAD >/dev/null; put b.txt b; git commit -q --amend --no-edit; squash; drop`, lost: []string{"mine"}},
		{name: "reverted, picked again, and that reverted with more amended in", script: `put a.txt a; git commit -qm mine; c=$(git rev-parse HEAD); git revert --no-edit HEAD >/dev/null; git cherry-pick "$c" >/dev/null; git revert --no-edit HEAD >/dev/null; put b.txt b; git commit -q --amend --no-edit; squash; drop`, lost: []string{"mine"}},
		{name: "two tries dropped, brought back, and that reverted with more amended in", script: `put a.txt a; git commit -qm one; put a.txt b; git commit -qm two; git rm -q a.txt; git commit -qm drop; git checkout -q HEAD~1 -- a.txt; git commit -qm restore; git revert --no-edit HEAD >/dev/null; put b.txt b; git commit -q --amend --no-edit; squash; drop`, lost: []string{"two"}},
		{name: "reverted, then a like line taken out and put back", script: `printf 'one\noff\na\nb\nc\nd\nthree\non\n' >f; git add f; git commit -qm base; printf 'one\non\na\nb\nc\nd\nthree\non\n' >f; git commit -qam mine
			git revert --no-edit HEAD >/dev/null; put z.txt z; git commit -q --amend --no-edit; printf 'one\noff\na\nb\nc\nd\nthree\noff\n' >f; git commit -qam three; git revert --no-edit HEAD >/dev/null; squash
			printf 'one\noff\na\nb\nc\nd\nthree\noff\n' >f; git commit -qam "three again"; drop`, lost: []string{"mine"}},
		{name: "a revert with more amended in, its message kept", script: `put a.txt a; git commit -qm mine; git revert --no-edit HEAD >/dev/null; put b.txt b; git commit -q --amend --no-edit; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "a file git shows as binary, reverted after other work", script: `printf 'a\000b' >x.bin; git add x.bin; git commit -qm mine; put b.txt b; git commit -qm b; git revert -n HEAD~1; git commit -qm undo; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "reverted after other work, then rebased", script: `put a.txt a; git commit -qm mine; put b.txt b; git commit -qm b; git revert --no-edit HEAD~1 >/dev/null; advance m.txt; git rebase -q main; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "a branch merged with our side kept", script: pushed + `git checkout -q -b s main; put a.txt a; git commit -qm mine; git checkout -q topic; git merge -q -s ours --no-edit s; git reset -q --hard origin/topic; git branch -q -D s`, lost: []string{"mine"}},
		{name: "a branch merged with our side kept, message amended", script: pushed + `git checkout -q -b s main; put a.txt a; git commit -qm mine; git checkout -q topic; git merge -q -s ours --no-edit s; git commit -q --amend -m again; git reset -q --hard origin/topic; git branch -q -D s`, lost: []string{"mine"}},
		{name: "a branch merged with our side kept, then more", script: pushed + `git checkout -q -b s main; put a.txt a; git commit -qm mine; git checkout -q topic; git merge -q -s ours --no-edit s; put c.txt c; git commit -qm c; c=$(git rev-parse HEAD)
git reset -q --hard origin/topic; git branch -q -D s; git cherry-pick "$c" >/dev/null; save`, lost: []string{"mine"}},
		{name: "a conflict settled for our side", script: `put README p; git commit -qm p; save; git checkout -q -b s main; put README a; git commit -qm mine; git checkout -q topic
git merge -q s >/dev/null 2>&1 || true; git checkout -q --ours README; git add README; git commit -q --no-edit; git reset -q --hard origin/topic; git branch -q -D s`, lost: []string{"mine"}},
		{name: "tried and reverted, the default branch renamed", script: `git remote set-head origin -a >/dev/null; git push -q origin main:trunk; git --git-dir="${REMOTE#file://}" symbolic-ref HEAD refs/heads/trunk; git push -q origin :main; git fetch -q --prune
git checkout -q --detach; put a.txt a; git commit -qm mine; git revert --no-edit HEAD >/dev/null; git checkout -q main`, lost: []string{"mine"}},
		{name: "tried and reverted past an old default branch", script: `(others; put m m; git commit -qm m; git push -q origin main); git fetch -q "$REMOTE" main; git checkout -q --detach FETCH_HEAD
put a.txt a; git commit -qm mine; git revert --no-edit HEAD >/dev/null; git checkout -q main`, lost: []string{"mine"}},
		{name: "a merge that took nothing from one side, a fix amended in", script: pushed + `git checkout -q -b s main; put a.txt a; git commit -qm mine; git checkout -q topic; git merge -q -s ours --no-edit s; put e.txt e; git commit -q --amend --no-edit
git branch -q -D s; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "a conflict settled for our side with a fix in the merge", script: `put README p; git commit -qm p; save; git checkout -q -b s main; put README a; git commit -qm mine; git checkout -q topic
git merge -q s >/dev/null 2>&1 || true; git checkout -q --ours README; put e.txt e; git add README; git commit -q --no-edit; git branch -q -D s; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		{name: "a conflict settled for their side with a fix in the merge", script: `put README mine; git commit -qm mine; git checkout -q -b s main; put README a; git commit -qm a; git checkout -q topic
git merge -q s >/dev/null 2>&1 || true; git checkout -q --theirs README; put e.txt e; git add README; git commit -q --no-edit; git branch -q -D s; git reset -q --soft main; git commit -qm all; save`, lost: []string{"mine"}},
		// A rebase makes a merge anew, without what was added in it.
		{name: "added in a merge, then rebased with its merges", script: mergedByHand(`put fix.txt fix; `), lost: []string{"Merge branch 's' into topic"}},
		// A commit made while a rebase was stopped has the author, time and
		// subject of the one it skipped.
		{name: "skipped in a rebase that a new commit was made in", script: `export GIT_AUTHOR_DATE="1700000000 +0000"
put README mine; git commit -qm wip; put b.txt b; git commit -qm two
git checkout -q main; put README theirs; put b.txt x; git commit -qm edit; git push -q origin main; git checkout -q topic
git rebase -q main >/dev/null 2>&1 || true; git rebase --skip >/dev/null 2>&1 || true
git checkout -q HEAD -- .; put c.txt c; git commit -qm wip; put c.txt cc; git commit -q --amend --no-edit; put b.txt both; git rebase --continue >/dev/null 2>&1; save`, lost: []string{"wip"}},
		{name: "amended, then a rebase of another branch given up", script: `put README mine; git commit -qm one; save; git checkout -q -b mine; put README better; put b.txt more; git commit -q --amend --no-edit
git checkout -q topic; put z.txt z; git commit -qm later; save; git checkout -q main; put z.txt other; git commit -qm edit; git push -q origin main; git checkout -q mine
git rebase -q main topic >/dev/null 2>&1 || true; git push -q origin HEAD:refs/heads/kept; git rebase --quit; git checkout -q -f topic; git branch -q -D mine`, lost: []string{"one"}},
		// Without its finish line the log doesn't say what a rebase moved.
		{name: "a rebase on a detached HEAD", script: conflict + `git checkout -q --detach; git branch -q -D topic; git rebase -q main >/dev/null 2>&1 || true
put README both; git rebase --continue >/dev/null 2>&1; git push -q origin HEAD:refs/heads/topic; git checkout -q main`, lost: []string{"one"}},
		{name: "amended on a detached HEAD, then a rebase of a branch given up", script: `put a.txt a; git commit -qm one; put README mine; git commit -qm two; save; git checkout -q main; put README theirs; git commit -qm edit; git push -q origin main
git checkout -q --detach topic~1; put extra.txt x; git commit -q --amend --no-edit; git rebase -q main topic >/dev/null 2>&1 || true; git rebase --quit; git checkout -q -f topic`, lost: []string{"one"}},
		{name: "made in a rebase that was given up, then the branch rebased by name", script: `export GIT_AUTHOR_DATE="1700000000 +0000"
put a.txt a; git commit -qm one; put b.txt b; git commit -qm two; save; git checkout -q main; git checkout -q topic
GIT_SEQUENCE_EDITOR='f() { sed 1s/pick/edit/ "$1" >"$1.n"; mv "$1.n" "$1"; }; f' git rebase -q -i main >/dev/null 2>&1; put extra.txt x; git commit -qm two; git rebase --quit
git rebase -q --force-rebase main topic; save; git checkout -q main; git branch -q -D topic`, lost: []string{"two"}},
		{name: "on a branch git update-ref made", script: `put a.txt a; c=$(git commit-tree -p main -m mine $(git write-tree)); git reset -q --hard; git update-ref refs/heads/n $c; git branch -q -f n main`, lost: []string{"mine"}},
		{name: "left in a worktree that moved on", script: `git worktree add -q --detach ../app-wt; cd ../app-wt; put a.txt one; git commit -qm mine; git checkout -q --detach HEAD~1`, lost: []string{"mine"}},
		{name: "differing from a held one only in white space", script: `printf 'if x:\n    y\n' >a.py; git add a.py; git commit -qm mine; git reset -q --hard main
printf 'if x:\ny\n' >a.py; git add a.py; git commit -qm other; save`, lost: []string{"mine"}},
		{name: "a binary file unlike the held one", script: `printf 'a\000b' >x.bin; git add x.bin; git commit -qm mine; git reset -q --hard main; printf 'a\000c' >x.bin; git add x.bin; git commit -qm other; save`, lost: []string{"mine"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Each case has its own clones, remote, home and scratch
			// directory, and changes nothing the package or process shares.
			t.Parallel()
			h := newHeldFixture(t)
			h.history(t, tc.script)
			v := Evaluate(context.Background(), h.unit(), h.policy(t))
			if got := lostSubjects(v); !slices.Equal(got, tc.lost) {
				t.Fatalf("lost %q; want %q\nchecks %+v\nlet go %+v", got, tc.lost, v.Checks, v.LetGo)
			}
			if tc.lost == nil {
				if v.Kind != Reap {
					t.Errorf("verdict %s %+v; want reap", v.Kind, v.Checks)
				}
				return
			}
			c := keepWith(t, v, "tools/app: commit "+v.Lost[0].Commit[:12], "is on no branch, tag, stash or remote",
				"git -C "+h.clone+" push origin ", ":refs/heads/<name>")
			if c.Name != CheckRepository || c.Class != KeepHeld {
				t.Errorf("kept by %s as %v; want an item held by the repository check", c.Name, c.Class)
			}
		})
	}
}

func TestSavingALostCommitLetsTheUnitGo(t *testing.T) {
	h := newHeldFixture(t)
	id := h.history(t, `git checkout -q --detach; put a.txt one; git commit -qm mine; git rev-parse HEAD; git checkout -q topic`)
	if v := Evaluate(context.Background(), h.unit(), h.policy(t)); v.Kind != Keep || len(v.Lost) != 1 || v.Lost[0].Commit != id {
		t.Fatalf("verdict %s, lost %+v; want %s kept", v.Kind, v.Lost, id)
	}
	gitRun(t, h.clone, "push", "-q", "origin", id+":refs/heads/saved")
	if v := Evaluate(context.Background(), h.unit(), h.policy(t)); v.Kind != Reap {
		t.Errorf("verdict %s %+v; want reap once the remote has it", v.Kind, v.Checks)
	}
}

func TestLetGoCommitsCarryTheirReason(t *testing.T) {
	h := newHeldFixture(t)
	id := h.history(t, `put a.txt one; git commit -qm one; git rev-parse HEAD; put a.txt two; git commit -q --amend --no-edit; save`)
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	if len(v.LetGo) != 1 || v.LetGo[0].Commit != id || v.LetGo[0].Repo != "tools/app" || v.LetGo[0].Reason != goReplaced {
		t.Errorf("let go %+v; want %s as amended", v.LetGo, id)
	}
}

func TestEachRuleGivesItsReason(t *testing.T) {
	const conflict = `put README mine; git commit -qm one; git checkout -q main; put README theirs; git commit -qm edit; git push -q origin main; git checkout -q topic; git rebase -q main >/dev/null 2>&1 || true
put README both; git rebase --continue >/dev/null 2>&1; save`
	for reason, script := range map[string]string{
		goSameFiles:  `two; git reset -q --soft main; git commit -qm both; save`,
		goSameChange: `put a.txt one; git commit -qm one; git checkout -q -b pick main; put z.txt z; git commit -qm z; git cherry-pick topic >/dev/null; git push -q origin pick; git branch -q -D topic`,
		goWholeOne:   `two; advance m.txt; squash; drop`,
		goWholeLine:  `put a.txt one; git commit -qm one; put a.txt two; git commit -qm two; advance m.txt; git reset -q --hard main; put a.txt half; git commit -qm half; put a.txt two; git commit -qm rest; save`,
		goRebased:    conflict,
		goRemote:     `put a.txt one; git commit -qm one; git push -q origin topic; git checkout -q main; git branch -q -D topic; git update-ref -d refs/remotes/origin/topic`,
	} {
		t.Run(reason, func(t *testing.T) {
			h := newHeldFixture(t)
			h.history(t, script)
			v := Evaluate(context.Background(), h.unit(), h.policy(t))
			if v.Kind != Reap || len(v.LetGo) == 0 {
				t.Fatalf("verdict %s %+v, let go %+v; want reap with some let go", v.Kind, v.Checks, v.LetGo)
			}
			for _, l := range v.LetGo {
				if l.Reason != reason {
					t.Errorf("%q let go because %q; want %q", l.Subject, l.Reason, reason)
				}
			}
		})
	}
}

func TestTooManyLeftoversKeep(t *testing.T) {
	h := newHeldFixture(t)
	h.history(t, `two; git reset -q --hard main`)
	was := maxLeftovers
	maxLeftovers = 1
	defer func() { maxLeftovers = was }()
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	if c := keepWith(t, v, "more than 1 commits only its logs hold"); c.Class != KeepCouldNotCheck {
		t.Errorf("class %v; want could not check", c.Class)
	}
}

func TestALogThatCannotBeReadKeeps(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, log string){
		"cut short": func(t *testing.T, log string) { writeFile(t, log, "0000 half a line") },
		"a link": func(t *testing.T, log string) {
			if err := os.Rename(log, log+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(log+".real", log); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHeldFixture(t)
			spoil(t, filepath.Join(h.clone, ".git", "logs", "HEAD"))
			v := Evaluate(context.Background(), h.unit(), h.policy(t))
			if c := keepWith(t, v, "couldn't be checked", "logs/HEAD"); c.Class != KeepCouldNotCheck {
				t.Errorf("class %v; want could not check", c.Class)
			}
		})
	}
}

func TestLeftoversOutOfTimeKeep(t *testing.T) {
	h := newHeldFixture(t)
	h.history(t, `put a.txt one; git commit -qm one; git reset -q --hard main`)
	was := leftoverTime
	leftoverTime = time.Nanosecond
	defer func() { leftoverTime = was }()
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	if c := keepWith(t, v, "the check timed out after 1ns"); c.Class != KeepCouldNotCheck {
		t.Errorf("class %v; want could not check", c.Class)
	}
}

func TestAnUnreachableRemoteLeavesALostCommitUnchecked(t *testing.T) {
	h := newHeldFixture(t)
	h.history(t, `git checkout -q --detach; put a.txt one; git commit -qm mine; git checkout -q topic`)
	if err := os.Rename(h.remote, h.remote+".gone"); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	if c := keepWith(t, v, `"mine"`, "couldn't be checked against the clone URL"); c.Class != KeepCouldNotCheck {
		t.Errorf("class %v; want could not check", c.Class)
	}
	if len(v.Lost) != 1 || !v.Lost[0].Unasked {
		t.Errorf("lost %+v; want one, marked as not asked about", v.Lost)
	}
}

// A clone with no log of HEAD that borrows a shared store: what the store
// holds and nothing in the clone names isn't the clone's, and what the clone
// stores itself is.
func TestACloneWithNoLogIsJudgedByItsOwnObjects(t *testing.T) {
	for _, packed := range []bool{false, true} {
		h := newHeldFixture(t)
		for _, n := range []string{"1", "2"} {
			gitRun(t, h.other, "checkout", "-q", "--detach", "origin/main")
			commitFile(t, h.other, "stray"+n, n, "stray "+n)
		}
		gitRun(t, h.other, "checkout", "-q", "main")
		if err := os.RemoveAll(h.clone); err != nil {
			t.Fatal(err)
		}
		gitRun(t, h.root, "clone", "-q", "-c", "core.logAllRefUpdates=false", "--reference", h.other, h.remoteURL, h.clone)
		gitRun(t, h.clone, "checkout", "-q", "main")
		if _, err := os.Stat(filepath.Join(h.clone, ".git", "logs", "HEAD")); err == nil {
			t.Fatal("the clone has a log of HEAD")
		}
		if v := Evaluate(context.Background(), h.unit(), h.policy(t)); v.Kind != Reap {
			t.Fatalf("packed %v: verdict %s %+v; the store's strays kept an untouched clone", packed, v.Kind, v.Checks)
		}
		h.history(t, `git checkout -q --detach; put a.txt one; git commit -qm mine; git checkout -q main; git branch -q -D topic`)
		if packed {
			gitRun(t, h.clone, "repack", "-q", "-a", "-d", "-l", "-k")
		}
		v := Evaluate(context.Background(), h.unit(), h.policy(t))
		if got := lostSubjects(v); !slices.Equal(got, []string{"mine"}) {
			t.Errorf("packed %v: lost %q; want the clone's own commit\n%+v", packed, got, v.Checks)
		}
	}
}

func TestADiscardedCommitLetsTheUnitGo(t *testing.T) {
	h := newHeldFixture(t)
	id := h.history(t, `git checkout -q --detach; put a.txt one; git commit -qm mine; git rev-parse HEAD; put b.txt b; git commit -qm more; git rev-parse HEAD; git checkout -q topic`)
	older, newest, _ := strings.Cut(id, "\n")
	writeFile(t, filepath.Join(h.instance, ".niwa", "instance.json"), `{"created":"2026-01-02T03:04:05Z"}`)
	ledger := NewLedgerStore(h.home, h.root)
	discard := func(repo string, commits ...string) Verdict {
		t.Helper()
		var r DiscardRecord
		for _, c := range commits {
			r.Commits = AddDiscardCommit(r.Commits, repo, c, "t", time.Now())
		}
		if err := WriteDiscard(ledger, h.instance, r, time.Now()); err != nil {
			t.Fatal(err)
		}
		p := h.policy(t)
		p.Discards = &DiscardPolicy{Ledger: ledger}
		return Evaluate(context.Background(), h.unit(), p)
	}
	for name, v := range map[string]Verdict{
		"another repository": discard("tools/other", newest),
		"an older commit":    discard("tools/app", older),
	} {
		if len(v.Lost) != 1 || v.Lost[0].Commit != newest {
			t.Errorf("discarding %s: lost %+v; want the newest commit still kept", name, v.Lost)
		}
	}
	// A record releases what the person was shown and nothing under it.
	if v := discard("tools/app", newest); len(v.Lost) != 1 || v.Lost[0].Commit != older {
		t.Errorf("discarding the newest alone: lost %+v; want the older commit still kept", v.Lost)
	}
	v := discard("tools/app", newest, older)
	if len(v.Lost) != 0 || len(v.LetGo) != 2 || v.LetGo[0].Reason != goDiscarded {
		t.Errorf("lost %+v, let go %+v, checks %+v; want both commits discarded", v.Lost, v.LetGo, v.Checks)
	}
	// Without the ledger's word the record is anybody's.
	if v := Evaluate(context.Background(), h.unit(), h.policy(t)); len(v.Lost) != 1 {
		t.Errorf("a record nothing vouches for let the commit go: %+v", v)
	}
}

// An amend that restores the message within one second gives the first commit
// again, so the log says each of the two replaced the other.
func TestCommitsThatReplacedEachOtherKeep(t *testing.T) {
	h := newHeldFixture(t)
	h.history(t, `git checkout -q --detach; put a.txt one; export GIT_COMMITTER_DATE="1700000000 +0000"
git commit -qm one; git commit -q --amend -m two; git commit -q --amend -m one; git checkout -q topic`)
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	if v.Kind != Keep || len(v.Lost) != 1 || len(v.Lost[0].With) != 1 {
		t.Errorf("verdict %s, lost %+v, let go %+v; want one named and the other with it", v.Kind, v.Lost, v.LetGo)
	}
}

// A commit isn't let go for the copy on a fetched branch the remote has since
// deleted: that branch is let go itself.
func TestAFetchedBranchThatGoesHoldsNothing(t *testing.T) {
	h := trackingFixture(t)
	h.history(t, somebodyElses)
	if v := Evaluate(context.Background(), h.unit(), h.policy(t)); v.Kind != Reap || len(v.LetGo) != 1 {
		t.Fatalf("while the remote has the branch: %s %+v, let go %+v", v.Kind, v.Checks, v.LetGo)
	}
	gitRun(t, h.other+"-2", "push", "-q", "origin", ":theirs")
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	if got := lostSubjects(v); v.Kind != Keep || !slices.Equal(got, []string{"mine"}) {
		t.Errorf("once the remote dropped it: %s, lost %q, let go %+v; want the commit kept", v.Kind, got, v.LetGo)
	}
}

// A person discards the amended version while a branch still holds the first
// one, so the first one was never shown to them. When the branch goes, it
// keeps.
func TestADiscardDoesNotReachWhatAnAmendReplaced(t *testing.T) {
	h := newHeldFixture(t)
	id := h.history(t, `put a.txt one; put b.txt b; git commit -qm first; git checkout -q --detach
git rm -q -f b.txt; git commit -q --amend -m second; git rev-parse HEAD; git checkout -q main`)
	writeFile(t, filepath.Join(h.instance, ".niwa", "instance.json"), `{"created":"2026-01-02T03:04:05Z"}`)
	ledger := NewLedgerStore(h.home, h.root)
	if err := WriteDiscard(ledger, h.instance, DiscardRecord{Commits: AddDiscardCommit(nil, "tools/app", id, "t", time.Now())}, time.Now()); err != nil {
		t.Fatal(err)
	}
	gitRun(t, h.clone, "branch", "-q", "-D", "topic")
	p := h.policy(t)
	p.Discards = &DiscardPolicy{Ledger: ledger}
	v := Evaluate(context.Background(), h.unit(), p)
	if got := lostSubjects(v); !slices.Equal(got, []string{"first"}) {
		t.Errorf("lost %q, let go %+v; want the first version kept", got, v.LetGo)
	}
}

// What goes with a lost commit is its lost history and what an amend
// replaced, and nothing a branch or another line holds.
func TestALostCommitNamesWhatGoesWithIt(t *testing.T) {
	h := newHeldFixture(t)
	h.history(t, `put h.txt h; git commit -qm held; save
git checkout -q --detach; put a.txt one; git commit -qm first
put b.txt b; put gone.txt g; git commit -qm draft; git rm -q --cached gone.txt; rm gone.txt; git commit -q --amend -m final
git checkout -q --detach topic; put c.txt c; git commit -qm apart; git checkout -q topic`)
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	got := map[string][]string{}
	for _, c := range v.Lost {
		var with []string
		for _, w := range c.With {
			with = append(with, w.Subject)
		}
		slices.Sort(with)
		got[c.Subject] = with
	}
	want := map[string][]string{"final": {"draft", "first"}, "apart": nil}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lost, with what goes along: %q; want %q", got, want)
	}
}

func TestACommitMadeAndLeftSinceTheRuleIsADifference(t *testing.T) {
	t.Run("with logs", func(t *testing.T) { commitSinceTheRule(t, newHeldFixture(t)) })
	// With no log to gain a line, the clone's objects say it.
	t.Run("with no logs", func(t *testing.T) {
		h := newHeldFixture(t)
		gitRun(t, h.clone, "config", "core.logAllRefUpdates", "false")
		if err := os.RemoveAll(filepath.Join(h.clone, ".git", "logs")); err != nil {
			t.Fatal(err)
		}
		commitSinceTheRule(t, h)
	})
}

// A HEAD that moved where no log, status or ref says so.
func TestAHeadMovedSinceTheRuleIsADifference(t *testing.T) {
	h := newHeldFixture(t)
	gitRun(t, h.clone, "commit", "-q", "--allow-empty", "-m", "same files")
	gitRun(t, h.clone, "push", "-q", "origin", "main")
	gitRun(t, h.clone, "checkout", "-q", "--detach")
	p := h.policy(t)
	v := Evaluate(context.Background(), h.unit(), p)
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v", v.Kind, v.Checks)
	}
	gitRun(t, h.clone, "-c", "core.logAllRefUpdates=false", "update-ref", "--no-deref", "HEAD", "HEAD~1")
	d := p.Env.TakeSnapshot(context.Background(), v, h.instance, h.instance, nil).RuleDifferences(v)
	if !slices.ContainsFunc(d, func(s string) bool { return strings.HasPrefix(s, "HEAD at ") }) {
		t.Errorf("differences %q; want the HEAD that moved", d)
	}
}

func commitSinceTheRule(t *testing.T, h heldFixture) {
	t.Helper()
	p := h.policy(t)
	v := Evaluate(context.Background(), h.unit(), p)
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v", v.Kind, v.Checks)
	}
	before := p.Env.TakeSnapshot(context.Background(), v, h.instance, h.instance, nil)
	if d := before.RuleDifferences(v); len(d) != 0 {
		t.Fatalf("differences in an unchanged unit: %q", d)
	}
	gitRun(t, h.clone, "checkout", "-q", "--detach")
	commitFile(t, h.clone, "late", "l", "late")
	gitRun(t, h.clone, "checkout", "-q", "main")
	after := p.Env.TakeSnapshot(context.Background(), v, h.instance, h.instance, nil)
	want := []string{"git's logs in tools/app"}
	if d := after.RuleDifferences(v); !slices.Equal(d, want) {
		t.Errorf("against the rule: %q; want %q", d, want)
	}
	if d := CompareSnapshots(before, after, nil); !slices.Equal(d, want) {
		t.Errorf("between snapshots: %q; want %q", d, want)
	}
}
