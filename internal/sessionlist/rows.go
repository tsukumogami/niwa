package sessionlist

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The words a niwa.session.list/v1 row's exists member takes.
const (
	SessionExistsYes     = "yes"
	SessionExistsNo      = "no"
	SessionExistsUnknown = "unknown"
)

// Row is one session record.
type Row struct {
	Session     clidoc.Session `json:"session"`
	Exists      string         `json:"exists"`
	HasInstance bool           `json:"has_instance"`
	Created     string         `json:"created,omitempty"`
	// DispatchRole is the role the session was dispatched in, one of
	// clidoc.DispatchRoles(), on every row: none when dispatch recorded no
	// role (sessionDispatchRole).
	DispatchRole string `json:"dispatch_role"`
	// SessionRole is one of clidoc.SessionRoles() on every row: pr-reviewer
	// for a review niwa watch staged, none for every other row.
	SessionRole string `json:"session_role"`
	// Throwaway reports, on every row, whether niwa dispatch started the
	// session under a name that marks it as one that exists only for a test.
	Throwaway bool `json:"throwaway"`
	// Mode and Activity are a dispatched session's, the values niwa sessions
	// <target> --json reports for it. A review row has the mode its staged
	// record holds and no activity. Every other row has neither.
	Mode     *clidoc.ModeFact `json:"mode,omitempty"`
	Activity *clidoc.Activity `json:"activity,omitempty"`
	// Wake is a dispatched session's wake record (WakeFact), left
	// out when the session has none.
	Wake *clidoc.WakeFact `json:"wake,omitempty"`
	// Review is a review row's review object; every other row has none.
	Review *clidoc.Review `json:"review,omitempty"`
}

// ListWorkspaceSessions builds one row per session record under the
// canonical root, ordered by session id. A session record is joined to a
// launch record by session id, then by dispatch id, and the launch record
// only fills identity fields the session record lacks. A launch store that
// fails its owner and mode check, and a record that fails the strict read,
// contribute nothing. The error is the session store's, when it can't be
// read, or ctx's when it ends.
func ListWorkspaceSessions(ctx context.Context, root string, now time.Time, warn *GraceWarning) ([]Row, error) {
	answers := NewModeAnswers(enginebase.HomeDir(), WorkspaceModeCommand(root))
	mappings, err := workspace.ListSessionMappingsOrNone(root)
	if err != nil {
		return nil, err
	}
	// Each review niwa watch staged is one row, built from its staged record.
	// A mapping with no origin, as the SessionStart hook writes, that stands
	// for the same session is left out, so a review never lists twice: one
	// naming a review's session id, and, for a review whose session id wasn't
	// captured, one whose instance is the review's instance. A review
	// instance holds only that review's session.
	reviews := StagedReviewRecords(root)
	if len(mappings) == 0 && len(reviews) == 0 {
		return nil, nil
	}
	reviewIDs := map[string]bool{}
	reviewInstances := map[string]bool{}
	for _, rec := range reviews {
		if enginebase.ValidSessionID(rec.SessionID) {
			reviewIDs[rec.SessionID] = true
		} else if rec.InstancePath != "" && filepath.IsAbs(rec.InstancePath) {
			// A review with no session id is matched by its instance instead.
			reviewInstances[filepath.Clean(rec.InstancePath)] = true
		}
	}
	var kept []workspace.SessionMapping
	for _, m := range mappings {
		// A watch mapping is a review's: its row comes from the staged
		// record, never from the mapping.
		if m.Origin == workspace.MappingOriginWatch {
			continue
		}
		if m.Origin == "" && (reviewIDs[m.SessionID] || (m.InstancePath != "" && reviewInstances[filepath.Clean(m.InstancePath)])) {
			continue
		}
		kept = append(kept, m)
	}
	var candidates []Candidate
	if len(kept) > 0 {
		candidates = JoinCandidates(root, kept, CheckedLaunchRecords(root))
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].SessionID < candidates[j].SessionID })

	var rows []Row
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c.Mapping == nil {
			// A launch record no session record took names no session record,
			// so it is no row.
			continue
		}
		row := Row{
			Session:      Identity(c),
			Exists:       sessionExists(*c.Mapping, now, warn),
			DispatchRole: sessionDispatchRole(*c.Mapping),
			SessionRole:  clidoc.SessionRoleNone,
			Throwaway:    sessionThrowaway(*c.Mapping),
		}
		row.Session.CurrentName = sessionCurrentName(*c.Mapping)
		row.Session.HeldForPerson = Hold(root, c.SessionID)
		if c.Mapping.Origin == workspace.MappingOriginDispatch && enginebase.ValidSessionID(c.SessionID) {
			// The same reads niwa sessions <target> makes, so the two agree.
			// Each reads only this row's files, and a failure is this row's.
			mode := ModeFact(c.WorkspaceRoot, c)
			mode.Answered = answers.For(c.SessionID)
			act := Activity(c, now)
			row.Mode, row.Activity = &mode, &act
			row.Wake = WakeFact(enginebase.HomeDir(), c.SessionID)
		}
		if c.InstancePath != "" {
			if _, err := os.Lstat(c.InstancePath); err == nil {
				row.HasInstance = true
			}
		}
		if !c.Mapping.Created.IsZero() {
			row.Created = c.Mapping.Created.UTC().Format(time.RFC3339)
		}
		rows = append(rows, row)
	}
	for _, rec := range reviews {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows = append(rows, ReviewSessionRow(root, rec, now, warn))
	}
	return rows, nil
}

