// Package gitexclude records niwa's ignore coverage in a managed repository's
// .git/info/exclude so niwa-authored files stay invisible to the repository's
// git status. Of niwa's it imports only the file lock, childoutput and
// childproc, so both internal/workspace (the apply path) and internal/worktree (the
// worktree-create path) can use it without an import cycle.
package gitexclude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/filelock"
)

// errNotGitRepo signals that the target working tree is not a git repository,
// so there is no git status to keep clean and EnsureRepoExclude is a no-op.
var errNotGitRepo = errors.New("not a git repository")

// niwa records its ignore coverage between these sentinel lines in a managed
// repository's .git/info/exclude. The delimited block lets niwa add to its own
// patterns in place while preserving any user-authored exclude content outside
// the markers.
const (
	niwaExcludeBegin = "# >>> niwa managed >>>"
	niwaExcludeEnd   = "# <<< niwa managed <<<"
)

// niwaExcludePatterns are the ignore patterns niwa writes so its output stays
// invisible to a managed repository's git status. "*.local*" covers every
// materialized managed-repo file (all carry the .local infix); ".niwa/" covers
// the per-worktree scaffolding niwa writes into a worktree.
var niwaExcludePatterns = []string{"*.local*", ".niwa/"}

// EnsureRepoExclude records niwa's ignore coverage in the git exclude file for
// the working tree at tree. The exclude file (.git/info/exclude) is
// repository-local and never committed, so recording coverage changes no
// tracked file; it is resolved from the shared common git directory, so one
// write covers the primary checkout and every linked worktree of the
// repository.
//
// The block only grows: a pattern an earlier call recorded stays, whichever
// tree or command recorded it. Another run may have recorded it for a file it
// is about to write, so a pattern with no file yet is no sign of a stale one.
//
// Runs may call this at the same time. One that finds something missing holds
// a lock from reading the file to replacing it, and the new content is written
// beside the file and renamed over it, so no pattern is lost and no reader sees
// half a file. Where no lock can be taken it goes on without one, and where the
// folder can't be written to it writes the file in place. When the block already
// reads as niwa would write it, nothing is locked or written, which keeps a
// repository niwa can't write to working once it is covered.
//
// Content before the first opening marker and after the last closing one is
// preserved. An exclude file that can't be brought up to date in a real
// repository returns an error, and the caller decides what it means for the
// write that was to follow. A tree that is not a git repository at all is a
// silent no-op: there is no git status to pollute.
//
// ctx ends the wait for the lock, and then nothing is written. The git that
// finds the repository runs to its end whatever ctx says.
//
// extraPatterns are ignore patterns beyond the base set (e.g. operator-chosen
// secret-output target paths whose names are not matched by "*.local*"). A
// path has to go through Pattern first.
func EnsureRepoExclude(ctx context.Context, tree string, extraPatterns ...string) error {
	commonDir, err := gitCommonDir(ctx, tree)
	if err != nil {
		if errors.Is(err, errNotGitRepo) {
			return nil
		}
		return fmt.Errorf("resolving git common dir for %s: %w", tree, err)
	}

	path := filepath.Join(commonDir, "info", "exclude")
	if updated, err := withPatterns(path, extraPatterns); err != nil || updated == nil {
		return err
	}

	unlock, err := filelock.WaitFileLock(ctx, filepath.Join(commonDir, "niwa", "exclude.lock"), "niwa", lockTimeout)
	switch {
	case err == nil:
		defer unlock()
	case errors.Is(err, filelock.ErrLockHeld), ctx.Err() != nil:
		return fmt.Errorf("locking %s: %w", path, err)
	default:
		// No lock can be had here, on a file system without locks say. Go on
		// without one: of two runs at the same moment the later one's file
		// then stays, whole, without what only the earlier one added.
	}
	// Read again: another run may have changed the file before the lock.
	updated, err := withPatterns(path, extraPatterns)
	if err != nil || updated == nil {
		return err
	}
	if err := replaceFile(path, updated); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// lockTimeout bounds the wait for another run's write of the same file, which
// takes milliseconds. A variable so a test needn't wait that long.
var lockTimeout = 30 * time.Second

// withPatterns returns the exclude file at path with extra and the base
// patterns added to niwa's block, or nil when the block has them all.
func withPatterns(path string, extra []string) ([]byte, error) {
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	updated := renderNiwaBlock(existing, unionPatterns(append(blockPatterns(existing), extra...)))
	if bytes.Equal(existing, updated) {
		return nil, nil
	}
	return updated, nil
}

// replaceFile writes data beside path and renames it over path, keeping the
// mode of a file that is there and refusing one that is read-only. A symlink at
// path stays one: the file it leads to is the one replaced.
func replaceFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
		// A rename would replace a file its owner made read-only, so ask first.
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		f.Close()
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	} else if _, err := os.Lstat(path); err == nil {
		// A symlink to a file that isn't there yet: writing through it makes
		// the file.
		return overwrite(path, data, mode)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".exclude-*")
	if errors.Is(err, fs.ErrPermission) {
		// The folder can't be written to, but the file may be.
		return overwrite(path, data, mode)
	}
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Chmod(mode), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	err = os.Rename(tmp.Name(), path)
	if errors.Is(err, syscall.EBUSY) {
		// The file is a mount of its own, which a rename can't replace.
		return overwrite(path, data, mode)
	}
	return err
}

