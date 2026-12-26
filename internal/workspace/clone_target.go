package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/tsukumogami/niwa/internal/childoutput"
)

// cloneTarget is what a clone worker found at a repository's directory when
// it looked, once, before anything was borrowed or cloned into it. The zero
// value allows no removal.
type cloneTarget struct {
	// fresh is true when the directory was missing or empty, so a clone can
	// go there. It is false for a directory that already held a clone.
	fresh bool
	// existed is true when the directory was there, empty. A removal then
	// keeps it and takes only what is in it, or nothing at all when the
	// directory is a symlink (clearCloneTarget).
	existed bool
}

// clear removes what a failed attempt left at dir, when dir was missing or
// empty before the attempt. Every removal in a repository's directory after a
// failed clone goes through here.
func (t cloneTarget) clear(dir string) {
	if t.fresh {
		clearCloneTarget(dir, t.existed)
	}
}

// occupiedTargetError is the failure of a repository whose directory holds
// something but isn't a clone, or can't be read. What it holds may be files
// niwa wrote: they count too. It is permanent: the directory is left as it is
// until a person moves or removes it.
type occupiedTargetError struct {
	dir string
	why string // what is at dir, following its path in the message
	fix string // what the person does about it
}

func (e *occupiedTargetError) Error() string {
	return fmt.Sprintf("%s %s, so niwa left it as it is. %s, then run the command again", e.dir, e.why, e.fix)
}

// lookAtCloneTarget says what is at a repository's directory. A directory
// that is missing or empty is fresh; one that holds a clone, as CloneWith
// decides it, isn't, and has nothing to clone. Anything else is an
// occupiedTargetError, and so is a directory niwa can't read.
func lookAtCloneTarget(dir string) (cloneTarget, error) {
	if repoAlreadyCloned(dir) {
		return cloneTarget{}, nil
	}
	unreadable := func(err error) error {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return &occupiedTargetError{dir, fmt.Sprintf("can't be read (%v)", err), "Make it readable, or move or remove it"}
	}

	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return cloneTarget{fresh: true}, nil
	}
	if err != nil {
		return cloneTarget{}, unreadable(err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		fi, err = os.Stat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return cloneTarget{}, &occupiedTargetError{dir, "is a symlink with nothing at the path it points to", "Move or remove it"}
		}
		if err != nil {
			return cloneTarget{}, unreadable(err)
		}
	}
	if !fi.IsDir() {
		return cloneTarget{}, &occupiedTargetError{dir, "isn't a folder", "Move or remove it"}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return cloneTarget{}, unreadable(err)
	}
	if len(entries) > 0 {
		return cloneTarget{}, &occupiedTargetError{dir, "has files in it but isn't a git clone", "Move the files somewhere else or remove the folder"}
	}
	return cloneTarget{fresh: true, existed: true}, nil
}

// gitFoundTargetOccupied reports whether err is git refusing to clone into a
// directory that isn't empty. git has written nothing then, so whatever is
// there was put there after niwa's last look, and stays. It reads git's
// English message, which CloneWith asks for.
func gitFoundTargetOccupied(err error) bool {
	return err != nil && strings.Contains(childoutput.Text(err), "already exists and is not an empty directory")
}

// checkStillFresh is the check before each attempt at a directory that was
// missing or empty: something can appear there while niwa waits for a mirror
// or between attempts, and what a failed attempt left can be there still. It
// only ever adds a refusal; what may be removed was settled by the first look.
//
// It is niwa's last look, made just before a full clone starts; for a borrowing
// clone it is git's own refusal of a directory that isn't empty. From then on
// niwa can't tell its own leftovers from anybody else's files. So a file someone
// puts in the directory while git runs, or after the last attempt failed and
// before what it left is cleared, is removed with those leftovers. In niwa
// workspace retry a clone that worked stays at risk until the run ends, since a
// later step that fails takes the new clone back. A file put there between
// attempts, or while niwa waits for the mirror's lock, is kept.
func checkStillFresh(dir string) error {
	now, err := lookAtCloneTarget(dir)
	if err == nil && !now.fresh {
		return &occupiedTargetError{
			dir,
			"has a .git that wasn't there when the run began, from an attempt niwa couldn't clear or from somebody else",
			"Remove what is in the folder, unless it is a clone you finished yourself",
		}
	}
	return err
}
