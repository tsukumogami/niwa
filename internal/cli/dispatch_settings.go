package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
)

// renderLaunchSettings renders the inline settings document a dispatch passes
// to the launched agent's settings flag, and reports whether there is one.
//
// A launch has exactly one settings slot: a repeated settings flag is
// last-wins and silent, so a second document would quietly drop the first.
// Every contributor therefore adds its key to one map that step (9c) of
// runDispatch builds, and the map is rendered here once. Each contributor
// decides for itself whether its key goes in; rendering says nothing about
// which of them did, so a caller that needs to know whether its own key was
// sent must track that from its own decision, not from this result.
//
// The encoding is encoding/json's, which sorts map keys, so two contributors
// always produce the same bytes in the same order. With remote control's key
// alone the output is byte-identical to remoteControlSettingsJSON.
//
// Contributors must pass constant keys and values only -- never workspace,
// repository, or prompt input. The document outranks the instance's own
// settings files, so anything a caller could influence here would let that
// caller rewrite the worker's configuration.
//
// Four values are exceptions, and they are named here so they stay the only
// ones. The first is the launch environment contributor's "env" key, a
// launchEnv (dispatch_env.go) that can marshal to nothing but a JSON object of
// string values. Its keys come from these places and no others:
//
//   - OTEL_RESOURCE_ATTRIBUTES, the lineage value composed in
//     dispatch_lineage.go from niwa's own entries, each checked against an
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
//     dispatchIdentityPattern;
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
// mcpApprovalList that can marshal to nothing but a JSON array of strings.
// Their names come from the ApprovedMCPServers niwa recorded in the state of
// the instance this dispatch just provisioned, which the pipeline computed
// from its own approval decision over [mcp.servers], split by the record's
// share; they are never read from a .mcp.json or a settings file. Each name
// must match authority.MCPServerNamePattern and each list holds at most
// maxLaunchMCPServers, so a hand-edited state file can't push a key-like or
// instruction-like string into the document.
//
// The third exception is the hooks key (launchHooks), which two hooks share:
// the first-read guard's PreToolUse entry (firstReadGuardHooks), on a
// dispatch with --first-read, and the resumed hook's SessionStart entry with
// matcher "resume" (resumedHookHooks), on every Claude Code launch. The one
// non-constant value in each is niwa's own os.Executable() path,
// single-quoted: the guard's whole command runs that path, and the resumed
// hook's is the fallback arm of workspace.GuardedNiwaHookCommand, which runs
// niwa from PATH first. The brief's path and line count never enter the
// document; the dispatch records them in the instance, where the guard reads
// them. Nothing from the session goes into the resumed hook's command
// either: it reads the session's id and directory from the hook's own
// payload when it runs.
//
// The fourth is a dispatch profile's permissions key, a profileDenyList that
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
func renderLaunchSettings(settings map[string]any) (string, bool) {
	if len(settings) == 0 {
		return "", false
	}
	doc, err := json.Marshal(settings)
	if err != nil {
		// The string, boolean, and number constants contributors pass always
		// encode, so this is a contributor's programming error. Returning no
		// document would leave that contributor's record (rcInjected, for one)
		// saying its key was sent, so it panics instead.
		panic(fmt.Sprintf("renderLaunchSettings: encoding launch settings: %v", err))
	}
	return string(doc), true
}

// maxLaunchMCPServers caps how many names one launch list carries. Each of the
// two lists, enabledMcpjsonServers (the approval) and disabledMcpjsonServers
// (the servers a capped share withholds), holds at most this many.
const maxLaunchMCPServers = authority.MaxMCPServers

// filterMCPServerNames splits names into the ones a launch list may carry and
// the ones it leaves out, both in their original order. A name is left out
// when it doesn't match authority.MCPServerNamePattern, or when maxLaunchMCPServers
// names are already kept. The dispatch runs it over both lists: a held server
// left out of the approval only prompts, so it warns, while a withheld server
// left out of the disabled list could still be approved by the instance's own
// settings, so the capped dispatch is refused.
func filterMCPServerNames(names []string) (kept, dropped []string) {
	for _, name := range names {
		if !authority.MCPServerNamePattern.MatchString(name) || len(kept) >= maxLaunchMCPServers {
			dropped = append(dropped, name)
			continue
		}
		kept = append(kept, name)
	}
	return kept, dropped
}

// shareCapsMCPServers reports whether the record's share caps the tool
// servers its launch approves. Two shares don't: one written before the
// share recorded servers, and a dispatch with no dispatcher that named no
// --mcp-server, whose share is the root share's every declared server. Every
// other share (a flag's, a dispatcher's) caps them, and its launch must
// disable every server the instance approves that the share doesn't hold.
func shareCapsMCPServers(rec authority.Record) bool {
	return !rec.HoldsAllMCPServers() && rec.MCPServersSource != authority.LayerRootShare
}

