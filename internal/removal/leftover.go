package removal

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/release"
)

// Leftover commits: commits made in a clone that no branch, tag, stash, HEAD
// or remote holds any more. One made on a detached HEAD and then left, one
// reset away and one on a deleted branch are all still in a log of HEAD, and
// that log goes with the instance. An amend or a rebase leaves commits there
// too, and those must not keep an instance: the work moved on into another
// commit. So each leftover is judged. It is let go only when
//
//   - a held commit outside its own history has exactly its files, or a held
//     commit or branch makes the same whole change; its history goes with it,
//     but for what that history did and undid again;
//   - a held commit makes the same single change;
//   - the log says it was amended, squashed, fixed up or reworded, and what
//     replaced it is held or was itself let go;
//   - a rebase that wasn't aborted made a commit with its author, time and
//     subject, which no other commit it moved has, and the one it made is held
//     or was itself let go. A merge goes this way only when it adds nothing
//     its parents don't have, as git makes a merge anew without that.
//
// Anything else is lost work and keeps, and so does a case the logs leave in
// doubt. What gets past the rules: an amend that dropped a file, something
// written in one commit and taken out in a later one that isn't its plain
// revert, when the end result is held, a commit changed while a rebase conflict
// was resolved or settled by a rebase's own options, a stash that was dropped,
// a commit made with git commit-tree that was only checked out or reset onto,
// and a commit whose only log went with git worktree remove.
//
// A pass remembers what these rules said (leftover_memory.go). A change to
// any of them, readMade's reading of the logs included, needs a new
// leftoverMemorySchema, or a clone that didn't change keeps the old answer.

// The reasons a leftover commit is let go, as the removal record words them.
const (
	goSameFiles  = "a held commit has the same files"
	goSameChange = "a held commit makes the same change"
	goWholeOne   = "its whole change is in one held commit"
	goWholeLine  = "its whole change is in a held branch"
	goReplaced   = "it was amended, and what replaced it is held or was let go"
	goRebased    = "it was rebased, and the commit made from it is held or was let go"
	goRemote     = "a remote holds it or its content"
	goDiscarded  = "a person discarded it"
)

// leftoverTime bounds the whole judgment of one clone's leftovers. Past it
// the clone couldn't be checked, which keeps. maxLeftovers bounds how many
// are judged. Variables so a test can lower them.
var (
	leftoverTime = 12 * time.Second
	maxLeftovers = 5000
)

// LostCommit is a leftover commit that keeps: Repo names the repository in
// evidence, and Subject is the commit's own first line. With are the other
// lost commits a person gives up with this one, newest first: the ones in its
// history, and the ones an amend or a rebase replaced with any of them.
type LostCommit struct {
	Repo, Commit, Subject string
	With                  []LostCommit
}

