package watch

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// ProvisionedLocalSettingsRel is the Claude Code settings file niwa's plugin
// pre-warm writes at the root of every instance it provisions with
// workspace-declared plugins (workspace.ProvisionedLocalSettingsRel). Nothing
// else in a freshly provisioned instance writes it before a session starts.
const ProvisionedLocalSettingsRel = workspace.ProvisionedLocalSettingsRel

// maxProvisionedSettingsBytes bounds the read of the pre-warmed settings
// file. A larger file is not recorded, so the removal rule keeps the
// instance on it, as it did before the file was recorded at all.
const maxProvisionedSettingsBytes = 1 << 20

// RecordProvisionedSettings records the instance-root
// .claude/settings.local.json as one of the instance's managed files, with
// the hash of the bytes it holds now, in the record and hash format
// recordReviewSettings uses. The removal rule then counts the file as niwa's
// own for as long as it holds those bytes, so a discarded, rolled-back or
// reaped instance that holds nothing else is removed. A byte changed after
// this call (an edit by the session, or by a person) makes the hash differ,
// and the rule keeps the instance on the file as before. A later niwa apply
// carries the record while the bytes still match and never deletes the file
// (workspace's carryProvisionedSettings).
//
// It is called right after an instance is provisioned (by watch, dispatch
// and the session-start hook), before the command writes anything of its
// own there and before any session works in it, when the
// only writer the file can have had is niwa's provisioning and its plugin
// pre-warm. That moment is what makes the bytes niwa's, so it must not be
// called later. The comparison is by content, not by name: a file of this
// name written after the call is never recorded, and one niwa recorded and
// something else then changed stops matching.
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
	if err := recordReviewSettings(instancePath, path, nil, false, data); err != nil {
		return fmt.Errorf("recording %s: %w", ProvisionedLocalSettingsRel, err)
	}
	return nil
}

// readProvisionedSettings reads the file at path without following a link
// there. ok is false, with no error, when the file is absent, is not a
// regular file, or is over maxProvisionedSettingsBytes.
func readProvisionedSettings(path string) (data []byte, ok bool, err error) {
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
