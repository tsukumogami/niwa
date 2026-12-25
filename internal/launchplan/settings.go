package launchplan

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/tsukumogami/niwa/internal/authority"
)

// RenderSettings renders the inline settings document a launch passes
// to the launched agent's settings flag, and reports whether there is one.
//
// A launch has exactly one settings slot: a repeated settings flag is
// last-wins and silent, so a second document would quietly drop the first.
// Every contributor therefore adds its key to one map the caller builds, and
// the map is rendered here once. Each contributor
// decides for itself whether its key goes in; rendering says nothing about
// which of them did, so a caller that needs to know whether its own key was
// sent must track that from its own decision, not from this result.
//
// The encoding is encoding/json's, which sorts map keys, so two contributors
// always produce the same bytes in the same order. With remote control's key
// alone the output is the document a dispatch has always passed for it.
//
// Contributors must pass constant keys and values only -- never workspace,
// repository, or prompt input. The document outranks the instance's own
// settings files, so anything a caller could influence here would let that
// caller rewrite the worker's configuration.
//
// Four values are exceptions, and they are named here so they stay the only
// ones. The first is the launch environment contributor's "env" key, a
// EnvObject (env.go) that can marshal to nothing but a JSON object of
// string values. Its keys come from these places and no others:
//
//   - OTEL_RESOURCE_ATTRIBUTES, the lineage value composed from niwa's own
//     entries (attributes.go), each checked against an
//     alphabet that has no ',' or '=', and from attributes the developer's own
//     settings and environment already set, each checked against the
//     attribute parser's own rule;
//   - the names [session.dispatch_env] passthrough declares, which the config
//     load accepted only as plain variable names that are not reserved to
//     niwa or Claude Code, not one niwa sets here, and not shaped like a
//     credential. Their values are copied verbatim from niwa's own
//     environment, the developer's shell, and are never read from a file a
//     repository controls;
//   - NIWA_REAP_KEY, whose value must match removalpass.ReapKeyPattern;
//   - NIWA_DISPATCH_ID and NIWA_WORKSPACE, whose values must match
//     identityPattern;
//   - for a profiled dispatch, NIWA_DISPATCH_PROFILE, whose value is a
//     profile name config.ValidProfileName accepts, and the profile's own env
//     values, the constants agentplan.ProfileSettings spells for the agent
//     (ENABLE_CLAUDEAI_MCP_SERVERS=false for Claude), and the profile's
//     CLAUDE_CODE_AUTO_COMPACT_WINDOW, the decimal form of an integer config
//     load bounded to 100000 through 1000000. The window goes in this object
//     only, never in the process environment.
//
// Every key and value is a JSON string inside the one "env" object, so nothing
// in them can add a settings key outside it.
//
// The second exception is the MCP approval contributor's
// enabledMcpjsonServers and disabledMcpjsonServers keys, each an
// MCPApprovalList that can marshal to nothing but a JSON array of strings.
// Their names come from the ApprovedMCPServers niwa recorded in the state of
// the instance this dispatch just provisioned, which the pipeline computed
// from its own approval decision over [mcp.servers], split by the record's
// share; they are never read from a .mcp.json or a settings file. Each name
// must match authority.MCPServerNamePattern and each list holds at most
// MaxMCPServers, so a hand-edited state file can't push a key-like or
// instruction-like string into the document.
//
// The third exception is the hooks key, which two hooks share:
// the first-read guard's PreToolUse entry (firstReadGuardHooks in internal/cli), on a
// dispatch with --first-read, and the resumed hook's SessionStart entry with
// matcher "resume" (ResumedHook), on every Claude Code launch. The one
// non-constant value in each is niwa's own path, single-quoted: the running
// binary's for a dispatch, the workspace's link to the named niwa for a
// session a program holds. The guard's whole command runs that path, and the resumed
// hook's is the fallback arm of workspace.GuardedNiwaHookCommand, which runs
// niwa from PATH first. The brief's path and line count never enter the
// document; the dispatch records them in the instance, where the guard reads
// them. Nothing from the session goes into the resumed hook's command
// either: it reads the session's id and directory from the hook's own
// payload when it runs.
//
// The fourth is a dispatch profile's permissions key, a list type that
// can marshal to nothing but {"deny":[...]}. Its names come from the
// workspace config's [session.dispatch_profiles], which config load accepted
// only as names passing config.ValidateProfileToolName, and the list checks
// each name against that grammar again when it marshals. The check at load is
// the one that counts: this function runs after provisioning and panics on a
// marshal error, so the render-time check only guards against a contributor
// that skipped the load. The profile's other key, disableBundledSkills, is a
// constant true and needs no exception.
//
// An empty or nil map returns ("", false), and the caller then appends no
// settings flag at all. A value encoding/json can't encode panics, since only
// a contributor breaking the constants rule can cause one.
func RenderSettings(settings map[string]any) (string, bool) {
	if len(settings) == 0 {
		return "", false
	}
	doc, err := json.Marshal(settings)
	if err != nil {
		// The string, boolean, and number constants contributors pass always
		// encode, so this is a contributor's programming error. Returning no
		// document would leave that contributor's record (rcInjected, for one)
		// saying its key was sent, so it panics instead.
		panic(fmt.Sprintf("RenderSettings: encoding launch settings: %v", err))
	}
	return string(doc), true
}

