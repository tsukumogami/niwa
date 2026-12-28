package worktree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// WorktreeUnchanged reports whether a session's worktree holds nothing beyond
// what it was created with, so removing it can't lose anything. It is the
// condition automatic teardown requires, stricter than DestroySession's dirty
// guard, which only looks at the working tree:
//
//   - the record has a base commit and ignored-file fingerprints (older
//     records never qualify);
//   - `git status` shows nothing, untracked files included;
//   - no submodule's folder without a repository holds anything, which git's
//     status doesn't show (submodulefolder.UnseenInSubmodules);
//   - the git-ignored files are exactly the ones there when niwa finished
//     setting the worktree up, with the same contents (IgnoredFingerprints).
//     `git worktree remove --force` deletes ignored files, so an ignored file
//     added since (build output, a `.env.local`, notes, even under niwa's own
//     `*.local*` pattern), one deleted since, or one edited since (a
//     materialized settings.local.json, a copied env file) counts as a change;
//   - HEAD and the session branch both still point at the base commit, so
//     nothing was committed and the checkout wasn't moved;
//   - no stash entry was made from the session branch. The stash is shared by
//     every worktree of the repo, so entries are matched by the branch named
//     in their message.
//
// When it returns false the string says which condition failed. Any git
// failure is returned as an error, which callers treat as "changed".
func WorktreeUnchanged(ctx context.Context, state SessionLifecycleState, gitInvoker GitInvoker) (bool, string, error) {
	if state.BaseCommit == "" {
		return false, "no base commit is recorded", nil
	}
	if state.IgnoredFingerprints == nil || state.IgnoredFingerprints.Files == nil {
		return false, "no fingerprints of its ignored files are recorded", nil
	}
	if state.WorktreePath == "" {
		return false, "", errors.New("worktree path is empty")
	}
	if _, err := os.Stat(state.WorktreePath); err != nil {
		return false, "", fmt.Errorf("checking worktree %s: %w", state.WorktreePath, err)
	}
	git := func(args ...string) (string, error) {
		out, err := gitInvoker.CommandContext(ctx, append([]string{"-C", state.WorktreePath}, args...)...).Output()
		if err != nil {
			return "", fmt.Errorf("git %s in %s: %w", strings.Join(args, " "), state.WorktreePath, err)
		}
		return strings.TrimSpace(string(out)), nil
	}

	status, err := git("status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return false, "", err
	}
	if status != "" {
		return false, "it has uncommitted or untracked files", nil
	}
	// A tracked file marked assume-unchanged or skip-worktree hides its edits
	// from `git status`, so such a mark alone counts as a change. `ls-files
	// -v` tags the first with a lowercase letter and the second with "S".
	tags, err := git("ls-files", "-v")
	if err != nil {
		return false, "", err
	}
	for _, line := range strings.Split(tags, "\n") {
		if line != "" && (line[0] == 'S' || (line[0] >= 'a' && line[0] <= 'z')) {
			return false, "a tracked file is marked assume-unchanged or skip-worktree: " + strings.TrimSpace(line[1:]), nil
		}
	}
	unseen, err := unseenSubmoduleFiles(ctx, state.WorktreePath, gitInvoker)
	if err != nil {
		return false, "", err
	}
	if unseen != "" {
		return false, "it has " + unseen, nil
	}
	now, err := FingerprintIgnoredFiles(ctx, state.WorktreePath, gitInvoker)
	if err != nil {
		return false, "", err
	}
	if reason := compareFingerprints(state.IgnoredFingerprints.Files, now.Files); reason != "" {
		return false, reason, nil
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return false, "", err
	}
	if head != state.BaseCommit {
		return false, "its HEAD is no longer the commit it started at", nil
	}
	branch := state.EffectiveBranchName()
	tip, err := git("rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return false, "", err
	}
	if tip != state.BaseCommit {
		return false, "branch " + branch + " has moved off the commit it started at", nil
	}
	stashes, err := git("stash", "list", "--format=%gs")
	if err != nil {
		return false, "", err
	}
	for _, line := range strings.Split(stashes, "\n") {
		if strings.HasPrefix(line, "WIP on "+branch+":") || strings.HasPrefix(line, "On "+branch+":") {
			return false, "a stash entry was made from branch " + branch, nil
		}
	}
	return true, "", nil
}

