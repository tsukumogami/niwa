package removalpass

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// DestroyKept is one instance destroy's preflight found still needed, with
// every reason it found, in the order it found them.
type DestroyKept struct {
	Instance string
	Reasons  []string
	// Answer is the removal answer the reasons give together: held when a
	// session is running or the gate refused, could-not-check when only a
	// listing or the gate's own answer failed.
	Answer string
	// Items is the same reasons as named items: each says which check made
	// it (the gate, the session listing or an owed wake) and its own answer.
	Items []PreflightItem
	// Damaged is the file of a damaged session record that may name the
	// instance, or "". GateUnasked is that the workspace has a pre-removal
	// command and it wasn't started because of that record.
	Damaged     string
	GateUnasked bool
}

// PreflightItem is one reason the preflight keeps an instance: the check that
// found it, its words and its own removal answer.
type PreflightItem struct {
	Check  removal.CheckName
	Reason string
	Answer string
	// Repair is whether Reason names something a person can repair, after which
	// the same command can tell. Only an owed wake's item sets it.
	Repair bool
	// Sessions are the ids of the sessions a session item holds, each one
	// workspace.ValidSessionID accepts, so a caller can run niwa stop <id>.
	Sessions []string
}

// PreflightRun is what one preflight reads: the instances, the gate's step,
// the session listing (nil leaves the session check out, and the gate then
// never hears that the sessions ended), Claude Code's jobs root, the process
// listing (taken at most once, and only for a command that is declared and an
// instance with a mapped session), where the grace period's warning goes and,
// for a caller that sets them, the pass's deadline and the writer the gate's
// warnings go to (nil prints none). A caller that sets List sets JobsRoot and
// Processes too: the reading calls both.
type PreflightRun struct {
	Root      string
	Dirs      []string
	Step      string
	List      ClaudeSessionLister
	JobsRoot  func() (string, error)
	Processes func() *removal.Listing
	deadline  time.Time
	Out       io.Writer
	Grace     *sessionlist.GraceWarning
	// OwedWakes adds what OwedWakeItems finds, for a run with a List whose
	// session store could be read: a store that can't be keeps every instance
	// with a reason of its own. The verdict-only question leaves it off: the
	// rule it asks too reads the same from the facts.
	OwedWakes bool
	// Calls runs the listing UnrecordedSessionWhy takes, which is never List's.
	Calls *ClaudeCalls
	ctx   context.Context // as RemovalGate's
}

// PreflightKept finds the instances of r that something still needs: a
// session that runs in one, a record or a path that can't be read and might be
// one's, the workspace's before_remove command or, where r asks, an owed wake.
// It prints only warnings. The command package's destroyPreflight calls it and
// says more.
func PreflightKept(r PreflightRun) []DestroyKept {
	items := make(map[string][]PreflightItem, len(r.Dirs))
	workspaceRoot, instanceDirs := r.Root, r.Dirs

	// The sessions are read first, since what they read decides what the gate
	// hears; their reasons are listed first too.
	var (
		mappings      []workspace.SessionMapping
		unreadRecords []error
		storeErr      error
	)
	// The sessions without a record come before every other reading, since their
	// listing can take a while and what is read here isn't all read again before
	// the removal. What it finds is listed after the command was asked, so that
	// the command hears what it heard without this.
	unrecorded := map[string]string{}
	if r.List != nil {
		ctx := r.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		for _, d := range instanceDirs {
			unrecorded[filepath.Clean(d)] = UnrecordedSessionWhy(WithClaudeCalls(ctx, r.Calls), workspaceRoot, d)
		}
	}
	damaged, damagedWhys, unasked := map[string]string{}, map[string]string{}, map[string]bool{}
	recorded, unreadHere, readErr := workspace.ReadSessionStore(workspaceRoot)
	for _, d := range instanceDirs {
		if recs, here := damagedFor(recorded, unreadHere, d); len(recs) > 0 {
			dir := filepath.Clean(d)
			damaged[dir], damagedWhys[dir] = damagedFile(recs[0]), damagedReason(recs, here, dir, anywhereByHand)
		}
	}
	if r.List != nil {
		mappings, unreadRecords, storeErr = workspace.ReadSessionStore(workspaceRoot)
		rows := sync.OnceValues(func() ([]ClaudeSessionRow, error) { return r.List(context.Background()) })
		for _, d := range instanceDirs {
			dir := filepath.Clean(d)
			_, items[dir] = InstanceSessions(mappings, unreadRecords, storeErr, dir, rows)
		}
	}

	out := r.Out
	if out == nil {
		out = io.Discard
	}
	gate := NewRemovalGate(workspaceRoot, r.Step, out)
	gate.Deadline, gate.ctx = r.deadline, r.ctx
	if gate.Active() {
		ids := map[string][]string{}
		byPath, idsErr := SessionIDsByInstance(workspaceRoot)
		if idsErr == nil {
			// A damaged record the first reading would have shown isn't known then.
			idsErr = readErr
		}
		for path, sids := range byPath {
			ids[filepath.Clean(path)] = append(ids[filepath.Clean(path)], sids...)
		}
		processes := sync.OnceValue(r.Processes)
		for _, d := range instanceDirs {
			dir := filepath.Clean(d)
			if idsErr != nil && gate.CfgErr == nil {
				// The command is told an instance's sessions, so it isn't asked
				// while niwa doesn't know them. With its declaration unread it
				// isn't started either, and the gate says why and what to do.
				items[dir] = append(items[dir], PreflightItem{Check: removal.CheckGate, Reason: "the instance's sessions couldn't be read: " + idsErr.Error(), Answer: clidoc.AnswerCouldNotCheck})
				continue
			}
			if damaged[dir] != "" && gate.CfgErr == nil {
				// Nor while a damaged record may hide one of them. A command that
				// isn't asked hasn't let the instance go, so the record keeps it
				// where nothing else does: a run without a List has no session
				// item, and one with a List reads again what the record is of,
				// which can have changed since.
				unasked[dir] = true
				if len(items[dir]) == 0 {
					items[dir] = append(items[dir], PreflightItem{Check: removal.CheckGate, Reason: damagedWhys[dir], Answer: clidoc.AnswerCouldNotCheck})
				}
				continue
			}
			var ended EndedReading
			// A session item is already a reason of its own, and says the
			// sessions haven't been read as ended.
			if r.List != nil && len(items[dir]) == 0 {
				ended = ReadSessionsEnded(workspaceRoot, dir, mappings, unreadRecords, r.JobsRoot, processes, time.Now(), r.Grace)
			}
			if allowed, reason := gate.CheckEnded(dir, ids[dir], ended.Ended); !allowed {
				answer := GateAnswerOf(gate)
				if ended.Why != "" && answer == clidoc.AnswerHeld {
					reason += "; " + WithheldReason(ended.Why)
				}
				items[dir] = append(items[dir], PreflightItem{Check: removal.CheckGate, Reason: reason, Answer: answer})
			}
		}
	}

	if storeErr == nil {
		for _, d := range instanceDirs {
			dir := filepath.Clean(d)
			if why := unrecorded[dir]; why != "" {
				items[dir] = append(items[dir], PreflightItem{Check: removal.CheckSession, Reason: why, Answer: clidoc.AnswerCouldNotCheck})
			}
		}
	}

	// A session store that can't be read is a reason of its own already.
	if r.OwedWakes && storeErr == nil {
		for _, d := range instanceDirs {
			dir := filepath.Clean(d)
			items[dir] = append(items[dir], owedWakeItems(workspaceRoot, mappings, dir, dir, false)...)
		}
	}

	var kept []DestroyKept
	for _, d := range instanceDirs {
		dir := filepath.Clean(d)
		if len(items[dir]) == 0 {
			continue
		}
		k := DestroyKept{Instance: dir, Items: items[dir], Damaged: damaged[dir], GateUnasked: unasked[dir]}
		answers := make([]string, 0, len(items[dir]))
		for _, it := range items[dir] {
			k.Reasons = append(k.Reasons, it.Reason)
			answers = append(answers, it.Answer)
		}
		k.Answer = CombineAnswers(answers...)
		kept = append(kept, k)
	}
	return kept
}

