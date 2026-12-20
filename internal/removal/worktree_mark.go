package removal

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// A linked worktree's removal is one walk: the tree, its .git file, then its
// admin directory. A stop in the walk leaves a half-deleted tree (which reads
// as changes) or a tree gone with its admin directory left (which reads as a
// prunable worktree). So the walk marks the admin directory before it
// deletes anything, and a retry finishes a worktree it marked.
//
// The mark has two states. pending is written once the worktree's last
// read-only check has passed; begun replaces it just before the first
// delete. A removal that stops with nothing deleted clears the mark, so the
// next attempt judges the worktree as any other. The retry prelude finishes
// only a begun worktree and clears a pending one.

// WorktreeMarkName is the file in a worktree's admin directory a removal
// writes before its first delete.
const WorktreeMarkName = "niwa-removing"

const (
	markPending = "pending"
	markBegun   = "begun"
)

func markStop(adminRel string, err error) error {
	return &WalkStop{Path: adminRel + "/" + WorktreeMarkName, Reason: "the worktree couldn't be marked for removal, so nothing of it was deleted: " + adminRel + ": " + err.Error()}
}

// writeWorktreeMark writes state into the mark file of the admin directory
// open at afd, creating it without following a link.
func writeWorktreeMark(afd int, state string) error {
	fd, err := retryEINTR(func() (int, error) {
		return unix.Openat(afd, WorktreeMarkName, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	})
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	_, err = unix.Write(fd, []byte(state+"\n"))
	return err
}

// clearWorktreeMark removes the mark; when it can't, it makes it pending so a
// retry still judges the worktree.
func clearWorktreeMark(afd int) {
	if err := unix.Unlinkat(afd, WorktreeMarkName, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		_ = writeWorktreeMark(afd, markPending)
	}
}

// readWorktreeMark reads the mark file of the admin directory open at afd:
// "" when there is none, markPending, markBegun, or "unreadable" for a mark
// that isn't a small regular file with one of the two words.
func readWorktreeMark(afd int) string {
	fd, err := retryEINTR(func() (int, error) {
		return unix.Openat(afd, WorktreeMarkName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	})
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return ""
		}
		return "unreadable"
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG || st.Size > 32 {
		return "unreadable"
	}
	buf := make([]byte, 32)
	n, _ := unix.Read(fd, buf)
	switch strings.TrimSpace(string(buf[:n])) {
	case markPending:
		return markPending
	case markBegun:
		return markBegun
	}
	return "unreadable"
}

// markedAdmin is an admin directory holding a mark.
type markedAdmin struct {
	rel   string // path below the instance
	state string
}

// cloneDirs lists the clone directories of the instance, by path below it: a
// top-level directory holding .git, or a directory below a group directory
// holding .git. .niwa is not entered.
func cloneDirs(instance string) []string {
	var out []string
	// Read from the listing, not by a lookup of dir/.git: on a disk that
	// ignores letter case that lookup also finds a .GIT, which is never a
	// clone niwa finishes a removal in.
	hasGit := func(dir string) bool {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		for _, e := range entries {
			if gitEntryOf(e.Name()) == gitEntryExact {
				return e.IsDir()
			}
		}
		return false
	}
	top, err := os.ReadDir(instance)
	if err != nil {
		return nil
	}
	for _, e := range top {
		if e.Name() == niwaDirName || !e.IsDir() {
			continue
		}
		dir := filepath.Join(instance, e.Name())
		if hasGit(dir) {
			out = append(out, e.Name())
			continue
		}
		kids, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, k := range kids {
			if k.IsDir() && hasGit(filepath.Join(dir, k.Name())) {
				out = append(out, e.Name()+"/"+k.Name())
			}
		}
	}
	return out
}

// findMarks lists the admin directories under the instance's clones that hold
// a mark, sorted.
func findMarks(rootFd int, instance string) []markedAdmin {
	var out []markedAdmin
	for _, repo := range cloneDirs(instance) {
		adminBase := repo + "/.git/worktrees"
		entries, err := os.ReadDir(filepath.Join(instance, filepath.FromSlash(adminBase)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			rel := adminBase + "/" + e.Name()
			w := &treeWalk{root: instance}
			if dev, err := fdDevice(rootFd); err == nil {
				w.dev = dev
			}
			parent, name, err := w.openParent(rootFd, rel)
			if err != nil {
				continue
			}
			afd, err := w.openDir(parent, name, rel, nil)
			if parent != rootFd {
				unix.Close(parent)
			}
			if err != nil {
				continue
			}
			if st := readWorktreeMark(afd); st != "" {
				out = append(out, markedAdmin{rel: rel, state: st})
			}
			unix.Close(afd)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out
}

// openAdmin opens the admin directory rel, below the instance.
func openAdmin(rootFd int, instance, rel string) (w *treeWalk, parent int, name string, afd int, err error) {
	dev, err := fdDevice(rootFd)
	if err != nil {
		return nil, -1, "", -1, changed(".")
	}
	w = &treeWalk{root: instance, dev: dev}
	parent, name, err = w.openParent(rootFd, rel)
	if err != nil {
		return nil, -1, "", -1, err
	}
	afd, err = w.openDir(parent, name, rel, nil)
	if err != nil {
		if parent != rootFd {
			unix.Close(parent)
		}
		return nil, -1, "", -1, err
	}
	return w, parent, name, afd, nil
}

// adminTree reads the gitdir file of the admin directory open at afd and
// returns the work tree it names, relative to the instance, "" when it can't
// be read or isn't inside the instance.
func adminTree(afd int, instance string) string {
	fd, err := retryEINTR(func() (int, error) {
		return unix.Openat(afd, "gitdir", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	})
	if err != nil {
		return ""
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG || st.Size > maxGitFileBytes {
		return ""
	}
	buf := make([]byte, st.Size)
	n, _ := unix.Read(fd, buf)
	line, ok := oneLine(buf[:n])
	if !ok || !strings.HasSuffix(line, "/.git") {
		return ""
	}
	tree := strings.TrimSuffix(line, "/.git")
	for _, base := range []string{instance, canonical(instance)} {
		if rel, err := relBelow(base, tree); err == nil {
			return rel
		}
	}
	return ""
}

// FinishMarkedWorktrees is the retry prelude's step for linked worktrees: it
// finishes each worktree an earlier attempt marked begun and clears each mark
// still pending, so the worktree goes through the normal verdict. It returns
// the admin directories it finished, by path below the instance.
//
// A begun worktree whose tree still has its .git file goes through the same
// no-follow removal as any worktree, with the .git file matched against the
// admin directory and the lock checked. One whose tree is gone, or has lost
// its .git file, is finished from the admin directory, the lock checked
// there; a missing tree is not an error. A locked admin directory is kept
// and returned as the error.
func FinishMarkedWorktrees(instance string) ([]string, error) {
	rootFd, err := retryEINTR(func() (int, error) { return unix.Open(instance, dirOpenFlags, 0) })
	if err != nil {
		return nil, changed(".")
	}
	defer unix.Close(rootFd)
	var finished []string
	var first error
	for _, m := range findMarks(rootFd, instance) {
		switch m.state {
		case markPending:
			w, parent, _, afd, err := openAdmin(rootFd, instance, m.rel)
			_ = w
			if err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			clearWorktreeMark(afd)
			unix.Close(afd)
			if parent != rootFd {
				unix.Close(parent)
			}
		case markBegun:
			if err := finishMarked(rootFd, instance, m.rel); err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			finished = append(finished, m.rel)
		default:
			if first == nil {
				first = &WalkStop{Path: m.rel + "/" + WorktreeMarkName, Reason: "the worktree's removal mark can't be read: " + m.rel + "/" + WorktreeMarkName}
			}
		}
	}
	return finished, first
}

// ClearPendingMarks removes every pending mark under the instance: a restore
// of the marker calls it, since a pending mark means the walk never began.
func ClearPendingMarks(instance string) error {
	rootFd, err := retryEINTR(func() (int, error) { return unix.Open(instance, dirOpenFlags, 0) })
	if err != nil {
		return changed(".")
	}
	defer unix.Close(rootFd)
	var first error
	for _, m := range findMarks(rootFd, instance) {
		if m.state != markPending {
			continue
		}
		_, parent, _, afd, err := openAdmin(rootFd, instance, m.rel)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		clearWorktreeMark(afd)
		unix.Close(afd)
		if parent != rootFd {
			unix.Close(parent)
		}
	}
	return first
}

func finishMarked(rootFd int, instance, adminRel string) error {
	w, aParent, aName, afd, err := openAdmin(rootFd, instance, adminRel)
	if err != nil {
		return err
	}
	defer func() {
		unix.Close(afd)
		if aParent != rootFd {
			unix.Close(aParent)
		}
	}()
	if err := lockedAt(afd, adminRel); err != nil {
		return err
	}
	wtRel := adminTree(afd, instance)
	if wtRel != "" {
		var st unix.Stat_t
		wParent, wName, perr := w.openParent(rootFd, wtRel)
		if perr == nil {
			err := unix.Fstatat(wParent, wName+"/.git", &st, unix.AT_SYMLINK_NOFOLLOW)
			if err == nil && uint32(st.Mode)&unix.S_IFMT == unix.S_IFREG {
				if wParent != rootFd {
					unix.Close(wParent)
				}
				return removeWorktreeAt(rootFd, instance, nil, wtRel, adminRel, true, false)
			}
			// No .git file: the tree's own contents were removed first and
			// the file last, so what is left is at most an empty directory.
			if uerr := unix.Unlinkat(wParent, wName, unix.AT_REMOVEDIR); uerr != nil && !errors.Is(uerr, unix.ENOENT) && !errors.Is(uerr, unix.ENOTEMPTY) && !errors.Is(uerr, unix.EEXIST) {
				if wParent != rootFd {
					unix.Close(wParent)
				}
				return changed(wtRel)
			}
			if wParent != rootFd {
				unix.Close(wParent)
			}
		}
	}
	// The admin directory is read first and the walk removes it: a git
	// directory or a .git entry in it stops the walk, as in a normal removal.
	if err := w.walkDir(afd, adminRel, false); err != nil {
		return err
	}
	return finishAdminDir(w, rootFd, aParent, aName, afd, adminRel)
}

// WorktreeBegun reports whether the worktree whose admin directory is
// adminDir carries a begun mark: a walk that failed after deleting something
// leaves it, one that failed before its first delete clears it. A caller
// whose walk returned an error reads it to tell whether the instance has
// started to lose files, since from then on the marker must not go back.
func WorktreeBegun(adminDir string) bool {
	p := filepath.Join(adminDir, WorktreeMarkName)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 32 {
		return false
	}
	b, err := os.ReadFile(p)
	return err == nil && strings.TrimSpace(string(b)) == markBegun
}