// CheckedLaunchRecords returns the launch records under root that pass the
// store's owner and mode check and the strict per-record read. A store that
// is missing, fails its check or can't be listed gives none; a record that
// fails is left out. Nothing here is reported: a launch record only ever
// fills in identity a session record lacks.
func CheckedLaunchRecords(root string) []workspace.LaunchRecord {
	if err := workspace.CheckLaunchStore(root); err != nil {
		return nil
	}
	entries, err := workspace.ListLaunchRecords(root)
	if err != nil {
		return nil
	}
	var records []workspace.LaunchRecord
	for _, e := range entries {
		if e.Err != nil {
			continue
		}
		rec, err := workspace.ReadLaunchRecordChecked(root, e.Record.DispatchID)
		if err != nil {
			continue
		}
		records = append(records, rec)
	}
	return records
}

// sessionExists reads whether the session m records still exists through
// State, as reap reads it, with the agent's record store resolved the
// way cleanup resolves it. For an agent whose entry is removed with the
// session, a missing entry is only no when the store positively lists no
// entry for it: a store that is unset, missing or can't be read, or an entry
// whose state can't be read, is unknown, never no.
func sessionExists(m workspace.SessionMapping, now time.Time, warn *GraceWarning) string {
	if !enginebase.ValidSessionID(m.SessionID) {
		return SessionExistsUnknown
	}
	jobsDir, presence := sessionRecordStore(m)
	verdict, _ := State(m.Agent, m.SessionID, jobsDir, m.InstancePath, now, warn)
	switch verdict {
	case IsLive:
		return SessionExistsYes
	case IsGone:
		if presence && !JobEntryGone(jobsDir, m.SessionID) {
			return SessionExistsUnknown
		}
		return SessionExistsNo
	}
	return SessionExistsUnknown
}

// sessionRecordStore resolves the record store of the agent m records, the
// way cleanup resolves it, and whether that agent's entry is removed with the
// session. It is "" for an agent niwa doesn't know or can't launch.
func sessionRecordStore(m workspace.SessionMapping) (root string, presence bool) {
	ag, err := agent.ParseAgent(m.Agent)
	if err != nil {
		return "", false
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	if !ok {
		return "", false
	}
	return removal.RecordStoreRoot(spec.Records, enginebase.HomeDir(), os.Getenv), spec.Records.Liveness == agentplan.LivenessRecordPresence
}

// sessionCurrentName is the name the session m records has now, read by
// jobEntryName from the same job entry sessionExists reads, in the record
// store resolved the same way, and passed through Clean. It is "" whenever
// jobEntryName reads none or the name fails Clean. It is never filled from
// the dispatch-time name.
func sessionCurrentName(m workspace.SessionMapping) string {
	if !enginebase.ValidSessionID(m.SessionID) {
		return ""
	}
	jobsDir, _ := sessionRecordStore(m)
	name := jobEntryName(m.Agent, jobsDir, m.SessionID)
	if name == "" {
		return ""
	}
	cleaned, ok := clidoc.Clean(name)
	if !ok {
		return ""
	}
	return cleaned
}