// label names the commit in evidence: commit <short id> "<subject>".
func (c LostCommit) label() string {
	return "commit " + shortID(c.Commit) + " " + strconv.Quote(ScrubEvidence(c.Subject, 80))
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// commitFacts is what the rules read of one commit.
type commitFacts struct {
	tree      string
	parents   []string
	author    string // name, email, time and subject
	subject   string
	committed int64
}

// leftoverJudge judges one clone's leftovers.
type leftoverJudge struct {
	e *Env
	t repoTarget
	o callOpts

	// left are the leftovers, newest first; facts has all of them.
	left  []string
	isMy  map[string]bool
	facts map[string]commitFacts
	// amended maps a commit to what the logs say replaced it, and rebased
	// maps a leftover to the commits a rebase made from it.
	amended map[string][]string
	rebased map[string][]string
	// present are the commits the logs name that are still there.
	present map[string]bool
	// why is the reason each commit is let go.
	why map[string]string
	// past is the leftovers' history, themselves included, down to where it
	// meets the default branch, and treeCount how many commits of it have each
	// tree (readPast).
	past      map[string]pastCommit
	treeCount map[string]int
	// change is the fingerprint of each leftover's own change and undo that
	// of the change that takes it back, both read once (readChanges).
	change, undo map[string]string
}

type pastCommit struct {
	tree    string
	parents []string
}

// madeLogs is what the logs say was made in a clone.
type madeLogs struct {
	made    map[string]bool
	amended map[string][]string
	rebases []rebaseRun
	stashes []string
	// digest is a hash of every line read of the HEADs' and branches' logs,
	// for the re-read to compare. The stashes are compared on their own.
	digest string
	// noHeadLog is set when a worktree has no log of HEAD.
	noHeadLog bool
}

// rebaseRun is one rebase a log of HEAD tells of, other than an aborted one:
// the tip it started from, the commit it moved the work onto and the commits
// made while it ran.
type rebaseRun struct {
	from, onto string
	made       []string
}

// rebaseRuns finds the rebases in one log of HEAD. finished maps a branch and
// the tip a rebase gave it to the tip it had, by the branch's own log.
//
// A detached HEAD's rebase writes no line when it ends, so a run ends at the
// next line that only moves HEAD. One that was given up looks the same, which
// does no harm: only a commit the rebase made can stand for an old one. But a
// run with no last line that began on a branch may have been of another
// branch, as git rebase <onto> <branch> is, and the log doesn't say which. It
// doesn't count.
//
// Only what the rebase itself committed counts as made by it. A plain commit
// made while it was stopped can be new work with the author, time and subject
// of a commit it skipped.
func rebaseRuns(lines []logLine, finished map[string]string) []rebaseRun {
	var runs []rebaseRun
	var run *rebaseRun
	on, startedOn := "", ""
	end := func(finished bool) {
		if run != nil && len(run.made) > 0 && (finished || detachedAt(startedOn)) {
			runs = append(runs, *run)
		}
		run = nil
	}
	for _, line := range lines {
		action, rest := logAction(line.message)
		switch {
		case strings.HasSuffix(action, "(start)"):
			end(false)
			run, startedOn = &rebaseRun{from: line.old, onto: line.new}, on
		case strings.HasSuffix(action, "(abort)"):
			run = nil
		case strings.HasSuffix(action, "(reset)"):
			// With --rebase-merges, a step back to a commit already there.
		case strings.HasSuffix(action, "(finish)"):
			branch, named := strings.CutPrefix(rest, "returning to refs/heads/")
			if run != nil && named {
				if was, ok := finished[branch+" "+line.new]; ok {
					run.from = was
				} else if startedOn != branch {
					// It was started from another branch, whose tip isn't
					// what was rebased.
					run = nil
				}
			}
			end(true)
			if named {
				on = branch
			}
		case onlyMoves(line):
			end(false)
			if action == "checkout" {
				if i := strings.LastIndex(rest, " to "); i >= 0 {
					on = rest[i+len(" to "):]
				}
			}
		case run != nil && (byRebase(action) || strings.HasSuffix(action, "(amend)") && slices.Contains(run.made, line.old)):
			run.made = append(run.made, line.new)
		}
	}
	end(false)
	return runs
}

// byRebase reports whether a log line's action is a rebase's own step, one
// git pull ran included.
func byRebase(action string) bool {
	word, _, _ := strings.Cut(action, " ")
	return strings.TrimSuffix(word, ":") == "rebase" || word == "pull" && strings.HasSuffix(action, ")")
}

// detachedAt reports whether on, what a checkout's log line says HEAD moved
// to, is surely no local branch: a whole commit id, HEAD or a commit before
// it, or a branch of origin.
func detachedAt(on string) bool {
	return isObjectID(on) || on == "HEAD" || strings.HasPrefix(on, "HEAD~") || strings.HasPrefix(on, "HEAD^") || strings.HasPrefix(on, "origin/")
}

// logAction splits a log line's message into what git did and the rest,
// which can be a commit's subject. An action can hold a URL.
func logAction(message string) (action, rest string) {
	action, rest, ok := strings.Cut(message, ": ")
	if !ok {
		action = strings.TrimSuffix(message, ":")
	}
	return action, rest
}

// readMade reads the logs of every worktree's HEAD and of the local
// branches. Lines that only move a ref (a checkout, a reset, a fetch) make
// nothing: somebody else's branch checked out for a look isn't this clone's
// work.
func readMade(common string) (madeLogs, error) {
	m := madeLogs{made: map[string]bool{}, amended: map[string][]string{}}
	var heads [][]logLine
	finished := map[string]string{}
	if _, err := os.Lstat(filepath.Join(common, "reftable")); err == nil {
		return m, errors.New(whyNotFiles)
	}
	admins, err := worktreeAdmins(common)
	if err != nil {
		return m, err
	}
	logs := &logReader{common: common}
	sum := sha256.New()
	add := func(p string, worktree bool) (bool, error) {
		lines, err := logs.read(p)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		rel, _ := filepath.Rel(common, p)
		if err != nil {
			return false, fmt.Errorf("the log %s can't be read: %w", filepath.ToSlash(rel), err)
		}
		fmt.Fprintf(sum, "%s\x00", rel)
		for i, line := range lines {
			fmt.Fprintf(sum, "%s %s %s\n", line.old, line.new, line.message)
			if worktree && i == 0 && zeroID(line.old) && line.message == "" {
				// git worktree add starts a worktree's log this way. In any
				// other log, only git update-ref writes such a line.
				continue
			}
			action, _ := logAction(line.message)
			if replacesCommit(action) && !zeroID(line.old) {
				m.amended[line.old] = append(m.amended[line.old], line.new)
			}
			branch, ok := strings.CutPrefix(filepath.ToSlash(rel), "logs/refs/heads/")
			if ok && strings.HasSuffix(action, "(finish)") {
				finished[branch+" "+line.new] = line.old
			}
			if !zeroID(line.new) && !onlyMoves(line) {
				m.made[line.new] = true
			}
		}
		if filepath.Base(filepath.Dir(p)) == "logs" {
			heads = append(heads, lines)
		}
		return len(lines) > 0, nil
	}
	for _, dir := range append([]string{common}, admins...) {
		found, err := add(filepath.Join(dir, "logs", "HEAD"), dir != common)
		if err != nil {
			return m, err
		}
		m.noHeadLog = m.noHeadLog || !found
	}
	branches := filepath.Join(common, "logs", "refs", "heads")
	err = filepath.WalkDir(branches, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil && p == branches && errors.Is(err, fs.ErrNotExist):
			return fs.SkipAll
		case err != nil:
			return err
		case d.IsDir():
			return nil
		}
		_, err = add(p, false)
		return err
	})
	if err != nil {
		return m, err
	}
	for _, lines := range heads {
		m.rebases = append(m.rebases, rebaseRuns(lines, finished)...)
	}
	lines, err := logs.read(filepath.Join(common, "logs", "refs", "stash"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return m, fmt.Errorf("the stash's log can't be read: %w", err)
	}
	for _, line := range lines {
		m.stashes = append(m.stashes, line.new)
	}
	m.digest = hex.EncodeToString(sum.Sum(nil))
	return m, nil
}