// compareFingerprints returns why the current ignored files differ from the
// baseline, or "" when they are the same files with the same fingerprints.
// Paths are visited in sorted order so the reason is stable.
func compareFingerprints(baseline, current map[string]string) string {
	paths := make([]string, 0, len(baseline)+len(current))
	for p := range baseline {
		paths = append(paths, p)
	}
	for p := range current {
		if _, ok := baseline[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		was, inBaseline := baseline[p]
		is, inCurrent := current[p]
		switch {
		case !inBaseline:
			return "it has git-ignored files that weren't there when niwa set it up, such as " + p
		case !inCurrent:
			return "a git-ignored file that was there when niwa set it up has been deleted: " + p
		case was != is:
			return "a git-ignored file that was there when niwa set it up has changed: " + p
		}
	}
	return ""
}

// FingerprintIgnoredFiles fingerprints every git-ignored file in a worktree;
// see IgnoredFingerprints for the forms. A link is fingerprinted by its target
// and never followed, so nothing outside the worktree is read. The hook
// records the result once it has set the worktree up.
//
// Every ignored file is read in full, at create and again at each check. That
// cost is accepted: the files are local, an agent worktree rarely holds large
// ignored trees, and a slow or failed check only keeps the worktree (a
// SubagentStop that times out is a non-blocking error), never removes one.
func FingerprintIgnoredFiles(ctx context.Context, worktreePath string, gitInvoker GitInvoker) (IgnoredFingerprints, error) {
	paths, err := ListIgnoredFiles(ctx, worktreePath, gitInvoker)
	if err != nil {
		return IgnoredFingerprints{}, err
	}
	files := make(map[string]string, len(paths))
	for _, p := range paths {
		fp, err := fingerprintFile(ctx, filepath.Join(worktreePath, p))
		if err != nil {
			return IgnoredFingerprints{}, err
		}
		files[p] = fp
	}
	return IgnoredFingerprints{Files: files}, nil
}

// RecordIgnoredBaseline fingerprints every git-ignored file the worktree
// holds now and writes the result to the session's record as its
// IgnoredFingerprints, replacing any it had. A create path calls it once
// niwa has finished setting the worktree up, before anyone else has used it,
// so the record names niwa's files and their contents. On an error the
// record is left as it was.
func RecordIgnoredBaseline(ctx context.Context, sessionsDir, sessionID, worktreePath string, gitInvoker GitInvoker) error {
	fingerprints, err := FingerprintIgnoredFiles(ctx, worktreePath, gitInvoker)
	if err != nil {
		return err
	}
	state, err := ReadSessionLifecycleState(sessionsDir, sessionID)
	if err != nil {
		return err
	}
	state.IgnoredFingerprints = &fingerprints
	return WriteSessionLifecycleState(sessionsDir, state)
}

// RefreshIgnoredBaseline updates the session record's IgnoredFingerprints
// for the paths a re-sync wrote, and only those, creating the record's map
// when it has none. Each path is absolute, as ApplyToWorktree returns it;
// one outside the worktree is skipped. A file or link is re-fingerprinted
// and its entry replaced, and a path that is gone loses its entry. A path
// that is a directory (a copied plugin-skill tree) is refreshed as a prefix:
// every git-ignored file under it is re-fingerprinted and the entries under
// it that are gone are dropped.
//
// Every other entry is kept as it was, so an edit to a niwa file the re-sync
// didn't rewrite still reads as changed, and an ignored file someone else
// wrote is never taken into the record. On an error the record is left as
// it was.
func RefreshIgnoredBaseline(ctx context.Context, sessionsDir, sessionID, worktreePath string, written []string, gitInvoker GitInvoker) error {
	state, err := ReadSessionLifecycleState(sessionsDir, sessionID)
	if err != nil {
		return err
	}
	files := map[string]string{}
	if state.IgnoredFingerprints != nil {
		for p, fp := range state.IgnoredFingerprints.Files {
			files[p] = fp
		}
	}
	for _, abs := range written {
		rel, ok := worktreeRelPath(worktreePath, abs)
		if !ok {
			continue
		}
		path := filepath.Join(worktreePath, filepath.FromSlash(rel))
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			delete(files, rel)
			continue
		case err != nil:
			return fmt.Errorf("refreshing the baseline for %s: %w", path, err)
		case info.IsDir():
			if err := refreshIgnoredTree(ctx, worktreePath, rel, files, gitInvoker); err != nil {
				return err
			}
			continue
		}
		fp, err := fingerprintFile(ctx, path)
		if err != nil {
			return err
		}
		files[rel] = fp
	}
	state.IgnoredFingerprints = &IgnoredFingerprints{Files: files}
	return WriteSessionLifecycleState(sessionsDir, state)
}

