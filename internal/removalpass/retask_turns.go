package removalpass

import (
	"context"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A turn an agent's niwa retask sent carries the labels of one a person typed,
// so by itself it holds its session's unit for removal.ActivityWindow. The
// retask records who asked and the digest of what it sent, and here the
// removal finds the turn that record accounts for and judges what is left.
// Whatever it can't read, or can't tell, leaves the hold as it was.

// retaskReadLimit is the time a pass spends reading transcripts back over the
// activity window, for all its units together. A read stops where the lines
// are old enough, so only very long transcripts meet the limit. What it cuts
// off is held, and a later pass tries again. A variable so a test can shorten
// it.
var retaskReadLimit = 5 * time.Second

// apartFromRetasks is what session c's activity facts are apart from the turns
// identified agents sent with niwa retask, or nil when f stands as it is: it
// holds nothing, something else in it holds too, or no turn is proven sent.
// The conditions are asked in order of what they cost.
func apartFromRetasks(ctx context.Context, c sessionlist.Candidate, f removal.SessionFacts, jobsDir string, now time.Time) *removal.ActivityFacts {
	if len(removal.SessionKeeps([]removal.SessionFacts{f}, now)) == 0 {
		return nil
	}
	// A turn read as a person's is one no retask claims.
	rest := f
	rest.Apart = &removal.ActivityFacts{Activity: f.Activity}
	if len(removal.SessionKeeps([]removal.SessionFacts{rest}, now)) > 0 {
		return nil
	}
	// Without a record that could account for a turn in the window there is
	// nothing to judge, and the agent's own files aren't read.
	since := readSince(now)
	turns, err := workspace.ReadRetaskTurns(c.WorkspaceRoot, c.SessionID)
	if err != nil || !slices.ContainsFunc(turns, func(t workspace.RetaskTurn) bool {
		return t.By.Identified() && t.At.After(since)
	}) {
		return nil
	}
	// A question the turn ended on waits for a person, and nothing else here
	// says so.
	if sources.ReadAsk(jobsDir, c.SessionID) != sources.AskNone {
		return nil
	}
	// A session that goes on under another id writes a transcript this read
	// wouldn't see, so it has to be certain that this one doesn't.
	if running, ok := ObservedRunningID(c.SessionID, c.InstancePath, c.WorkspaceRoot, CallerRecordsRoot); !ok || running != c.SessionID {
		return nil
	}
	res, ok := retaskReadsIn(ctx).readBack(ctx, sessionlist.TranscriptPath(enginebase.HomeDir(), c.InstancePath, c.SessionID, ""), now)
	if !ok {
		return nil
	}
	// The state after the transcript: a retask writes its entry before its
	// turn, so an entry for every turn that was read is there.
	st, err := workspace.ReadSessionState(c.WorkspaceRoot, c.SessionID)
	if err != nil {
		return nil
	}
	person, unattributed, ok := sessionlist.ActivityApartFromRetasks(res, now, since, st, turns)
	if !ok {
		return nil
	}
	// In the form the facts themselves are in (UnitSessionFacts).
	act := sessionlist.ActivityDoc(person, unattributed)
	return &removal.ActivityFacts{
		Activity:               RemovalActivity(act),
		UnattributedActivity:   RemovalUnattributed(act),
		UncountedActivity:      person.MaybeAt.Truncate(time.Second),
		UnattributedUnreadable: act.UnattributedReason == clidoc.ActivityReasonAmbiguousClaim,
	}
}

// readSince is how far back a turn can lie and still bear on whether a session
// is held at now. Clocks may differ by as much as the rest of the activity read
// allows for, and a turn a claim window older than the oldest that holds can
// share its window, which makes both ambiguous.
func readSince(now time.Time) time.Time {
	return now.Add(-removal.ActivityWindow - activity.FutureSlack - activity.ClaimWindow)
}

// retaskReads is what one pass has read back so far and the time it has left
// for more.
type retaskReads struct {
	mu   sync.Mutex
	left time.Duration
	kept map[string]readBack
}

// readBack is one transcript's scan with the file it was read from.
type readBack struct {
	file os.FileInfo
	res  activity.Result
}

type retaskReadsKey struct{}

// withRetaskReads gives everything judged under ctx one retaskReadLimit, and
// has a transcript that hasn't changed read back once: a pass reads a unit's
// facts again under the unit's lock.
func withRetaskReads(ctx context.Context) context.Context {
	return context.WithValue(ctx, retaskReadsKey{}, newRetaskReads())
}

func newRetaskReads() *retaskReads {
	return &retaskReads{left: retaskReadLimit, kept: map[string]readBack{}}
}

// retaskReadsIn is what ctx carries, or a new one: outside a pass each session
// has a limit of its own.
func retaskReadsIn(ctx context.Context) *retaskReads {
	if r, ok := ctx.Value(retaskReadsKey{}).(*retaskReads); ok {
		return r
	}
	return newRetaskReads()
}

// readBack is a scan of the transcript at path that covers the activity window
// before now. ok is false when it can't be read, the time ran out, or the file
// changed meanwhile.
func (r *retaskReads) readBack(ctx context.Context, path string, now time.Time) (activity.Result, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	before, err := os.Lstat(path)
	if err != nil {
		return activity.Result{}, false
	}
	if k, ok := r.kept[path]; ok && activity.Unchanged(k.file, before) {
		return k.res, true
	}
	ctx, cancel := context.WithTimeout(ctx, r.left)
	defer cancel()
	start := time.Now()
	res, err := activity.ReadBackTo(ctx, path, activity.MaxRead, readSince(now), now)
	r.left -= time.Since(start)
	if err != nil {
		return activity.Result{}, false
	}
	after, err := os.Lstat(path)
	if err != nil || !activity.Unchanged(before, after) {
		return activity.Result{}, false
	}
	r.kept[path] = readBack{file: after, res: res}
	return res, true
}