// cappedUnreadableStateError refuses a dispatch whose share caps its tool
// servers when the instance state, the one list of the servers the instance
// approves, can't be read. It names the state file and the cap, so it reads
// apart from the cap's refusal of a server outside the dispatcher's share.
func cappedUnreadableStateError(statePath string, stateErr error, rec authority.Record) error {
	return fmt.Errorf("niwa: error: could not read %s (%v); this dispatch's share caps its tool servers (%s from %s), and without the servers the instance approves the launch can't disable the ones the share withholds, so the capped dispatch is refused",
		statePath, stateErr, authority.MCPServersText(rec), rec.MCPServersSource)
}

// droppedNameReason says why filterMCPServerNames left a name out: the name
// pattern, or the count limit for a name that matches it.
func droppedNameReason(name string) string {
	if authority.MCPServerNamePattern.MatchString(name) {
		return fmt.Sprintf("a launch list holds at most %d names", maxLaunchMCPServers)
	}
	return "name must match " + authority.MCPServerNamePattern.String()
}

// undisableableWithheldError refuses a capped dispatch when the instance
// approves servers the share withholds that the launch's disabled list can't
// carry, since filterMCPServerNames leaves them out. Left out of that list,
// the instance's own settings could still approve them. It names every such
// server with its reason, and the cap.
func undisableableWithheldError(dropped []string, rec authority.Record) error {
	parts := make([]string, len(dropped))
	for i, name := range dropped {
		parts[i] = quoteDroppedName(name) + " (" + droppedNameReason(name) + ")"
	}
	return fmt.Errorf("niwa: error: this dispatch's share caps its tool servers (%s from %s), but the launch can't disable the withheld servers %s, so the instance's own settings could approve them; the capped dispatch is refused",
		authority.MCPServersText(rec), rec.MCPServersSource, strings.Join(parts, ", "))
}

// noSettingsWithheldError refuses a capped dispatch of an agent whose launch
// takes no settings document, when its share withholds servers the instance
// approves: nothing in that launch can disable them. It names every withheld
// server, and the cap.
func noSettingsWithheldError(ag agent.Agent, withheld []string, rec authority.Record) error {
	quoted := make([]string, len(withheld))
	for i, name := range withheld {
		quoted[i] = quoteDroppedName(name)
	}
	return fmt.Errorf("niwa: error: this dispatch's share caps its tool servers (%s from %s), but the %s launch has no settings document to disable the withheld servers %s, so the worker could start them; the capped dispatch is refused",
		authority.MCPServersText(rec), rec.MCPServersSource, ag, strings.Join(quoted, ", "))
}

// shareMCPApproval splits the instance's approved servers by the record's
// share: held are the ones the session holds, in their recorded order, and
// withheld the rest. A share that caps nothing (shareCapsMCPServers) leaves
// the approval as the instance records it, so an operator's dispatch
// approves what it approved before the cap, an overlay's server included.
func shareMCPApproval(approved []string, rec authority.Record) (held, withheld []string) {
	if !shareCapsMCPServers(rec) {
		return approved, nil
	}
	in := map[string]bool{}
	for _, n := range rec.MCPServers {
		in[n] = true
	}
	for _, n := range approved {
		if in[n] {
			held = append(held, n)
		} else {
			withheld = append(withheld, n)
		}
	}
	return held, withheld
}

// mcpApprovalList is the launch settings document's enabledMcpjsonServers
// value. Its one field is unexported and it marshals to a JSON array of
// strings and nothing else, so no name can add a key or change the
// document's shape.
type mcpApprovalList struct{ names []string }

// MarshalJSON renders the names as a JSON array of strings, [] when empty.
func (l mcpApprovalList) MarshalJSON() ([]byte, error) {
	names := l.names
	if names == nil {
		names = []string{}
	}
	return json.Marshal(names)
}

// profileDenyList is the launch settings document's permissions value for a
// profiled launch. Its one field is unexported, and it marshals to exactly
// {"deny":[...]} over names that pass config.ValidateProfileToolName, so no
// name can add a key, an allow rule, or change the document's shape.
type profileDenyList struct{ names []string }

// MarshalJSON renders {"deny":[...]}, [] when empty, and refuses a name
// outside the tool-name grammar.
func (l profileDenyList) MarshalJSON() ([]byte, error) {
	names := l.names
	if names == nil {
		names = []string{}
	}
	for _, n := range names {
		if err := config.ValidateProfileToolName(n); err != nil {
			return nil, err
		}
	}
	return json.Marshal(struct {
		Deny []string `json:"deny"`
	}{Deny: names})
}

// maxWarnedNameBytes bounds how much of a dropped name a warning prints.
const maxWarnedNameBytes = 80

// quoteDroppedName renders a name for a warning line: Go-quoted, so control
// characters and escape sequences reach the terminal escaped, and at most
// maxWarnedNameBytes long, with "..." marking a cut.
func quoteDroppedName(name string) string {
	q := strconv.Quote(name)
	if len(q) <= maxWarnedNameBytes {
		return q
	}
	// Every raw byte quotes to at least one byte, so no prefix longer than
	// the budget can fit.
	n := len(name)
	if n > maxWarnedNameBytes {
		n = maxWarnedNameBytes
	}
	for ; n > 0; n-- {
		q = strconv.Quote(name[:n]) + "..."
		if len(q) <= maxWarnedNameBytes {
			return q
		}
	}
	return `""...`
}
