package removal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/testhook"
)

// The re-read before removal and the check after the flip.
//
// The rule's verdict is read once, early in a pass, and a unit is removed
// seconds later: after the gate, the reads of each worktree inside the
// instance, the flip of the instance's marker to removing and the checks
// after it. A writer that arrives in between could change a repository or a
// record and have that change deleted unseen. So after the gate allows a
// removal the pass reads every repository the walk found again (a fresh
// configuration check, git status, the index flags and a prunable
// worktree's staged entries), compares that with what the rule read, and
// records a snapshot of each repository's refs, HEADs, stashes and git logs and
// a hash of every record under .niwa. The records are compared too, with the hash
// the pass took before the rule judged the unit (ReadRecords), so a keep
// record written while the gate ran keeps the unit. After the flip it takes
// the same snapshot again, with the marker's own change to instance.json
// left out of the hash, and compares the two. Any difference keeps the unit and puts the marker
// back, and nothing is removed before that check has passed. The on-reap
// command runs last, once the instance is gone.
//
// Every entry is keyed by its path relative to the instance root, or
// "job:"-prefixed in the job directory. Every git call goes through
// gitCommand.

// RepoRead is one repository the walk found and what the rule read in it,
// carried on the verdict so the re-read and the check after the flip read the
// same repositories without a second walk.
type RepoRead struct {
	// Rel names the repository: its work tree, or its git directory when
	// it has none, relative to the instance, or "job:"-prefixed in the job
	// directory.
	Rel string

	dirs repoDirs
	// base is the root the walk found it under, in the form the walk used;
	// inInstance is true when that root is the instance, as against the job
	// directory.
	base       string
	inInstance bool
	linked     bool
	prunable   bool
	// wtInfo and gitInfo are what the walk saw at its directories; the
	// check after the flip compares them, so it reads the directories the
	// walk found.
	wtInfo, gitInfo fs.FileInfo

	// read is true when every read below ran without an error: a
	// repository whose reads didn't finish can't be compared, and keeps.
	read   bool
	status []statusEntry
	index  []indexEntry
	staged []string
	// checkouts are the submodules with a .git entry in their folder that the
	// walk came to.
	checkouts []string
	// prints are the rule's fingerprints of the untracked and git-ignored
	// paths it counted as unique, keyed by the path status printed. The
	// re-read takes the same paths again.
	prints map[string]string
	// logs is the digest of the clone's logs the rule judged its leftover
	// commits by, empty for a linked worktree, whose log the clone's covers.
	// refs, by name, and heads, the commit of every worktree's HEAD, are what
	// it took as held: a leftover let go for a branch's sake must not go once
	// that branch has.
	logs  string
	refs  map[string]string
	heads []string
}

// Linked reports whether the repository is a linked worktree's admin
// directory with its work tree.
func (r RepoRead) Linked() bool { return r.linked }

// InInstance reports whether the repository sits in the instance, rather
// than in the job directory.
func (r RepoRead) InInstance() bool { return r.inInstance }

// Prunable reports whether the repository is a worktree whose working tree
// is gone, judged through its admin directory.
func (r RepoRead) Prunable() bool { return r.prunable }

// repoState is one repository as one snapshot read it.
type repoState struct {
	workTree bool
	// inJobDir is true for a repository in the job directory.
	inJobDir bool
	// program is the key the snapshot's own configuration read flagged.
	program string
	// rechecked is why the configuration read right before or right after the
	// snapshot's status kept the repository, a key written after the
	// snapshot's own read. It says so when the status had run.
	rechecked string
	status    []string
	// versions is what the index holds for each tracked path the status
	// names (statusEntry.Index).
	versions map[string]string
	index    []string
	staged   []string
	// checkouts are the submodules with a .git entry in their folder.
	checkouts []string
	prints    map[string]string
	// unread names each loose path whose fingerprint couldn't be read;
	// the snapshot counts each as a read that failed.
	unread    []string
	refs      map[string]string
	worktrees map[string]string
	stashes   []string
	logs      string
	// gitDir is where the repository was read, and logSums madeLogs.sums.
	gitDir  string
	logSums map[string]string
}

