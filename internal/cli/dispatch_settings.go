package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
)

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

// undisableableWithheldError refuses a capped dispatch when the instance
// approves servers the share withholds that the launch's disabled list can't
// carry, since launchplan.FilterMCPServerNames leaves them out. Left out of that list,
// the instance's own settings could still approve them. It names every such
// server with its reason, and the cap.
func undisableableWithheldError(dropped []string, rec authority.Record) error {
	parts := make([]string, len(dropped))
	for i, name := range dropped {
		parts[i] = launchplan.QuoteDroppedName(name) + " (" + launchplan.DroppedNameReason(name) + ")"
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
		quoted[i] = launchplan.QuoteDroppedName(name)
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
