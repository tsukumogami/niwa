package removal

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// removingGitName is what RemoveJobDir renames a .git directory to once it
// has taken its HEAD, so what a removal that stops half-way leaves reads as
// plain files and not as a repository that can't be read.
const removingGitName = "git.niwa-removing"

// RemoveJobDir removes the job directory of the session with full id id under
// jobsRoot, for a session whose agent entry is gone: Claude Code has nothing
// left to remove it by. began is whether anything was removed, with an error
// too. A session with no job directory is a success with nothing removed.
//
// It goes through repositories, which RemoveTreeAt never does, so it can't be
// called without a judgment: judge gets the path of the directory, held open
// by then, and its error keeps the directory with nothing removed. A nil judge
// is an error. judge is where a caller asks the removal rule about the
// directory and whether it is this session's and unused.
//
// The steps are:
//
//  1. the vet every claude rm waits on (VetJobDir), which refuses a link on
//     the way, a directory another account can write to and a link that leaves
//     it, then a descriptor for the directory the vet read;
//  2. a read of the whole tree: each entry's device, inode, type, size and
//     modification time;
//  3. judge;
//  4. the tree read again and compared, so anything added, changed or removed
//     while judge ran keeps the directory with nothing removed;
//  5. the list of mounts: a mount point in the directory keeps it with nothing
//     removed, since the files there may live outside it, and so does a list
//     that can't be read (noMountUnder);
//  6. the removal, which compares each entry once more right before it goes.
//     What it can't see is a write to a file in the moment between that
//     comparison and the unlink, or through a descriptor opened earlier.
//
// Everything is opened relative to its parent's descriptor without following
// a link, on the jobs root's device; a link is removed as a link. A directory
// whose owner can't write to it (a Go module cache) gets the owner's write
// bit through its descriptor, and nothing outside the tree is ever changed.
//
// ctx is asked before every entry that is read or removed, so a removal that
// runs out of time stops between two. What it leaves can be judged and removed
// by a later run: state.json goes first, then every .git file and every git
// directory's HEAD, in one go that doesn't ask ctx, and only then the rest, so
// no run finds half a repository.
//
// A removal that has begun and then stops, for whatever reason, with something
// new in the directory leaves a file named stoppedName at the top of it. With
// its repository already taken apart, the new file would look like any other
// scratch to the next run.
func RemoveJobDir(ctx context.Context, jobsRoot, home, id string, judge func(dir string) error) (began bool, err error) {
	if judge == nil {
		return false, errors.New("no judgment of the job directory was given")
	}
	vetID := id
	if dir := JobDirFor(jobsRoot, id); dir != "" {
		vetID = filepath.Base(dir)
	}
	v := defaultJobDirVet()
	vetted, err := v.vet(ctx, jobsRoot, home, id, vetID)
	if err != nil {
		return false, err
	}
	if vetted.path == "" {
		return false, nil
	}
	fd, st, err := openVetted(vetted)
	if err != nil {
		return false, err
	}
	defer unix.Close(fd)
	parent, err := retryEINTR(func() (int, error) { return unix.Open(jobsRoot, dirOpenFlags, 0) })
	if err != nil {
		return false, err
	}
	defer unix.Close(parent)

	w := &jobDirWalk{ctx: ctx, root: vetted.path, fixer: writableWalk{ctx: ctx, uid: v.uid, dev: uint64(st.Dev)}}
	tree := &jobNode{st: *st}
	if err := w.read(fd, ".", tree); err != nil {
		return false, err
	}
	if err := judge(vetted.path); err != nil {
		return false, err
	}
	if err := w.compare(fd, ".", tree); err != nil {
		return false, err
	}
	name := filepath.Base(vetted.path)
	if !namesDir(parent, name, st) {
		return false, changed(".")
	}
	if err := noMountUnder(vetted.path, "."); err != nil {
		return false, err
	}
	if err := w.unmark(fd, tree); err != nil {
		return w.began, w.noteStop(fd, tree, err)
	}
	if err := w.remove(fd, ".", tree); err != nil {
		return w.began, w.noteStop(fd, tree, err)
	}
	if !namesDir(parent, name, st) {
		return w.began, changed(".")
	}
	if err := unix.Unlinkat(parent, name, unix.AT_REMOVEDIR); err != nil {
		return w.began, w.noteStop(fd, tree, w.stop(".", err))
	}
	return true, nil
}

