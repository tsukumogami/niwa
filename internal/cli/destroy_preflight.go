package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// destroyKept is one instance destroy's preflight found still needed, with
// every reason it found, in the order it found them.
type destroyKept struct {
	Instance string
	Reasons  []string
	// Answer is the removal answer the reasons give together: held when a
	// session is running or the gate refused, could-not-check when only a
	// listing or the gate's own answer failed.
	Answer string
	// Items is the same reasons as named items: each says which check made
	// it (the gate or the session listing) and its own answer.
	Items []preflightItem
}

// preflightItem is one reason the preflight keeps an instance: the check that
// found it, its words and its own removal answer.
type preflightItem struct {
	Check  removal.CheckName
	Reason string
	Answer string
	// Sessions are the ids of the sessions a session item holds, each one
	// workspace.ValidSessionID accepts, so a caller can run niwa stop <id>.
	Sessions []string
}

// destroyPreflight finds the instances among instanceDirs that something
// still needs, before destroy prompts or removes anything. Two things keep an
// instance. One is a session Claude Code lists as running: the Claude session
// mapped to it and, when it has one, any other session working inside it. The
// other is the workspace's [session.before_remove] command, asked once per
// instance under step, after the sessions are read: it hears that they ended
// when none of them is running, each reads stopped or gone, and no process is
// left in the instance (readSessionsEnded). A reading that can't say so
// doesn't keep the instance by itself; it is named beside the command's
// refusal when the command refuses. Every reason is collected, not only the first, so a
// refusal can say everything that stands in the way at once.
//
// Claude Code's sessions are listed at most once, and only when some instance
// has a mapped Claude session: an instance nobody mapped a session to has no
// owner the listing could report. A listing that fails is itself a reason for
// each instance that has a mapped session, since niwa can't then tell whether
// that session is running. So is a mapping, or a running session's directory,
// whose path can't be resolved and might be the instance's: an unplaced path
// never reads as no session. And so is a session record that can't be read or
// parsed, for an instance no readable record names (unreadMayName).
//
// It prints none of what it found: the caller reports that. w takes only the
// warnings the gate's secrets give, such as stored values that may be stale,
// which the caller couldn't know of otherwise.
func destroyPreflight(w io.Writer, workspaceRoot string, instanceDirs []string, step string, list claudeSessionLister) []destroyKept {
	return preflightKept(preflightRun{
		root: workspaceRoot, dirs: instanceDirs, step: step, list: list, out: w,
		jobsRoot: oneUnitJobsRoot,
		processes: func() *removal.Listing {
			return listProcessesFunc(context.Background(), removal.NewProcessEnv(os.Getenv("PATH"), workspaceRoot))
		},
	})
}

// preflightRun is what one preflight reads: the instances, the gate's step,
// the session listing (nil leaves the session check out, and the gate then
// never hears that the sessions ended), Claude Code's jobs root, the process
// listing (taken at most once, and only for a command that is declared and an
// instance with a mapped session) and, for a caller that sets them, the
// pass's deadline and the writer the gate's warnings go to (nil prints none).
// A caller that sets list sets jobsRoot and processes too: the reading calls
// both.
type preflightRun struct {
	root      string
	dirs      []string
	step      string
	list      claudeSessionLister
	jobsRoot  func() (string, error)
	processes func() *removal.Listing
	deadline  time.Time
	out       io.Writer
}