// Snapshot is a unit's repositories and records as one read saw them.
type Snapshot struct {
	repos map[string]*repoState
	// records maps each record under .niwa, by its path relative to the
	// instance, to a hash of its content or a note of what is there.
	records map[string]string
	// failed names every read that didn't finish. A failed read can't be
	// compared, so it counts as a difference.
	failed []string
}

// Failed returns the reads the snapshot couldn't make, each naming the
// repository or record and the error.
func (s Snapshot) Failed() []string { return append([]string(nil), s.failed...) }

// Records is the records under .niwa as one read saw them, hashed as a
// snapshot hashes them. The pass reads them under the instance's lock
// before the rule judges the unit, so the re-read can tell a record written
// or changed since the judgment, while the workspace's before_remove command
// ran, say, from one that was already there.
type Records struct {
	hashes map[string]string
	// failed names the read that didn't finish, empty when it did.
	failed string
}

// ReadRecords hashes every record under .niwa in the instance at at.
func ReadRecords(at string) Records {
	hashes, err := hashRecords(at)
	if err != nil {
		return Records{failed: niwaDirName + ": " + errText(err)}
	}
	return Records{hashes: hashes}
}

// RecordDifferences compares the records the snapshot s hashed with the
// earlier read before. It returns every record that is new, changed or
// gone, named as the check after the flip names it, and, in unread, the
// earlier read that didn't finish, which counts as a difference too. A
// snapshot whose own read of the records failed has that failure in its
// Failed list already, and nothing more is compared.
func (s Snapshot) RecordDifferences(before Records) (diffs, unread []string) {
	if before.failed != "" {
		d := before.failed + " (before the rule judged the unit)"
		return []string{d}, []string{d}
	}
	if s.records == nil {
		return nil, nil
	}
	return mapDiffs("", "", before.hashes, s.records, nil), nil
}

// maxRecordHashBytes bounds how much of one record under .niwa is hashed. A
// larger file is noted by its size and modification time instead.
const maxRecordHashBytes = 8 << 20

// maxRecordEntries bounds how many entries the record hash reads under
// .niwa; more fails the read, which keeps.
const maxRecordEntries = 4096

// TakeSnapshot reads the unit the verdict v describes, with the instance
// that was at instancePath when the rule ran now found at at: the instance's
// own path for the re-read and for the check after the flip (the pass reads
// both at instancePath now; at stays a separate argument so a snapshot of an
// instance read under another path still compares by relative path). Each
// repository in v.Repos
// whose Rel is in skip is left out; the worktrees a pass removes in between
// are named there. Repositories in the job directory are read where they
// are.
//
// For every repository it checks the directories are still the ones the
// walk found (the same device and inode, no link on the way down), runs a
// fresh configuration check, and reads git status and the index flags of a
// work tree, the staged entries of a worktree whose working tree is gone or of
// a submodule's store with nothing checked out, which submodules have a
// .git entry in their folder, every ref for-each-ref lists, each worktree's HEAD
// from git worktree list and the stash list. It hashes every record under .niwa
// at at.
func (e *Env) TakeSnapshot(ctx context.Context, v Verdict, instancePath, at string, skip []string) Snapshot {
	return e.takeSnapshot(ctx, v, instancePath, at, skip)
}

// takeSnapshot is TakeSnapshot.
func (e *Env) takeSnapshot(ctx context.Context, v Verdict, instancePath, at string, skip []string) Snapshot {
	s := Snapshot{repos: map[string]*repoState{}}
	skipped := map[string]bool{}
	for _, rel := range skip {
		skipped[rel] = true
	}
	lab := newSnapshotLabeler(v, instancePath, at)
	for _, r := range v.Repos {
		if skipped[r.Rel] {
			continue
		}
		st, err := e.readRepoState(ctx, r, instancePath, at, lab)
		if err != nil {
			s.failed = append(s.failed, r.Rel+": "+err.Error())
			continue
		}
		s.repos[r.Rel] = st
		s.failed = append(s.failed, st.unread...)
	}
	records, err := hashRecords(at)
	if err != nil {
		s.failed = append(s.failed, niwaDirName+": "+errText(err))
	} else {
		s.records = records
	}
	return s
}

