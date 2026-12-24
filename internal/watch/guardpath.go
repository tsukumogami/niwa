package watch

import (
	"slices"
	"strings"
)

// The guard hooks name niwa by its own path, and an installed niwa's path
// holds its version, so an upgrade changes it. The staged record keeps the
// path (StagedRecord.GuardPath), and only the record ties an earlier path to
// niwa: nothing in the settings can vouch for one.

// GuardPath returns the path the guard hooks this niwa writes name it by. A
// stage and a wake record it with the settings digest.
func GuardPath() string { return guardBinPath() }

// guardHookPrefix is how every guard hook command naming bin starts.
func guardHookPrefix(bin string) string { return shellQuote(bin) + " watch guard-" }

// RenameGuardPath rewrites merged's guard hooks that name niwa by the path
// recorded so they name the running one, for VerifyReviewSettings and
// VerifyDocumentSettings, which require each command to be exactly the one
// this niwa writes. Only the path changes, so a command that differs
// anywhere else still fails them. The caller must have checked that the
// settings are still, byte for byte, the ones recorded with the path. The
// file on disk isn't touched.
func RenameGuardPath(merged map[string]any, recorded string) {
	for _, entry := range preToolUseEntries(merged) {
		m, _ := entry.(map[string]any)
		inner, _ := m["hooks"].([]any)
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			cmd, _ := hm["command"].(string)
			if rest, ok := strings.CutPrefix(cmd, guardHookPrefix(recorded)); ok {
				hm["command"] = guardHookPrefix(guardBinPath()) + rest
			}
		}
	}
}

// dropGuardHooks returns preToolUse without the guard hooks that name niwa by
// the path recorded. A wake adds this niwa's own in their place: one left
// behind would refuse every call once that niwa is removed, since a guard
// that can't run blocks. A hook naming any other path stays, as does the rest
// of an entry that also holds other hooks.
func dropGuardHooks(preToolUse []any, recorded string) []any {
	isRecorded := func(h any) bool {
		hm, _ := h.(map[string]any)
		cmd, _ := hm["command"].(string)
		return strings.HasPrefix(cmd, guardHookPrefix(recorded)) && strings.HasSuffix(cmd, failClosedWrapper)
	}
	return slices.DeleteFunc(preToolUse, func(entry any) bool {
		m, _ := entry.(map[string]any)
		inner, _ := m["hooks"].([]any)
		if !slices.ContainsFunc(inner, isRecorded) {
			return false
		}
		inner = slices.DeleteFunc(inner, isRecorded)
		m["hooks"] = inner
		return len(inner) == 0
	})
}
