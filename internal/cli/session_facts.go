package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The facts of one dispatched session: its current mode, its wait (the hold
// niwa wait set writes) and when a person last typed in it. niwa sessions
// <target> prints them and niwa mode set changes the mode. The read takes no
// lock and writes nothing.

// resolveDispatchedSession resolves arg to a session in the workspace at root
// the way stop does, and refuses one niwa dispatch didn't start with
// not-dispatched: only a session whose session record says dispatch wrote it
// has facts. A watch review session normally has neither record, so an
// unknown target that a watch review record names is refused not-dispatched
// too, rather than as unknown.
func resolveDispatchedSession(root, verb, arg string) (sessionlist.Candidate, error) {
	c, err := resolveSessionTarget(root, verb, arg)
	if err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) && wr.State == retaskUnknownTarget && namesWatchReview(root, arg) {
			return sessionlist.Candidate{}, workerRefuse(verb, arg, clidoc.ReasonNotDispatched,
				"it is a niwa watch review session, which niwa dispatch didn't start, so it has no recorded mode or facts")
		}
		return sessionlist.Candidate{}, err
	}
	if c.Mapping == nil || c.Mapping.Origin != workspace.MappingOriginDispatch {
		return sessionlist.Candidate{}, workerRefuse(verb, arg, clidoc.ReasonNotDispatched,
			"no session record written by niwa dispatch records it, so it has no recorded mode or facts")
	}
	if !workspace.ValidSessionID(c.SessionID) {
		return sessionlist.Candidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "its session record holds no session id niwa can use")
	}
	return c, nil
}

// namesWatchReview reports whether a watch review record under root names arg
// by its handle or its session id. A store that can't be read names nothing.
func namesWatchReview(root, arg string) bool {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return false
	}
	for _, h := range handles {
		if h == arg {
			return true
		}
		if !workspace.ValidSessionID(arg) {
			continue
		}
		rec, err := watch.LoadStagedRecord(root, h)
		if config.ConfigDirUnread(err) {
			return false
		}
		if err == nil && rec.SessionID == arg {
			return true
		}
	}
	return false
}

// buildSessionFacts builds the niwa.session.facts/v1 document for c as it
// reads at now. The hold is the document's wait, so the session object
// carries none.
func buildSessionFacts(c sessionlist.Candidate, now time.Time) clidoc.SessionFacts {
	return sessionFactsWith(c, sessionlist.Activity(c, now))
}

// sessionFactsWith is buildSessionFacts for a caller that has already read
// c's activity.
func sessionFactsWith(c sessionlist.Candidate, a clidoc.Activity) clidoc.SessionFacts {
	return clidoc.SessionFacts{
		Schema:   clidoc.KindSessionFacts,
		Session:  sessionlist.Identity(c),
		Mode:     sessionlist.ModeFact(c.WorkspaceRoot, c),
		Wait:     sessionlist.Hold(c.WorkspaceRoot, c.SessionID),
		Activity: a,
	}
}

// sessionFactsCommand prints the facts of the session target names in the
// workspace --workspace names, or the working directory's.
func sessionFactsCommand(out io.Writer, jsonOut, lastMsg, wsSet bool, wsValue, target string) error {
	// An empty or flag-like target is refused from the name alone, before any
	// workspace is resolved, so resolveSessionTarget needs no root here.
	if target == "" || strings.HasPrefix(target, "-") {
		_, err := resolveSessionTarget("", verbSessions, target)
		return err
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", sessionsWorkspaceFlag)}
	}
	// A staged review answers first, from its record: niwa watch started it,
	// not dispatch, so the dispatched lookup below would refuse it.
	m, found, err := resolveReview(sessionReviewRoots(wsSet, wsValue), verbSessions, target)
	if err != nil {
		return err
	}
	if found {
		return reviewFactsCommand(out, jsonOut, lastMsg, m, target)
	}
	root, err := sessionsReadRoot(wsSet, wsValue)
	if err != nil {
		return err
	}
	c, err := resolveDispatchedSession(root, verbSessions, target)
	if err != nil {
		return err
	}
	if lastMsg {
		return lastMessageCommand(out, jsonOut, c, target)
	}
	now := time.Now()
	facts := buildSessionFacts(c, now)
	facts.Mode.Answered = sessionlist.ModeAnswered(enginebase.HomeDir(), sessionlist.WorkspaceModeCommand(c.WorkspaceRoot), c.SessionID)
	if jsonOut {
		return clidoc.Encode(out, facts)
	}
	printSessionFacts(out, c, facts, now)
	return nil
}