// stoppedName is the file a removal leaves at the top of a job directory when
// it stopped part way and something new was there. While it counts
// (stoppedHere), the rule takes job scratch for unique. What the workspace
// declared disposable, and what a person named, is judged as before.
const stoppedName = "niwa-removal-stopped"

// noteStop leaves stoppedName in the job directory open at fd when a removal
// that has begun stopped with err and something new is there: a file that
// wasn't, or one that changed. That needn't be what stopped it: a removal that
// ran out of time may not have reached it. The error it returns then says that
// something changed, and says so when the file couldn't be written. A stop that
// leaves nothing new returns err, and the next run just finishes it.
func (w *jobDirWalk) noteStop(fd int, tree *jobNode, err error) error {
	if !w.began {
		return err
	}
	at := ""
	var stop *WalkStop
	var st unix.Stat_t
	if errors.As(err, &stop) && stop.Changed && unix.Fstatat(fd, stop.Path, &st, unix.AT_SYMLINK_NOFOLLOW) != unix.ENOENT {
		at = stop.Path
	} else if at = w.newcomer(fd, ".", tree); at == "" {
		return err
	}
	if !WalkChanged(err) {
		err = fmt.Errorf("%w; %w", err, changed(at))
	}
	if noteErr := w.writeStopped(fd, tree, at); noteErr != nil {
		return fmt.Errorf("%w; niwa couldn't note that in the directory, so the next run may not know about it: %v", err, noteErr)
	}
	return err
}

// newcomer is the path of one entry below the directory open at fd that isn't
// what the first read saw, or "" when there is none. An entry that is gone
// isn't one, and a directory that can't be read is: nobody knows what is in it.
// It doesn't ask ctx, which may be what stopped the removal, and reads no more
// than the first read did.
func (w *jobDirWalk) newcomer(fd int, rel string, n *jobNode) string {
	names, err := readDirNames(fd)
	if err != nil {
		return rel
	}
	for _, name := range names {
		child, at := n.children[name], path.Join(rel, name)
		var st unix.Stat_t
		if unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == unix.ENOENT {
			continue
		}
		if child == nil || !unchanged(fd, name, child) {
			return at
		}
		if !child.isDir() {
			continue
		}
		cfd, err := w.open(fd, name, at, child)
		if err != nil {
			return at
		}
		at = w.newcomer(cfd, at, child)
		unix.Close(cfd)
		if at != "" {
			return at
		}
	}
	return ""
}

// writeStopped writes stoppedName, which names at, where the removal stopped,
// for a person who looks. An older one is replaced, so its time is this stop's.
func (w *jobDirWalk) writeStopped(fd int, tree *jobNode, at string) error {
	if err := w.writable(fd, ".", tree); err != nil {
		return err
	}
	if err := unix.Unlinkat(fd, stoppedName, 0); err != nil && err != unix.ENOENT {
		return err
	}
	f, err := retryEINTR(func() (int, error) {
		return unix.Openat(fd, stoppedName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0o600)
	})
	if err != nil {
		return err
	}
	note := os.NewFile(uintptr(f), stoppedName)
	_, err = fmt.Fprintf(note, "niwa stopped removing this directory because something new turned up at %q.\n", at)
	return errors.Join(err, note.Close())
}

// stoppedHere reports whether an earlier removal of the job directory dir
// stopped at something new and nobody has settled that since. Claude Code
// writes state.json again when it takes a directory back into use, so one that
// is newer than the note ends it. Equal times, and times that can't be read,
// don't.
func stoppedHere(dir string) bool {
	note, err := os.Lstat(filepath.Join(dir, stoppedName))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	state, err := os.Lstat(filepath.Join(dir, "state.json"))
	return err != nil || !state.ModTime().After(note.ModTime())
}