// rebase moves p from under from to under to, when it sits under from.
func rebase(p, from, to string) string {
	if p == "" || from == "" {
		return p
	}
	p, from = filepath.Clean(p), filepath.Clean(from)
	if !within(p, from) {
		return p
	}
	rel, err := filepath.Rel(from, p)
	if err != nil {
		return p
	}
	return filepath.Join(to, rel)
}

// readRepoState reads one repository for a snapshot.
func (e *Env) readRepoState(ctx context.Context, r RepoRead, instancePath, at string, lab snapshotLabeler) (*repoState, error) {
	if e == nil {
		return nil, errors.New("git can't be run for this pass")
	}
	dirs, base := r.dirs, r.base
	if r.inInstance {
		dirs.GitDir = rebase(rebase(dirs.GitDir, r.base, at), instancePath, at)
		dirs.WorkTree = rebase(rebase(dirs.WorkTree, r.base, at), instancePath, at)
		base = at
	}
	for _, d := range []struct {
		path     string
		recorded fs.FileInfo
	}{{dirs.WorkTree, r.wtInfo}, {dirs.GitDir, r.gitInfo}} {
		if d.path == "" {
			continue
		}
		if err := noLinkBelow(base, d.path); err != nil {
			return nil, fmt.Errorf("changed since the walk: %v", err)
		}
		info, err := os.Lstat(d.path)
		switch {
		case err != nil:
			return nil, fmt.Errorf("changed since the walk: %s", errText(err))
		case info.Mode()&fs.ModeSymlink != 0, !info.IsDir():
			return nil, fmt.Errorf("changed since the walk: %s is no longer a directory", relOrSelf(base, d.path))
		case d.recorded != nil && !os.SameFile(info, d.recorded):
			return nil, fmt.Errorf("changed since the walk: %s is not the directory the walk found", relOrSelf(base, d.path))
		}
	}

	rc, err := e.readConfig(ctx, dirs)
	if err != nil {
		return nil, err
	}
	key, _ := e.refusal(rc)
	st := &repoState{workTree: dirs.WorkTree != "", inJobDir: !r.inInstance, program: key, gitDir: dirs.GitDir}
	if key != "" {
		// Nothing else runs in a repository whose configuration names a
		// program; the flagged key is the difference.
		return st, nil
	}
	opts := callOpts{excludesUnset: rc.excludesUnset}
	if dirs.WorkTree != "" {
		testhook.RemovalBeforeStatus(testhook.StageReread, dirs.GitDir, dirs.WorkTree)
		entries, warn, err := repoStatus(ctx, e, dirs, opts)
		var refused *configRefused
		if errors.As(err, &refused) {
			// The read right before the status, or the one right after it,
			// found a key written since this read's own configuration
			// read. The reason is the difference, and one found after the
			// status says a program may have run.
			st.rechecked = refused.why
			return st, nil
		}
		if err != nil {
			return nil, err
		}
		if warn != "" {
			return nil, fmt.Errorf("the status read reported a problem: %s", warn)
		}
		if len(r.prints) > 0 {
			paths := make([]string, 0, len(r.prints))
			for p := range r.prints {
				paths = append(paths, p)
			}
			sort.Strings(paths)
			st.prints = fingerprintLoose(dirs.WorkTree, paths)
			for _, p := range paths {
				if fingerprintIsUnread(st.prints[p]) {
					st.unread = append(st.unread, lab.loose(r.Rel, p)+": could not be read: "+st.prints[p])
				}
			}
		}
		index, err := listIndex(ctx, e, dirs, opts)
		if err != nil {
			return nil, err
		}
		st.index = indexKeys(index)
		// As the first read did it, so that only a change is a difference.
		if entries, err = settleEntries(dirs.WorkTree, entries, index); err != nil {
			return nil, err
		}
		st.status, st.versions = statusKeys(entries), indexVersions(entries)
		if st.checkouts, err = checkoutsAt(dirs.WorkTree, index); err != nil {
			return nil, err
		}
	}
	if r.prunable || dirs.NoTree {
		staged, err := e.readTreelessIndex(ctx, dirs)
		if err != nil {
			return nil, err
		}
		st.staged = sortedCopy(staged)
	}
	refs, warn, err := listRefs(ctx, e, dirs, opts)
	if err != nil {
		return nil, err
	}
	if warn != "" {
		return nil, fmt.Errorf("the ref listing reported a problem: %s", warn)
	}
	st.refs = map[string]string{}
	for _, rf := range refs {
		st.refs[rf.Name] = rf.OID
	}
	wt, err := e.readWorktrees(ctx, dirs, opts, lab)
	if err != nil {
		return nil, err
	}
	st.worktrees = wt
	stashes, err := listStashes(ctx, e, dirs, opts)
	if err != nil {
		return nil, err
	}
	st.stashes = stashes
	if r.logs != "" {
		// A commit made and left since the rule's read moves no ref and no
		// HEAD: only a log has it, or in a clone with none, its objects.
		m, err := e.readLogs(ctx, dirs, opts, dirs.GitDir)
		if err != nil {
			return nil, err
		}
		st.logs, st.logSums = m.digest, m.sums
	}
	return st, nil
}

