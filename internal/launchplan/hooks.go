package launchplan

import (
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The SessionStart hook every Claude Code dispatch puts in its launch settings
// document. A background job's resume re-applies the hooks of the settings
// document it was launched with, and fires SessionStart with source "resume",
// so the hook runs on every resume of the session: niwa's own (retask, watch
// continuation, observer wake, resume) and anyone else's. The launch of a
// session a program holds carries it too, for every start (HeldHook).
//
// The suffix sends the command's standard output to /dev/null. SessionStart
// adds a hook's output to the session's context, and the hook resolves niwa
// PATH-first, so a niwa on PATH that predates the subcommand would otherwise
// print its help there. The command prints nothing anyway.
const ResumedHookCommand = "instance resumed-hook"

const ResumedHookSuffix = ResumedHookCommand + " >/dev/null"

const ResumedHookEvent = "SessionStart"

const ResumedHookMatcher = "resume"

const ResumedHookTimeout = 15

// ResumedHook is the launch settings document's SessionStart entry
// list for the resumed hook. niwaPath is an absolute path, the running
// binary's for a dispatch and the workspace's link to the named niwa for a
// session a program holds: the fallback workspace.GuardedNiwaHookCommand runs when PATH has no niwa.
//
// Unlike the first-read guard, the hook is PATH-first: the settings document
// is saved with the job and re-applied on every resume for the session's
// whole life, so it must follow niwa upgrades rather than pin the binary
// that dispatched it.
func ResumedHook(niwaPath string) []any {
	return startHook(ResumedHookMatcher, niwaPath)
}

// HeldHook is ResumedHook for a session a program holds: it runs on every
// start, so that each one leaves the mark the library's ConfirmHooks looks for,
// and falls back to link, the instance's own link to its niwa. The command
// still records a resume only when the start is one.
func HeldHook(link string) []any {
	return startHook(workspace.EveryStartMatcher, link)
}

func startHook(matcher, niwaPath string) []any {
	return []any{
		map[string]any{
			"matcher": matcher,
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
