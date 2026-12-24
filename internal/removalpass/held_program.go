package removalpass

import (
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// prepareCutShort reports whether the instance is what is left of a prepare
// that was killed before its create recorded the files it made: its marker
// says a program had it prepared, its lifecycle says the create never ended,
// the wait an unregistered instance gets is over, and no session or program
// was ever given it. Anything niwa can't read counts as no. The caller holds
// the instance's lock.
func prepareCutShort(root, instance string, now time.Time) bool {
	at, _, ok := removal.ReadPrepared(instance)
	if !ok || now.Sub(at) < DispatchBackstopTTL {
		return false
	}
	state, err := workspace.LoadState(instance)
	if err != nil {
		return false
	}
	switch state.Lifecycle {
	case workspace.LifecycleProvisioning, workspace.LifecycleRemoving:
	default:
		return false
	}
	if BackstopMapped(root, instance) {
		return false
	}
	holders, unread, err := launchreg.ListHolders(root)
	if err != nil || len(unread) > 0 {
		return false
	}
	for _, h := range holders {
		if h.Instance == instance {
			return false
		}
	}
	return true
}

// cutShortNames is the names niwa generates in an instance for cfg, for one a
// killed prepare left: those of a directory with no record, and the tool
// servers' file where cfg declares any. That file isn't on the common list,
// which also judges a workspace root, where a person may have written one.
func cutShortNames(cfg *config.WorkspaceConfig) []string {
	names := ProvisionedNamesFromConfig(cfg)
	if len(cfg.MCP.Servers) > 0 {
		names = append(names, ".mcp.json")
	}
	return names
}

// heldByProgram reports whether a launch record is of a session a program
// registered and holds: such a session may not have started yet, so its
// missing conversation says nothing. A holder record niwa can't read counts
// as one.
func heldByProgram(root string, rec workspace.LaunchRecord) bool {
	h, err := launchreg.ReadHolder(root, rec.SessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	held, _ := removal.DispatchRetained(filepath.Join(root, rec.InstanceName))
	return held && h.Finished() && h.DispatchID == rec.DispatchID
}