// namesDir reports whether name under the directory open at parent is still
// the directory st describes.
func namesDir(parent int, name string, st *unix.Stat_t) bool {
	var now unix.Stat_t
	return unix.Fstatat(parent, name, &now, unix.AT_SYMLINK_NOFOLLOW) == nil && sameFile(st, &now)
}

// jobNode is one entry of the job directory as RemoveJobDir first read it.
type jobNode struct {
	st unix.Stat_t
	// children is a directory's entries by name.
	children map[string]*jobNode
	// git is set on a directory that is a git directory or has a .git entry,
	// and on every directory above one.
	git bool
}

func (n *jobNode) isDir() bool { return uint32(n.st.Mode)&unix.S_IFMT == unix.S_IFDIR }

// jobDirWalk is one RemoveJobDir's walks over the tree.
type jobDirWalk struct {
	ctx context.Context
	// root is the job directory's path, for the test hook alone.
	root  string
	fixer writableWalk
	began bool
}

// open opens the child directory name of the directory open at fd, n being
// what the first read saw there.
func (w *jobDirWalk) open(fd int, name, rel string, n *jobNode) (int, error) {
	t := treeWalk{root: w.root, dev: w.fixer.dev}
	return t.openDir(fd, name, rel, &n.st)
}

// read reads the tree below the directory open at fd into n.
func (w *jobDirWalk) read(fd int, rel string, n *jobNode) error {
	names, err := readDirNames(fd)
	if err != nil {
		return changed(rel)
	}
	n.children = make(map[string]*jobNode, len(names))
	n.git = isGitDirAt(fd)
	for _, name := range names {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		child, at := &jobNode{}, path.Join(rel, name)
		if err := unix.Fstatat(fd, name, &child.st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return changed(at)
		}
		if child.isDir() {
			cfd, err := w.open(fd, name, at, child)
			if err != nil {
				return err
			}
			err = w.read(cfd, at, child)
			unix.Close(cfd)
			if err != nil {
				return err
			}
		}
		n.git = n.git || child.git || isGitEntry(name)
		n.children[name] = child
	}
	return nil
}

// entries lists the directory open at fd and fails on a name the first read
// didn't see there.
func (w *jobDirWalk) entries(fd int, rel string, n *jobNode) ([]string, error) {
	names, err := readDirNames(fd)
	if err != nil {
		return nil, changed(rel)
	}
	for _, name := range names {
		if n.children[name] == nil {
			return nil, changed(path.Join(rel, name))
		}
	}
	return names, nil
}

// unchanged reports whether the entry name of the directory open at fd is
// still what the first read saw: the same file, and for one that isn't a
// directory the same size and modification time too. A directory's own time
// moves as its entries go.
func unchanged(fd int, name string, n *jobNode) bool {
	var now unix.Stat_t
	if unix.Fstatat(fd, name, &now, unix.AT_SYMLINK_NOFOLLOW) != nil || !sameFile(&n.st, &now) {
		return false
	}
	return n.isDir() || now.Size == n.st.Size && now.Mtim == n.st.Mtim
}

// compare fails unless the tree below the directory open at fd is the one n
// holds.
func (w *jobDirWalk) compare(fd int, rel string, n *jobNode) error {
	names, err := w.entries(fd, rel, n)
	if err != nil {
		return err
	}
	if len(names) != len(n.children) {
		return changed(rel)
	}
	for _, name := range names {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		child, at := n.children[name], path.Join(rel, name)
		if !unchanged(fd, name, child) {
			return changed(at)
		}
		if !child.isDir() {
			continue
		}
		cfd, err := w.open(fd, name, at, child)
		if err != nil {
			return err
		}
		err = w.compare(cfd, at, child)
		unix.Close(cfd)
		if err != nil {
			return err
		}
	}
	return nil
}

