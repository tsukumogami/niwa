package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// ProvisionedLocalSettingsRel is the Claude Code settings file niwa's plugin
// pre-warm writes at the root of an instance it provisions with
// workspace-declared plugins: `claude plugin install --scope local` records
// the plugins' enablement there. The pipeline never writes it. It is one of
// the files RecordProvisionedFiles records right after provisioning, and the
// one an apply carries even from a state written before records were
// flagged as provisioned.
const ProvisionedLocalSettingsRel = ".claude/settings.local.json"

// maxProvisionedFileBytes bounds the read of one provisioned file. It is the
// removal rule's own cap on hashing a managed file, so every file recorded
// here is one the rule can judge. A larger file is not recorded, and the
// rule keeps the instance on it, as it did before.
const maxProvisionedFileBytes = 16 << 20

// maxProvisionedFiles bounds how many files one provisioning records.
// Provisioning normally delivers a handful outside the repositories; past
// the cap the record stops, and the rule keeps the instance on any file left
// out.
const maxProvisionedFiles = 4096

// provisionedRecordBound bounds the walk and the hashing of one
// provisioning's record. A variable so a test can watch it run out. When it
// runs out, what was recorded stays recorded and the rest is left out, so
// the rule keeps the instance on what the record never reached.
var provisionedRecordBound = 20 * time.Second

// RecordProvisionedFiles records, as the instance's own managed files, every
// file outside the repositories and outside .niwa that provisioning left in
// the instance: the pre-warmed .claude/settings.local.json, and whatever the
// workspace's setup scripts wrote at the instance root, such as a tool they
// build under .claude. Each record holds the hash of the bytes the file holds
// now, with its size and modification time, and is flagged as provisioned.
// The removal rule then counts the file as niwa's own for as long as it
// holds those bytes, so a discarded, rolled-back or reaped instance that
// holds nothing else is removed. A byte changed after this call (an edit by
// the session, or by a person) makes the record stop matching, and the rule
// keeps the instance on the file as before. A later niwa apply carries the
// records while the bytes still match, records what its own plugin pre-warm
// changed, and never deletes the files (carryProvisionedFiles).
//
// It is called at the end of Applier.CreateWith, which every command
// that makes an instance goes through: right after the instance is
// provisioned, before the command writes anything of its own there and
// before any session works in it, when the only writers the
// instance can have had are niwa's provisioning, its plugin pre-warm and the
// setup scripts it ran. That moment is what makes the bytes niwa's, so it
// must not be called later. A file written after the call keeps the instance,
// except settings.local.json when an apply's pre-warm accounts for all it
// holds (prewarmWatch).
//
// A create that is about to run a setup script calls it before that too
// (setupRecord.start), when niwa alone has written there. That record is what a
// failed create is judged by; a finished one replaces it.
//
// A repository (a directory holding a .git entry) is left to the rule's
// repository check and not walked, and so is the folder of a repository the
// state records not cloned. A link, anything that is not a regular
// file, and a file over the size cap are not recorded. A file a managed
// entry already records at its current bytes is left as it is; one an entry
// records at other bytes is recorded anew, since at this moment its bytes
// are niwa's whatever an earlier state said. An instance with no state
// records nothing.
//
// The walk is bounded by a file count and a time limit. When either runs
// out, the files recorded so far are saved and the error says the record is
// incomplete: every file it never reached stays unrecorded, and the rule
// keeps the instance on it, which loses nothing.
func RecordProvisionedFiles(instancePath string) error {
	root, err := filepath.Abs(instancePath)
	if err != nil {
		return fmt.Errorf("recording provisioned files: %w", err)
	}
	state, err := LoadState(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("recording provisioned files: %w", err)
	}
	at := map[string][]int{}
	for i, mf := range state.ManagedFiles {
		p := filepath.Clean(mf.Path)
		at[p] = append(at[p], i)
	}

	deadline := time.Now().Add(provisionedRecordBound)
	recorded, changed := 0, false
	var stopped error
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// An entry the walk can't read is left unrecorded; the rule
			// judges it on its own walk.
			if d != nil && d.IsDir() && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if time.Now().After(deadline) {
			stopped = fmt.Errorf("the walk ran past %s", provisionedRecordBound)
			return filepath.SkipAll
		}
		if repo, ok := state.Repos[d.Name()]; ok && !repo.Cloned && filepath.Dir(filepath.Dir(path)) == root {
			// The folder of a repository that wasn't cloned: niwa writes
			// nothing there, so what it holds is somebody else's.
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			if filepath.Dir(path) == root && d.Name() == StateDir {
				return filepath.SkipDir
			}
			if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if recorded >= maxProvisionedFiles {
			stopped = fmt.Errorf("more than %d files are outside the repositories", maxProvisionedFiles)
			return filepath.SkipAll
		}
		data, st, ok, err := readProvisionedFile(path)
		if err != nil || !ok {
			return nil
		}
		hash := HashBytes(data)
		idx := at[path]
		if len(idx) > 0 && allHash(state.ManagedFiles, idx, hash) {
			return nil
		}
		now := time.Now()
		for _, i := range idx {
			state.ManagedFiles[i].ContentHash = hash
			state.ManagedFiles[i].Generated = now
			state.ManagedFiles[i].Provisioned = true
			state.ManagedFiles[i].Stat = st
		}
		if len(idx) == 0 {
			state.ManagedFiles = append(state.ManagedFiles, ManagedFile{Path: path, ContentHash: hash, Generated: now, Provisioned: true, Stat: st})
		}
		recorded++
		changed = true
		return nil
	})
	if changed {
		if err := SaveState(root, state); err != nil {
			return fmt.Errorf("recording provisioned files: %w", err)
		}
	}
	if walkErr != nil {
		return fmt.Errorf("recording provisioned files: %w", walkErr)
	}
	if stopped != nil {
		return fmt.Errorf("recording provisioned files: stopped after %d: %w", recorded, stopped)
	}
	return nil
}