// readLogs is readMade for the rule and for its re-read. With no log of HEAD
// nothing says what was made here, so every commit the clone itself stores is
// asked about, and what it stores counts in the digest: a commit made since
// adds no line to any log. What it borrows from a shared store isn't its own.
func (e *Env) readLogs(ctx context.Context, dirs repoDirs, o callOpts, common string) (madeLogs, error) {
	logs, err := readMade(common)
	if err != nil || !logs.noHeadLog {
		return logs, err
	}
	own, err := e.ownObjects(ctx, dirs, o, common)
	if err != nil {
		return logs, err
	}
	own = uniq(own)
	for _, id := range own {
		logs.made[id] = true
	}
	sum := sha256.Sum256([]byte(logs.digest + "\n" + strings.Join(own, "\n")))
	logs.digest = hex.EncodeToString(sum[:])
	return logs, nil
}

// replacesCommit reports whether a log line's action puts a new commit in
// the place of the old one.
func replacesCommit(action string) bool {
	for _, s := range []string{"(amend)", "(fixup)", "(squash)", "(reword)"} {
		if strings.HasSuffix(action, s) {
			return true
		}
	}
	return false
}

// onlyMoves reports whether a log line moved a ref to a commit that was
// already there. A line that makes a commit ends in its subject, which can
// say anything, so only a pull or a merge is asked whether it was a
// fast-forward, and only when nothing but its own words stands before that.
func onlyMoves(line logLine) bool {
	for _, p := range []string{"checkout:", "reset:", "clone:", "branch:", "Branch:", "fetch"} {
		if strings.HasPrefix(line.message, p) {
			return true
		}
	}
	action, rest := logAction(line.message)
	for _, s := range []string{"(start)", "(finish)", "(abort)"} {
		if strings.HasSuffix(action, s) {
			return true
		}
	}
	word, _, _ := strings.Cut(action, " ")
	return rest == "Fast-forward" && (word == "pull" || word == "merge") && !strings.HasSuffix(action, ")")
}

// logsDir is the common git directory t's logs are in.
func (t repoTarget) logsDir() (string, error) {
	dir := t.repo.Common
	if dir == "" {
		dir = t.Dirs.GitDir
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("the clone's git directory isn't known")
	}
	return dir, nil
}

// leftovers judges the leftover commits of t's clone by what the clone holds.
// refs are every ref and worktree HEAD that stays judged on its own: what one
// of them reaches is held here. It returns the judge, whose lost commits are
// still to be asked of the remotes; nil when the clone has no leftover at all.
func (e *Env) leftovers(ctx context.Context, t repoTarget, o callOpts, refs []ref, common string, logs madeLogs) (*leftoverJudge, error) {
	if len(logs.made) == 0 {
		return nil, nil
	}
	j := &leftoverJudge{e: e, t: t, o: o, isMy: map[string]bool{}, amended: logs.amended, rebased: map[string][]string{}, why: map[string]string{}}

	var tips []string
	for _, rf := range refs {
		tips = append(tips, rf.OID)
	}
	tips = append(tips, logs.stashes...)
	types, err := j.types(ctx, append(sortedSet(logs.made), tips...))
	if err != nil {
		return nil, err
	}
	j.present = map[string]bool{}
	var made, held []string
	for _, id := range sortedSet(logs.made) {
		if types[id] == "commit" {
			made = append(made, id)
			j.present[id] = true
		}
	}
	for _, id := range uniq(tips) {
		if types[id] == "commit" || types[id] == "tag" {
			held = append(held, id)
		}
	}
	if len(made) == 0 {
		return nil, nil
	}
	j.left, err = j.revs(ctx, made, held)
	if err != nil {
		return nil, err
	}
	if len(j.left) == 0 {
		return nil, nil
	}
	if len(j.left) > maxLeftovers {
		return nil, fmt.Errorf("it has more than %d commits only its logs hold", maxLeftovers)
	}
	for _, c := range j.left {
		j.isMy[c] = true
	}
	if j.facts, err = j.read(ctx, j.left); err != nil {
		return nil, err
	}
	for _, c := range j.left {
		if _, ok := j.facts[c]; !ok {
			return nil, errors.New("a commit only its logs hold can't be read")
		}
	}
	basis := leftoverBasis(common, logs, refs, j.left)
	why, known := t.leftoverMemory.recall(t.Rel, basis)
	if known {
		j.why = why
		if j.done() {
			return j, nil
		}
	}
	if err := j.replacements(ctx, logs.rebases); err != nil {
		return nil, err
	}
	if known {
		return j, nil
	}
	if err := j.judge(ctx, refs, held, types); err != nil {
		return nil, err
	}
	t.leftoverMemory.remember(t.Rel, basis, j.why)
	return j, nil
}

// replacements settles which commit stands for which old one. A line that
// only looks like an amend, as when a rebase rewords a commit it just made on
// top of the one before, is dropped: the new commit is a child of the old. A
// rebase replaced a leftover with each commit it made that has the
// leftover's author, time and subject; one it skipped it replaced with
// nothing. When two of the commits it moved have the same three, as the
// halves of a split commit can, nothing says which one was made anew, and
// neither counts as replaced.
func (j *leftoverJudge) replacements(ctx context.Context, rebases []rebaseRun) error {
	for old, news := range j.amended {
		j.amended[old] = slices.DeleteFunc(news, func(n string) bool { return slices.Contains(j.facts[n].parents, old) })
	}
	var made []string
	for _, r := range rebases {
		for _, id := range r.made {
			if j.present[id] {
				made = append(made, id)
			}
		}
	}
	if len(made) == 0 {
		return nil
	}
	facts, err := j.read(ctx, uniq(made))
	if err != nil {
		return err
	}
	var ontos []string
	for _, r := range rebases {
		ontos = append(ontos, r.onto)
	}
	types, err := j.types(ctx, ontos)
	if err != nil {
		return err
	}
	for _, r := range rebases {
		by := map[string][]string{}
		for _, id := range r.made {
			if f, ok := facts[id]; ok {
				by[f.author] = append(by[f.author], id)
			}
		}
		line := slices.DeleteFunc(j.line(r.from), func(c string) bool {
			return slices.Contains(r.made, c) || len(by[j.facts[c].author]) == 0
		})
		if len(line) == 0 || types[r.onto] != "commit" {
			continue
		}
		ids, err := j.revs(ctx, []string{r.from}, []string{r.onto})
		if err != nil {
			return err
		}
		moved, err := j.read(ctx, ids)
		if err != nil {
			return err
		}
		alike := map[string]int{}
		for _, f := range moved {
			alike[f.author]++
		}
		for _, c := range line {
			key := j.facts[c].author
			if alike[key] != 1 {
				continue
			}
			if len(j.facts[c].parents) > 1 {
				// The merge a rebase makes in this one's place has nothing of
				// what was added in it by hand.
				plain, err := j.plainMerge(ctx, c)
				if err != nil {
					return err
				}
				if !plain {
					continue
				}
			}
			j.rebased[c] = append(j.rebased[c], by[key]...)
		}
	}
	return nil
}