// refreshIgnoredTree replaces files' entries under the directory rel with
// the git-ignored files git lists under it now, fingerprinted.
func refreshIgnoredTree(ctx context.Context, worktreePath, rel string, files map[string]string, gitInvoker GitInvoker) error {
	prefix := rel + "/"
	for p := range files {
		if strings.HasPrefix(p, prefix) {
			delete(files, p)
		}
	}
	out, err := gitInvoker.CommandContext(ctx, "-C", worktreePath, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--", ":(literal)"+prefix).Output()
	if err != nil {
		return fmt.Errorf("listing ignored files under %s in %s: %w", rel, worktreePath, err)
	}
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" || !strings.HasPrefix(p, prefix) {
			continue
		}
		fp, err := fingerprintFile(ctx, filepath.Join(worktreePath, filepath.FromSlash(p)))
		if err != nil {
			return err
		}
		files[p] = fp
	}
	return nil
}

// worktreeRelPath returns abs relative to worktreePath, slash separated, and
// whether it lies inside the worktree (the worktree itself excluded). The
// two are compared as given and then with links resolved, since a re-sync
// and the record may spell the worktree's path differently.
func worktreeRelPath(worktreePath, abs string) (string, bool) {
	try := func(base, p string) (string, bool) {
		rel, err := filepath.Rel(base, p)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	if !filepath.IsAbs(abs) {
		return "", false
	}
	if rel, ok := try(filepath.Clean(worktreePath), filepath.Clean(abs)); ok {
		return rel, true
	}
	base, err := filepath.EvalSymlinks(worktreePath)
	if err != nil {
		return "", false
	}
	// The path itself may be a link (a delivered skill), so only its
	// directory is resolved.
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", false
	}
	return try(base, filepath.Join(dir, filepath.Base(abs)))
}

// fingerprintAfterLstat, when set, runs between fingerprintFile's Lstat and
// its open of a regular file. A test seam: it lets a test swap the file for
// something else in that window.
var fingerprintAfterLstat func(path string)

// fingerprintChunk is how much of a file fingerprintFile hashes between two
// checks of its context.
const fingerprintChunk = 64 << 10

