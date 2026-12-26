package removal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"syscall"

	"golang.org/x/sys/unix"
)

// maxWritableDepth bounds how deep OwnerWritableJobDir walks below the job
// directory. A job directory deeper than this keeps what lies below it as
// it is.
const maxWritableDepth = 64

// OwnerWritableJobDir gives the owner write permission on every directory of
// session id's job directory under jobsRoot that lacks it, so a removal
// that failed on a read-only directory a worker left there (a Go module
// cache, a copied plugin cache) can remove the job directory when run again.
// It returns how many directories it changed.
//
// The job directory is first vetted exactly as VetJobDir vets it before
// Claude Code's removal, rmID being the id that removal is given, so it is the one
// directory that is this session's and the one the removal acts on; a vet that
// fails is the error, and nothing is changed. The walk then starts from a
// descriptor for the path the vet passed, checked by device and inode
// against the file info the vet's own checks were made on, not a second
// Lstat, so a directory swapped in after the vet is refused. It opens
// every directory below it relative to its parent with O_NOFOLLOW, checking
// it is the directory the parent's listing named. It never follows a
// symbolic link, changes no file, link or other entry, adds no bit but the
// owner's write bit, and leaves alone a directory owned by another uid, on
// another device, or that can't be opened (one with no owner read bit);
// unopenable directories are counted, and when they were all it found,
// that is the error; the others are passed over without a word. A
// directory that changes while it is read stops the walk with an error;
// what was already changed stays changed, which is safe, since claude rm
// deletes the whole job directory and no bit beyond the owner's is added.
func OwnerWritableJobDir(ctx context.Context, jobsRoot, home, id, rmID string) (int, error) {
	v := defaultJobDirVet()
	vetted, err := v.vet(ctx, jobsRoot, home, id, rmID)
	if err != nil {
		return 0, err
	}
	if vetted.path == "" {
		// The vet passed a session with no job directory: there is nothing
		// to make writable.
		return 0, nil
	}
	fd, st, err := openVetted(vetted)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	w := writableWalk{ctx: ctx, uid: v.uid, dev: uint64(st.Dev)}
	if err := w.fix(fd, st, "."); err != nil {
		return w.changed, err
	}
	if err := w.walk(fd, ".", 0); err != nil {
		return w.changed, err
	}
	if w.changed == 0 && w.unread > 0 {
		return 0, fmt.Errorf("%d of its directories can't be opened by their owner, so they were left as they are", w.unread)
	}
	return w.changed, nil
}

// openVetted opens the job directory the vet passed and fails unless the
// descriptor is the inode the vet's checks were made on: a directory put at
// the path after the vet is refused, however it looks to a fresh Lstat.
func openVetted(vetted vettedJobDir) (int, *unix.Stat_t, error) {
	fd, err := retryEINTR(func() (int, error) { return unix.Open(vetted.path, dirOpenFlags, 0) })
	if err != nil {
		return -1, nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, nil, err
	}
	if !sameStat(&st, vetted.info) {
		unix.Close(fd)
		return -1, nil, errors.New("the job directory changed after its vet")
	}
	return fd, &st, nil
}

// sameStat reports whether st, from an open descriptor, is the file info
// describes, by device and inode.
func sameStat(st *unix.Stat_t, info os.FileInfo) bool {
	s, ok := info.Sys().(*syscall.Stat_t)
	return ok && uint64(st.Dev) == uint64(s.Dev) && uint64(st.Ino) == uint64(s.Ino)
}

// writableWalk is one OwnerWritableJobDir walk.
type writableWalk struct {
	ctx     context.Context
	uid     uint32
	dev     uint64
	changed int
	// unread counts the directories the walk couldn't open (no owner read
	// bit) and so left as they were.
	unread int
}

// fix adds the owner's write bit to the directory open at fd, which st
// describes, when it is the person's, on the walk's device, and lacks it.
func (w *writableWalk) fix(fd int, st *unix.Stat_t, rel string) error {
	if st.Uid != w.uid || uint64(st.Dev) != w.dev {
		return nil
	}
	mode := uint32(st.Mode) & 0o7777
	if mode&0o200 != 0 {
		return nil
	}
	if err := unix.Fchmod(fd, mode|0o200); err != nil {
		return &WalkStop{Path: rel, Reason: "the owner's write bit couldn't be added at " + rel + ": " + err.Error()}
	}
	w.changed++
	return nil
}

// walk fixes every directory below the one open at fd, depth first.
func (w *writableWalk) walk(fd int, rel string, depth int) error {
	if depth >= maxWritableDepth {
		return nil
	}
	if err := w.ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return StepTimedOut(w.ctx, "adding write bits in its job directory")
		}
		return err
	}
	names, err := readDirNames(fd)
	if err != nil {
		return changed(rel)
	}
	for _, name := range names {
		child := path.Join(rel, name)
		var lst unix.Stat_t
		if err := unix.Fstatat(fd, name, &lst, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return changed(child)
		}
		if lst.Mode&unix.S_IFMT != unix.S_IFDIR || uint64(lst.Dev) != w.dev || lst.Uid != w.uid {
			continue
		}
		cfd, err := retryEINTR(func() (int, error) {
			return unix.Openat(fd, name, dirOpenFlags, 0)
		})
		if err != nil {
			if errors.Is(err, unix.EACCES) {
				w.unread++
				continue
			}
			return changed(child)
		}
		var st unix.Stat_t
		if err := unix.Fstat(cfd, &st); err != nil || st.Dev != lst.Dev || st.Ino != lst.Ino {
			unix.Close(cfd)
			return changed(child)
		}
		err = w.fix(cfd, &st, child)
		if err == nil {
			err = w.walk(cfd, child, depth+1)
		}
		unix.Close(cfd)
		if err != nil {
			return err
		}
	}
	return nil
}