// plainMerge reports whether everything in merge c is in one of its parents:
// git's combined diff shows only what differs from all of them.
func (j *leftoverJudge) plainMerge(ctx context.Context, c string) (bool, error) {
	out, err := j.words(ctx, false, "", append(append([]string{"diff-tree", "--cc", "--no-commit-id"}, diffFlags...), c)...)
	return len(out) == 0, err
}

// replacedBy are the commits that stand for old by the logs' word.
func (j *leftoverJudge) replacedBy(old string) []string {
	return slices.Concat(j.amended[old], j.rebased[old])
}

// judge applies the rules, the cheap ones first: comparing whole branches
// takes a process or two for each, so it is left to what nothing else
// explains.
func (j *leftoverJudge) judge(ctx context.Context, refs []ref, heldTips []string, types map[string]string) error {
	main := defaultRef(refs, types)
	base, err := j.readPast(ctx, main)
	if err != nil {
		return err
	}
	var not []string
	if base != "" {
		not = []string{base}
	}
	held, err := j.revs(ctx, heldTips, not)
	if err != nil {
		return err
	}
	facts, err := j.read(ctx, held)
	if err != nil {
		return err
	}
	byTree := map[string][]string{}
	for c, f := range facts {
		byTree[f.tree] = append(byTree[f.tree], c)
	}
	for _, c := range j.left {
		same := byTree[j.facts[c].tree]
		if len(same) == 0 {
			continue
		}
		mine, err := j.revs(ctx, []string{c}, not)
		if err != nil {
			return err
		}
		own := map[string]bool{}
		for _, id := range mine {
			own[id] = true
		}
		if slices.ContainsFunc(same, func(id string) bool { return !own[id] }) {
			if err := j.lineGoes(ctx, c, goSameFiles); err != nil {
				return err
			}
		}
	}
	j.followAmends()
	if j.done() {
		return nil
	}

	patches, err := j.patches(ctx, held)
	if err != nil {
		return err
	}
	if err := j.readChanges(ctx); err != nil {
		return err
	}
	heldPatch := map[string]bool{}
	for _, p := range patches {
		heldPatch[p] = true
	}
	for _, c := range j.left {
		if p := j.change[c]; p != "" && heldPatch[p] {
			j.goes(c, goSameChange)
		}
	}
	j.followAmends()
	if j.done() {
		return nil
	}

	wholes := map[string]string{}
	for _, c := range j.left {
		if j.why[c] != "" {
			continue
		}
		if wholes[c], err = j.whole(ctx, main, c); err != nil {
			return err
		}
		if wholes[c] != "" && heldPatch[wholes[c]] {
			if err := j.lineGoes(ctx, c, goWholeOne); err != nil {
				return err
			}
		}
	}
	j.followAmends()
	if j.done() || main == "" {
		return nil
	}

	// A branch that took in a leftover's change was written after it, so a
	// remote branch older than every leftover still unexplained is passed
	// over. A tip the default branch contains adds nothing to compare.
	oldest := int64(-1)
	for _, c := range j.left {
		if at := j.facts[c].committed; j.why[c] == "" && (oldest < 0 || at < oldest) {
			oldest = at
		}
	}
	unmerged, err := j.revs(ctx, heldTips, []string{main})
	if err != nil {
		return err
	}
	ahead := map[string]bool{}
	for _, c := range unmerged {
		ahead[c] = true
	}
	branches := map[string]bool{}
	for _, rf := range refs {
		if !ahead[rf.OID] || strings.HasPrefix(rf.Name, "refs/tags/") {
			continue
		}
		f, ok := facts[rf.OID]
		if !strings.HasPrefix(rf.Name, trackingRefRoot) || !ok || f.committed >= oldest {
			branches[rf.OID] = true
		}
	}
	heldWhole := map[string]bool{}
	for _, tip := range sortedSet(branches) {
		w, err := j.whole(ctx, main, tip)
		if err != nil {
			return err
		}
		if w != "" {
			heldWhole[w] = true
		}
	}
	for _, c := range j.left {
		if j.why[c] == "" && wholes[c] != "" && heldWhole[wholes[c]] {
			if err := j.lineGoes(ctx, c, goWholeLine); err != nil {
				return err
			}
		}
	}
	j.followAmends()
	return nil
}

// defaultRef is the clone's copy of its remote's default branch: what a
// remote's HEAD names, or else its main or master.
func defaultRef(refs []ref, types map[string]string) string {
	for _, want := range []string{"/HEAD", "/main", "/master"} {
		for _, rf := range refs {
			rest, ok := strings.CutPrefix(rf.Name, trackingRefRoot)
			if ok && strings.Count(rest, "/") == 1 && strings.HasSuffix(rest, want) && types[rf.OID] == "commit" {
				return rf.OID
			}
		}
	}
	return ""
}

