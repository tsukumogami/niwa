package removalpass

import (
	"errors"
	"io/fs"
	"os"
	"sort"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The pass's over question: each stopped unit with no valid mark is asked,
// at every pass, whether its work is over (over.go). A unit the over
// command answers over gets its retire mark. The mark is what can let the
// unit go: the take reads a stopped unit that carries a valid mark as
// stopped (pass_act.go), and the rule and the gate may then remove it, in the
// same pass or a later one. A session hold and every other check still keep
// it, and a stopped unit with no valid mark stays kept on its liveness.

// stoppedUnit is a mapped ephemeral instance whose Claude session is still
// listed but isn't working: its job entry is there, its state isn't
// "working" and its tempo isn't "active".
type stoppedUnit struct {
	Name         string
	InstancePath string
	SessionID    string
	Mapping      workspace.SessionMapping
	// Sessions are every mapped session id naming the instance, for
	// NIWA_SESSION_IDS and the mark's basis.
	Sessions []string
	// LastActivity is the later of the job's state.json and the session
	// transcript's modification times; zero when neither could be read.
	LastActivity time.Time
}

// UnitOver is what the pass's over question did for one stopped unit, kept
// for the unit listing.
type UnitOver struct {
	Name         string
	InstancePath string
	// Asked is true when the over command ran (or was due and found no time
	// left); Skipped says why it wasn't asked otherwise.
	Asked   bool
	Skipped string
	// Answer is "over", "not_over" or "unknown"; Exit the command's status
	// or -1; Reason the command's own line; Note niwa's word on an unknown
	// answer or on a mark that couldn't be written.
	Answer  string
	Exit    int
	Reason  string
	Note    string
	AskedAt time.Time
	// Mark is the unit's mark state after the question; MarkReason why a
	// mark there doesn't count, and VoidedReason why one was voided.
	Mark         removal.MarkKind
	MarkReason   string
	VoidedReason string
	// Disagreement is the refusal recorded against a valid mark, if any.
	Disagreement *removal.Disagreement
	// StoppedSince is the unit's StoppedActivity reading at selection.
	StoppedSince time.Time
	// Reach says how far the pass got with the unit: asked or skipped for a
	// reason of its own, cut short by the deadline, or never started.
	Reach reach
	// NoRecord is set when the instance's lock was held or the instance is
	// gone: nothing was read, and nothing is recorded for the unit.
	NoRecord bool
	// Held is the keep record's hold that kept the unit from being asked,
	// nil when none did.
	Held *removal.KeepHold
}

// reach is how far a pass got with one unit.
type reach uint8

const (
	// ReachDone: the pass finished with the unit.
	ReachDone reach = iota
	// ReachCut: the pass started on the unit and its deadline cut it short.
	ReachCut
	// ReachNone: the pass never started on the unit.
	ReachNone
)

// OverAnswerNoCommand is the answer recorded for a stopped unit in a
// workspace with no [session.over] command.
const OverAnswerNoCommand = removal.UnitAnswerNoCommand

// SelectStoppedUnits lists the stopped units of the workspace: instances
// joined with their session mappings by the rules SelectReapTargets uses (the
// instance and its mapping both ephemeral), whose mapped agent is Claude and
// whose job entry under jobsDir is still listed (removal.SessionListed) with a
// state other than "working" and a tempo other than "active". It reads and
// writes nothing in an instance.
func SelectStoppedUnits(workspaceRoot, jobsDir string) ([]stoppedUnit, error) {
	if jobsDir == "" {
		return nil, nil
	}
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil, err
	}
	records, err := workspace.EnumerateInstanceRecordsWith(workspaceRoot, mappings)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]workspace.SessionMapping, len(mappings))
	ids := map[string][]string{}
	for _, m := range mappings {
		if m.InstancePath != "" {
			byPath[m.InstancePath] = m
			ids[m.InstancePath] = append(ids[m.InstancePath], m.SessionID)
		}
	}
	home := enginebase.HomeDir()
	var units []stoppedUnit
	for _, rec := range records {
		if !rec.Ephemeral {
			continue
		}
		m, ok := byPath[rec.Path]
		if !ok || !m.Ephemeral {
			continue
		}
		if !ObservedAgentMapping(m.Agent) {
			continue
		}
		if !removal.SessionListed(jobsDir, m.SessionID) {
			continue
		}
		js, ok := jobstate.Find(jobsDir, m.SessionID)
		if !ok || js.State == "working" || js.Tempo == "active" {
			continue
		}
		sessions := append([]string(nil), ids[rec.Path]...)
		sort.Strings(sessions)
		units = append(units, stoppedUnit{
			Name:         reapTargetName(ReapTarget{InstancePath: rec.Path, Mapping: m}),
			InstancePath: rec.Path,
			SessionID:    m.SessionID,
			Mapping:      m,
			Sessions:     sessions,
			LastActivity: StoppedActivity(jobsDir, home, rec.Path, m.SessionID),
		})
	}
	return units, nil
}

// StoppedActivity is the later of the session's job state.json and its
// transcript's modification times.
func StoppedActivity(jobsDir, home, instancePath, sessionID string) time.Time {
	var latest time.Time
	paths := []string{}
	if p := jobStateFileFor(jobsDir, sessionID); p != "" {
		paths = append(paths, p)
	}
	if home != "" {
		paths = append(paths, sessionlist.TranscriptPath(home, instancePath, sessionID, ""))
	}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	return latest
}

