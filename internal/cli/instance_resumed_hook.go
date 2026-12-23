package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumedHookSuffix, resumedHookEvent, resumedHookMatcher and
// resumedHookTimeout describe the SessionStart hook every Claude Code
// dispatch puts in its launch settings document. A background job's resume
// re-applies the hooks of the settings document it was launched with, and
// fires SessionStart with source "resume", so the hook runs on every resume
// of the session: niwa's own (retask, watch continuation, observer wake,
// resume) and anyone else's.
//
// The suffix sends the command's standard output to /dev/null. SessionStart
// adds a hook's output to the session's context, and the hook resolves niwa
// PATH-first, so a niwa on PATH that predates the subcommand would otherwise
// print its help there. The command prints nothing anyway.
const (
	resumedHookCommand = "instance resumed-hook"
	resumedHookSuffix  = resumedHookCommand + " >/dev/null"
	resumedHookEvent   = "SessionStart"
	resumedHookMatcher = "resume"
	resumedHookTimeout = 15
	// resumedHookHolder names the hook in the state lock file.
	resumedHookHolder = "niwa resumed hook"
)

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
// state file write nothing.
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
	if p.HookEventName != resumedHookEvent || p.Source != resumedHookMatcher {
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

// resumedHookHooks is the launch settings document's SessionStart entry
// list for the resumed hook. niwaPath is the running binary's absolute path,
// the fallback workspace.GuardedNiwaHookCommand runs when PATH has no niwa.
//
// Unlike the first-read guard, the hook is PATH-first: the settings document
// is saved with the job and re-applied on every resume for the session's
// whole life, so it must follow niwa upgrades rather than pin the binary
// that dispatched it.
func resumedHookHooks(niwaPath string) []any {
	return []any{
		map[string]any{
			"matcher": resumedHookMatcher,
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": workspace.GuardedNiwaHookCommand(niwaPath, resumedHookSuffix),
					"timeout": resumedHookTimeout,
				},
			},
		},
	}
}

// checkResumeHooks admits a recorded settings document's hooks value only
// when it is exactly the resumed hook dispatch emits, alone: one SessionStart
// entry, as resumedHookHooks renders it, for a fallback niwa path that is
// absolute, holds no control character and no single quote. The path is the
// one niwa held when it dispatched, which an upgrade may since have moved, so
// it isn't required to be this niwa's; the hook runs it only when PATH holds
// no niwa. Anything else, the first-read guard's entry included, refuses.
func checkResumeHooks(raw json.RawMessage) error {
	bad := fmt.Errorf("key %q must hold only the resumed hook dispatch emits", launchHooksKey)
	var hooks map[string][]struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(raw, &hooks) != nil || len(hooks) != 1 {
		return bad
	}
	entries := hooks[resumedHookEvent]
	if len(entries) != 1 || len(entries[0].Hooks) != 1 {
		return bad
	}
	cmd := entries[0].Hooks[0].Command
	prefix := "command -v niwa >/dev/null 2>&1 && exec niwa " + resumedHookSuffix + "; exec '"
	suffix := "' " + resumedHookSuffix
	if !strings.HasPrefix(cmd, prefix) || !strings.HasSuffix(cmd, suffix) || len(cmd) < len(prefix)+len(suffix) {
		return bad
	}
	niwaPath := cmd[len(prefix) : len(cmd)-len(suffix)]
	if niwaPath == "" || !strings.HasPrefix(niwaPath, "/") || strings.ContainsRune(niwaPath, '\'') ||
		strings.IndexFunc(niwaPath, unicode.IsControl) >= 0 ||
		path.Clean(niwaPath) != niwaPath || !resumedHookBinaryName(path.Base(niwaPath)) {
		return bad
	}
	if !sameJSON(raw, map[string]any{resumedHookEvent: resumedHookHooks(niwaPath)}) {
		return bad
	}
	return nil
}

// resumedHookBinaryName reports whether name may be the base name of the
// niwa a recorded resumed hook falls back to when PATH holds no niwa: "niwa",
// the name every install gives it, or the running niwa's own base name, so a
// build installed under another name (a test binary among them) still
// resumes what it dispatched. It keeps a changed launch record from naming
// some other program for a resume to run.
func resumedHookBinaryName(name string) bool {
	if name == "niwa" {
		return true
	}
	self, err := os.Executable()
	return err == nil && name == filepath.Base(self)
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
		hooks[resumedHookEvent] = resumedHookHooks(niwaPath)
	}
	if len(hooks) == 0 {
		return nil
	}
	return hooks
}