// InstanceSessions reads which sessions run in the instance directory dir:
// the running ones, and an item for each of them and for each reading that
// couldn't say. mappings, unreadRecords and storeErr are the session store's
// reading. rows lists Claude Code's sessions, and is called only when a Claude
// session is mapped to the instance. The preflight, an unforced reset's read
// right before it deletes, and a forced reset's list of sessions to end all come
// from here.
func InstanceSessions(mappings []workspace.SessionMapping, unreadRecords []error, storeErr error, dir string, rows func() ([]ClaudeSessionRow, error)) (running []RunningSession, items []PreflightItem) {
	unread := func(why string) {
		items = append(items, PreflightItem{Check: removal.CheckSession, Reason: why, Answer: clidoc.AnswerCouldNotCheck})
	}
	why := UnownedWhy(mappings, unreadRecords, dir)
	if storeErr != nil {
		why = fmt.Sprintf("could not read the session store to check whether a session runs in it (%v)", storeErr)
	}
	if why != "" {
		unread(why)
	}
	owners := ClaudeOwners(mappings, []string{dir})
	if len(owners) == 0 {
		return nil, items
	}
	listed, err := rows()
	if err != nil {
		unread(fmt.Sprintf("could not list Claude Code's sessions to check whether its session is running (%v)", err))
		return nil, items
	}
	running = RunningSessionsIn(listed, dir, owners)
	for _, r := range running {
		items = append(items, PreflightItem{Check: removal.CheckSession, Reason: RunningSessionReason(r.Row, r.Mapping), Answer: clidoc.AnswerHeld, Sessions: validSessions(r.Mapping.SessionID)})
	}
	if why := UnplacedRunningSession(listed, dir); why != "" {
		unread(why)
	}
	return running, items
}

// validSessions is the ids that are valid session ids, the filter cleanup
// applies before it names a session to stop.
func validSessions(ids ...string) []string {
	var out []string
	for _, id := range ids {
		if workspace.ValidSessionID(id) {
			out = append(out, id)
		}
	}
	return out
}

// RunningSessionReason names a running session by the short id Claude Code's
// own verbs take, and by its session name when the mapping recorded one.
func RunningSessionReason(row ClaudeSessionRow, m workspace.SessionMapping) string {
	id := row.ID
	if !watch.IsSafeHandle(id) {
		// The id comes from another program's output; fall back to a prefix
		// of the session id rather than print something unusable.
		if len(validSessions(m.SessionID)) == 0 {
			return "a Claude session with no usable id is still running"
		}
		id = m.SessionID
		if len(id) > 8 {
			id = id[:8]
		}
	}
	name := ""
	if m.SessionName != "" {
		name = " (" + SanitizeRemovalGateText(m.SessionName, 80) + ")"
	}
	return fmt.Sprintf("Claude session %s%s is still running", id, name)
}