// readWorktrees runs git worktree list --porcelain -z and returns each
// worktree's record, keyed by its path relative to the instance (or
// "job:"-prefixed), the value being every field git printed for it: its
// HEAD, its branch or detached state, and its bare, locked and prunable
// flags.
func (e *Env) readWorktrees(ctx context.Context, r repoDirs, o callOpts, lab snapshotLabeler) (map[string]string, error) {
	cmd, err := e.gitCommand(ctx, r, o, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("listing worktrees: %v", err)
	}
	// The listing is parsed by the rule's own parser first, so a record it
	// refuses fails the read here too.
	if _, err := parseWorktreeEntries(out); err != nil {
		return nil, err
	}
	wt := map[string]string{}
	for _, block := range strings.Split(string(out[:len(out)-2]), "\x00\x00") {
		fields := strings.Split(block, "\x00")
		path := strings.TrimPrefix(fields[0], "worktree ")
		rest := append([]string(nil), fields[1:]...)
		sort.Strings(rest)
		wt[lab.label(path)] = strings.Join(rest, "; ")
	}
	return wt, nil
}

// snapshotLabeler names a path git printed by where it sits: relative to
// the instance in any form it has had in this pass, "job:"-prefixed in a
// job directory, as given anywhere else.
type snapshotLabeler struct {
	instance []string
	job      []string
}

func newSnapshotLabeler(v Verdict, instancePath, at string) snapshotLabeler {
	var l snapshotLabeler
	add := func(list *[]string, p string) {
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		for _, have := range *list {
			if have == p {
				return
			}
		}
		*list = append(*list, p)
	}
	add(&l.instance, instancePath)
	add(&l.instance, at)
	add(&l.instance, canonical(at))
	for _, r := range v.Repos {
		if r.inInstance {
			add(&l.instance, r.base)
		} else {
			add(&l.job, r.base)
		}
	}
	return l
}

func (l snapshotLabeler) label(p string) string {
	p = filepath.Clean(p)
	for _, list := range []struct {
		bases  []string
		prefix string
	}{{l.instance, ""}, {l.job, jobPrefix}} {
		for _, base := range list.bases {
			if !within(p, base) {
				continue
			}
			rel, err := filepath.Rel(base, p)
			if err != nil {
				continue
			}
			rel = filepath.ToSlash(rel)
			if list.prefix == "" {
				return rel
			}
			if rel == "." {
				return list.prefix
			}
			return list.prefix + rel
		}
	}
	return p
}

