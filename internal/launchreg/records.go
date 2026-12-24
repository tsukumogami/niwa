package launchreg

import (
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// WriteAuthorityRecord writes a session's authority record, for a dispatch and for
// Register. It is a variable so a test can make the write fail and watch the rollback.
var WriteAuthorityRecord = workspace.WriteAuthorityRecord

// CreateLineageEntry writes the lineage entry, for both as well. It is a variable
// so a test can make the write fail and watch the rollback.
var CreateLineageEntry = workspace.CreateLineageEntry

// WriteLaunchRecord writes the launch record, for both as well. It is a variable
// so a test can make the write fail.
var WriteLaunchRecord = workspace.WriteLaunchRecord

// LineageEntry is the entry of a dispatch with no parent and no principal: its
// identity alone. A dispatch with either sets them on it.
func LineageEntry(dispatchID, instance, agentName string, now time.Time) lineage.Entry {
	return lineage.Entry{
		Schema:     lineage.SchemaEntryV1,
		DispatchID: dispatchID,
		Instance:   instance,
		Agent:      agentName,
		Origin:     lineage.OriginDispatch,
		WrittenAt:  now.UTC().Format(time.RFC3339),
	}
}

// WriteSessionMapping writes m as the mapping of a session started in an
// instance made for it, recording only the hash of its caller key.
func WriteSessionMapping(root string, m workspace.SessionMapping, callerKey string, now time.Time) error {
	m.Ephemeral = true
	m.Origin = workspace.MappingOriginDispatch
	m.CallerKeySHA256 = callerplace.KeyHash(callerKey)
	m.Created = now.UTC()
	return workspace.WriteSessionMapping(root, m)
}
