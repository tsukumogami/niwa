package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// markerUnreadableError is the refusal for a directory whose marker, or the
// .niwa/ it lives in, can't be used: a marker that can't be read can't be
// flipped, and a link in either place is never followed. It names what can't
// be read and the ways on: a repair, or moving the directory out. It comes before
// niwa asks about owed wakes, so it doesn't say whether one is owed. It returns nil
// for a directory whose marker reads, and for one with no marker at all (a
// half-removed leftover).
func markerUnreadableError(dir string) error {
	name := removal.ScrubEvidence(filepath.Base(dir), 80)
	way := "repair that and run the same command again, or " + moveOut([]string{name})
	for _, p := range []string{filepath.Join(dir, workspace.StateDir), filepath.Join(dir, workspace.StateDir, workspace.StateFile)} {
		if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return removalpass.WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: %s is a symbolic link, which niwa doesn't follow; %s",
				name, removal.ScrubEvidence(filepath.Base(p), 40), way), clidoc.AnswerCouldNotCheck)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, workspace.StateDir, workspace.StateFile)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return markerUnread(dir, err)
	}
	if _, err := workspace.LoadState(dir); err != nil {
		return markerUnread(dir, err)
	}
	return nil
}

// markerUnread is the refusal for a directory whose marker couldn't be loaded, for
// the reason err. It gives the file's path itself, so err goes without it, and only
// err is shortened.
func markerUnread(dir string, err error) error {
	name := removal.ScrubEvidence(filepath.Base(dir), 80)
	return removalpass.WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: its marker, %s, can't be read: %v; repair that and run the same command again, or %s",
		name, removal.ScrubEvidence(filepath.Join(dir, workspace.StateDir, workspace.StateFile), 4096), removal.ScrubEvidence(removalpass.ErrText(err), 200), moveOut([]string{name})), clidoc.AnswerCouldNotCheck)
}