// recordWrittenFiles records the files at paths, which a create that is still
// running has just written, in the instance's state with the hash of what they
// hold now. A path recorded before is recorded anew. The state keeps saying that
// the instance is being made.
func recordWrittenFiles(instanceRoot string, paths []string, now time.Time) error {
	state, err := LoadState(instanceRoot)
	if err != nil {
		return fmt.Errorf("recording the files written so far: %w", err)
	}
	for _, path := range paths {
		mf, err := hashManagedFile(path, nil, now)
		if err != nil {
			return fmt.Errorf("recording the files written so far: %w", err)
		}
		if i := slices.IndexFunc(state.ManagedFiles, func(m ManagedFile) bool { return m.Path == path }); i >= 0 {
			state.ManagedFiles[i] = mf
		} else {
			state.ManagedFiles = append(state.ManagedFiles, mf)
		}
	}
	if err := SaveState(instanceRoot, state); err != nil {
		return fmt.Errorf("recording the files written so far: %w", err)
	}
	return nil
}

// allHash reports whether every managed entry at idx holds hash.
func allHash(files []ManagedFile, idx []int, hash string) bool {
	for _, i := range idx {
		if files[i].ContentHash != hash {
			return false
		}
	}
	return true
}

// readProvisionedFile reads the file at path without following a link
// there. It opens the path once, refusing a link at the last component, and
// checks and reads that one descriptor, so what it returns is the content of
// the regular file the open found, never of a link's target swapped in after
// a check by name, with that descriptor's size and modification time. ok is
// false, with no error, when the file is absent, is a link, is not a regular
// file, or is over maxProvisionedFileBytes.
func readProvisionedFile(path string) (data []byte, st *FileStat, ok bool, err error) {
	// O_NONBLOCK keeps the open from waiting on a FIFO put at the path; the
	// regular-file check below then refuses it.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxProvisionedFileBytes {
		return nil, nil, false, nil
	}
	data, err = io.ReadAll(io.LimitReader(f, maxProvisionedFileBytes+1))
	if err != nil {
		return nil, nil, false, err
	}
	if int64(len(data)) != info.Size() {
		// The file changed while it was read: nothing here can vouch for
		// its bytes.
		return nil, nil, false, nil
	}
	return data, &FileStat{Size: info.Size(), MtimeNS: info.ModTime().UnixNano()}, true, nil
}

