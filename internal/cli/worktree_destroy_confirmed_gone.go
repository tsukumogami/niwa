package cli

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/worktree"
)

type goneOutcome int

const (
	// goneNotGone: the worktree directory is there; the removal rule judges it.
	goneNotGone goneOutcome = iota
	// goneEnded: the directory is confirmed gone and the record was ended.
	goneEnded
	// goneKept: the directory couldn't be read, or the record couldn't be
	// written; the record stays active and a kept line was printed.
	goneKept
)

// handleGoneActive settles a record that isn't terminal, without --force, when its worktree
// directory is confirmed gone, that is os.Lstat answers fs.ErrNotExist. There
// is nothing left to judge or remove, so the record is ended with no git call
// at all: the session branch, the worktree admin directory under
// .git/worktrees and every ref stay as they are. Any other Lstat error (a
// permission error, an unmounted path) keeps the record with a kept line that
// names the read error.
func handleGoneActive(w io.Writer, instanceRoot string, st worktree.SessionLifecycleState) goneOutcome {
	_, err := os.Lstat(st.WorktreePath)
	if err == nil {
		return goneNotGone
	}
	name := worktreeKeptName(instanceRoot, st.WorktreePath)
	if !errors.Is(err, fs.ErrNotExist) {
		reportKeptUnit(w, removalpass.KeptUnit{Name: name, Reason: "the worktree directory can't be read: " + err.Error()})
		return goneKept
	}
	st.Status = worktree.SessionStatusEnded
	if werr := worktree.WriteSessionLifecycleState(filepath.Join(instanceRoot, ".niwa", "sessions"), st); werr != nil {
		reportKeptUnit(w, removalpass.KeptUnit{Name: name, Reason: "the worktree is gone but its record can't be written: " + werr.Error()})
		return goneKept
	}
	return goneEnded
}
