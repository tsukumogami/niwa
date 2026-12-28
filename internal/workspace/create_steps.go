package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellword"
)

// The named points of a create where a test can stop it, to reproduce a kill
// there. Each after the first is reached only once what its name says is on disk.
const (
	createStepLooked       = "looked"        // a create with RemoveOnFailure found nothing at its path
	createStepMarker       = "marker"        // the provisioning marker is written
	createStepGitignore    = "gitignore"     // the instance .gitignore is written
	createStepClaimDropped = "claim-dropped" // the claim marker is removed
	createStepClone        = "clone"         // a repository's clone finished
	createStepRecorded     = "recorded"      // a create with RecordAsWritten recorded the files so far
	createStepBeforeReady  = "before-ready"  // everything is written but the ready marker
)

// createStepHook is called at each createStep point of a create. A test sets
// it to return errSimulatedKill at one point, which ends the create there with
// nothing cleaned up, as a kill would. Production leaves it as it is.
var createStepHook = func(step string) error { return nil }

// createFolder is the directory a create builds in, and what the create may do
// with it when it fails. Only a folder this create made, or one its caller
// claimed for it that held nothing else, is the create's to remove, and once a
// setup script may have run there only when it holds no work (whyKept).
type createFolder struct {
	path  string
	owned bool
	// marker is the .niwa/instance.json a found folder already held, nil when
	// it had none.
	marker []byte
	// hadStateDir says a found folder already had a .niwa, a link included.
	hadStateDir bool
	// setup says whether a setup script may have run in an owned folder.
	setup *setupRecord
	// keepOnFailure and removeOnFailure are the CreateOptions fields.
	keepOnFailure   func(instanceRoot string, stays bool) string
	removeOnFailure bool
}

// KeptInstanceError is a failure that left the folder at Path: one that was
// there before the create, or, with a Reason, one the create made in which a
// setup script may have left work. The failure is the create's, or one its
// caller had after the create (CreateOutcome.KeepFound). It wraps the failure
// itself.
type KeptInstanceError struct {
	Path string
	Err  error
	// Reason is why a folder the create made stays; empty for one it found.
	Reason string
	// ByHand says niwa destroy can't take the folder, since its instance marker
	// can't be read.
	ByHand bool
}

// handRemovalGuide says how to remove an instance directory by hand.
const handRemovalGuide = "https://github.com/tsukumogami/niwa/blob/main/docs/guides/half-made-and-half-removed.md#removing-one-by-hand"

func (e *KeptInstanceError) Error() string {
	return e.Err.Error() + "\n" + e.Notice()
}

func (e *KeptInstanceError) Unwrap() error { return e.Err }

// Notice says the folder was kept, and why and what to do about it, or for one
// the create found, what in it the create may still have changed.
func (e *KeptInstanceError) Notice() string {
	if e.Reason != "" {
		kept := "niwa kept the folder " + e.Path + ", because a setup script may have left work in it: " + e.Reason + ". Push what you want to keep, or move it out. "
		if e.ByHand {
			return kept + "niwa can't read its records there, so then delete the folder yourself: " + handRemovalGuide
		}
		name := shellword.Quote(filepath.Base(e.Path))
		if strings.HasPrefix(name, "-") {
			name = "-- " + name
		}
		return kept + "Then this removes it: niwa destroy " + name
	}
	return "The folder " + e.Path + " was there before this create, so niwa kept it. " +
		"Files niwa writes there, such as CLAUDE.md, may have been overwritten, " +
		"and a repository folder without a .git may have been cleared."
}

// openCreateFolder makes the directory at path, or takes the one already
// there. claimed says the caller made the directory for this create; it counts
// only while the directory holds nothing but the claim marker.
func openCreateFolder(path string, claimed bool) (createFolder, error) {
	f := createFolder{path: path}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return f, err
	}
	err := os.Mkdir(path, 0o755)
	if err == nil {
		f.owned = true
		return f, nil
	}
	if fi, statErr := os.Stat(path); statErr != nil || !fi.IsDir() {
		return f, err
	}
	if claimed && holdsOnlyClaim(path) {
		f.owned = true
		return f, nil
	}
	stateDir := filepath.Join(path, StateDir)
	if _, err := os.Lstat(stateDir); err == nil {
		f.hadStateDir = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return f, err
	}
	f.marker, err = os.ReadFile(filepath.Join(stateDir, StateFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return f, err
	}
	return f, nil
}

// holdsOnlyClaim reports whether dir is empty or holds only the claim marker.
// The marker may be missing: writing it is best-effort.
func holdsOnlyClaim(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != InstanceClaimMarker {
			return false
		}
	}
	return true
}

// discard ends a create that failed with err (without being killed) and
// returns the error to report. A folder the create owns is removed, so a
// failure leaves nothing behind, unless a setup script may have left work in
// it (whyKept): then it stays with its marker, half-made, and the error says
// why. One it found is kept, with its instance marker back as it was. A
// simulated kill leaves everything, as a real one does.
func (f createFolder) discard(err error) error {
	if errors.Is(err, errSimulatedKill) {
		return err
	}
	if f.owned {
		if kept := f.keepWork(err); kept != nil {
			return kept
		}
		_ = os.RemoveAll(f.path)
		return err
	}
	return f.keep(err)
}