func (j *leftoverJudge) goes(c, reason string) {
	if j.why[c] == "" {
		j.why[c] = reason
	}
}

// lineGoes lets c go with the leftovers in its history: the whole line's
// result is what is held. A commit with exactly the files of an earlier one
// undid all that lies between, as a revert does, or a merge that took nothing
// from one side, and a revert with other work before it undid the one commit.
// What was undone isn't in the result, so it stays to be judged on its own, but
// for the commits that themselves only put earlier files back. What a later
// commit took out while it did something else goes unnoticed, as it would in a
// squash merge.
func (j *leftoverJudge) lineGoes(ctx context.Context, c, reason string) error {
	line := j.line(c)
	if len(line) > 1 {
		if err := j.readChanges(ctx); err != nil {
			return err
		}
	}
	undone := j.undone(line)
	seen, trees := map[string]bool{}, map[string]bool{}
	todo := []string{c}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		trees[j.past[id].tree] = true
		if !j.isMy[id] {
			continue
		}
		if !undone[id] {
			j.goes(id, reason)
		}
		if back := j.sameFilesBefore(id); back != "" {
			todo = append(todo, back)
		} else {
			todo = append(todo, j.facts[id].parents...)
		}
	}
	for _, id := range line {
		if !seen[id] && trees[j.facts[id].tree] {
			j.goes(id, reason)
		}
	}
	return nil
}

// undone are the commits of line that a later one of it takes back whole and
// none after that makes again. One that itself takes back an earlier commit
// isn't among them: it has only what was there before.
func (j *leftoverJudge) undone(line []string) map[string]bool {
	in := map[string]bool{}
	for _, id := range line {
		in[id] = true
	}
	out := map[string]bool{}
	// Newest first: later says for a change whether the newest commit seen
	// that has to do with it makes it (true) or takes it back.
	later := map[string]bool{}
	var order []string
	for _, id := range j.left {
		if in[id] && j.change[id] != "" {
			order = append(order, id)
		}
	}
	for _, id := range order {
		made, seen := later[j.change[id]]
		if seen && !made {
			out[id] = true
		}
		if !seen {
			later[j.change[id]] = true
		}
		if _, seen := later[j.undo[id]]; !seen {
			later[j.undo[id]] = false
		}
	}
	earlier := map[string]bool{}
	for _, id := range slices.Backward(order) {
		if earlier[j.undo[id]] {
			delete(out, id)
		}
		earlier[j.change[id]] = true
	}
	return out
}

// readChanges reads change and undo for every leftover, once.
func (j *leftoverJudge) readChanges(ctx context.Context) (err error) {
	if j.change != nil {
		return nil
	}
	change, err := j.patches(ctx, j.left)
	if err != nil {
		return err
	}
	if j.undo, err = j.patches(ctx, j.left, "-R"); err != nil {
		return err
	}
	j.change = change
	return nil
}

// sameFilesBefore is the nearest commit in c's history with exactly c's
// files, "" when there is none.
func (j *leftoverJudge) sameFilesBefore(c string) string {
	tree := j.past[c].tree
	if j.treeCount[tree] < 2 {
		return ""
	}
	seen, todo := map[string]bool{c: true}, slices.Clone(j.past[c].parents)
	for len(todo) > 0 {
		id := todo[0]
		todo = todo[1:]
		p, ok := j.past[id]
		if !ok || seen[id] {
			continue
		}
		if p.tree == tree {
			return id
		}
		seen[id] = true
		todo = append(todo, p.parents...)
	}
	return ""
}

// readPast reads the leftovers' history into past, down to and including the
// commit where all of it meets main, which it returns. With no such commit it
// returns "" and reads all of the history.
func (j *leftoverJudge) readPast(ctx context.Context, main string) (base string, err error) {
	if main != "" {
		out, err := j.words(ctx, true, "", append([]string{"merge-base", "--octopus", main}, j.left...)...)
		if err != nil {
			return "", err
		}
		if len(out) > 0 {
			base = out[0]
		}
	}
	cmd, err := j.git(ctx, "log", "--no-color", "--format=%H %T %P", "--stdin")
	if err != nil {
		return "", err
	}
	in := strings.Join(j.left, "\n") + "\n"
	if base != "" {
		in += base + "^!\n"
	}
	cmd.Stdin = strings.NewReader(in)
	out, err := run(cmd)
	if err != nil {
		return "", fmt.Errorf("git log: %w", err)
	}
	j.past, j.treeCount = map[string]pastCommit{}, map[string]int{}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			j.past[f[0]] = pastCommit{tree: f[1], parents: f[2:]}
			j.treeCount[f[1]]++
		}
	}
	for _, c := range j.left {
		if _, ok := j.past[c]; !ok {
			return "", errors.New("the history of a commit only its logs hold can't be read")
		}
	}
	return base, nil
}

// line is c and the leftovers in its history, none when c isn't one.
func (j *leftoverJudge) line(c string) []string {
	var out []string
	seen, todo := map[string]bool{}, []string{c}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !j.isMy[id] || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		todo = append(todo, j.facts[id].parents...)
	}
	return out
}