// fingerprintFile fingerprints the file at path without following a link at
// it. A link is fingerprinted by its target text. A regular file is opened
// with O_NOFOLLOW and O_NONBLOCK, and the opened descriptor must still be a
// regular file with the device and inode the Lstat saw: a FIFO or a link
// swapped in between the two is never read or followed, and the fingerprint
// is an error, which every caller reads as changed. The read checks ctx
// between chunks, so a deadline stops it. An unchanged file's fingerprint
// text is the same as it has always been, so recorded fingerprints still
// match.
func fingerprintFile(ctx context.Context, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("fingerprinting %s: %w", path, err)
	}
	switch {
	case info.Mode().IsRegular():
		if fingerprintAfterLstat != nil {
			fingerprintAfterLstat(path)
		}
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return "", fmt.Errorf("fingerprinting %s: %w", path, err)
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil {
			return "", fmt.Errorf("fingerprinting %s: %w", path, err)
		}
		if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return "", fmt.Errorf("fingerprinting %s: it changed between its lstat and its open", path)
		}
		h := sha256.New()
		buf := make([]byte, fingerprintChunk)
		for {
			if err := ctx.Err(); err != nil {
				return "", fmt.Errorf("fingerprinting %s: %w", path, err)
			}
			n, err := f.Read(buf)
			h.Write(buf[:n])
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return "", fmt.Errorf("fingerprinting %s: %w", path, err)
			}
		}
		// The permission bits are part of the fingerprint, so a chmod
		// counts as a change too.
		return fmt.Sprintf("sha256:%s %04o", hex.EncodeToString(h.Sum(nil)), info.Mode().Perm()), nil
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return "", fmt.Errorf("fingerprinting %s: %w", path, err)
		}
		sum := sha256.Sum256([]byte(target))
		return "symlink:" + hex.EncodeToString(sum[:]), nil
	default:
		return "mode:" + info.Mode().String(), nil
	}
}

// Runtime files niwa writes into a worktree's .niwa/ after setup, which no
// baseline can hold. `niwa session attach` creates attach.lock and nothing
// deletes it; attach.state is the attach sentinel, staged as
// attach.state.tmp. BaselineMatcher counts them as niwa's without
// fingerprinting them. A new runtime file is added here.
var (
	runtimeLockFiles  = []string{".niwa/attach.lock"}
	runtimeStateFiles = []string{".niwa/attach.state", ".niwa/attach.state.tmp"}
)

// BaselineMatcher returns a predicate that answers whether the file at rel,
// relative to the worktree at worktreePath, is one niwa recorded in files
// (the session record's IgnoredFingerprints) and still holds what it
// recorded: it fingerprints the file now, as the record was written, and
// compares. A path not in files, one that can't be read and an expired ctx
// are false. niwa's runtime files are true whatever files holds:
// .niwa/attach.lock when it is a regular file, and .niwa/attach.state and
// its .tmp copy when they are regular files and no live process holds the
// attach. The predicate never removes anything, a stale attach state
// included.
func BaselineMatcher(ctx context.Context, worktreePath string, files map[string]string) func(rel string) bool {
	return func(rel string) bool {
		rel = filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
			return false
		}
		abs := filepath.Join(worktreePath, filepath.FromSlash(rel))
		regular := func() bool {
			info, err := os.Lstat(abs)
			return err == nil && info.Mode().IsRegular()
		}
		for _, p := range runtimeLockFiles {
			if rel == p {
				return regular()
			}
		}
		for _, p := range runtimeStateFiles {
			if rel == p {
				if !regular() {
					return false
				}
				_, avail, _ := ReadAttachState(worktreePath, false)
				return avail != AttachAttached
			}
		}
		want, ok := files[rel]
		if !ok || ctx.Err() != nil {
			return false
		}
		got, err := fingerprintFile(ctx, abs)
		return err == nil && got == want
	}
}