// statusKeys and indexKeys turn the status and index reads into sorted
// comparable lines. A changed file with something staged reads as "staged",
// since a discard releases a change only while it is in the work tree alone.
func statusKeys(entries []statusEntry) []string {
	out := make([]string, 0, len(entries))
	for _, en := range entries {
		kind := en.Kind
		if kind == "changed" && !strings.HasPrefix(en.XY, ".") {
			kind = "staged"
		}
		out = append(out, kind+" "+en.Path)
	}
	sort.Strings(out)
	return out
}

// indexVersions maps each tracked path in entries to what the index holds
// for it. statusKeys doesn't carry it, since its lines are shown to a person.
func indexVersions(entries []statusEntry) map[string]string {
	out := map[string]string{}
	for _, en := range entries {
		if en.Index != "" {
			out[en.Path] = en.Index
		}
	}
	return out
}

func indexKeys(entries []indexEntry) []string {
	out := make([]string, 0, len(entries))
	for _, en := range entries {
		out = append(out, string(en.Tag)+" "+en.Path)
	}
	sort.Strings(out)
	return out
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// RuleUnfinished is the difference RuleDifferences gives for a repository
// whose reads the rule didn't finish.
func RuleUnfinished(rel string) string {
	return rel + ": the rule's reads of it didn't finish"
}

// RuleDifferences compares the re-read s with what the rule read for v and
// returns every difference, each naming the repository and the path or key
// that differs. A read the rule didn't finish, a read the re-read couldn't
// make, or a flagged key is a difference too.
func (s Snapshot) RuleDifferences(v Verdict) []string {
	var out []string
	out = append(out, s.failed...)
	for _, r := range v.Repos {
		st, ok := s.repos[r.Rel]
		if !ok {
			continue // a failed read, already named
		}
		if !r.read {
			out = append(out, RuleUnfinished(r.Rel))
			continue
		}
		if st.program != "" {
			out = append(out, "key "+st.program+" in "+r.Rel)
			continue
		}
		if st.rechecked != "" {
			out = append(out, st.rechecked+" in "+r.Rel)
			continue
		}
		out = append(out, pathDiffs(r.Rel, statusKeys(r.status), st.status)...)
		out = append(out, versionDiffs(r.Rel, indexVersions(r.status), st.versions)...)
		out = append(out, printDiffs(r.Rel, r.prints, st.prints)...)
		out = append(out, pathDiffs(r.Rel, indexKeys(r.index), st.index)...)
		out = append(out, pathDiffs(r.Rel, sortedCopy(r.staged), st.staged)...)
		out = append(out, checkoutDiffs(r.Rel, r.checkouts, st.checkouts)...)
		if r.logs != st.logs {
			out = append(out, "git's logs in "+r.Rel)
		}
		if r.logs != "" {
			out = append(out, mapDiffs("ref ", r.Rel, r.refs, st.refs, nil)...)
			out = append(out, listDiffs("HEAD at ", r.Rel, r.heads, worktreeHeads(st.worktrees))...)
		}
	}
	return out
}

// worktreeHeads are the commits the HEADs in a readWorktrees answer name.
func worktreeHeads(worktrees map[string]string) []string {
	var out []string
	for _, fields := range worktrees {
		for _, f := range strings.Split(fields, "; ") {
			if id, ok := strings.CutPrefix(f, "HEAD "); ok && !zeroID(id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// CompareSnapshots compares a later snapshot with an earlier one and
// returns every difference. A repository in the earlier snapshot that the
// later one lacks, a flagged key, a status, index or staged entry that is
// new or gone, a staged version that changed, a .git entry that is new in a
// submodule's folder, a ref that is new, has moved
// or is gone, a stash entry that is new or gone, a worktree whose HEAD,
// branch or flags changed, a record under .niwa that is new, changed or gone,
// and every read the later snapshot couldn't make is a difference.
//
// lost names the repositories a caller removed in between; their entries
// may be gone from the later snapshot, as repositories and as entries in
// another repository's worktree listing. The pass removes nothing before
// its check after the flip, so it passes none.
func CompareSnapshots(before, after Snapshot, lost []string) []string {
	gone := map[string]bool{}
	for _, rel := range lost {
		gone[rel] = true
	}
	var out []string
	out = append(out, after.failed...)
	var rels []string
	for rel := range before.repos {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		b := before.repos[rel]
		a, ok := after.repos[rel]
		if !ok {
			if !gone[rel] && !failedNames(after.failed, rel) {
				out = append(out, rel+": gone")
			}
			continue
		}
		if a.program != "" {
			out = append(out, "key "+a.program+" in "+rel)
			continue
		}
		if a.rechecked != "" {
			out = append(out, a.rechecked+" in "+rel)
			continue
		}
		out = append(out, pathDiffs(rel, b.status, a.status)...)
		out = append(out, versionDiffs(rel, b.versions, a.versions)...)
		out = append(out, printDiffs(rel, b.prints, a.prints)...)
		out = append(out, pathDiffs(rel, b.index, a.index)...)
		out = append(out, pathDiffs(rel, b.staged, a.staged)...)
		out = append(out, checkoutDiffs(rel, b.checkouts, a.checkouts)...)
		out = append(out, mapDiffs("ref ", rel, b.refs, a.refs, nil)...)
		out = append(out, mapDiffs("worktree ", rel, b.worktrees, a.worktrees, gone)...)
		out = append(out, listDiffs("stash ", rel, b.stashes, a.stashes)...)
		if b.logs != a.logs {
			out = append(out, "git's logs in "+rel)
		}
	}
	for rel := range after.repos {
		if _, ok := before.repos[rel]; !ok {
			out = append(out, rel+": a repository the earlier read didn't see")
		}
	}
	out = append(out, mapDiffs("", "", before.records, after.records, nil)...)
	return out
}

// WorkSince returns every difference between before, taken before a removal
// began, and s, taken of the same unit after its worktrees in removed and its
// sessions' job directories went. What those took with them is no difference,
// and neither is a path git status no longer lists, nor a record under .niwa:
// the removal changes those itself.
func (s Snapshot) WorkSince(before Snapshot, removed []Worktree) []string {
	var lost []string
	for _, w := range removed {
		lost = append(lost, w.Rel)
	}
	b, a := Snapshot{repos: map[string]*repoState{}}, Snapshot{repos: map[string]*repoState{}, failed: s.failed}
	var logs []string
	for rel, was := range before.repos {
		if was.inJobDir {
			continue
		}
		now, ok := s.repos[rel]
		then := *was
		if ok {
			gone := func(k string) bool { return !slices.Contains(now.status, k) }
			then.status = slices.DeleteFunc(slices.Clone(was.status), gone)
			// The logs are compared one by one: a removed worktree's is gone,
			// and so may be the only one that had none (ownCommits).
			may := map[string]bool{ownCommits: len(removed) > 0}
			for _, w := range removed {
				if admin, err := filepath.Rel(was.gitDir, w.AdminDir); err == nil {
					may[filepath.ToSlash(admin)+"/logs/HEAD"] = true
				}
			}
			logs = append(logs, mapDiffs("git's log ", rel, was.logSums, now.logSums, may)...)
			then.logs = now.logs
		}
		b.repos[rel] = &then
	}
	for rel, now := range s.repos {
		if !now.inJobDir {
			a.repos[rel] = now
		}
	}
	return append(CompareSnapshots(b, a, lost), logs...)
}

// failedNames reports whether a failed read names the repository rel.
func failedNames(failed []string, rel string) bool {
	for _, f := range failed {
		if strings.HasPrefix(f, rel+": ") {
			return true
		}
	}
	return false
}

// pathDiffs names each entry in one sorted list and not the other, by the
// path it carries after its tag.
func pathDiffs(rel string, before, after []string) []string {
	var out []string
	b := map[string]bool{}
	for _, k := range before {
		b[k] = true
	}
	a := map[string]bool{}
	for _, k := range after {
		a[k] = true
	}
	name := func(k string) string {
		_, p, _ := strings.Cut(k, " ")
		if rel == "." || rel == "" {
			return p
		}
		return rel + "/" + p
	}
	for _, k := range after {
		if !b[k] {
			out = append(out, name(k))
		}
	}
	for _, k := range before {
		if !a[k] {
			out = append(out, name(k)+" (gone)")
		}
	}
	return dedupe(out)
}

// loose names the loose path p of the repository rel the way the status
// differences do.
func (l snapshotLabeler) loose(rel, p string) string {
	p = strings.TrimSuffix(p, "/")
	if rel == "." || rel == "" {
		return p
	}
	return rel + "/" + p
}

// versionDiffs names each path both reads list whose version in the index, its
// content or its mode, changed in between. A path only one of them lists is
// pathDiffs' to name.
func versionDiffs(rel string, before, after map[string]string) []string {
	var out []string
	for p, b := range before {
		a, ok := after[p]
		if !ok || a == b {
			continue
		}
		if rel != "." && rel != "" {
			p = rel + "/" + p
		}
		out = append(out, p+" (staged version changed)")
	}
	sort.Strings(out)
	return out
}

// printDiffs names each loose path whose fingerprint changed between two
// reads. A fingerprint that is a read's failure is left to the snapshot's
// failed list, where it counts as could-not-check.
func printDiffs(rel string, before, after map[string]string) []string {
	var out []string
	for p, b := range before {
		a, ok := after[p]
		if !ok || a == b || fingerprintIsUnread(a) || fingerprintIsUnread(b) {
			continue
		}
		name := strings.TrimSuffix(p, "/")
		if rel != "." && rel != "" {
			name = rel + "/" + name
		}
		out = append(out, name+" (rewritten)")
	}
	sort.Strings(out)
	return out
}

// mapDiffs names each key that is new, changed or gone between two maps,
// as "<kind><key> in <rel>". A key whose entry may be lost is allowed to
// be gone.
func mapDiffs(kind, rel string, before, after map[string]string, lost map[string]bool) []string {
	var keys []string
	seen := map[string]bool{}
	for k := range before {
		keys = append(keys, k)
		seen[k] = true
	}
	for k := range after {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	where := ""
	if rel != "" {
		where = " in " + rel
	}
	var out []string
	for _, k := range keys {
		bv, inBefore := before[k]
		av, inAfter := after[k]
		switch {
		case inBefore && !inAfter:
			if lost[k] {
				continue
			}
			out = append(out, kind+k+where+" (gone)")
		case !inBefore && inAfter:
			out = append(out, kind+k+where+" (new)")
		case bv != av:
			out = append(out, kind+k+where)
		}
	}
	return out
}

// listDiffs names each entry new to or gone from a list.
func listDiffs(kind, rel string, before, after []string) []string {
	b := map[string]string{}
	for _, k := range before {
		b[k] = ""
	}
	a := map[string]string{}
	for _, k := range after {
		a[k] = ""
	}
	return mapDiffs(kind, rel, b, a, nil)
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// hashRecords hashes every record under at/.niwa: each regular file
// directly in it and in its pids directory, through the shared no-follow,
// owner-checked reader. Any other entry is noted by its type, so a mark
// file, a link or a directory added later is a difference too. A .niwa
// that isn't there is noted as absent; one the rule can't use fails the
// read.
func hashRecords(at string) (map[string]string, error) {
	d := openNiwaDir(at)
	defer d.close()
	if d.absent {
		return map[string]string{niwaDirName: "absent"}, nil
	}
	if err := d.usable(); err != nil {
		return nil, err
	}
	out := map[string]string{}
	count := 0
	if err := hashDirAt(d.fd, niwaDirName, out, &count, true); err != nil {
		return nil, err
	}
	return out, nil
}

// hashDirAt notes every entry of the directory open at dirfd under label,
// descending into pids when descend is set.
func hashDirAt(dirfd int, label string, out map[string]string, count *int, descend bool) error {
	names, err := readDirNames(dirfd)
	if err != nil {
		return fmt.Errorf("%s: %v", label, err)
	}
	for _, name := range names {
		*count++
		if *count > maxRecordEntries {
			return fmt.Errorf("%s holds more than %d entries", niwaDirName, maxRecordEntries)
		}
		key := label + "/" + name
		var st unix.Stat_t
		if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return fmt.Errorf("%s: %v", key, err)
		}
		switch uint32(st.Mode) & unix.S_IFMT {
		case unix.S_IFREG:
			out[key] = hashRecordAt(dirfd, name, key, &st)
		case unix.S_IFDIR:
			if descend && name == "pids" {
				fd, err := retryEINTR(func() (int, error) { return unix.Openat(dirfd, name, dirOpenFlags, 0) })
				if err != nil {
					return openError(key, err)
				}
				var got unix.Stat_t
				err = unix.Fstat(fd, &got)
				if err == nil && !sameFile(&st, &got) {
					err = fmt.Errorf("%s changed while it was opened", key)
				}
				if err == nil {
					err = hashDirAt(fd, key, out, count, false)
				}
				unix.Close(fd)
				if err != nil {
					return err
				}
				out[key] = "directory"
				continue
			}
			out[key] = fmt.Sprintf("directory, owner %d", st.Uid)
		case unix.S_IFLNK:
			buf := make([]byte, 4096)
			n, err := unix.Readlinkat(dirfd, name, buf)
			if err != nil {
				out[key] = "symlink, unreadable"
			} else {
				out[key] = "symlink to " + string(buf[:n])
			}
		default:
			out[key] = fmt.Sprintf("type %o", uint32(st.Mode)&unix.S_IFMT)
		}
	}
	return nil
}

// hashRecordAt hashes the regular file name in the directory open at dirfd
// through the shared reader's open and checks. What it can't read is noted
// with the reason, which compares like any other value.
func hashRecordAt(dirfd int, name, key string, lst *unix.Stat_t) string {
	if int64(lst.Uid) != int64(currentUID()) {
		return fmt.Sprintf("another user's file (uid %d), size %d, modified %d", lst.Uid, lst.Size, lst.Mtim.Nano())
	}
	if lst.Size > maxRecordHashBytes {
		return fmt.Sprintf("size %d, modified %d", lst.Size, lst.Mtim.Nano())
	}
	b, err := readCappedAt(dirfd, name, maxRecordHashBytes)
	if err != nil {
		return "unreadable: " + errText(err)
	}
	if key == niwaDirName+"/instance.json" {
		b = withoutLifecycle(b)
	}
	sum := sha256.Sum256(b)
	return "sha256 " + hex.EncodeToString(sum[:])
}

// withoutLifecycle is the marker's bytes with its lifecycle field left out,
// so the flip to removing, the one change a removal makes on purpose between
// two reads, is not a difference. Everything else in the marker still counts.
// A marker that isn't a JSON object is hashed as it is.
func withoutLifecycle(b []byte) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return b
	}
	delete(m, "lifecycle")
	out, err := json.Marshal(m)
	if err != nil {
		return b
	}
	return out
}

// readDirNames lists the directory open at dirfd, sorted, without closing
// the descriptor.
func readDirNames(dirfd int) ([]string, error) {
	dup, err := unix.Dup(dirfd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "dir")
	defer f.Close()
	if _, err := unix.Seek(dup, 0, 0); err != nil {
		return nil, err
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}
