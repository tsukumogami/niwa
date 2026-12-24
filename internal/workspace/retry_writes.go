package workspace

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

// retryWrites is a retry's log of what niwa's own steps wrote or removed
// under root, outside the repository directories, so a failed retry can take
// back that and nothing else. Every caller but RetryRepo has a nil log, on
// which begin and beginPlan look at nothing and record nothing.
//
// It guards against mistakes, not against a program that lies: a change
// something else makes to one of a step's own paths while that step is
// running is taken for niwa's.
//
// When the log falls short, a file is left in place, never lost: a write no
// step logged, and one whose path couldn't be read or compared, are not
// undone, and retrySnapshot.changed names the path. Keep it that way: a step
// that forgets to log costs a leftover file, not somebody's work. A write that
// goes through a symlink isn't undone either, and it is named only when the
// file it lands on is under root and outside the repository directories.
type retryWrites struct {
	root     string
	repoDirs map[string]bool
	steps    [][]retryWrite
}

// retryWrite is one path a step changed: what was there just before the step
// and what the step left. nil means nothing was there. after is only compared
// with, so it holds a hash of a file's content and not the content: a step can
// leave a whole marketplace.
type retryWrite struct {
	path          string
	before, after *retrySnapshotEntry
}

// begin looks at paths, which the caller is about to write or remove, and
// returns the function to call once it has, whether or not it failed. That
// function looks again and logs each path that changed: the named ones,
// anything below one that is a directory, and each directory made above one.
func (w *retryWrites) begin(paths ...string) (done func()) {
	if w == nil {
		return func() {}
	}
	before := w.look(paths, true)
	return func() {
		after := w.look(paths, false)
		names := map[string]bool{}
		for p := range before.entries {
			names[p] = true
		}
		for p := range after.entries {
			names[p] = true
		}
		var step []retryWrite
		for p := range names {
			b, a := before.entries[p], after.entries[p]
			if b.same(a) || before.unsure(p) || after.unsure(p) {
				continue
			}
			step = append(step, retryWrite{path: p, before: b, after: a})
		}
		// A directory sorts before every path below it.
		sort.Slice(step, func(i, j int) bool { return step[i].path < step[j].path })
		if len(step) > 0 {
			w.steps = append(w.steps, step)
		}
	}
}

// beginDir is begin for a folder the caller is about to make unless it is
// there. One that is there isn't looked into: the caller changes nothing in
// it, so an edit something else makes to a file below it is never niwa's.
func (w *retryWrites) beginDir(dir string) (done func()) {
	if w == nil {
		return func() {}
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return func() {}
	}
	return w.begin(dir)
}

// beginPlan is begin for the paths a plan's entries name.
func (w *retryWrites) beginPlan(p *agentplan.Plan) (done func()) {
	if w == nil || p == nil {
		return func() {}
	}
	paths := make([]string, 0, len(p.Entries))
	for _, e := range p.Entries {
		paths = append(paths, e.Path)
	}
	return w.begin(paths...)
}

// retryLook is what begin saw: each path that was there, and each path it
// couldn't read, below which it knows nothing.
type retryLook struct {
	entries    map[string]*retrySnapshotEntry
	unreadable []string
}

func (l retryLook) unsure(path string) bool {
	for _, u := range l.unreadable {
		if pathUnder(u, path) {
			return true
		}
	}
	return false
}

// look reads each path, everything below one that is a directory, and the
// directories between root and it. It follows no symlink, and skips a path
// outside root and anything in a repository directory. Without keep, it holds
// a hash of each file's content in place of the content.
func (w *retryWrites) look(paths []string, keep bool) retryLook {
	l := retryLook{entries: map[string]*retrySnapshotEntry{}}
	// add records one path and reports whether it is a real directory.
	add := func(path string) bool {
		e, err := readRetryEntry(path)
		if err != nil {
			l.unreadable = append(l.unreadable, path)
			return false
		}
		if e == nil {
			return false
		}
		if !keep {
			e.forgetContent()
		}
		l.entries[path] = e
		return e.mode.IsDir()
	}
	for _, path := range paths {
		path = filepath.Clean(path)
		if path == w.root || !pathUnder(w.root, path) {
			continue
		}
		reached := true
		for _, dir := range dirsBetween(w.root, path) {
			if w.repoDirs[dir] || !add(dir) {
				reached = false
				break
			}
		}
		if !reached {
			continue
		}
		_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if w.repoDirs[p] {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					l.unreadable = append(l.unreadable, p)
				}
				return nil
			}
			add(p)
			return nil
		})
	}
	return l
}

