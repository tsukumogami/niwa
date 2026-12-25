package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumedHookHolder names the hook in the state lock file. The hook's entry in
// a launch's settings is launchplan.ResumedHook.
const resumedHookHolder = "niwa resumed hook"

// resumedHookPayload is the part of a SessionStart payload the hook reads.
type resumedHookPayload struct {
	SessionID     string `json:"session_id"`
	Cwd           string `json:"cwd"`
	HookEventName string `json:"hook_event_name"`
	Source        string `json:"source"`
}

// instanceResumedHookCmd is the SessionStart hook that records a resume in
// the session-state ledger as an outside-resume entry, so the turn the
// resume carries reads unattributed rather than as a person's
// (internal/activity's Entry has the claiming rule). It never fails the
// session: it always exits 0, prints nothing on standard output, and says
// on standard error why it wrote nothing, when that's an error.
var instanceResumedHookCmd = &cobra.Command{
	Use:           "resumed-hook",
	Short:         "Internal: SessionStart hook recording a resume in the session-state ledger (reads JSON on stdin)",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(cmd *cobra.Command, _ []string) {
		runResumedHook(cmd.Context(), cmd.InOrStdin(), cmd.ErrOrStderr(), time.Now())
	},
}

func init() {
	instanceCmd.AddCommand(instanceResumedHookCmd)
}

// runResumedHook reads one SessionStart payload and, for a resume of a
// session niwa dispatched, appends an outside-resume entry dated now to the
// ledger of the id the session's state lives under (resumedHookTarget). A
// payload that isn't a resume, an id nothing resolves and an unreadable
// state file write nothing. Whatever started the session, the mark of a start a
// program is waiting to confirm comes first (markStart).
//
// The entry is written whatever came before it, niwa's own relaunch
// included: the claim pairs the two, so one relaunch claims one turn. Any
// caller can run the hook with any payload; the most it can do is turn a
// turn that would have read as a person's or niwa's into an unattributed
// one, which holds as a person's does.
func runResumedHook(ctx context.Context, stdin io.Reader, stderr io.Writer, now time.Time) {
	if ctx == nil {
		ctx = context.Background()
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(stderr, "niwa resumed hook: internal error, nothing recorded: %v\n", r)
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(stdin, guardStdinLimit))
	if err != nil {
		return
	}
	var p resumedHookPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	markStart(p.SessionID, launchreg.PlaceLaunch)
	if p.HookEventName != launchplan.ResumedHookEvent || p.Source != launchplan.ResumedHookMatcher {
		return
	}
	if !workspace.ValidSessionID(p.SessionID) || p.Cwd == "" || !filepath.IsAbs(p.Cwd) {
		return
	}
	found, ok, err := workspace.FindInstance(p.Cwd)
	if err != nil || !ok {
		return
	}
	target, ok := resumedHookTarget(found.WorkspaceRoot, found.Instance, p.SessionID)
	if !ok {
		return
	}
	var spent func(workspace.SessionState) []bool
	if target == p.SessionID {
		if m, err := removalpass.AuthorityReadSessionMapping(found.WorkspaceRoot, target); err == nil && m.InstancePath != "" {
			spent = spentHookEntries(m.InstancePath, target, now)
		}
	}
	if err := workspace.AppendOutsideResume(ctx, found.WorkspaceRoot, target, resumedHookHolder, now, spent); err != nil {
		fmt.Fprintf(stderr, "niwa resumed hook: could not record the resume of session %s: %v\n", target, err)
	}
}

