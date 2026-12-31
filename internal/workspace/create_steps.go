package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
// claimed for it that held nothing else, is the create's to remove.
type createFolder struct {
	path  string
	owned bool
	// marker is the .niwa/instance.json a found folder already held, nil when
	// it had none.
	marker []byte
	// hadStateDir says a found folder already had a .niwa, a link included.
	hadStateDir bool
	// later says removeFailedCreate removes the folder, so discard doesn't.
	later bool
}

// KeptInstanceError is a failure in a folder that was there before the create:
// the folder was kept. The failure is the create's, or one its caller had after
// the create (CreateOutcome.KeepFound). It wraps the failure itself.
type KeptInstanceError struct {
	Path string
	Err  error
}

func (e *KeptInstanceError) Error() string {
	return e.Err.Error() + "\n" + e.Notice()
}

func (e *KeptInstanceError) Unwrap() error { return e.Err }

// Notice says the folder was kept, and what in it the create may still have
// changed.
func (e *KeptInstanceError) Notice() string {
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
// failure leaves nothing behind. One it found is kept, with its instance
// marker back as it was. A simulated kill leaves everything, as a real one
// does.
func (f createFolder) discard(err error) error {
	if errors.Is(err, errSimulatedKill) || f.later {
		return err
	}
	if f.owned {
		if kept := CheckNewProtected(filepath.Dir(f.path), f.path); kept != nil {
			return &LeftoverError{What: "folder", Path: f.path, Err: err, Kept: kept.Error()}
		}
		_ = os.RemoveAll(f.path)
		return err
	}
	return f.keep(err)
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

// LeftoverError is the failure Err of a create that left something niwa made
// at Path: removing it failed with Remove, or, with no Remove, niwa keeps it
// for the reason in Kept. It's a type of its own so a caller can read what was
// left.
type LeftoverError struct {
	What   string // "folder" or "link"
	Path   string
	Err    error
	Remove error
	Kept   string
}

func (e *LeftoverError) Error() string { return fmt.Sprintf("%v; %s", e.Err, e.Left()) }

// Left is the part of Error that names what was left, without Err.
func (e *LeftoverError) Left() string {
	if e.Remove == nil {
		return fmt.Sprintf("niwa kept the %s %s it had made: %s", e.What, e.Path, e.Kept)
	}
	return fmt.Sprintf("niwa couldn't remove the %s %s it had made: %v", e.What, e.Path, e.Remove)
}

// Unwrap returns the errors there are.
func (e *LeftoverError) Unwrap() []error {
	if e.Remove == nil {
		return []error{e.Err}
	}
	return []error{e.Err, e.Remove}
}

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

// failedCreate is what a create with RemoveOnFailure knew when it failed.
type failedCreate struct {
	// delivered says that the instance was finished and only a delivery outside
	// it, or the last pending marker, failed: then the Claude Code trust it was
	// given is withdrawn with it.
	delivered bool
	// linked says the create was given a niwa for the instance's hooks, whose
	// link goes too.
	linked bool
	// scripts says that a setup script may have run, which can leave work.
	scripts bool
	// unsaved is the finished state, when saving it is what failed.
	unsaved *InstanceState
	// keep is CreateOptions.KeepOnFailure.
	keep func(instanceRoot string) string
}

// removeFailedCreate takes back the instance of a create that has failed with
// err. The caller still holds the instance's lock. The returned error is err, or
// err with what stayed.
func (a *Applier) removeFailedCreate(workspaceRoot, instanceRoot string, f failedCreate, err error) error {
	if errors.Is(err, errSimulatedKill) {
		return err
	}
	keep := f.keep
	if !f.scripts {
		keep = nil
	} else if keep != nil && !f.delivered {
		recordFailedCreate(instanceRoot, f.unsaved)
	}
	remove := func() error { return os.RemoveAll(instanceRoot) }
	if f.delivered {
		remove = func() error {
			return DestroyInstance(workspaceRoot, instanceRoot, WithDestroyReporter(a.Reporter))
		}
	}
	return TakeBackInstance(workspaceRoot, instanceRoot, f.linked, keep, remove, err)
}

// recordFailedCreate records what the create wrote before it failed, so that
// the removal rule, now or in a later pass, can tell it from somebody's work.
// unsaved is the finished state, or nil when the create didn't get that far; it
// is saved as that of an instance still being made. What can't be recorded
// makes the rule keep more.
func recordFailedCreate(instanceRoot string, unsaved *InstanceState) {
	if unsaved != nil {
		state := *unsaved
		state.Lifecycle = LifecycleProvisioning
		// The create has withdrawn the trust it gave.
		state.ClaudeTrust, state.ClaudeTrustRepos = nil, nil
		// No state can be saved over a folder. One that holds something stays,
		// and the rule then keeps the instance.
		if info, err := os.Lstat(statePath(instanceRoot)); err == nil && info.IsDir() {
			_ = os.Remove(statePath(instanceRoot))
		}
		_ = SaveState(instanceRoot, &state)
	}
	_ = RecordProvisionedFiles(instanceRoot)
}

// TakeBackInstance removes an instance nobody was given, and its hook-niwa link
// when linked, after err. A protected instance stays with its link, and nothing
// is asked about it. keep, when set, is asked next, and what it says keeps both:
// a later pass judges the folder. The link goes even when the folder couldn't be
// removed, and a folder that's gone already is no failure. The returned error is
// err, or err with what stayed. The caller holds the instance's lock.
func TakeBackInstance(workspaceRoot, instanceRoot string, linked bool, keep func(instanceRoot string) string, remove func() error, err error) error {
	if _, statErr := os.Lstat(instanceRoot); !errors.Is(statErr, fs.ErrNotExist) {
		if kept := CheckProtected(workspaceRoot, instanceRoot); kept != nil {
			return InstanceStayed(workspaceRoot, instanceRoot, LeftoverError{Kept: kept.Error()}, err)
		}
		if keep != nil {
			if kept := keep(instanceRoot); kept != "" {
				return InstanceStayed(workspaceRoot, instanceRoot, LeftoverError{Kept: kept}, err)
			}
			// keep takes time, so the list is read again.
			if kept := CheckProtected(workspaceRoot, instanceRoot); kept != nil {
				return InstanceStayed(workspaceRoot, instanceRoot, LeftoverError{Kept: kept.Error()}, err)
			}
		}
		if removeErr := remove(); removeErr != nil {
			err = &LeftoverError{What: "folder", Path: instanceRoot, Err: err, Remove: removeErr}
		}
	}
	if !linked {
		return err
	}
	name := filepath.Base(instanceRoot)
	if linkErr := RemoveHookNiwa(workspaceRoot, name); linkErr != nil {
		err = &LeftoverError{What: "link", Path: HookNiwaLink(workspaceRoot, name), Err: err, Remove: linkErr}
	}
	return err
}

// InstanceStayed is err with the instance's folder, and its hook-niwa link when
// there is one, named as left for the reason in why, of which only Kept and
// Remove are read.
func InstanceStayed(workspaceRoot, instanceRoot string, why LeftoverError, err error) error {
	folder, link := why, why
	folder.What, folder.Path, folder.Err = "folder", instanceRoot, err
	name := filepath.Base(instanceRoot)
	if noHookNiwaDir(hookNiwaDir(workspaceRoot, name)) {
		return &folder
	}
	link.What, link.Path, link.Err = "link", HookNiwaLink(workspaceRoot, name), &folder
	if link.Kept != "" {
		link.Kept = "the folder's hooks run niwa by it"
	}
	return &link
}