// carryProvisionedFiles keeps the provisioning records through an apply. The
// pipeline doesn't produce those files, so without this cleanRemovedFiles
// would delete them (the settings file right after the apply's own pre-warm
// wrote it again) and the records would be lost.
//
// A record is carried when it is flagged as provisioned, or when it names
// the instance-root .claude/settings.local.json, which states written before
// the flag recorded without it. A path the pipeline produced this run is the
// pipeline's and is left to it, and one that leads out of the instance, or
// can't be followed, is cleanRemovedFiles' to name. Records are compared by
// the place they name, since an earlier apply may have been given another
// spelling of the instance's path. The file itself is never deleted: its path
// joins result.exemptPaths. The record is carried into result.managedFiles,
// with the hash it had, only while the file is still a regular file holding
// those bytes.
//
// settings.local.json alone can get a new hash, since the apply's own plugin
// pre-warm writes every new plugin version into it. prewarmed is that file's
// new record, or nil when niwa can't account for all the file holds, or when
// the pipeline produced the file (watchPrewarm). It is non-nil only right
// after a pre-warm, in one of two cases (prewarmWatch):
//
//   - The file held its recorded bytes right before the pre-warm, and holds
//     those settings plus what the pre-warm writes for the plugins and
//     marketplaces the workspace declares.
//   - The file holds exactly what the pre-warm generates for those plugins
//     and marketplaces, and nothing else. No earlier record is needed, so an
//     instance whose record an earlier apply dropped gets one again.
//
// A setting of anyone else's that is still in the file fails both, whether it
// was written before the pre-warm or while it ran. What can pass is a write
// that leaves the same settings (other spacing or key order), and one whose
// effect is gone, because the pre-warm wrote over it or because it only took
// a leftover out and the file ends exactly as generated.
//
// Any other changed file (changed by a session, a person or a setup script
// that ran again) or one replaced by a link loses the record, and the
// removal rule keeps the instance on it. The records reach the state only
// with the apply's own save, so an apply that fails or is killed before it
// leaves the earlier records, which no longer match a file the pre-warm
// changed. The next apply that finishes can then record the file only by the
// second case.
func carryProvisionedFiles(instanceRoot string, existing *InstanceState, result *pipelineResult, prewarmed *ManagedFile) {
	if existing == nil {
		return
	}
	root, err := filepath.Abs(instanceRoot)
	if err != nil {
		return
	}
	instance, err := ResolvePath(root)
	if err != nil {
		// cleanRemovedFiles deletes nothing then either.
		return
	}
	// With an error, settings is empty and no record is taken for it; the
	// other records are carried all the same.
	settings, _ := recordedPlace(filepath.Join(root, filepath.FromSlash(ProvisionedLocalSettingsRel)))
	produced := newPlaceSet()
	for _, mf := range result.managedFiles {
		produced.add(mf.Path)
	}
	carried := map[string]bool{}
	for _, mf := range existing.ManagedFiles {
		path, err := recordedPlace(mf.Path)
		if err != nil || !pathUnder(instance, path) {
			continue
		}
		if !mf.Provisioned && path != settings {
			continue
		}
		if produced.has(path) || carried[path] {
			continue
		}
		result.exemptPaths = append(result.exemptPaths, mf.Path)
		if st, ok := provisionedFileUnchanged(path, mf.ContentHash); ok {
			// The bytes are the recorded ones, so the size and time they
			// are read at now go with them: a file written again with the
			// same bytes keeps passing the rule's first look.
			if mf.Stat != nil {
				mf.Stat = st
			}
			result.managedFiles = append(result.managedFiles, mf)
			// Set only here: a record that no longer matches the file mustn't
			// hide one that does, made under another spelling.
			carried[path] = true
			if path == settings {
				prewarmed = nil
			}
		}
	}
	if prewarmed != nil {
		result.managedFiles = append(result.managedFiles, *prewarmed)
	}
}

// provisionedFileUnchanged reports whether path is a regular file, not a
// link, whose content hashes to want. The file is opened once, without
// following a link, and the hash is of the bytes read from that open
// descriptor (readProvisionedFile), so a link swapped in for the file is
// never hashed in its place. A file over the record cap can't hold recorded
// bytes and reports false. It returns the size and time the bytes were read
// at.
func provisionedFileUnchanged(path, want string) (*FileStat, bool) {
	data, st, ok, err := readProvisionedFile(path)
	if err != nil || !ok || HashBytes(data) != want {
		return nil, false
	}
	return st, true
}
