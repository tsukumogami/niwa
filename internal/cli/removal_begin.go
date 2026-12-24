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
// be read and the way out, which is by hand: copy out what is needed, then
// remove the directory. It returns nil for a directory whose marker reads,
// and for one with no marker at all (a half-removed leftover).
func markerUnreadableError(dir string) error {
	name := removal.ScrubEvidence(filepath.Base(dir), 80)
	for _, p := range []string{filepath.Join(dir, workspace.StateDir), filepath.Join(dir, workspace.StateDir, workspace.StateFile)} {
		if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return removalpass.WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: %s is a symbolic link, which niwa doesn't follow; copy out anything you need from the directory, then remove it by hand",
				name, removal.ScrubEvidence(filepath.Base(p), 40)), clidoc.AnswerCouldNotCheck)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, workspace.StateDir, workspace.StateFile)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return removalpass.WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: its marker can't be read: %v; copy out anything you need from the directory, then remove it by hand",
			name, removal.ScrubEvidence(removalpass.ErrText(err), 200)), clidoc.AnswerCouldNotCheck)
	}
	if _, err := workspace.LoadState(dir); err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: its marker can't be read: %v; copy out anything you need from the directory, then remove it by hand",
			name, removal.ScrubEvidence(err.Error(), 200)), clidoc.AnswerCouldNotCheck)
	}
	return nil
}