// followAmends lets go what a commit that is held or let go replaced, until
// nothing changes: one commit may be amended or rebased many times.
func (j *leftoverJudge) followAmends() {
	// One that is there and no leftover is held; one git has dropped
	// replaces nothing.
	settled := func(n string) bool { return j.why[n] != "" || !j.isMy[n] && j.present[n] }
	for changed := true; changed; {
		changed = false
		for _, old := range j.left {
			switch {
			case j.why[old] != "":
			case slices.ContainsFunc(j.amended[old], settled):
				j.why[old], changed = goReplaced, true
			case slices.ContainsFunc(j.rebased[old], settled):
				j.why[old], changed = goRebased, true
			}
		}
	}
}

func (j *leftoverJudge) done() bool {
	return !slices.ContainsFunc(j.left, func(c string) bool { return j.why[c] == "" })
}

// lost are the leftovers nothing explains, newest first.
func (j *leftoverJudge) lost() []string {
	var out []string
	for _, c := range j.left {
		if j.why[c] == "" {
			out = append(out, c)
		}
	}
	return out
}

// heldRemotely takes the remotes' answer on the lost commits. One whose
// content the default branch has takes its line with it, as lineGoes says.
func (j *leftoverJudge) heldRemotely(ctx context.Context, refs []ref, held map[string]bool) error {
	types := map[string]string{}
	for _, rf := range refs {
		types[rf.OID] = "commit"
	}
	if j.past == nil {
		// The clone's own judgment was remembered.
		if _, err := j.readPast(ctx, defaultRef(refs, types)); err != nil {
			return err
		}
	}
	for _, c := range j.lost() {
		if held[c] {
			if err := j.lineGoes(ctx, c, goRemote); err != nil {
				return err
			}
		}
	}
	j.followAmends()
	return nil
}

// named are the lost commits to name: the newest of each line, without one
// whose replacement is named already. Every lost commit is one of these or
// goes with one, so it is empty only when nothing is lost.
func (j *leftoverJudge) named() []LostCommit {
	lost := j.lost()
	below := map[string]bool{}
	for _, c := range lost {
		if slices.ContainsFunc(j.replacedBy(c), func(n string) bool { return j.isMy[n] && j.why[n] == "" && n != c }) {
			below[c] = true
		}
	}
	for _, c := range lost {
		if below[c] {
			continue
		}
		for _, id := range j.line(c) {
			if id != c {
				below[id] = true
			}
		}
	}
	var out []LostCommit
	told := map[string]bool{}
	name := func(c string) {
		lc := j.lostCommit(c)
		told[c] = true
		for _, id := range j.goesWith(c) {
			lc.With = append(lc.With, j.lostCommit(id))
			told[id] = true
		}
		out = append(out, lc)
	}
	for _, c := range lost {
		if !below[c] {
			name(c)
		}
	}
	// Two commits can each have replaced the other: an amend that undoes the
	// one before it within a second makes the first commit again.
	for _, c := range lost {
		if !told[c] {
			name(c)
		}
	}
	return out
}

func (j *leftoverJudge) lostCommit(c string) LostCommit {
	return LostCommit{Repo: filepath.ToSlash(j.t.Rel), Commit: c, Subject: j.facts[c].subject}
}