// ListIgnoredFiles returns the git-ignored files in a worktree, sorted, as
// paths relative to it.
func ListIgnoredFiles(ctx context.Context, worktreePath string, gitInvoker GitInvoker) ([]string, error) {
	out, err := gitInvoker.CommandContext(ctx, "-C", worktreePath, "ls-files", "-z", "--others", "--ignored", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("listing ignored files in %s: %w", worktreePath, err)
	}
	files := []string{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	sort.Strings(files)
	return files, nil
}

// deletedFingerprint is the fingerprint FingerprintWorktree records for a
// path git's status lists but that no longer exists, such as a tracked file
// a script deleted.
const deletedFingerprint = "deleted"

// WorktreeFingerprint is what a worktree held at one moment: every
// git-ignored file, as IgnoredFingerprints records them, plus every path
// `git status` reports (modified, deleted, staged and untracked files) with
// the same kind of content fingerprint. A path git reports that is gone is
// recorded as "deleted". It lives in memory only: the failed-setup rollback
// compares two of them to learn whether anything was written between them.
type WorktreeFingerprint struct {
	Files map[string]string
}

// FingerprintWorktree fingerprints a worktree's ignored files and its status
// entries; see WorktreeFingerprint. Status is read NUL-separated, so a name
// with a newline or a quote is read whole, and a rename or copy entry's
// second path is read too. A status path that no longer exists is recorded
// with a deleted marker rather than failing the fingerprint, so a deletion
// is a difference and not an error. Any other read failure is an error,
// which callers treat as "can't tell".
func FingerprintWorktree(ctx context.Context, worktreePath string, gitInvoker GitInvoker) (WorktreeFingerprint, error) {
	ignored, err := FingerprintIgnoredFiles(ctx, worktreePath, gitInvoker)
	if err != nil {
		return WorktreeFingerprint{}, err
	}
	files := ignored.Files
	out, err := gitInvoker.CommandContext(ctx, "-C", worktreePath, "status", "--porcelain", "-z", "--untracked-files=all").Output()
	if err != nil {
		return WorktreeFingerprint{}, fmt.Errorf("listing the status of %s: %w", worktreePath, err)
	}
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if e == "" {
			continue
		}
		if len(e) < 4 || e[2] != ' ' {
			return WorktreeFingerprint{}, fmt.Errorf("reading the status of %s: unexpected entry %q", worktreePath, e)
		}
		paths := []string{e[3:]}
		if e[0] == 'R' || e[0] == 'C' || e[1] == 'R' || e[1] == 'C' {
			// A rename or copy is followed by its source path.
			if i+1 < len(entries) && entries[i+1] != "" {
				i++
				paths = append(paths, entries[i])
			}
		}
		for _, p := range paths {
			p = strings.TrimSuffix(p, "/")
			fp, err := fingerprintFile(ctx, filepath.Join(worktreePath, filepath.FromSlash(p)))
			switch {
			case errors.Is(err, os.ErrNotExist):
				fp = deletedFingerprint
			case err != nil:
				return WorktreeFingerprint{}, err
			}
			files[p] = fp
		}
	}
	return WorktreeFingerprint{Files: files}, nil
}

// FingerprintDiff is how a later fingerprint differs from an earlier one,
// each list sorted: paths the later one has and the earlier doesn't, paths
// only the earlier one has, and paths in both with different fingerprints.
type FingerprintDiff struct {
	Added, Removed, Changed []string
}

// Empty reports whether the two fingerprints were the same.
func (d FingerprintDiff) Empty() bool {
	return len(d.Added)+len(d.Removed)+len(d.Changed) == 0
}

// First is the first differing path in sorted order, "" when there is none.
func (d FingerprintDiff) First() string {
	all := make([]string, 0, len(d.Added)+len(d.Removed)+len(d.Changed))
	all = append(all, d.Added...)
	all = append(all, d.Removed...)
	all = append(all, d.Changed...)
	if len(all) == 0 {
		return ""
	}
	sort.Strings(all)
	return all[0]
}

// Diff compares f, the earlier fingerprint, with now.
func (f WorktreeFingerprint) Diff(now WorktreeFingerprint) FingerprintDiff {
	var d FingerprintDiff
	for p, was := range f.Files {
		is, ok := now.Files[p]
		switch {
		case !ok:
			d.Removed = append(d.Removed, p)
		case is != was:
			d.Changed = append(d.Changed, p)
		}
	}
	for p := range now.Files {
		if _, ok := f.Files[p]; !ok {
			d.Added = append(d.Added, p)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Removed)
	sort.Strings(d.Changed)
	return d
}