// sessionReviewRoots is where niwa sessions <target> looks a review name up:
// the --workspace root when one is given, else every registered workspace
// and the working directory's. A --workspace value that doesn't resolve, a
// working directory outside any workspace, or one in a workspace left
// mid-refresh adds nothing here; the dispatched lookup after it gives that
// refusal.
func sessionReviewRoots(wsSet bool, wsValue string) []string {
	if wsSet {
		if root, err := sessionsReadRoot(true, wsValue); err == nil {
			return []string{root}
		}
		return nil
	}
	roots := registeredReviewRoots()
	if root, err := sessionsReadRoot(false, ""); err == nil {
		roots = append(roots, root)
	}
	return roots
}

// sessionsReadRoot is sessionWorkspaceRoot for niwa sessions <target>, a plain
// read: where that one restores a workspace left mid-refresh, this one leaves
// it as it is and refuses mid-refresh. A refresh that is still running can give
// that word for a moment too, so a program can try once more.
func sessionsReadRoot(wsSet bool, wsValue string) (string, error) {
	if wsSet {
		return resolveWorkspaceFlag(wsValue)
	}
	cwd, err := resolvedCwd()
	if err != nil {
		return "", fmt.Errorf("niwa: error: %w", err)
	}
	root, err := enclosingWorkspaceRoot(cwd)
	var refusal *enginebase.Refusal
	if err != nil && !errors.As(err, &refusal) {
		return "", fmt.Errorf("niwa: error: classifying working directory: %w", err)
	}
	if err == nil && root == "" {
		return "", refuseOutsideWorkspace(verbSessions, sessionsWorkspaceFlag)
	}
	return root, err
}

// reviewFactsCommand answers niwa sessions <target> for the staged review m.
// Its facts come from the review's record and listing row: the mode watch
// recorded (or not-recorded for an older record), no wait, since niwa wait
// set is for dispatched sessions, and the activity the transcript shows.
// --last-message reads the transcript as for a dispatched session; a review
// whose record holds no session id has none to read.
func reviewFactsCommand(out io.Writer, jsonOut, lastMsg bool, m reviewMatch, target string) error {
	c := reviewCandidate(m)
	if lastMsg {
		if c.SessionID == "" {
			return workerRefuse(verbSessions, target, clidoc.ReasonNoTranscript, "its review record holds no session id, so niwa can't find its transcript")
		}
		return lastMessageCommand(out, jsonOut, c, target)
	}
	now := time.Now()
	row := sessionlist.ReviewSessionRow(m.Root, m.Record, now, idleGraceWarning)
	facts := clidoc.SessionFacts{
		Schema:   clidoc.KindSessionFacts,
		Session:  row.Session,
		Mode:     *row.Mode,
		Activity: clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript, UnattributedReason: clidoc.ActivityReasonNoTranscript},
	}
	if c.SessionID != "" {
		facts.Activity = sessionlist.Activity(c, now)
	}
	if jsonOut {
		return clidoc.Encode(out, facts)
	}
	printSessionFacts(out, c, facts, now)
	if r := row.Review; r != nil && r.Need == clidoc.ReviewNeedUnavailable {
		fmt.Fprintf(out, "  need:     %s (%s)\n", reviewNeedReasonText(r.NeedReason), r.NeedReason)
	}
	return nil
}

