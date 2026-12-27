package launchplan

import (
	"github.com/tsukumogami/niwa/internal/workspace"
)

const ResumedHookCommand = "instance resumed-hook"

const ResumedHookSuffix = ResumedHookCommand + " >/dev/null"

const ResumedHookEvent = "SessionStart"

const ResumedHookMatcher = "resume"

const ResumedHookTimeout = 15

// ResumedHook is the launch settings document's SessionStart entry
// list for the resumed hook. niwaPath is the running binary's absolute path,
// the fallback workspace.GuardedNiwaHookCommand runs when PATH has no niwa.
//
// Unlike the first-read guard, the hook is PATH-first: the settings document
// is saved with the job and re-applied on every resume for the session's
// whole life, so it must follow niwa upgrades rather than pin the binary
// that dispatched it.
func ResumedHook(niwaPath string) []any {
	return []any{
		map[string]any{
			"matcher": ResumedHookMatcher,
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": workspace.GuardedNiwaHookCommand(niwaPath, ResumedHookSuffix),
					"timeout": ResumedHookTimeout,
				},
			},
		},
	}
}