// spentHookEntries is the pruning AppendOutsideResume runs for the session
// sessionID whose mapping names the instance at instancePath: activity.Spent
// over the session's transcript, read at the path the sessions listing reads
// it (the mapping's instance path, as the listing takes it), so an entry goes
// only when no turn that listing can read would read any differently without
// it. It is nil, and prunes nothing, when the transcript isn't there or can't
// be read, since niwa can't tell which turns an entry claims; the backstop
// then keeps the ledger bounded and records what it drops
// (workspace.SessionState.HookEvictedThrough). The tie's case gets no
// pruning either: its ledger is the recorded id's, while the turns are about
// to be read under the new one.
//
// The transcript is scanned here, before AppendOutsideResume takes the state
// lock niwa's own writers wait on, and its directory is the .claude directory
// under resumedHookHomeDir, never one from the caller's environment (HOME or
// CLAUDE_CONFIG_DIR): a caller that could point the scan at a transcript of
// its own making could have Spent prove an entry droppable that the real
// transcript rests on, and drop it with nothing recorded. On a host whose
// Claude Code keeps its transcripts under CLAUDE_CONFIG_DIR the scan finds
// nothing, so the hook prunes nothing and the backstop records what it drops.
func spentHookEntries(instancePath, sessionID string, now time.Time) func(workspace.SessionState) []bool {
	home, err := resumedHookHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return nil
	}
	// Not Deep: the hook runs in the session's start, and reads only where
	// the instance root and the job state under that same home point.
	path := sessionlist.TranscriptPathFor(sessiontranscript.Query{ClaudeDir: claudeconfig.Dir(home, nil), Instance: instancePath, SessionID: sessionID})
	res, err := activity.Scan(path, activity.MaxRead)
	if err != nil {
		return nil
	}
	return func(st workspace.SessionState) []bool {
		return activity.Spent(res, now, sessionlist.ActivityLedger(st))
	}
}

// resumedHookHomeDir is the running user's home directory from the account
// database, looked up by the process's user id: the caller can't set it, as
// it can HOME. A user the database doesn't hold has none, and the hook then
// prunes nothing. A variable so tests can point it at their own home.
var resumedHookHomeDir = func() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

// resumedHookTarget is the id the state of the session sessionID, running in
// instance under the workspace at root, lives under: sessionID itself when a
// dispatch-written mapping keyed by it names the instance, or else the
// recorded id the resume tie (removalpass.ResumedTie) leads to, which is where a
// prompted niwa resume writes its entry before it moves the state to a new
// id. ok is false when neither resolves, and then nothing is written: a
// state file is never created under an id no mapping holds, so a hook that
// fires before niwa resume moves the state can't block the move.
//
// It resolves through mappings and the resume tie only, never through
// NIWA_RESUMED_FROM: no writer follows that variable.
func resumedHookTarget(root, instance, sessionID string) (string, bool) {
	if m, err := removalpass.AuthorityReadSessionMapping(root, sessionID); err == nil {
		if m.Origin == workspace.MappingOriginDispatch && removalpass.MappingNamesInstance(m, instance) {
			return sessionID, true
		}
		return "", false
	}
	if original, _, ok := removalpass.ResumedTie(sessionID, instance, root); ok {
		return original, true
	}
	return "", false
}

// heldHookLink is the instance's link to its niwa when the session of rec is
// one a program registered, "" for every other: only such a session's record
// may hold the start hook of a launch composed for a program. The record of the
// hold and the link spell the root as it is on disk, and root may be the folder
// the person came through.
func heldHookLink(root string, rec workspace.LaunchRecord) string {
	if !workspace.ValidSessionID(rec.SessionID) || !enginebase.ValidInstanceName(rec.InstanceName) {
		return ""
	}
	root = workspace.CanonicalPath(root)
	h, err := launchreg.ReadHolder(root, rec.SessionID)
	if err != nil || !h.Finished() || h.DispatchID != rec.DispatchID || h.Instance != filepath.Join(root, rec.InstanceName) {
		return ""
	}
	return workspace.HookNiwaLink(root, rec.InstanceName)
}

// ownBinaryName is the running niwa's base name, "" when it can't be told.
func ownBinaryName() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Base(self)
}

// launchHooks is the launch settings document's hooks value: the resumed
// hook's SessionStart entry when withResumed is set, and the first-read
// guard's PreToolUse entry when withFirstRead is. It is nil when neither is.
func launchHooks(niwaPath string, withResumed, withFirstRead bool) map[string]any {
	hooks := map[string]any{}
	if withFirstRead {
		for k, v := range firstReadGuardHooks(niwaPath) {
			hooks[k] = v
		}
	}
	if withResumed {
		hooks[launchplan.ResumedHookEvent] = launchplan.ResumedHook(niwaPath)
	}
	if len(hooks) == 0 {
		return nil
	}
	return hooks
}