// askStoppedUnits asks the over question for each stopped unit, in order,
// while the pass has time. A unit past the deadline is left for the next
// pass, recorded as not asked. With no seam (no [session.over] command) each
// unit's mark is still read, and its answer is recorded as no command.
func (a *PassActor) askStoppedUnits(seam *OverSeam, units []stoppedUnit) []UnitOver {
	var out []UnitOver
	for _, u := range units {
		if a.Ctx.Err() != nil {
			out = append(out, UnitOver{Name: u.Name, InstancePath: u.InstancePath, Exit: -1, Skipped: "the pass's time ran out",
				StoppedSince: u.LastActivity, Reach: ReachNone})
			continue
		}
		out = append(out, a.askStoppedUnit(seam, u))
	}
	return out
}

// askStoppedUnit asks one stopped unit under its instance's lock, taken
// without blocking: a held lock asks nothing and removes nothing. A unit
// held by the dispatch-retain marker, by a program that has its session open or
// may have, or by its keep record, or carrying a valid mark, isn't asked. A voided mark, or one
// that doesn't count, is asked over. A nil seam asks nothing and records no
// command.
func (a *PassActor) askStoppedUnit(seam *OverSeam, u stoppedUnit) UnitOver {
	rec := UnitOver{Name: u.Name, InstancePath: u.InstancePath, Exit: -1, StoppedSince: u.LastActivity}
	release, err := instancelock.Take(u.InstancePath, a.LockHolder)
	if err != nil {
		rec.Skipped, rec.NoRecord = instancelock.Reason(err), true
		return rec
	}
	defer release()
	if _, err := os.Lstat(u.InstancePath); errors.Is(err, fs.ErrNotExist) {
		rec.Skipped, rec.NoRecord = "the instance is gone", true
		return rec
	}
	if held, why := removal.DispatchRetained(u.InstancePath); held {
		rec.Skipped = why
		return rec
	}
	if why := a.openHold(u.InstancePath, a.open); why.Reason != "" {
		rec.Skipped = why.Reason
		return rec
	}
	// Nobody is asked whether the work of a protected instance is over.
	if why := ProtectedWhy(a.Root, u.InstancePath); why.Reason != "" {
		rec.Skipped = why.Reason
		return rec
	}

	// A session active after the mark voids it: the activity the sessions'
	// facts record where there is one, and the job state and transcript
	// times. The facts don't decide whether the unit is asked: a unit a
	// session holds is asked all the same, and the rule keeps it after.
	facts, read := UnitSessionFactsFunc(a.Ctx, a.Root, u.InstancePath, a.JobsDir, a.Now, a.Out)
	if !read {
		rec.Skipped, rec.Reach = "its sessions' facts could not be read", ReachCut
		if a.Ctx.Err() != nil {
			rec.Skipped = "the pass's time ran out"
		}
		return rec
	}
	// A unit its keep record holds isn't asked: the hold keeps it whatever
	// the answer, until a session works after the record was written.
	// The listing prints the hold's own line, so the skip says only why.
	if h, _, held := removal.KeepRecordHold(u.InstancePath, JobDirFor(a.JobsDir, u.SessionID), facts); held {
		rec.Skipped, rec.Held = "its keep record holds it", &h
		return rec
	}
	void := &removal.VoidInput{
		LastActivity: LastActivity(facts, u.LastActivity),
		Branches: func() ([]removal.BasisBranch, error) {
			return a.env.ReadBranches(a.Ctx, u.InstancePath)
		},
	}
	ledger := removal.NewLedgerStore(enginebase.HomeDir(), a.Root)
	if seam != nil {
		ledger = seam.Ledger
	}
	st := removal.ReadMark(ledger, u.InstancePath, time.Now(), void)
	rec.setMark(st)
	if st.Kind == removal.MarkValid {
		rec.Skipped = "it carries a valid mark"
		return rec
	}
	if seam == nil {
		rec.Answer = OverAnswerNoCommand
		return rec
	}

	r := seam.Act(a.Ctx, u.InstancePath, u.Sessions)
	if r.AskedAt.IsZero() {
		// The pass's time ran out before the command could run: nothing was
		// asked.
		rec.Skipped, rec.Reach = r.Note, ReachCut
		return rec
	}
	rec.Asked = true
	rec.Answer = r.Answer.String()
	rec.Exit = r.Exit
	rec.Reason = r.Reason
	rec.Note = r.Note
	if r.MarkErr != "" {
		rec.Note = r.MarkErr
	}
	rec.AskedAt = r.AskedAt
	if r.Answer == OverUnknown && a.Ctx.Err() != nil {
		// The deadline cut the run short.
		rec.Reach = ReachCut
	}
	if r.MarkWritten || r.RemovedMark {
		rec.setMark(removal.ReadMark(seam.Ledger, u.InstancePath, time.Now(), nil))
	}
	return rec
}

// setMark records a mark reading.
func (r *UnitOver) setMark(st removal.MarkState) {
	r.Mark, r.MarkReason, r.VoidedReason = st.Kind, "", ""
	switch st.Kind {
	case removal.MarkVoided:
		r.VoidedReason = st.Reason
	case removal.MarkNone:
		r.MarkReason = st.Reason
	}
	r.Disagreement = st.Disagreement()
}
