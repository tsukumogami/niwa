package authcheck

import (
	"regexp"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The record reads the check makes. They are variables so a test can stall a
// read or count them; nothing else assigns them.
var (
	ReadRecord       = workspace.ReadAuthorityRecord
	ReadCopy         = workspace.ReadAuthorityCopy
	ReadLaunchRecord = workspace.ReadLaunchRecordChecked
)

// MatchRecordByCwd does a single pass over a store and returns the record whose
// recorded working directory is targetDir, already normalized by the caller.
//
// It reports ambiguous when more than one record claims targetDir. That is not
// a case to resolve: the caller hands over a freshly created, unique directory,
// so two sessions claiming it means something happened that niwa's model does
// not cover, and picking one would be a guess presented as a fact.
//
// A record that matches the directory but whose id has not been written yet is
// counted toward ambiguity and not returned as a match, so a caller polling for
// a launch keeps polling rather than concluding the session does not exist.
func MatchRecordByCwd(root string, r agentplan.SessionRecords, targetDir string) (rec removal.SessionRecord, ambiguous bool, err error) {
	records, err := removal.ScanSessionRecords(root, r)
	if err != nil {
		return removal.SessionRecord{}, false, err
	}

	var found removal.SessionRecord
	matches := 0
	for _, candidate := range records {
		if removalpass.NormalizePath(candidate.Cwd) != targetDir {
			continue
		}
		matches++
		if matches > 1 {
			return removal.SessionRecord{}, true, nil
		}
		if workspace.ValidSessionID(candidate.ID) {
			found = candidate
		}
	}
	return found, false, nil
}

// SessionNamePattern is the one definition of the forwarded session
// name's shape: a 1-40 character slug (maxDispatchSlugRunes; sanitizeInstanceSlug
// guarantees [a-z0-9_] with no leading or trailing underscore), a "-", and the
// 8-hex token, which is the same token the instance name ends in. The first and
// last slug characters are matched on their own, so the middle's {0,38} is
// maxDispatchSlugRunes minus 2. niwa list shows a name recorded on a session
// mapping only when it matches, because those files are writable by any
// same-user process.
const SessionNamePattern = "^[a-z0-9](?:[a-z0-9_]{0,38}[a-z0-9])?-[0-9a-f]{8}$"

// SessionNameRe is SessionNamePattern compiled.
var SessionNameRe = regexp.MustCompile(SessionNamePattern)

// ReadLineage reads one dispatch's lineage entry. An entry that is missing,
// unreadable or in a later version is no evidence.
func ReadLineage(root, dispatchID string) (lineage.Entry, bool) {
	stored, found, err := workspace.ReadLineageEntry(root, dispatchID)
	if err != nil || !found || stored.Parsed.LaterVersion {
		return lineage.Entry{}, false
	}
	return stored.Parsed.Entry, true
}

// ScanLineageFor returns the dispatch id of the first entry in the store that
// match accepts, in the store's file-name order.
func ScanLineageFor(root string, match func(lineage.Entry) bool) (string, bool) {
	results, err := workspace.ListLineageEntries(root)
	if err != nil {
		return "", false
	}
	for _, r := range results {
		if r.Err != nil || r.Entry.Parsed.LaterVersion {
			continue
		}
		if match(r.Entry.Parsed.Entry) {
			return r.DispatchID, true
		}
	}
	return "", false
}
