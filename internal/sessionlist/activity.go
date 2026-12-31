package sessionlist

import (
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Activity is when a person was last active in the session (typed a prompt or
// answered a permission prompt), read from the labels of its Claude Code
// transcript at the path stop and retask use. Only Claude sessions have labels
// to read: Codex, or an agent niwa doesn't know, reads unknown with
// agent-unsupported. A transcript that isn't there, or that the scan refuses
// (a symlink, a FIFO, a directory) or can't read, reads unknown with
// no-transcript, never none: none says niwa read the whole transcript and
// found no person's turn.
//
// The session-state ledger says when niwa (or an outside observer) put a
// prompt of its own into the transcript, and the turns it claims aren't a
// person's. A session with no state file has no ledger. A state file that's
// there but can't be read hides which turns were niwa's, so any turn that
// would have read as a person's reads unknown with ambiguous-claim instead,
// unless a person's permission answer is the latest activity.
//
// A transcript longer than the read whose tail holds no person's turn or
// answer reads the activity checkpoint a writing command saved, when the tail
// reaches back to it (activity.ApplyCheckpoint), and unknown with beyond-read
// otherwise.
//
// Beside the person's activity it reports the latest unattributed turn, one
// an outside-resume entry claimed (activity.Unattributed), as
// last_unattributed_at, or the reason it can't tell as unattributed_reason:
// the same reason as the person's when there is no transcript to read.
//
// It is LastPersonTurn in the facts document's form.
func Activity(c Candidate, now time.Time) clidoc.Activity {
	return ActivityDoc(LastPersonTurn(c, now))
}

// LastPersonTurn is ScanPersonTurn without the scan, for callers that need
// only the times. Activity and the removal keep's activity window read
// it.
func LastPersonTurn(c Candidate, now time.Time) (person, unattributed activity.Activity) {
	person, unattributed, _ = ScanPersonTurn(c, now)
	return person, unattributed
}

// ScanPersonTurn is the one read of when a person last typed in session c,
// or answered a permission prompt there, at now, with the latest
// unattributed turn the same read found beside it and the scan it judged,
// which is empty when there was no transcript to read. The callers of
// LastPersonTurn, the wake pass's quiet period and wake limit, and the
// observer's facts all go through it, so none of them can disagree with
// another on what counts as a person typing. The wake pass and the observer
// also take a beyond-read answer as none when activity.QuietBeyondRead settles
// it. A turn the session-state ledger claims, a wake or a retask among them, is
// never a person's.
//
// An agent other than Claude reads unknown with agent-unsupported; a
// transcript that isn't there or can't be read, unknown with no-transcript;
// both for the unattributed turn too.
func ScanPersonTurn(c Candidate, now time.Time) (person, unattributed activity.Activity, res activity.Result) {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		u := activity.Activity{State: activity.StateUnknown, Reason: clidoc.ActivityReasonAgentUnsupported}
		return u, u, activity.Result{}
	}
	res, ok := ScanSessionTranscript(c)
	if !ok {
		u := activity.Activity{State: activity.StateUnknown, Reason: clidoc.ActivityReasonNoTranscript}
		return u, u, activity.Result{}
	}
	st, err := workspace.ReadSessionState(c.WorkspaceRoot, c.SessionID)
	known := err == nil || errors.Is(err, fs.ErrNotExist)
	person, unattributed = ResolveActivity(res, now, st, known)
	return person, unattributed, res
}

// ActivityDoc is the facts document's form of a person's activity a and the
// latest unattributed turn u.
func ActivityDoc(a, u activity.Activity) clidoc.Activity {
	var doc clidoc.Activity
	switch a.State {
	case activity.StateAt:
		doc = clidoc.Activity{State: clidoc.ActivityAt, At: a.At.UTC().Format(time.RFC3339)}
	case activity.StateNone:
		doc = clidoc.Activity{State: clidoc.ActivityNone}
	default:
		doc = clidoc.Activity{State: clidoc.ActivityUnknown, Reason: a.Reason}
	}
	switch u.State {
	case activity.StateAt:
		doc.LastUnattributedAt = u.At.UTC().Format(time.RFC3339)
	case activity.StateNone:
	default:
		doc.UnattributedReason = u.Reason
	}
	return doc
}

// ScanSessionTranscript scans c's Claude Code transcript, at the path stop and
// retask use. ok is false when c has no instance or the transcript isn't
// there or can't be read.
func ScanSessionTranscript(c Candidate) (activity.Result, bool) {
	if c.InstancePath == "" {
		return activity.Result{}, false
	}
	path := TranscriptPath(enginebase.HomeDir(), c.InstancePath, c.SessionID, "")
	scan := c.ScanTranscript
	if scan == nil {
		scan = func(path string) (activity.Result, error) { return activity.Scan(path, activity.MaxRead) }
	}
	res, err := scan(path)
	if err != nil {
		return activity.Result{}, false
	}
	return res, true
}

// ResolveActivity is the activity a scan shows at now, given the session's
// state st (its ledger and checkpoint): the person's, and the latest
// unattributed turn's. known is false when the state file is there and fails
// its strict read: st is then empty, no turn can be told from niwa's, and
// only a person's permission answer that no human-labelled turn follows
// stands; a human-labelled turn could then be unattributed too, so the
// unattributed fact is unknown with ambiguous-claim whenever one is in reach.
//
// A complete ledger, one holding fewer of niwa's own entries than it keeps, that holds no
// outside-resume entry says no turn of the session is unattributed, however
// far back the read reached: every unattributed turn is claimed through such
// an entry.
//
// The person's activity also says how late a person may have been active in an
// entry it doesn't count (Activity.MaybeAt), a slash command or a compaction
// among them, whether a turn or a checkpoint gave the activity, and, for an
// ambiguous claim, when the turn in doubt was (Activity.DoubtAt). The
// unattributed activity says that too, but not when known is false: without the
// ledger no turn shows as unattributed, any may be, and no time ends that.
func ResolveActivity(res activity.Result, now time.Time, st workspace.SessionState, known bool) (person, unattributed activity.Activity) {
	return resolveActivity(res, now, st, known, ActivityLedger(st))
}

// resolveActivity is ResolveActivity with ledger standing in for st's own.
func resolveActivity(res activity.Result, now time.Time, st workspace.SessionState, known bool, ledger []activity.Entry) (person, unattributed activity.Activity) {
	person, unattributed = countedActivity(res, now, st, known, ledger)
	person.MaybeAt = activity.MaybeNewer(res, person, now, ledger...)
	person.DoubtAt = activity.LatestDoubt(res, person, now, ledger...)
	unattributed.DoubtAt = activity.LatestUnattributedDoubt(res, unattributed, now, ledger...)
	return person, unattributed
}

// ActivityApartFromRetasks is ResolveActivity without the turns an identified
// agent session's niwa retask sent, as turns, the session's records of them
// (workspace.ReadRetaskTurns), account for: what a person may have done apart
// from them. ok is false when they account for no turn, and when one dated
// after since is left that may be a person's though it reads as niwa's own
// (activity.ClaimedAlone): res can reach further back than the ledger tells the
// two apart.
//
// A record counts only with the ledger entry the same retask wrote, one of its
// kind that names no other writer, and only when its caller was an identified
// agent session. A person's retask is a person's turn, and one whose
// caller couldn't be placed may be. activity.SettleSent says which turn a
// record accounts for.
//
// The checkpoint's unattributed time is dropped when it is one of those turns.
// An older one it stood in front of isn't known then, so the answer is good
// only as far back as res reaches (activity.ReachesBack).
func ActivityApartFromRetasks(res activity.Result, now, since time.Time, st workspace.SessionState, turns []workspace.RetaskTurn) (person, unattributed activity.Activity, ok bool) {
	var sent []activity.Sent
	for _, turn := range turns {
		if !turn.By.Identified() {
			continue
		}
		if slices.ContainsFunc(st.Ledger, func(e workspace.LedgerEntry) bool {
			return e.Kind == workspace.LedgerKindRetask && e.By == nil && e.At.Equal(turn.At)
		}) {
			sent = append(sent, activity.Sent{At: turn.At, Text: turn.TextSHA256})
		}
	}
	res, ledger, settled := activity.SettleSent(res, now, ActivityLedger(st), sent)
	if len(settled) == 0 || activity.ClaimedAlone(res, now, since, ledger...) {
		return activity.Activity{}, activity.Activity{}, false
	}
	if cp := st.Checkpoint; cp != nil && cp.LastUnattributedAt != nil && slices.ContainsFunc(settled, cp.LastUnattributedAt.Equal) {
		apart := *cp
		apart.LastUnattributedAt = nil
		st.Checkpoint = &apart
	}
	person, unattributed = resolveActivity(res, now, st, true, ledger)
	return person, unattributed, true
}

// countedActivity is resolveActivity from the entries niwa can count.
func countedActivity(res activity.Result, now time.Time, st workspace.SessionState, known bool, ledger []activity.Entry) (person, unattributed activity.Activity) {
	if !known {
		turnsOnly := res
		turnsOnly.Answers = nil
		typed := activity.Resolve(turnsOnly, now)
		answered := activity.Resolve(activity.Result{Answers: res.Answers, Whole: true}, now)
		unattributed = typed
		if typed.State == activity.StateAt {
			unattributed = activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim, LedgerUnread: true}
		}
		if answered.State == activity.StateAt && (typed.State != activity.StateAt || !typed.At.After(answered.At)) {
			return answered, unattributed
		}
		if typed.State == activity.StateAt {
			return activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim, LedgerUnread: true}, unattributed
		}
		return typed, unattributed
	}
	person = activity.Resolve(res, now, ledger...)
	unattributed = activity.Unattributed(res, now, ledger...)
	if cp := st.Checkpoint; cp != nil {
		saved := &activity.Checkpoint{LastPersonAt: cp.LastPersonAt, LastUnattributedAt: cp.LastUnattributedAt, ScannedSize: cp.ScannedSize}
		person = activity.ApplyCheckpoint(person, res, saved)
		unattributed = activity.ApplyUnattributedCheckpoint(unattributed, res, saved)
	}
	if unattributed.State == activity.StateUnknown && unattributed.Reason == activity.ReasonBeyondRead &&
		workspace.NiwaLedgerEntries(st.Ledger) < workspace.MaxLedgerEntries && !hasOutsideResume(st.Ledger) && st.HookEvictedThrough == nil {
		unattributed = activity.Activity{State: activity.StateNone}
	}
	return person, unattributed
}

// ActivityLedger is st's ledger as the activity claim reads it, with st's
// HookEvictedThrough, when set, as an EvictedThrough entry last.
func ActivityLedger(st workspace.SessionState) []activity.Entry {
	entries := make([]activity.Entry, 0, len(st.Ledger)+1)
	for _, e := range st.Ledger {
		entries = append(entries, activity.Entry{
			At:            e.At,
			OutsideResume: e.Kind == workspace.LedgerKindOutsideResume,
			Deliberate:    e.Kind == workspace.LedgerKindRetask || e.Kind == workspace.LedgerKindResume,
		})
	}
	if w := st.HookEvictedThrough; w != nil {
		entries = append(entries, activity.Entry{At: *w, EvictedThrough: true})
	}
	return entries
}

// hasOutsideResume reports whether ledger holds an outside-resume entry.
func hasOutsideResume(ledger []workspace.LedgerEntry) bool {
	for _, e := range ledger {
		if e.Kind == workspace.LedgerKindOutsideResume {
			return true
		}
	}
	return false
}