// unmark takes state.json and what makes git see a repository: first every
// .git that isn't a directory, a linked worktree's or a submodule's, and once
// none names a git directory any more, every git directory's HEAD and its .git
// name. ctx isn't asked, since stopping here is what would leave half a
// repository; there are a few calls for each repository and no more.
func (w *jobDirWalk) unmark(fd int, tree *jobNode) error {
	if n := tree.children["state.json"]; n != nil && !n.isDir() {
		if err := w.unlink(fd, "state.json", "state.json", tree); err != nil {
			return err
		}
	}
	if !tree.git {
		return nil
	}
	if err := w.unmarkGit(fd, ".", tree, false); err != nil {
		return err
	}
	return w.unmarkGit(fd, ".", tree, true)
}

func (w *jobDirWalk) unmarkGit(fd int, rel string, n *jobNode, gitDirs bool) error {
	if gitDirs && isGitDirAt(fd) {
		if err := w.unlink(fd, "HEAD", path.Join(rel, "HEAD"), n); err != nil {
			return err
		}
	}
	for name, child := range n.children {
		at := path.Join(rel, name)
		if !child.isDir() {
			if !gitDirs && isGitEntry(name) {
				if err := w.unlink(fd, name, at, n); err != nil {
					return err
				}
			}
			continue
		}
		if !child.git {
			continue
		}
		cfd, err := w.open(fd, name, at, child)
		if err != nil {
			return err
		}
		err = w.unmarkGit(cfd, at, child, gitDirs)
		unix.Close(cfd)
		if err != nil {
			return err
		}
	}
	if !gitDirs {
		return nil
	}
	var gits []string
	for name, child := range n.children {
		if child.isDir() && isGitEntry(name) {
			gits = append(gits, name)
		}
	}
	for _, name := range gits {
		to := removingGitName
		for i := 2; n.children[to] != nil; i++ {
			to = fmt.Sprintf("%s-%d", removingGitName, i)
		}
		if err := w.writable(fd, rel, n); err != nil {
			return err
		}
		if err := unix.Renameat(fd, name, fd, to); err != nil {
			return w.stop(path.Join(rel, name), err)
		}
		w.began = true
		n.children[to] = n.children[name]
		delete(n.children, name)
	}
	return nil
}

// remove removes everything below the directory open at fd.
func (w *jobDirWalk) remove(fd int, rel string, n *jobNode) error {
	names, err := w.entries(fd, rel, n)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		child, at := n.children[name], path.Join(rel, name)
		if !child.isDir() {
			if err := w.unlink(fd, name, at, n); err != nil {
				return err
			}
			continue
		}
		cfd, err := w.open(fd, name, at, child)
		if err != nil {
			return err
		}
		err = w.remove(cfd, at, child)
		unix.Close(cfd)
		if err != nil {
			return err
		}
		if err := w.writable(fd, rel, n); err != nil {
			return err
		}
		if err := unix.Unlinkat(fd, name, unix.AT_REMOVEDIR); err != nil {
			return w.stop(at, err)
		}
		w.began = true
	}
	return nil
}

// unlink removes the entry name, not a directory, of the directory open at
// fd, which dir describes, when it is still what the first read saw.
func (w *jobDirWalk) unlink(fd int, name, rel string, dir *jobNode) error {
	if err := w.writable(fd, path.Dir(rel), dir); err != nil {
		return err
	}
	n := dir.children[name]
	if n == nil || !unchanged(fd, name, n) {
		return changed(rel)
	}
	if err := unix.Unlinkat(fd, name, 0); err != nil {
		return w.stop(rel, err)
	}
	w.began = true
	delete(dir.children, name)
	return nil
}

// writable gives the owner write permission on the directory open at fd,
// once.
func (w *jobDirWalk) writable(fd int, rel string, n *jobNode) error {
	if err := w.fixer.fix(fd, &n.st, rel); err != nil {
		return err
	}
	n.st.Mode |= 0o200
	return nil
}

// stop is the stop for a removal of rel that failed with err.
func (w *jobDirWalk) stop(rel string, err error) error {
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.EEXIST) || errors.Is(err, unix.EISDIR) || errors.Is(err, unix.ENOTDIR) {
		return changed(rel)
	}
	return &WalkStop{Path: rel, Reason: "couldn't be removed: " + rel + ": " + strings.TrimSpace(err.Error())}
}
