package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The facts of one dispatched session: its current mode, its wait (the hold
// niwa wait set writes) and when a person last typed in it. niwa sessions
// <target> prints them and niwa mode set changes the mode. The read takes no
// lock and writes nothing.

// modeNotRecordedReason is the reason a session whose launch record holds no
// dispatch mode reads as interactive.
const modeNotRecordedReason = "mode not recorded at dispatch"

// resolveDispatchedSession resolves arg to a session in the workspace at root
// the way stop does, and refuses one niwa dispatch didn't start with
// not-dispatched: only a session whose session record says dispatch wrote it
// has facts. A watch review session normally has neither record, so an
// unknown target that a watch review record names is refused not-dispatched
// too, rather than as unknown.
func resolveDispatchedSession(root, verb, arg string) (sessionCandidate, error) {
	c, err := resolveSessionTarget(root, verb, arg)
	if err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) && wr.State == retaskUnknownTarget && namesWatchReview(root, arg) {
			return sessionCandidate{}, workerRefuse(verb, arg, clidoc.ReasonNotDispatched,
				"it is a niwa watch review session, which niwa dispatch didn't start, so it has no recorded mode or facts")
		}
		return sessionCandidate{}, err
	}
	if c.Mapping == nil || c.Mapping.Origin != workspace.MappingOriginDispatch {
		return sessionCandidate{}, workerRefuse(verb, arg, clidoc.ReasonNotDispatched,
			"no session record written by niwa dispatch records it, so it has no recorded mode or facts")
	}
	if !workspace.ValidSessionID(c.SessionID) {
		return sessionCandidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "its session record holds no session id niwa can use")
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
		if err == nil && rec.SessionID == arg {
			return true
		}
	}
	return false
}

// launchModeFact is the mode a session reads before anyone changes it: the
// dispatch mode its launch record holds, set by dispatch when the record was
// written, or interactive, not recorded, when there is no record or it holds
// no mode niwa knows.
func launchModeFact(rec *workspace.LaunchRecord) clidoc.ModeFact {
	if rec != nil && (rec.DispatchMode == config.DispatchModeInteractive || rec.DispatchMode == config.DispatchModeAuto) {
		f := clidoc.ModeFact{Value: rec.DispatchMode, SetBy: clidoc.ModeSetByDispatch}
		if !rec.WrittenAt.IsZero() {
			f.SetAt = rec.WrittenAt.UTC().Format(time.RFC3339)
		}
		return f
	}
	return clidoc.ModeFact{
		Value:  config.DispatchModeInteractive,
		SetBy:  clidoc.ModeSetByNotRecorded,
		Reason: modeNotRecordedReason,
	}
}

// stateModeFact is the mode fact a session-state record holds.
func stateModeFact(m *workspace.ModeFact) clidoc.ModeFact {
	return clidoc.ModeFact{
		Value: m.Value,
		SetBy: m.SetBy,
		Via:   m.Via,
		SetAt: m.SetAt.UTC().Format(time.RFC3339),
	}
}

// sessionModeFact reads c's current mode: the session-state record's when it
// holds one, the launch record's when there is no record or it holds no mode,
// and unreadable when the record is there but fails its strict read.
func sessionModeFact(root string, c sessionCandidate) clidoc.ModeFact {
	st, err := workspace.ReadSessionState(root, c.SessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return launchModeFact(c.Launch)
	case err != nil:
		return clidoc.ModeFact{Unreadable: true}
	case st.Mode == nil:
		return launchModeFact(c.Launch)
	}
	return stateModeFact(st.Mode)
}

// sessionActivity is when a person last typed in the session, read from the
// origin labels of its Claude Code transcript at the path stop and retask
// use. Only Claude sessions have labels to read: Codex, or an agent niwa
// doesn't know, reads unknown with agent-unsupported. A transcript that isn't
// there, or that the scan refuses (a symlink, a FIFO, a directory) or can't
// read, reads unknown with no-transcript, never none: none says niwa read the
// whole transcript and found no person's turn.
func sessionActivity(c sessionCandidate, now time.Time) clidoc.Activity {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		return clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAgentUnsupported}
	}
	noTranscript := clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript}
	if c.InstancePath == "" {
		return noTranscript
	}
	res, err := activity.Scan(sessionattach.TranscriptPath(userHomeDir(), c.InstancePath, c.SessionID), activity.MaxRead)
	if err != nil {
		return noTranscript
	}
	a := activity.Resolve(res, now)
	switch a.State {
	case activity.StateAt:
		return clidoc.Activity{State: clidoc.ActivityAt, At: a.At.UTC().Format(time.RFC3339)}
	case activity.StateNone:
		return clidoc.Activity{State: clidoc.ActivityNone}
	}
	return clidoc.Activity{State: clidoc.ActivityUnknown, Reason: a.Reason}
}

// buildSessionFacts builds the niwa.session.facts/v1 document for c as it
// reads at now. The hold is the document's wait, so the session object
// carries none.
func buildSessionFacts(c sessionCandidate, now time.Time) clidoc.SessionFacts {
	return clidoc.SessionFacts{
		Schema:   clidoc.KindSessionFacts,
		Session:  sessionIdentity(c),
		Mode:     sessionModeFact(c.WorkspaceRoot, c),
		Wait:     sessionHold(c.WorkspaceRoot, c.SessionID),
		Activity: sessionActivity(c, now),
	}
}

// sessionFactsCommand prints the facts of the session target names in the
// workspace --workspace names, or the working directory's.
func sessionFactsCommand(out io.Writer, jsonOut, wsSet bool, wsValue, target string) error {
	// An empty or flag-like target is refused from the name alone, before any
	// workspace is resolved, so resolveSessionTarget needs no root here.
	if target == "" || strings.HasPrefix(target, "-") {
		_, err := resolveSessionTarget("", verbSessions, target)
		return err
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", sessionsWorkspaceFlag)}
	}
	root, err := sessionWorkspaceRoot(verbSessions, sessionsWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	c, err := resolveDispatchedSession(root, verbSessions, target)
	if err != nil {
		return err
	}
	now := time.Now()
	facts := buildSessionFacts(c, now)
	if jsonOut {
		return clidoc.Encode(out, facts)
	}
	printSessionFacts(out, c, facts, now)
	return nil
}

// printSessionFacts prints the facts for a person. It never prints the
// session-state record, and the wait reason is quoted and stripped of control
// characters by holdPhrase.
func printSessionFacts(out io.Writer, c sessionCandidate, f clidoc.SessionFacts, now time.Time) {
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
	if f.Wait == nil {
		fmt.Fprintln(out, "  wait:     none")
	} else {
		fmt.Fprintf(out, "  wait:     %s\n", holdPhrase(c.WorkspaceRoot, c.SessionID, f.Wait, now))
	}
	fmt.Fprintf(out, "  activity: %s\n", activityLine(f.Activity))
}

// modeLine says what a mode fact is, for a line of text.
func modeLine(c sessionCandidate, m clidoc.ModeFact) string {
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
		if m.Via != "" {
			line += " (" + m.Via + ")"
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
		return "a person last typed at " + a.At
	case clidoc.ActivityNone:
		return "no person has typed in the session"
	}
	return fmt.Sprintf("unknown (%s)", a.Reason)
}