// goesWith are the lost commits that nothing names once c is given up, newest
// first and without c: its lost history, and what an amend or a rebase
// replaced with one of these.
func (j *leftoverJudge) goesWith(c string) []string {
	goes := map[string]bool{}
	for _, id := range j.line(c) {
		if j.why[id] == "" {
			goes[id] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, old := range j.left {
			if j.why[old] == "" && !goes[old] && slices.ContainsFunc(j.replacedBy(old), func(n string) bool { return goes[n] }) {
				goes[old], changed = true, true
			}
		}
	}
	if len(goes) < 2 {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(j.left), func(id string) bool { return id == c || !goes[id] })
}

// letGo are the leftovers let go, each with its reason, for the removal
// record.
func (j *leftoverJudge) letGo() []release.LetGo {
	var out []release.LetGo
	for _, c := range j.left {
		if j.why[c] != "" {
			out = append(out, release.LetGo{Repo: filepath.ToSlash(j.t.Rel), Commit: c, Subject: ScrubEvidence(j.facts[c].subject, 200), Reason: j.why[c]})
		}
	}
	return out
}

// leftoverOutcome is what checkLeftovers found in one clone: at most one of
// keep and err, and the leftovers it let go.
type leftoverOutcome struct {
	keep, err string
	// logs is the digest of the logs it was judged by.
	logs  string
	lost  []LostCommit
	letGo []release.LetGo
}

// checkLeftovers judges the commits only the logs of t's clone hold. refs are
// the clone's refs and every worktree's HEAD, each judged on its own by
// checkHeld. The remotes are asked last, about what nothing in the clone
// explains, and a person's discard is asked after them.
func (e *Env) checkLeftovers(ctx context.Context, t repoTarget, o callOpts, refs []ref, ps proofSet) leftoverOutcome {
	ctx, cancel := context.WithTimeout(ctx, leftoverTime)
	defer cancel()
	failed := func(err error) leftoverOutcome {
		why := err.Error()
		if ctx.Err() != nil {
			why = "the check ran out of time"
		}
		return leftoverOutcome{err: "commits only its logs hold couldn't be checked: " + why}
	}
	common, err := t.logsDir()
	if err != nil {
		return failed(err)
	}
	logs, err := e.readLogs(ctx, t.Dirs, o, common)
	if err != nil {
		return failed(err)
	}
	j, err := e.leftovers(ctx, t, o, refs, common, logs)
	if err != nil {
		return failed(err)
	}
	if j == nil {
		return leftoverOutcome{logs: logs.digest}
	}
	var unread error
	if len(j.lost()) > 0 && len(ps.remotes) > 0 {
		if unread, err = j.askRemotes(ctx, refs, ps); err != nil {
			return failed(err)
		}
	}
	// Only the commits the record names: one that became lost after the
	// person confirmed, as when a branch is deleted, was never shown to them.
	// So this is last, and no rule draws on what goes here.
	for _, c := range j.lost() {
		if t.discardedCommit(c) {
			j.goes(c, goDiscarded)
		}
	}
	out := leftoverOutcome{letGo: j.letGo(), logs: logs.digest}
	named := j.named()
	if len(named) == 0 {
		return out
	}
	out.lost = named
	var labels []string
	for _, c := range named {
		label := c.label()
		if n := len(c.With); n > 0 {
			label += fmt.Sprintf(" and %d more under it", n)
		}
		labels = append(labels, label)
	}
	if unread != nil {
		out.err = nameSome(labels) + " couldn't be checked against the clone URL: " + unread.Error()
		return out
	}
	dir := t.Dirs.WorkTree
	if dir == "" {
		dir = t.Dirs.GitDir
	}
	is, it := "is", shortID(named[0].Commit)
	if len(named) > 1 {
		is, it = "are", "<commit>"
	}
	out.keep = fmt.Sprintf("%s %s on no branch, tag, stash or remote; to save it: git -C %s push origin %s:refs/heads/<name>",
		nameSome(labels), is, dir, it)
	return out
}

// askRemotes lets go what a proof remote holds of the lost commits. unread is
// why the answer isn't whole: a remote that couldn't be read may hold what is
// left.
func (j *leftoverJudge) askRemotes(ctx context.Context, refs []ref, ps proofSet) (unread, err error) {
	st, err := j.e.newStore()
	if err != nil {
		return nil, fmt.Errorf("scratch store unusable: %w", err)
	}
	defer st.remove()
	var answers []proofAnswer
	for _, pr := range ps.remotes {
		res, storeErr := j.e.remoteRefs(ctx, st, pr.url)
		switch {
		case storeErr != nil:
			return nil, fmt.Errorf("scratch store unusable: %w", storeErr)
		case res.err != nil:
			unread = errors.New(unreachableText(pr, res.err))
		default:
			answers = append(answers, proofAnswer{pr: pr, refs: res.refs, tips: res.tips})
		}
	}
	if len(answers) == 0 {
		return unread, nil
	}
	held := map[string]bool{}
	var ask []string
	for _, c := range j.lost() {
		if liveTip(answers, c) {
			held[c] = true
			continue
		}
		ask = append(ask, c)
	}
	if len(ask) > 0 {
		got, errs := j.e.heldCommits(ctx, j.t, j.o, answers, ask)
		if len(errs) > 0 {
			unread = errors.New(errs[0])
		}
		for _, c := range ask {
			held[c] = held[c] || got[c]
		}
	}
	return unread, j.heldRemotely(ctx, refs, held)
}

// git builds one of the judge's calls.
func (j *leftoverJudge) git(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return j.e.gitCommand(ctx, j.t.Dirs, j.o, args...)
}

// words runs a call and splits what it prints. With orNone, exit 1 is an
// empty answer: merge-base found no base.
func (j *leftoverJudge) words(ctx context.Context, orNone bool, in string, args ...string) ([]string, error) {
	cmd, err := j.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	if in != "" {
		cmd.Stdin = strings.NewReader(in)
	}
	out, err := run(cmd)
	if err != nil {
		if orNone && ctx.Err() == nil && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.Fields(string(out)), nil
}

// revs lists the commits of tips that none of not reaches, newest first.
func (j *leftoverJudge) revs(ctx context.Context, tips, not []string) ([]string, error) {
	if len(tips) == 0 {
		return nil, nil
	}
	var in strings.Builder
	for _, id := range tips {
		in.WriteString(id + "\n")
	}
	for _, id := range not {
		in.WriteString("^" + id + "\n")
	}
	return j.words(ctx, false, in.String(), "rev-list", "--topo-order", "--stdin")
}

// types is the object type of each id the clone holds.
func (j *leftoverJudge) types(ctx context.Context, ids []string) (map[string]string, error) {
	cmd, err := j.git(ctx, "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(strings.Join(uniq(ids), "\n") + "\n")
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	types := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if id, kind, ok := strings.Cut(line, " "); ok && kind != "missing" {
			types[id] = kind
		}
	}
	return types, nil
}

// read reads the facts of commits.
func (j *leftoverJudge) read(ctx context.Context, commits []string) (map[string]commitFacts, error) {
	facts := map[string]commitFacts{}
	if len(commits) == 0 {
		return facts, nil
	}
	cmd, err := j.git(ctx, "log", "--no-walk=unsorted", "--stdin", "--no-color",
		"--format=%H%x00%T%x00%P%x00%ct%x00%an%x00%ae%x00%at%x00%s")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(strings.Join(commits, "\n") + "\n")
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.SplitN(line, "\x00", 8)
		if len(f) != 8 {
			continue
		}
		at, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			return nil, errors.New("git log: a commit's time doesn't parse")
		}
		facts[f[0]] = commitFacts{tree: f[1], parents: strings.Fields(f[2]), committed: at,
			author: strings.Join(f[4:], "\x00"), subject: f[7]}
	}
	return facts, nil
}

// diffFlags make a diff depend on nothing the repository's configuration
// says: no program runs, and a changed submodule is shown. Without the a/ and
// b/ before a name, a change and the reverse of its revert read the same.
var diffFlags = []string{"--no-prefix", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color",
	"--full-index", "--ignore-submodules=none", "--submodule=short"}