// MaxMCPServers caps how many names one launch list carries. Each of the
// two lists, enabledMcpjsonServers (the approval) and disabledMcpjsonServers
// (the servers a capped share withholds), holds at most this many.
const MaxMCPServers = authority.MaxMCPServers

// FilterMCPServerNames splits names into the ones a launch list may carry and
// the ones it leaves out, both in their original order. A name is left out
// when it doesn't match authority.MCPServerNamePattern, or when MaxMCPServers
// names are already kept. The dispatch runs it over both lists: a held server
// left out of the approval only prompts, so it warns, while a withheld server
// left out of the disabled list could still be approved by the instance's own
// settings, so the capped dispatch is refused.
func FilterMCPServerNames(names []string) (kept, dropped []string) {
	for _, name := range names {
		if !authority.MCPServerNamePattern.MatchString(name) || len(kept) >= MaxMCPServers {
			dropped = append(dropped, name)
			continue
		}
		kept = append(kept, name)
	}
	return kept, dropped
}

// DroppedNameReason says why FilterMCPServerNames left a name out: the name
// pattern, or the count limit for a name that matches it.
func DroppedNameReason(name string) string {
	if authority.MCPServerNamePattern.MatchString(name) {
		return fmt.Sprintf("a launch list holds at most %d names", MaxMCPServers)
	}
	return "name must match " + authority.MCPServerNamePattern.String()
}

// MCPApprovalList is the launch settings document's enabledMcpjsonServers
// value. It marshals to a JSON array of strings and nothing else, so no name
// can add a key or change the document's shape. It checks no name: fill it
// with what FilterMCPServerNames kept.
type MCPApprovalList struct{ Names []string }

// MarshalJSON renders the names as a JSON array of strings, [] when empty.
func (l MCPApprovalList) MarshalJSON() ([]byte, error) {
	names := l.Names
	if names == nil {
		names = []string{}
	}
	return json.Marshal(names)
}

// MaxWarnedNameBytes bounds how much of a dropped name a warning prints.
const MaxWarnedNameBytes = 80

// QuoteDroppedName renders a name for a warning line: Go-quoted, so control
// characters and escape sequences reach the terminal escaped, and at most
// MaxWarnedNameBytes long, with "..." marking a cut.
func QuoteDroppedName(name string) string {
	q := strconv.Quote(name)
	if len(q) <= MaxWarnedNameBytes {
		return q
	}
	// Every raw byte quotes to at least one byte, so no prefix longer than
	// the budget can fit.
	n := len(name)
	if n > MaxWarnedNameBytes {
		n = MaxWarnedNameBytes
	}
	for ; n > 0; n-- {
		q = strconv.Quote(name[:n]) + "..."
		if len(q) <= MaxWarnedNameBytes {
			return q
		}
	}
	return `""...`
}

// CrossSessionInboundAccept is the value config.CrossSessionInboundKey takes in
// the launch settings document when the behavior is on. Off is expressed by
// leaving the key out, never by another value, so the worker keeps whatever
// the agent's own default is.
const CrossSessionInboundAccept = "accept"

// HooksKey is the launch settings document's hooks key. What it holds runs
// beside the hooks in the instance's own settings files: Claude Code documents
// that hook entries merge across user, project and local settings, and a live
// dispatch carrying this key still ran the instance's worktree guard.
const HooksKey = "hooks"