// overwrite writes data to path itself, for a file that can't be replaced. The
// file is never emptied first: the new content goes over the old one, and what
// is left of a longer old one is cut off last. The names already in niwa's
// block keep their place in the new content, so a stop in between leaves them
// whole. It can leave the new name out, and lines that follow the block can be
// incomplete.
func overwrite(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Truncate(int64(len(data)))
	}
	return errors.Join(err, f.Close())
}

// Pattern returns an ignore pattern that matches the file at rel, a path
// relative to the repository, whatever characters its name has. It escapes only
// what would keep git from matching that file, so a name git already understood
// keeps the line an earlier niwa wrote for it.
func Pattern(rel string) string {
	path := filepath.ToSlash(filepath.Clean(rel))
	end := len(strings.TrimRight(path, " "))
	var b strings.Builder
	for i, c := range []byte(path) {
		switch {
		case c == '\n', c == '\r':
			// A line of the file can't hold these; "?" matches any one character.
			b.WriteByte('?')
			continue
		case c == '\\', c == '[', i >= end, i == 0 && (c == '#' || c == '!'):
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// unionPatterns returns the base niwa patterns followed by the deduplicated
// extra patterns, preserving order and dropping empties. The base set always
// comes first so the managed block stays stable regardless of the extra set.
func unionPatterns(extra []string) []string {
	seen := make(map[string]bool, len(niwaExcludePatterns)+len(extra))
	out := make([]string, 0, len(niwaExcludePatterns)+len(extra))
	for _, p := range niwaExcludePatterns {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range extra {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// IsGitRepo reports whether tree is inside a git repository. It is used by
// callers that must positively confirm git-ignore coverage can be recorded
// before writing a custom-named secret file (a non-git tree means
// EnsureRepoExclude would no-op, leaving the file uncovered).
func IsGitRepo(ctx context.Context, tree string) bool {
	_, err := gitCommonDir(ctx, tree)
	return err == nil
}

// gitCommonDir resolves the shared git directory for the working tree at tree.
// For a primary checkout this is <tree>/.git; for a linked worktree it is the
// primary repository's .git. git's --git-common-dir output may be relative to
// tree, in which case it is resolved against tree.
func gitCommonDir(ctx context.Context, tree string) (string, error) {
	cmd := childproc.Command(context.WithoutCancel(ctx), "git", "-C", tree, "rev-parse", "--git-common-dir")
	// Force the C locale so git's error text is stable for the not-a-repo check.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "not a git repository") {
			return "", errNotGitRepo
		}
		return "", childoutput.Attached(childoutput.Child{
			Step: childoutput.StepGit, Program: "git", Err: err, Output: stderr.String(),
			// git's messages went to stderr, so err holds none of them.
			Sentinel: err,
		}, fmt.Sprintf("git rev-parse --git-common-dir: %v: %s", err, strings.TrimSpace(childoutput.Scrub(ctx, stderr.String()))))
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", fmt.Errorf("git rev-parse --git-common-dir returned empty output")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(tree, dir)
	}
	return dir, nil
}

// renderNiwaBlock returns existing with niwa's managed exclude block inserted or
// replaced in place. Content before the first opening marker and after the last
// closing one is preserved verbatim.
// The function is pure and idempotent: renderNiwaBlock(renderNiwaBlock(x)) is
// equal to renderNiwaBlock(x). The result always ends with a trailing newline.
// patterns is the full ordered ignore set to write between the markers (base
// plus any extras), already deduplicated by the caller.
func renderNiwaBlock(existing []byte, patterns []string) []byte {
	blockLines := []string{niwaExcludeBegin}
	blockLines = append(blockLines, patterns...)
	blockLines = append(blockLines, niwaExcludeEnd)

	var lines []string
	if len(existing) > 0 {
		lines = strings.Split(strings.TrimSuffix(string(existing), "\n"), "\n")
	}

	var result []string
	if begin, end, ok := blockBounds(lines); ok {
		// Replace the existing niwa block in place, keeping surrounding content.
		result = append(result, lines[:begin]...)
		result = append(result, blockLines...)
		result = append(result, lines[end+1:]...)
	} else {
		// No existing block: append after current content, separated by a blank
		// line when the file already has content.
		result = append(result, lines...)
		if len(result) > 0 && result[len(result)-1] != "" {
			result = append(result, "")
		}
		result = append(result, blockLines...)
	}

	return []byte(strings.Join(result, "\n") + "\n")
}

// blockBounds returns the indexes of the lines that open and close niwa's
// block, and false when lines holds no whole block.
func blockBounds(lines []string) (begin, end int, ok bool) {
	begin, end = -1, -1
	for i, l := range lines {
		switch strings.TrimSpace(l) {
		case niwaExcludeBegin:
			if begin == -1 {
				begin = i
			}
		case niwaExcludeEnd:
			end = i
		}
	}
	return begin, end, begin != -1 && end >= begin
}

// blockPatterns returns the ignore patterns niwa's block in existing holds. A
// line that takes a name back in ("!name") is none of niwa's and isn't kept.
func blockPatterns(existing []byte) []string {
	lines := strings.Split(string(existing), "\n")
	begin, end, ok := blockBounds(lines)
	if !ok {
		return nil
	}
	var patterns []string
	for _, l := range lines[begin+1 : end] {
		// Spaces are part of a pattern, so only the end of a line is taken off.
		l = strings.TrimSuffix(l, "\r")
		switch strings.TrimSpace(l) {
		case "", niwaExcludeBegin, niwaExcludeEnd:
			continue
		}
		if !strings.HasPrefix(l, "!") {
			patterns = append(patterns, l)
		}
	}
	return patterns
}