// reviewNeedReasonText says why a review's need is unavailable, for a line of
// text. The reason is one of clidoc.ReviewNeedReasons, as the review's
// listing row has it.
func reviewNeedReasonText(reason string) string {
	switch reason {
	case clidoc.ReviewNeedReasonKotoVersion:
		return "niwa can't raise or check the review's need: at the last watch pass koto was missing or older than " + watch.KotoReviewNeedMinVersion + ", or its version couldn't be read"
	case clidoc.ReviewNeedReasonNoSessionID:
		return "niwa can't raise or check the review's need: its record holds no usable session id"
	case clidoc.ReviewNeedReasonAnchorForeign:
		return "niwa can't raise or check the review's need: its session in koto was opened with a key that isn't this review's"
	case clidoc.ReviewNeedReasonInvalidRecord:
		return "niwa can't raise or check the review's need: the need fields in its record fail niwa's check"
	case clidoc.ReviewNeedReasonTooManyNeeds:
		return "the review's need wasn't raised: the limit on open needs is reached or koto couldn't check it"
	case clidoc.ReviewNeedReasonRaiseFailed:
		return "the review's need may not have been raised: niwa's last try failed, and a later watch pass can try again"
	case clidoc.ReviewNeedReasonWithdrawFailed:
		return "niwa couldn't finish replacing an earlier draft's need, so the review's open needs may be out of date"
	case clidoc.ReviewNeedReasonWaitFailed:
		return "niwa couldn't read or record the review's needs or wait in koto, so its need may be missing or its answer may not wake the review"
	case clidoc.ReviewNeedReasonClearFailed:
		return "niwa couldn't read or clear the review's wait in koto, so its needs and wait there may be out of date"
	}
	return "niwa can't say whether the review's need is raised: its record gives no reason this niwa knows"
}

// printSessionFacts prints the facts for a person. It never prints the
// session-state record, and the wait reason is quoted and stripped of control
// characters by holdPhrase.
func printSessionFacts(out io.Writer, c sessionlist.Candidate, f clidoc.SessionFacts, now time.Time) {
	s := f.Session
	fmt.Fprintf(out, "Session %s\n", sessionsDash(s.SessionID))
	if s.ShortID != "" {
		fmt.Fprintf(out, "  short id: %s\n", s.ShortID)
	}
	if s.SessionName != "" {
		fmt.Fprintf(out, "  name:     %s\n", s.SessionName)
	}
	if s.InstanceName != "" {
		fmt.Fprintf(out, "  instance: %s\n", s.InstanceName)
	}
	fmt.Fprintf(out, "  mode:     %s\n", modeLine(c, f.Mode))
	if f.Mode.Answered != nil {
		fmt.Fprintf(out, "  answered: %s\n", modeAnsweredLine(f.Mode.Answered))
	}
	if f.Wait == nil {
		fmt.Fprintln(out, "  wait:     none")
	} else {
		fmt.Fprintf(out, "  wait:     %s\n", holdPhrase(c.WorkspaceRoot, c.SessionID, f.Wait, now))
	}
	fmt.Fprintf(out, "  activity: %s\n", activityLine(f.Activity))
}

// modeLine says what a mode fact is, for a line of text.
func modeLine(c sessionlist.Candidate, m clidoc.ModeFact) string {
	if m.Unreadable {
		path, _ := workspace.SessionStatePath(c.WorkspaceRoot, c.SessionID)
		return fmt.Sprintf("the session's state record is there but can't be read (%s)", filepath.Clean(path))
	}
	line := m.Value
	switch m.SetBy {
	case clidoc.ModeSetByNotRecorded:
		return line + " (" + m.Reason + ")"
	case clidoc.ModeSetByDispatch:
		line += ", set by dispatch"
	default:
		line += ", set by " + m.SetBy
		if a := m.Attribution; a != nil && m.SetBy == clidoc.ModeSetByAgent && a.Identified() {
			line += " " + a.Session
		}
		var notes []string
		if m.Via != "" {
			notes = append(notes, m.Via)
		}
		if m.Unverified {
			notes = append(notes, "unverified")
		}
		if len(notes) > 0 {
			line += " (" + strings.Join(notes, ", ") + ")"
		}
	}
	if m.SetAt != "" {
		line += " at " + m.SetAt
	}
	return line
}

// activityLine says what an activity is, for a line of text.
func activityLine(a clidoc.Activity) string {
	switch a.State {
	case clidoc.ActivityAt:
		return "a person was last active at " + a.At
	case clidoc.ActivityNone:
		return "no person has been active in the session"
	}
	return fmt.Sprintf("unknown (%s)", a.Reason)
}
