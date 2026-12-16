package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ProvisionedLocalSettingsRel is the Claude Code settings file niwa's plugin
// pre-warm writes at the root of an instance it provisions with
// workspace-declared plugins: `claude plugin install --scope local` records
// the plugins' enablement there. The pipeline never writes it; the commands
// that provision an instance record it in managed_files right after
// provisioning (RecordProvisionedSettings), with the hash of the bytes the
// pre-warm left, so the removal rule counts it as niwa's own while it still
// holds them.
const ProvisionedLocalSettingsRel = ".claude/settings.local.json"

// maxProvisionedSettingsBytes bounds the read of the pre-warmed settings
// file. A larger file is not recorded, so the removal rule keeps the
// instance on it, as it did before the file was recorded at all.
const maxProvisionedSettingsBytes = 1 << 20

// RecordProvisionedSettings records the instance-root
// .claude/settings.local.json as one of the instance's managed files, with
// the hash of the bytes it holds now (RecordManagedFile). The removal rule
// then counts the file as niwa's own for as long as it holds those bytes, so
// a discarded, rolled-back or reaped instance that holds nothing else is
// removed. A byte changed after this call (an edit by the session, or by a
// person) makes the hash differ, and the rule keeps the instance on the file
// as before. A later niwa apply carries the record while the bytes still
// match and never deletes the file (carryProvisionedSettings).
//
// It is called right after an instance is provisioned (by watch, dispatch
// and the session-start hook), before the command writes anything of its
// own there and before any session works in it, when the only writer the
// file can have had is niwa's provisioning and its plugin pre-warm. That
// moment is what makes the bytes niwa's, so it must not be called later. The
// comparison is by content, not by name: a file of this name written after
// the call is never recorded, and one niwa recorded and something else then
// changed stops matching.
//
// No file records nothing. A file that is a link or not a regular file, or
// one over the size cap, is not recorded and returns no error: the rule keeps
// the instance on it, which loses nothing. An instance with no state records
// nothing.
func RecordProvisionedSettings(instancePath string) error {
	path := filepath.Join(instancePath, filepath.FromSlash(ProvisionedLocalSettingsRel))
	data, ok, err := readProvisionedSettings(path)
	if err != nil {
		return fmt.Errorf("recording %s: %w", ProvisionedLocalSettingsRel, err)
	}
	if !ok {
		return nil
	}
	// The file is new to the instance as niwa provisioned it, so it is
	// recorded as niwa's whatever entry an earlier state held for the path.
	if err := RecordManagedFile(instancePath, path, nil, false, data); err != nil {
		return fmt.Errorf("recording %s: %w", ProvisionedLocalSettingsRel, err)
	}
	return nil
}

// readProvisionedSettings reads the file at path without following a link
// there. It opens the path once, refusing a link at the last component, and
// checks and reads that one descriptor, so what it returns is the content of
// the regular file the open found, never of a link's target swapped in after
// a check by name. ok is false, with no error, when the file is absent, is a
// link, is not a regular file, or is over maxProvisionedSettingsBytes.
func readProvisionedSettings(path string) (data []byte, ok bool, err error) {
	// O_NONBLOCK keeps the open from waiting on a FIFO put at the path; the
	// regular-file check below then refuses it.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxProvisionedSettingsBytes {
		return nil, false, nil
	}
	data, err = io.ReadAll(io.LimitReader(f, maxProvisionedSettingsBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxProvisionedSettingsBytes {
		return nil, false, nil
	}
	return data, true, nil
}

// carryProvisionedSettings keeps the provisioning record of the instance-root
// .claude/settings.local.json through an apply. The pipeline doesn't produce
// that file, so without this cleanRemovedFiles would delete it, right after
// the apply's own pre-warm wrote it again, and the record would be lost.
//
// The file itself is never deleted: its path joins result.exemptPaths. The
// record is carried into result.managedFiles, with the hash provisioning
// recorded, only while the file is still a regular file holding those bytes.
// A file changed since (by a session, a person, or a pre-warm that enabled a
// new plugin) or replaced by a link loses the record, and the removal rule
// keeps the instance on it, as it did before the file was recorded at all.
// The apply never records the file anew: only the moment right after
// provisioning makes its bytes niwa's.
func carryProvisionedSettings(instanceRoot string, existing *InstanceState, result *pipelineResult) {
	if existing == nil {
		return
	}
	root, err := filepath.Abs(instanceRoot)
	if err != nil {
		return
	}
	path := filepath.Join(root, filepath.FromSlash(ProvisionedLocalSettingsRel))
	for _, mf := range result.managedFiles {
		if filepath.Clean(mf.Path) == path {
			return
		}
	}
	for _, mf := range existing.ManagedFiles {
		if filepath.Clean(mf.Path) != path {
			continue
		}
		result.exemptPaths = append(result.exemptPaths, mf.Path)
		if provisionedSettingsUnchanged(path, mf.ContentHash) {
			result.managedFiles = append(result.managedFiles, mf)
		}
		return
	}
}

// provisionedSettingsUnchanged reports whether path is a regular file, not a
// link, whose content hashes to want. The file is opened once, without
// following a link, and the hash is of the bytes read from that open
// descriptor (readProvisionedSettings), so a link swapped in for the file
// is never hashed in its place. A file over the record cap can't hold
// recorded bytes and reports false.
func provisionedSettingsUnchanged(path, want string) bool {
	data, ok, err := readProvisionedSettings(path)
	return err == nil && ok && HashBytes(data) == want
}