// dirsBetween returns the directories strictly between root and path, the
// topmost first.
func dirsBetween(root, path string) []string {
	var dirs []string
	for dir := filepath.Dir(path); dir != root && pathUnder(root, dir); dir = filepath.Dir(dir) {
		dirs = append([]string{dir}, dirs...)
	}
	return dirs
}

// readRetryEntry reads what is at path without following a symlink: nil when
// nothing is there.
func readRetryEntry(path string) (*retrySnapshotEntry, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e := &retrySnapshotEntry{mode: fi.Mode()}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		e.target, err = os.Readlink(path)
	case fi.Mode().IsRegular():
		e.data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

// same reports whether e and o record the same thing: the kind, then a
// link's target, or the mode and a regular file's content.
func (e *retrySnapshotEntry) same(o *retrySnapshotEntry) bool {
	if e == nil || o == nil {
		return e == o
	}
	if e.mode.Type() != o.mode.Type() {
		return false
	}
	if e.mode&fs.ModeSymlink != 0 {
		return e.target == o.target
	}
	if e.mode != o.mode {
		return false
	}
	if e.sum == nil && o.sum == nil {
		return bytes.Equal(e.data, o.data)
	}
	return e.contentSum() == o.contentSum()
}

// forgetContent keeps the hash of a regular file's content in its place.
func (e *retrySnapshotEntry) forgetContent() {
	if e.mode.IsRegular() {
		sum := e.contentSum()
		e.sum, e.data = &sum, nil
	}
}

func (e *retrySnapshotEntry) contentSum() [sha256.Size]byte {
	if e.sum != nil {
		return *e.sum
	}
	return sha256.Sum256(e.data)
}

// undo takes back what the log records, the newest step first. A path goes
// back to what it was just before the step only while it is still what the
// step left; one something else has changed, replaced or deleted since is
// left as it is, and so is one that can't be read. An older step leaves such a
// path alone too, even when it now is what that step left. A directory a step
// made goes only when nothing is in it. It returns every error it met while
// changing something and goes on past each one.
//
// Each path is looked at right before it is changed. A change that lands in
// that short gap is lost.
func (w *retryWrites) undo() error {
	var errs []error
	// left holds each path a step found not to be what it left.
	left := map[string]bool{}
	for i := len(w.steps) - 1; i >= 0; i-- {
		step := w.steps[i]
		cleared := map[string]bool{}
		for j := len(step) - 1; j >= 0; j-- {
			c := step[j]
			if left[c.path] || c.after == nil || (c.before != nil && c.before.mode.Type() == c.after.mode.Type()) {
				continue
			}
			now, err := readRetryEntry(c.path)
			if err != nil || !now.same(c.after) || !w.reachable(c.path) {
				left[c.path] = true // retrySnapshot.changed names it or a directory above
				continue
			}
			// os.Remove takes only an empty directory, so one that holds
			// something else's file stays.
			if err := os.Remove(c.path); err == nil {
				cleared[c.path] = true
			} else if !now.mode.IsDir() || !dirHasEntries(c.path) {
				errs = append(errs, err)
			}
		}
		for _, c := range step {
			if left[c.path] || c.before == nil {
				continue
			}
			now, err := readRetryEntry(c.path)
			if err != nil {
				left[c.path] = true
				continue
			}
			ours := now.same(c.after)
			if ours && now != nil && now.mode.Type() != c.before.mode.Type() {
				// The loop above left it there: somebody added to it, or it
				// couldn't be removed.
				continue
			}
			if !ours && !(now == nil && cleared[c.path]) || !w.reachable(c.path) {
				left[c.path] = true
				continue
			}
			if err := c.before.put(c.path); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// reachable reports whether every directory between root and path is a real
// one, so nothing is written or removed through a link.
func (w *retryWrites) reachable(path string) bool {
	for _, dir := range dirsBetween(w.root, path) {
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}

func dirHasEntries(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}
