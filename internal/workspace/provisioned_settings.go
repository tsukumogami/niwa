package workspace

import (
	"os"
	"path/filepath"
)

// ProvisionedLocalSettingsRel is the Claude Code settings file niwa's plugin
// pre-warm writes at the root of an instance it provisions with
// workspace-declared plugins: `claude plugin install --scope local` records
// the plugins' enablement there. The pipeline never writes it; the commands
// that provision an instance record it in managed_files right after
// provisioning, with the hash of the bytes the pre-warm left, so the removal
// rule counts it as niwa's own while it still holds them.
const ProvisionedLocalSettingsRel = ".claude/settings.local.json"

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
// link, whose content hashes to want.
func provisionedSettingsUnchanged(path, want string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	got, err := HashFile(path)
	return err == nil && got == want
}
