package launchplan

import (
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumedHookSuffix, ResumedHookEvent, ResumedHookMatcher and
// resumedHookTimeout describe the SessionStart hook every Claude Code
// dispatch puts in its launch settings document. A background job's resume
// re-applies the hooks of the settings document it was launched with, and
// fires SessionStart with source "resume", so the hook runs on every resume
// of the session: niwa's own (retask, watch continuation, observer wake,
// resume) and anyone else's.
//
// The suffix sends the command's standard output to /dev/null. SessionStart
// adds a hook's output to the session's context, and the hook resolves niwa
// PATH-first, so a niwa on PATH that predates the subcommand would otherwise
// print its help there. The command prints nothing anyway.
const (
	ResumedHookCommand = "instance resumed-hook"
	resumedHookSuffix  = ResumedHookCommand + " >/dev/null"
	ResumedHookEvent   = "SessionStart"
	ResumedHookMatcher = "resume"
	namedStartMatcher  = "startup|" + ResumedHookMatcher
	resumedHookTimeout = 15
)

// ResumedHook is the launch settings document's SessionStart entry
// list for the resumed hook. niwaPath is the running binary's absolute path,
// the fallback workspace.GuardedNiwaHookCommand runs when PATH has no niwa.
//
// Unlike the first-read guard, the hook is PATH-first: the settings document
// is saved with the job and re-applied on every resume for the session's
// whole life, so it must follow niwa upgrades rather than pin the binary
// that dispatched it.
func ResumedHook(niwaPath string) []any {
	return resumedHook(ResumedHookMatcher, workspace.GuardedNiwaHookCommand(niwaPath, resumedHookSuffix))
}

// NamedStartHook is ResumedHook for a session in an instance a program
// prepared: it runs the niwa the program named, by the instance's link
// (workspace.HookNiwaLink), as the instance's own hooks do. It runs at a first
// start too, where the command leaves the mark the library's ConfirmHooks looks
// for. What it records of a resume it records at a resume only.
func NamedStartHook(link string) []any {
	return resumedHook(namedStartMatcher, workspace.NamedNiwaHookCommand(link, resumedHookSuffix))
}

// namedResumedHook is NamedStartHook as launches were composed with it before
// it ran at a first start. No release wrote this form, only builds of main made
// before ConfirmHooks was added. CheckRecordedHooks alone still needs it, and
// says until when.
func namedResumedHook(link string) []any {
	return resumedHook(ResumedHookMatcher, workspace.NamedNiwaHookCommand(link, resumedHookSuffix))
}

func resumedHook(matcher, command string) []any {
	return []any{
		map[string]any{
			"matcher": matcher,
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": command,
					"timeout": resumedHookTimeout,
				},
			},
		},
	}
}