// preflightKept is destroyPreflight over a preflightRun.
func preflightKept(r preflightRun) []destroyKept {
	items := make(map[string][]preflightItem, len(r.dirs))
	workspaceRoot, instanceDirs := r.root, r.dirs

	// The sessions are read first, since what they read decides what the gate
	// hears; their reasons are listed first too.
	var (
		mappings      []workspace.SessionMapping
		unreadRecords []error
	)
	if r.list != nil {
		var storeErr error
		mappings, unreadRecords, storeErr = workspace.ReadSessionStore(workspaceRoot)
		rows := sync.OnceValues(func() ([]claudeSessionRow, error) { return r.list(context.Background()) })
		for _, d := range instanceDirs {
			dir := filepath.Clean(d)
			_, items[dir] = instanceSessions(mappings, unreadRecords, storeErr, dir, rows)
		}
	}

	out := r.out
	if out == nil {
		out = io.Discard
	}
	gate := newRemovalGate(workspaceRoot, r.step, out)
	gate.deadline = r.deadline
	if gate.active() {
		ids := map[string][]string{}
		for path, sids := range sessionIDsByInstance(workspaceRoot) {
			ids[filepath.Clean(path)] = append(ids[filepath.Clean(path)], sids...)
		}
		processes := sync.OnceValue(r.processes)
		for _, d := range instanceDirs {
			dir := filepath.Clean(d)
			var ended endedReading
			// A session item is already a reason of its own, and says the
			// sessions haven't been read as ended.
			if r.list != nil && len(items[dir]) == 0 {
				ended = readSessionsEnded(workspaceRoot, dir, mappings, unreadRecords, r.jobsRoot, processes, time.Now())
			}
			if allowed, reason := gate.checkEnded(dir, ids[dir], ended.Ended); !allowed {
				answer := gateAnswerOf(gate)
				if ended.Why != "" && answer == clidoc.AnswerHeld {
					reason += "; " + withheldReason(ended.Why)
				}
				items[dir] = append(items[dir], preflightItem{Check: removal.CheckGate, Reason: reason, Answer: answer})
			}
		}
	}

	var kept []destroyKept
	for _, d := range instanceDirs {
		dir := filepath.Clean(d)
		if len(items[dir]) == 0 {
			continue
		}
		k := destroyKept{Instance: dir, Items: items[dir]}
		answers := make([]string, 0, len(items[dir]))
		for _, it := range items[dir] {
			k.Reasons = append(k.Reasons, it.Reason)
			answers = append(answers, it.Answer)
		}
		k.Answer = combineAnswers(answers...)
		kept = append(kept, k)
	}
	return kept
}

// instanceSessions reads which sessions run in the instance directory dir:
// the running ones, and an item for each of them and for each reading that
// couldn't say. mappings, unreadRecords and storeErr are the session store's
// reading. rows lists Claude Code's sessions, and is called only when a Claude
// session is mapped to the instance. The preflight, an unforced reset's read
// right before it deletes, and a forced reset's list of sessions to end all come
// from here.
func instanceSessions(mappings []workspace.SessionMapping, unreadRecords []error, storeErr error, dir string, rows func() ([]claudeSessionRow, error)) (running []runningSession, items []preflightItem) {
	unread := func(why string) {
		items = append(items, preflightItem{Check: removal.CheckSession, Reason: why, Answer: clidoc.AnswerCouldNotCheck})
	}
	why := unownedWhy(mappings, unreadRecords, dir)
	if storeErr != nil {
		why = fmt.Sprintf("could not read the session store to check whether a session runs in it (%v)", storeErr)
	}
	if why != "" {
		unread(why)
	}
	owners := claudeOwners(mappings, []string{dir})
	if len(owners) == 0 {
		return nil, items
	}
	listed, err := rows()
	if err != nil {
		unread(fmt.Sprintf("could not list Claude Code's sessions to check whether its session is running (%v)", err))
		return nil, items
	}
	running = runningSessionsIn(listed, dir, owners)
	for _, r := range running {
		items = append(items, preflightItem{Check: removal.CheckSession, Reason: runningSessionReason(r.Row, r.Mapping), Answer: clidoc.AnswerHeld, Sessions: validSessions(r.Mapping.SessionID)})
	}
	if why := unplacedRunningSession(listed, dir); why != "" {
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

// runningSessionReason names a running session by the short id Claude Code's
// own verbs take, and by its session name when the mapping recorded one.
func runningSessionReason(row claudeSessionRow, m workspace.SessionMapping) string {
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
		name = " (" + sanitizeRemovalGateText(m.SessionName, 80) + ")"
	}
	return fmt.Sprintf("Claude session %s%s is still running", id, name)
}

// reportDestroyKept lists every kept instance with its reasons. With force
// the reasons are printed as overridden; without it, as what stopped the
// destroy.
func reportDestroyKept(w io.Writer, kept []destroyKept, force bool) {
	for _, k := range kept {
		name := sanitizeRemovalGateText(filepath.Base(k.Instance), 80)
		if force {
			fmt.Fprintf(w, "niwa: --force overrides what still needs %s:\n", name)
		} else if k.Answer == clidoc.AnswerCouldNotCheck {
			// Nothing was found: a check couldn't run, so the kept line
			// says that rather than that the instance is needed.
			fmt.Fprintf(w, "niwa: %s was kept because a check couldn't run:\n", name)
		} else {
			fmt.Fprintf(w, "niwa: %s is still needed:\n", name)
		}
		for _, r := range k.Reasons {
			fmt.Fprintf(w, "  - %s\n", r)
		}
	}
}