// keepWork is the error of a create that failed with err and whose own folder
// has to stay, or nil when the folder may go.
func (f createFolder) keepWork(err error) error {
	reason, byHand := f.whyKept()
	if reason == "" {
		return nil
	}
	return &KeptInstanceError{Path: f.path, Err: err, Reason: reason, ByHand: byHand}
}

// whyKept is why a folder the create owns has to stay after a failure, or ""
// when it may go. byHand says its instance marker can't be read.
//
// Until a setup script may have run, only niwa has written there. From then
// on the caller's KeepOnFailure decides, and anything that leaves the question
// open keeps: a marker that can't be read, niwa's own files not recorded, no
// KeepOnFailure. RemoveOnFailure without a KeepOnFailure removes regardless.
func (f createFolder) whyKept() (reason string, byHand bool) {
	if f.setup == nil || !f.setup.ran {
		return "", false
	}
	if f.keepOnFailure == nil && f.removeOnFailure {
		return "", false
	}
	_, stateErr := LoadState(f.path)
	open := ""
	switch {
	case stateErr != nil:
		open = fmt.Sprintf("niwa can't read its own records there: %v", stateErr)
	case f.setup.err != nil:
		open = fmt.Sprintf("niwa couldn't record which files there are its own: %v", f.setup.err)
	case f.keepOnFailure == nil:
		open = "niwa can't tell whether it did"
	}
	if f.keepOnFailure != nil {
		reason = f.keepOnFailure(f.path, open != "")
	}
	if reason == "" {
		reason = open
	}
	return reason, stateErr != nil
}

// keep puts a found folder's instance marker back and wraps err to say the
// folder was kept. A folder that had no marker is left without one: with this
// create's, niwa would list it as an instance and could later remove it.
func (f createFolder) keep(err error) error {
	stateDir := filepath.Join(f.path, StateDir)
	marker := filepath.Join(stateDir, StateFile)
	var markerErr error
	if f.marker != nil {
		markerErr = replaceMarker(marker, f.marker)
	} else if markerErr = os.Remove(marker); errors.Is(markerErr, fs.ErrNotExist) {
		markerErr = nil
	}
	if markerErr != nil {
		err = fmt.Errorf("%w (and its instance marker couldn't be put back: %v)", err, markerErr)
	}
	// Remove takes an empty directory, but also a link to a full one, so only
	// a .niwa this create made may go.
	if !f.hadStateDir {
		_ = os.Remove(stateDir)
	}
	return &KeptInstanceError{Path: f.path, Err: err}
}

// LeftoverError is the failure Err of a create that left the folder it made at
// Path, since removing it failed with Remove. It's a type of its own so a
// caller can read which folder was left.
type LeftoverError struct {
	Path   string
	Err    error
	Remove error
}

func (e *LeftoverError) Error() string {
	return fmt.Sprintf("%v; niwa couldn't remove the folder %s it had made: %v", e.Err, e.Path, e.Remove)
}

// Unwrap returns both errors.
func (e *LeftoverError) Unwrap() []error { return []error{e.Err, e.Remove} }

// replaceMarker writes data over the instance marker at path through a rename,
// as SaveState does, so a kill can't leave half of it. It keeps the file's
// mode.
func replaceMarker(path string, data []byte) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), stateTempPrefix+"*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(fi.Mode().Perm())
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// foundAtCreatePath is the refusal of a create with RemoveOnFailure that found
// something at its folder's path.
func foundAtCreatePath(path string) error {
	what := "something"
	if fi, err := os.Lstat(path); err == nil {
		switch {
		case fi.IsDir():
			what = "a folder"
		case fi.Mode()&fs.ModeSymlink != 0:
			what = "a link"
		case fi.Mode().IsRegular():
			what = "a file"
		}
	}
	return fmt.Errorf("%s is already at %s, and this create didn't make it, so niwa changed nothing there; look at what it holds and move or remove it", what, path)
}

// removeFailedCreate is what CreateOptions.RemoveOnFailure adds once a create
// has failed with err. delivered says that the instance was finished and only
// a delivery outside it, or the last pending marker, failed: then the Claude
// Code trust it was given is withdrawn with it. The caller still holds the
// instance's lock. The returned error is err, or err with what niwa couldn't
// remove. A folder with a reason to stay (createFolder.whyKept) stays.
func (a *Applier) removeFailedCreate(workspaceRoot string, folder createFolder, delivered bool, err error) error {
	instanceRoot := folder.path
	var kept *KeptInstanceError
	if errors.Is(err, errSimulatedKill) || errors.As(err, &kept) {
		return err
	}
	if delivered {
		if kept := folder.keepWork(err); kept != nil {
			return kept
		}
	}
	var removeErr error
	if delivered {
		removeErr = DestroyInstance(workspaceRoot, instanceRoot, WithDestroyReporter(a.Reporter))
	} else {
		removeErr = os.RemoveAll(instanceRoot)
	}
	if removeErr != nil {
		return &LeftoverError{Path: instanceRoot, Err: err, Remove: removeErr}
	}
	return err
}
