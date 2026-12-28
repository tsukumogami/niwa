package workspace

import (
	"os"
	"path/filepath"
)

// setupRecord is what a create knows about the folder it makes once a
// repository's setup script may have run there. Until then only niwa has
// written into the folder, and a failed create may delete it unasked.
type setupRecord struct {
	// ran is set before the first script starts.
	ran bool
	// err is why niwa's own files couldn't all be recorded. The removal rule
	// can't tell them from a script's then.
	err error
}

// hasSetupScripts reports whether RunSetupScripts would find a file to run in
// repoDir. A directory it can't read counts as one that has.
func hasSetupScripts(repoDir, setupDir string) bool {
	if setupDir == "" {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(repoDir, setupDir))
	if err != nil {
		return !os.IsNotExist(err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			return true
		}
	}
	return false
}

// start notes that a setup script is about to run in instanceRoot, and records
// niwa's own files in the instance's marker first, whose lifecycle stays
// provisioning: files are the ones the pipeline wrote, repos the
// repositories it cloned. If the create then fails, the removal rule counts
// them as niwa's while they hold these bytes. What a script writes or changes
// isn't recorded, so it counts as work.
//
// It does nothing on a nil record (apply, retry, and a create in a folder it
// found, none of which delete the instance) or once a script has run.
func (r *setupRecord) start(instanceRoot string, files func() ([]ManagedFile, error), repos map[string]RepoState) {
	if r == nil || r.ran {
		return
	}
	r.ran = true
	r.err = func() error {
		managed, err := files()
		if err != nil {
			return err
		}
		st, err := LoadState(instanceRoot)
		if err != nil {
			return err
		}
		st.ManagedFiles, st.Repos = managed, repos
		if err := SaveState(instanceRoot, st); err != nil {
			return err
		}
		return RecordProvisionedFiles(instanceRoot)
	}()
}

// watchPrewarm is watchPrewarm for a create whose scripts have run, and nil
// for one with none: the plugin pre-warm is the only thing niwa writes in the
// instance between the scripts and the finished state.
func (r *setupRecord) watchPrewarm(instanceRoot string, result *pipelineResult) *prewarmWatch {
	if r == nil || !r.ran {
		return nil
	}
	// With no state that can be read the folder stays anyway (createFolder.whyKept).
	st, err := LoadState(instanceRoot)
	if err != nil {
		return nil
	}
	return watchPrewarm(instanceRoot, st, result)
}

// addPrewarmed adds the file the pre-warm wrote to niwa's own files. A nil mf
// is a file niwa can't account for, which then counts as work.
func (r *setupRecord) addPrewarmed(instanceRoot string, mf *ManagedFile) {
	if mf == nil {
		return
	}
	st, err := LoadState(instanceRoot)
	if err == nil {
		st.ManagedFiles = append(st.ManagedFiles, *mf)
		err = SaveState(instanceRoot, st)
	}
	if err != nil && r.err == nil {
		r.err = err
	}
}