// patches is the fingerprint of each commit's own change. A merge has none,
// and neither has a commit that changes nothing.
func (j *leftoverJudge) patches(ctx context.Context, commits []string, extra ...string) (map[string]string, error) {
	if len(commits) == 0 {
		return map[string]string{}, nil
	}
	args := append([]string{"log", "--no-walk=unsorted", "--stdin", "--no-merges", "-p", "--format=commit %H"}, diffFlags...)
	args = append(args, extra...)
	return j.prints(ctx, strings.Join(commits, "\n")+"\n", args...)
}

// whole is the fingerprint of everything c changes since it left main, ""
// when that is nothing or c has no history in common with it.
func (j *leftoverJudge) whole(ctx context.Context, main, c string) (string, error) {
	base, err := j.fork(ctx, main, c)
	if err != nil || base == "" || base == c {
		return "", err
	}
	args := append([]string{"diff-tree", "-r", "-p"}, diffFlags...)
	prints, err := j.prints(ctx, "", append(args, base, c)...)
	return prints[""], err
}

func (j *leftoverJudge) fork(ctx context.Context, main, c string) (string, error) {
	if main == "" {
		return "", nil
	}
	out, err := j.words(ctx, true, "", "merge-base", main, c)
	if err != nil || len(out) == 0 {
		return "", err
	}
	return out[0], nil
}

// prints runs a diff call and fingerprints each commit's change in it, under
// "" for a diff with no commit line.
func (j *leftoverJudge) prints(ctx context.Context, in string, args ...string) (map[string]string, error) {
	cmd, err := j.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	if in != "" {
		cmd.Stdin = strings.NewReader(in)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	prints, readErr := fingerprintDiff(out)
	if readErr != nil {
		// Drain what is left so git can end.
		_, _ = io.Copy(io.Discard, out)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git %s: %s", args[0], firstNonEmpty(lastLine(stderr.String()), err.Error()))
	}
	return prints, readErr
}

// fingerprintDiff hashes each commit's change in git's patch output. Where a
// hunk sits is left out, so a change moved by a rebase still matches.
// Everything else counts, white space included, and so do the ids of a file
// git shows as binary, whose content the patch doesn't have. git patch-id
// ignores white space, and in older versions what a binary file holds.
func fingerprintDiff(r io.Reader) (map[string]string, error) {
	prints := map[string]string{}
	h, wrote, id, index := sha256.New(), false, "", ""
	flush := func() {
		if wrote {
			prints[id] = hex.EncodeToString(h.Sum(nil))
		}
		h.Reset()
		wrote, index = false, ""
	}
	put := func(s string) {
		_, _ = io.WriteString(h, s)
		wrote = true
	}
	br := bufio.NewReaderSize(r, 1<<16)
	// A line longer than the buffer comes in pieces; only its first piece
	// says what kind of line it is.
	start := true
	for {
		piece, err := br.ReadSlice('\n')
		s := string(piece)
		switch {
		case s == "":
		case !start:
			put(s)
		case strings.HasPrefix(s, "commit "):
			flush()
			id = strings.TrimSpace(strings.TrimPrefix(s, "commit "))
		case strings.HasPrefix(s, "index "):
			index = s
		case strings.HasPrefix(s, "Binary files "):
			put(index + s)
		case strings.HasPrefix(s, "@@ "):
			put("@@\n")
		case s == "\n" && !wrote:
			// The line between a commit and its patch.
		default:
			put(s)
		}
		start = strings.HasSuffix(s, "\n") || s == ""
		if err == io.EOF {
			break
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
	flush()
	return prints, nil
}

// ownObjects lists the ids of every object the clone itself stores, loose
// and packed, and none it borrows from another store.
func (e *Env) ownObjects(ctx context.Context, dirs repoDirs, o callOpts, common string) ([]string, error) {
	dir := filepath.Join(common, "objects")
	bad := func(err error) ([]string, error) {
		return nil, fmt.Errorf("this clone has no log of HEAD, and its own objects can't be listed: %w", err)
	}
	entries, err := readRealDir(dir)
	if err != nil {
		return bad(err)
	}
	var ids []string
	for _, en := range entries {
		name := en.Name()
		if len(name) != 2 || strings.Trim(name, "0123456789abcdef") != "" {
			continue
		}
		loose, err := readRealDir(filepath.Join(dir, name))
		if err != nil {
			return bad(err)
		}
		for _, l := range loose {
			if id := name + l.Name(); isObjectID(id) {
				ids = append(ids, id)
			}
		}
	}
	packs, err := readRealDir(filepath.Join(dir, "pack"))
	if errors.Is(err, fs.ErrNotExist) {
		return ids, nil
	}
	if err != nil {
		return bad(err)
	}
	for _, p := range packs {
		if !strings.HasSuffix(p.Name(), ".idx") {
			continue
		}
		if !p.Type().IsRegular() {
			return bad(errors.New("a pack's index isn't a regular file"))
		}
		f, err := os.Open(filepath.Join(dir, "pack", p.Name()))
		if err != nil {
			return bad(err)
		}
		cmd, err := e.gitCommand(ctx, dirs, o, "show-index")
		if err != nil {
			f.Close()
			return bad(err)
		}
		cmd.Stdin = f
		out, err := run(cmd)
		f.Close()
		if err != nil {
			return bad(err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if fields := strings.Fields(line); len(fields) >= 2 && isObjectID(fields[1]) {
				ids = append(ids, fields[1])
			}
		}
	}
	return ids, nil
}

// readRealDir lists dir, refusing one that is a link.
func readRealDir(dir string) ([]fs.DirEntry, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("not a directory")
	}
	return os.ReadDir(dir)
}

// uniq is ids without repeats and without git's "no commit", sorted.
func uniq(ids []string) []string {
	out := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == "" || zeroID(id) })
	sort.Strings(out)
	return slices.Compact(out)
}
