package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/fallbacknotice"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(instanceCmd)
	instanceCmd.AddCommand(instanceFromHookCmd)
}

// instanceCmd is the parent of `niwa instance ...`. It hosts the
// workspace-root Claude Code session hook entry point (`from-hook`). It is
// deliberately DISTINCT from the per-repo worktree hook (`niwa worktree
// from-hook`, internal/cli/session_from_hook_cmd.go): that command operates at
// the worktree level on WorktreeCreate/WorktreeRemove events, while this one
// operates at the instance level on Claude SessionStart/SessionEnd events. The
// two share nothing but the `from-hook` suffix convention. See DESIGN
// Decision 2 (naming -- avoid the "session" collision).
var instanceCmd = &cobra.Command{
	Use:    "instance",
	Short:  "Instance-level operations (Claude Code session hook entry point)",
	Hidden: true,
}

// instanceFromHookCmd is the thin entry Claude Code invokes as the
// workspace-root SessionStart/SessionEnd hook command (an absolute-path
// `niwa instance from-hook`, piping the hook JSON on stdin). It reads the
// payload, validates session_id, and dispatches on hook_event_name to the
// provisioning (SessionStart) or teardown (SessionEnd) path.
var instanceFromHookCmd = &cobra.Command{
	Use:         "from-hook",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Internal: dispatch a Claude Code session hook (reads JSON on stdin)",
	Hidden:      true,
	Long: `Internal entry point invoked directly by Claude Code's workspace-root
SessionStart/SessionEnd hooks.

Reads the Claude hook JSON payload on stdin and dispatches on
hook_event_name. Not intended for direct human use; the hook command is an
absolute-path "niwa instance from-hook" written into the workspace-root
.claude/settings.json by niwa.`,
	Args:          cobra.NoArgs,
	SilenceErrors: true,
	SilenceUsage:  true,
	RunE:          runInstanceFromHook,
}

// instanceHookPayload is the subset of the Claude Code SessionStart/SessionEnd
// hook JSON this command reads. Absent fields decode to their zero value.
type instanceHookPayload struct {
	HookEventName  string `json:"hook_event_name"`
	SessionID      string `json:"session_id"`
	Cwd            string `json:"cwd"`
	TranscriptPath string `json:"transcript_path"`
	Source         string `json:"source"`
}

const (
	hookEventSessionStart = "SessionStart"
	hookEventSessionEnd   = "SessionEnd"

	// bgJobTemplate is the job-state `template` value Claude Code records for a
	// dispatched background worker. An interactive/foreground session carries
	// "claude". This is the confirmed coordinator-vs-worker discriminator (see
	// DESIGN Decision 3).
	bgJobTemplate = "bg"

	// sessionNamePrefixLen is how many leading hex characters of the session
	// UUID are used as the `--name` suffix for the provisioned instance. A
	// UUID prefix is filesystem-safe; 12 chars keeps collisions negligible
	// while sidestepping the NextInstanceNumber race an unnamed concurrent
	// create would hit (DESIGN Decision 5).
	sessionNamePrefixLen = 12
)

// provisionResult carries the outcome of an instance provision. On success it
// holds the instance directory name and its absolute path, mirroring the
// machine surface of `niwa create --json` ({name, path}), which the real
// provisioner reuses. When Create fails, Name and Path are empty but Keys and
// Notices still carry what the run recorded, so the caller can report it.
type provisionResult struct {
	Name string
	Path string

	// Keys are the declared keys the provisioning run could not supply. On the
	// hook path they must travel inside the injected context: the hook's stderr
	// is discarded rather than shown to the agent, and a hook that exits
	// non-zero emits no structured output at all, so a report written anywhere
	// else on a partial provision reaches nobody.
	Keys []keyreport.Entry

	// Notices is what the run's store fallback served, missed or could not
	// write. Like Keys, it is returned on success and on a Create failure,
	// and on the hook's payload paths (success and strict refusal) it goes
	// into the injected context. Unlike Keys, the hook also prints it to
	// stderr on every failure return that writes no payload: its messages
	// tell the operator to run `infisical login`, and a failing hook's stderr
	// is where the operator looks, which PRD R21 requires. The key report
	// keeps its original behaviour there on purpose: nothing asks for it on
	// stderr, and a run with no fallback must print exactly what it did
	// before the store existed. Nil when the run failed before
	// Create; a nil collector renders nothing.
	Notices *fallbacknotice.Collector

	// Mirrors are the host mirrors the run found broken, with what it did
	// about each, and the healthy ones whose mirror log couldn't be written;
	// a healthy mirror with a working log isn't listed (see
	// Applier.MirrorResults). Like Keys they come back on success and on a
	// Create failure. The run has already warned about each on stderr; the
	// hook also puts their notices into the injected context, the only place
	// a session sees them.
	Mirrors []mirror.Result

	// BorrowNotices are the warning lines for the new clones that were to
	// borrow from their host mirror and were made in full instead (see
	// Applier.BorrowNotices). Like Mirrors they come back on success and on a
	// Create failure, have already been printed on stderr, and the hook puts
	// them into the injected context after the mirror notices.
	BorrowNotices []string
}

// The names the mirror log gives the commands that provision through
// provisionInstance, and the lock wait the hook uses. A session waits on its
// SessionStart hook, so the hook waits 10 seconds for another command's
// restore rather than mirror.DefaultLockWait, and reports the mirror busy.
const (
	mirrorCommandHook     = "from-hook"
	mirrorCommandDispatch = "dispatch"
	mirrorCommandWorktree = "worktree"
	hookMirrorLockWait    = 10 * time.Second
)

// provisionMirrorKey is the context key withProvisionMirror stores under.
type provisionMirrorKey struct{}

// provisionMirror is the mirror log name and lock wait a provisioning
// caller asks for.
type provisionMirror struct {
	command  string
	lockWait time.Duration
}

// withProvisionMirror tells provisionInstance which command its mirror check
// logs as and how long a restore waits for the mirror's lock (zero keeps the
// default). A caller that sets nothing, `niwa watch` and `niwa resume`, logs
// as create, the pipeline's own name. It rides the context rather than a
// parameter so provisionInstanceFunc keeps the signature every test fake
// substitutes, the way WithDisposableGit reaches the same call.
func withProvisionMirror(ctx context.Context, command string, lockWait time.Duration) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, provisionMirrorKey{}, provisionMirror{command: command, lockWait: lockWait})
}

// provisionInstanceFunc provisions an ephemeral instance for the given session
// under workspaceRoot, naming it from namePrefix (the `--name` suffix) joined
// to the config name with sep. The hook path passes "-" (so the hook-created
// name stays byte-identical to before); the dispatch path passes "+" when a
// user slug is present so the config|slug boundary is unambiguous. It returns
// the created instance's name and absolute path. It is a package variable so
// tests can substitute a fake provisioner that does no clone, exercising the
// guard + mapping + injection logic in isolation.
//
// cloneWorkers overrides clone concurrency: `niwa dispatch --parallel` passes
// its flag value, while the SessionStart hook, watch, and reap paths pass 0,
// meaning "use the [global] clone_workers config, else the built-in default".
// It is a parameter rather than package state because concurrent dispatches
// share the process and would otherwise overwrite each other's setting.
var provisionInstanceFunc = realProvisionInstance

// reviewProvisioningKey marks a provisioning context as niwa watch's, for a
// pull-request review instance.
type reviewProvisioningKey struct{}

// withReviewProvisioning returns ctx marked so the provisioner creates the
// instance on the review allowlist (workspace.Applier.ReviewInstance). It rides
// the context rather than the provisioner's arguments so the many fakes that
// stand in for provisionInstanceFunc keep their signature.
func withReviewProvisioning(ctx context.Context) context.Context {
	return context.WithValue(ctx, reviewProvisioningKey{}, true)
}

// isReviewProvisioning reports whether ctx carries withReviewProvisioning's mark.
func isReviewProvisioning(ctx context.Context) bool {
	v, _ := ctx.Value(reviewProvisioningKey{}).(bool)
	return v
}

// provisionInstanceNamedFunc creates the instance named name under
// workspaceRoot, the name exactly as given rather than computed. `niwa resume`
// restores a destroyed dispatch instance through it, since Claude Code keys a
// transcript by its working directory and the session can only be resumed at
// its original path. A package variable for the same reason as
// provisionInstanceFunc.
var provisionInstanceNamedFunc = realProvisionInstanceNamed

// destroyInstanceFunc force-destroys the instance at instancePath. It is a
// package variable so SessionEnd teardown tests can substitute a fake that
// records the call without touching the filesystem.
var destroyInstanceFunc = realDestroyInstance

func runInstanceFromHook(cmd *cobra.Command, _ []string) error {
	raw, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return fmt.Errorf("niwa: error: reading hook payload from stdin: %w", err)
	}

	var payload instanceHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("niwa: error: parsing hook payload JSON: %w", err)
	}

	switch payload.HookEventName {
	case hookEventSessionStart:
		return runInstanceHookStart(cmd, payload, defaultJobsDir())
	case hookEventSessionEnd:
		return runInstanceHookEnd(cmd, payload)
	default:
		// Unknown event: no-op exit 0. Unlike the worktree create hook, neither
		// session event blocks the session, so an unrecognized event is not a
		// hard error -- it is simply not ours to handle.
		return nil
	}
}

// runInstanceHookStart handles a SessionStart hook. It applies the three-part
// guard (DESIGN Decision 3); on passing it provisions an ephemeral instance,
// writes the session->instance mapping, and emits the additionalContext
// injection JSON on stdout. If any guard fails it is a clean no-op (exit 0, no
// output), so ordinary sessions are untouched.
//
// jobsDir is injected (rather than read from the environment) so the guard's
// job-state read is unit-testable against a fixture jobs tree.
func runInstanceHookStart(cmd *cobra.Command, payload instanceHookPayload, jobsDir string) error {
	// session_id flows from untrusted hook stdin into a path component and the
	// instance name. Reject anything that is not a canonical UUID before use.
	if !workspace.ValidSessionID(payload.SessionID) {
		return nil
	}

	// The hook's cwd is the launch root (the workspace root for a dispatched
	// session). Resolve the workspace root from it; if it does not resolve to a
	// workspace, this is not a session we provision for.
	workspaceRoot, ok := resolveHookWorkspaceRoot(payload.Cwd)
	if !ok {
		return nil
	}

	// A session niwa dispatched already has its instance and its mapping, and
	// the mapping is what binds it to the dispatch's grant. Its SessionStart can
	// still fire at the workspace root (a resume does), and provisioning for it
	// would replace that mapping with one for a fresh instance. So an existing
	// dispatch-written mapping ends the hook here. Dispatch writes the mapping
	// only once it has captured the session id, so a hook racing that write
	// for the same id can still slip past; the ordinary case is a resume, long
	// after.
	//
	// Neither this path nor a declined guard provisions, so neither runs the
	// mirror check a provision would; each checks the workspace's recorded
	// mirrors itself and reports only a mirror that wasn't healthy.
	//
	// A dispatched session's start is also where koto's dispatcher record is
	// put back to the one its launch record names (correctKotoDispatcher);
	// what it reports goes to a log, never into this payload.
	//
	// A niwa watch review's mapping ends the hook the same way: the review
	// already has its instance, and the mapping is how reap and discard find
	// its session. A review has no launch record, so no koto correction runs.
	endForOrigin := func(m workspace.SessionMapping) (ended bool, err error) {
		switch m.Origin {
		case workspace.MappingOriginDispatch:
			runHookKotoCorrection(workspaceRoot, payload)
			return true, writeHookMirrorNotices(cmd, workspaceRoot)
		case workspace.MappingOriginWatch:
			return true, writeHookMirrorNotices(cmd, workspaceRoot)
		}
		return false, nil
	}
	mapping, mapErr := workspace.ReadSessionMapping(workspaceRoot, payload.SessionID)
	if mapErr == nil {
		if ended, err := endForOrigin(mapping); ended {
			return err
		}
	}

	if !sessionStartGuardPasses(workspaceRoot, payload.Cwd, payload.SessionID, jobsDir) {
		return writeHookMirrorNotices(cmd, workspaceRoot)
	}

	// Two starts of one session can overlap. The session's lock is held from
	// this read of its mapping until the mapping is written, so the later start
	// finds the earlier one's instance instead of provisioning over it.
	release, err := takeSessionStartLock(workspaceRoot, payload.SessionID)
	if errors.Is(err, workspace.ErrLockHeld) {
		return writeHookMirrorNotices(cmd, workspaceRoot, sessionStartBusyNotice)
	}
	if err != nil {
		return writeHookMirrorNotices(cmd, workspaceRoot, sessionStartLockNotice(err))
	}
	defer release()

	// A config refresh moves the whole store away for a moment, and a read in
	// that moment finds no mapping. The store's lock keeps the refresh out. It
	// is let go before provisioning, which takes it again.
	releaseStore, err := workspace.LockSessionStore(workspaceRoot)
	if err != nil {
		return writeHookMirrorNotices(cmd, workspaceRoot, sessionStartLockNotice(err))
	}
	mapping, mapErr = workspace.ReadSessionMappingLockedOrNone(workspaceRoot, payload.SessionID)
	releaseStore()

	// An earlier start of this session already gave it an instance, and the
	// session may have work there. Provisioning again would run over that
	// folder, so the session is only told where it is. A mapping whose folder
	// is gone falls through and provisions. One that can't be read may name a
	// folder that is still there, so of the read's errors only a missing
	// mapping provisions.
	if mapErr != nil && !errors.Is(mapErr, fs.ErrNotExist) {
		return writeHookMirrorNotices(cmd, workspaceRoot, unreadMappingNotice(workspaceRoot, payload.SessionID, "can't read the session's record", mapErr.Error()))
	}
	if mapErr == nil {
		if ended, err := endForOrigin(mapping); ended {
			return err
		}
		if mapping.PathUnread != "" {
			return writeHookMirrorNotices(cmd, workspaceRoot, unreadMappingNotice(workspaceRoot, payload.SessionID, "can't resolve the instance path in the session's record", mapping.PathUnread))
		}
		if mappedInstancePresent(workspaceRoot, mapping) {
			return writeMappedInstanceContext(cmd, workspaceRoot, payload, mapping)
		}
	}

	// The launch floor. The hook never refuses: under it the instance is still
	// provisioned and the session's context carries a warning. The check runs
	// only here, on the provisioning path, so a hook that declined, or found
	// the session's instance or a record it can't read, reads no disk. The
	// exception is a start with no usable mapping whose folder is occupied:
	// provisioning finds that out, after this check. A failed reading's skip
	// line goes to stderr, since stdout is the one JSON document.
	floorVerdict, floorWarning, floorShort := admitHookStart(cmd.ErrOrStderr(), workspaceRoot)

	namePrefix := payload.SessionID[:sessionNamePrefixLen]
	// The hook joins the session-hex suffix with "-" so the provisioned name
	// stays "<config>-<sessionhex>", byte-identical to the pre-"+"-separator
	// behavior. "+" is reserved for user-supplied dispatch slugs.
	// cloneWorkers is 0 here: the hook path takes the [global] clone_workers
	// config or the built-in default, the same as before this call gained the
	// parameter.
	ctx := withFreeFolderOnly(withProvisionMirror(cmd.Context(), mirrorCommandHook, hookMirrorLockWait))
	res, err := provisionInstanceFunc(ctx, workspaceRoot, payload.Cwd, namePrefix, "-", 0)
	mirrorNotices := append(mirrorResultNotices(res.Mirrors), res.BorrowNotices...)
	// With no usable mapping, the session's folder can still be there: a first
	// start was killed before it wrote one, or a person removed the record.
	// Nothing was made over it.
	var occupied *occupiedFolderError
	if errors.As(err, &occupied) {
		return writeHookMirrorNotices(cmd, workspaceRoot, occupiedFolderNotice(occupied))
	}
	if errors.Is(err, workspace.ErrStrictSecrets) {
		// A strict refusal is the workspace working as configured, and the
		// guarantee it buys -- no instance materializes holding a shortfall --
		// is already upheld by Create, which removed the directory it made
		// before returning, or kept one that was there before it. What is left
		// to decide is only who hears about it, and a non-zero exit answers
		// "nobody": this hook returns before it writes
		// stdout, so a failing exit emits no payload at all and the session
		// starts anyway, with the agent working at the root and no idea why it
		// has no instance. That is the silence R14 exists to prevent, so the
		// strict path takes the same delivery route as the partial one: emit
		// the report as context, exit 0. No mapping is written, because there
		// is no instance to map to. Every other provisioning failure is still
		// a failure and still exits non-zero.
		var kept *workspace.KeptInstanceError
		if errors.As(err, &kept) {
			mirrorNotices = append(mirrorNotices, kept.Notice())
		}
		out, buildErr := buildStrictFailureInjection(res.Keys, res.Notices, mirrorNotices...)
		if buildErr != nil {
			renderNotices(cmd.ErrOrStderr(), res.Notices)
			return fmt.Errorf("niwa: error: assembling session context: %w", buildErr)
		}
		if _, wErr := cmd.OutOrStdout().Write(out); wErr != nil {
			renderNotices(cmd.ErrOrStderr(), res.Notices)
			return fmt.Errorf("niwa: error: writing session context: %w", wErr)
		}
		return nil
	}
	// From here on, a failure return writes no payload, so the fallback
	// notices go to stderr instead (see provisionResult.Notices for why the
	// key report does not).
	if err != nil {
		renderNotices(cmd.ErrOrStderr(), res.Notices)
		return fmt.Errorf("niwa: error: provisioning instance for session %s: %w", payload.SessionID, err)
	}
	// Create recorded the files provisioning left outside the repositories as
	// niwa's (workspace.RecordProvisionedFiles) before the session was handed
	// the instance, so the reap that later judges it doesn't keep it on them
	// while they still hold those bytes.

	mapping = workspace.SessionMapping{
		SessionID:      payload.SessionID,
		InstanceName:   res.Name,
		InstancePath:   res.Path,
		TranscriptPath: payload.TranscriptPath,
		Ephemeral:      true,
	}
	if err := workspace.WriteSessionMapping(workspaceRoot, mapping); err != nil {
		renderNotices(cmd.ErrOrStderr(), res.Notices)
		return fmt.Errorf("niwa: error: writing session mapping for %s: %w", payload.SessionID, err)
	}

	// The session's reap key is its session id, the value a reap recomputes
	// from this mapping. It reaches the session through the hook's env file;
	// a session whose hook has none simply runs without it.
	if err := writeReapKeyEnvFile(os.Getenv("CLAUDE_ENV_FILE"), removalpass.ReapKeyFor(mapping)); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa: warning: could not give session %s its reap key: %v\n", payload.SessionID, err)
	}

	// The session's MCP set comes from its project, the workspace root, so
	// the servers the instance declares never reach it. The names niwa
	// recorded for the instance go into a notice that says so. A state that
	// can't be read means no notice, not a failed hook: the instance exists
	// and the session can still use it.
	var mcpServers []string
	if st, stErr := workspace.LoadState(res.Path); stErr == nil {
		mcpServers = st.ApprovedMCPServers
	}

	// Provisioning succeeded, so the warning is about to reach the session: the
	// record gets its line now, and a hook whose provisioning failed wrote none.
	// The write prints nothing, so stdout stays the one JSON document.
	if floorShort {
		recordAdmission(admission.CommandHook, admission.EventWarned, floorVerdict)
	}

	out, err := buildSessionStartInjectionWithWarning(res.Path, floorWarning, res.Keys, res.Notices, mcpServers, mirrorNotices...)
	if err != nil {
		renderNotices(cmd.ErrOrStderr(), res.Notices)
		return fmt.Errorf("niwa: error: assembling session context: %w", err)
	}
	if _, err := cmd.OutOrStdout().Write(out); err != nil {
		renderNotices(cmd.ErrOrStderr(), res.Notices)
		return fmt.Errorf("niwa: error: writing session context: %w", err)
	}
	return nil
}

// mappedInstancePresent reports whether the folder m names is there: a real
// directory directly under workspaceRoot, where the hook makes instances. A
// mapping naming anything else isn't one it can vouch for. The parent is
// compared as a file, since one directory can be spelled two ways. The
// instance's marker isn't read: a folder in any state may hold work.
func mappedInstancePresent(workspaceRoot string, m workspace.SessionMapping) bool {
	if !filepath.IsAbs(m.InstancePath) {
		return false
	}
	path := filepath.Clean(m.InstancePath)
	if fi, err := os.Lstat(path); err != nil || !fi.IsDir() {
		return false
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return false
	}
	root, err := os.Stat(workspaceRoot)
	return err == nil && os.SameFile(parent, root)
}

// sessionStartBusyNotice is what a start tells the session when another start
// of it still holds the session's lock.
const sessionStartBusyNotice = "Another start of this session is still making its niwa instance, so this start made nothing. " +
	"Don't work at the launch directory: wait for the other start to finish, then restart or resume the session to get its instance."

// takeSessionStartLock takes the lock a SessionStart hook holds while it
// decides on and makes sessionID's instance, waiting as provision.TakeLock
// does. Its key is a path that never exists, so it is no instance's lock. It
// is taken before the instance's lock and the session store's, never after.
func takeSessionStartLock(workspaceRoot, sessionID string) (func(), error) {
	return provision.TakeLock(filepath.Join(workspace.SessionsDir(workspaceRoot), sessionID), "instance from-hook")
}

// sessionStartLockNotice tells a session that a lock its start needs couldn't
// be taken, so nothing was made for it.
func sessionStartLockNotice(err error) string {
	return "niwa made no instance for this session, because it couldn't take a lock it needs (" + removal.ScrubEvidence(err.Error(), 200) + "). " +
		"Don't work at the launch directory: report this and stop."
}

// unreadMappingNotice tells a session that its record can't be used, so
// nothing was made for it. problem says what niwa can't do, and why gives the
// error.
func unreadMappingNotice(workspaceRoot, sessionID, problem, why string) string {
	return "niwa made no instance for this session, because it " + problem + " " +
		filepath.Join(workspace.SessionsDir(workspaceRoot), sessionID+".json") + " (" + removal.ScrubEvidence(why, 200) + "). " +
		"The record may name an instance that holds this session's work. Report this and stop. A person should repair the record, " +
		"or the access to the folder it names. If they remove the record instead, the session still gets no new instance " +
		"while its folder is in the workspace root: they should look at what's in it and move it out of there first."
}

// byHandGuide is where a person reads what to do with a folder niwa can't
// judge.
const byHandGuide = "https://github.com/tsukumogami/niwa/blob/main/docs/guides/half-made-and-half-removed.md#removing-one-by-hand"

// instanceProblem says what is wrong with the instance at path and what a
// person does about it; both are "" for a ready one. st and err are what
// loading its state gave. niwa destroy is named only for the two states it
// finishes, and not when .niwa or the marker is a link, which it refuses.
// mapped says a session's record names the instance: destroy refuses while
// that session runs and removes it too unless told to keep it.
func instanceProblem(path string, st *workspace.InstanceState, err error, mapped bool) (what, next string) {
	byHand := "A person should look at what's in it first; " + byHandGuide + " says how to remove one by hand."
	if errors.Is(err, fs.ErrNotExist) {
		return "has no instance marker, so niwa can't tell what it holds", byHand
	}
	if err != nil {
		return "has a marker niwa can't read (" + removal.ScrubEvidence(err.Error(), 200) + "), so niwa can't tell whether the instance is whole", byHand
	}
	if st.IsReady() {
		return "", ""
	}
	switch st.EffectiveLifecycle() {
	case workspace.LifecycleProvisioning:
		what = "is half-made: the create that began it hasn't finished"
	case workspace.LifecycleRemoving:
		what = "is half-removed: a removal of it began and hasn't finished"
	default:
		return "is in a state this niwa doesn't know", "A person should look at it first, with a newer niwa if one made it."
	}
	stateDir := filepath.Join(path, workspace.StateDir)
	for _, p := range []string{stateDir, filepath.Join(stateDir, workspace.StateFile)} {
		if fi, err := os.Lstat(p); err != nil || fi.Mode()&fs.ModeSymlink != 0 {
			return what, byHand
		}
	}
	name := filepath.Base(path)
	next = "A person should copy out anything changed there since, "
	if !mapped {
		return what, next + "then run: " + removalpass.DestroyWay(name)
	}
	command, ok := removalpass.DestroyPasteCommand(name, "--keep-session")
	if !ok {
		command = "niwa destroy --keep-session, naming the instance; " + removalpass.NoCommandNote
	}
	return what, next + "stop this session, then run the command below. The session's next start then makes a new instance. " +
		"Without --keep-session, the command removes the session too.\n" + command
}

// notReadyMappingNotice tells a session its instance isn't whole, and is ""
// for a ready one.
func notReadyMappingNotice(m workspace.SessionMapping, st *workspace.InstanceState, err error) string {
	what, next := instanceProblem(m.InstancePath, st, err, true)
	if what == "" {
		return ""
	}
	return "This session's niwa instance at " + m.InstancePath + " " + what + ". Don't work in it: report this and stop. " + next
}

// freeFolderOnlyKey is the context key withFreeFolderOnly stores under.
type freeFolderOnlyKey struct{}

// withFreeFolderOnly makes realProvisionInstance refuse, with an
// occupiedFolderError, a name something already stands at. The SessionStart
// hook asks for it because its name is the same at every start of the session,
// so a folder there may hold the session's work. niwa dispatch asks for it
// because its instance is always a new one.
func withFreeFolderOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, freeFolderOnlyKey{}, true)
}

// occupiedFolderError is a provision that made nothing because something was
// already at path. what completes "It ..." and next is what a person does.
type occupiedFolderError struct{ path, what, next string }

func (e *occupiedFolderError) Error() string {
	return e.path + " is already there: it " + e.what
}

// checkFreeFolderOnly is checkFolderFree for a ctx that asked for it
// (withFreeFolderOnly), and nil for any other.
func checkFreeFolderOnly(ctx context.Context, path string) error {
	if ctx == nil || ctx.Value(freeFolderOnlyKey{}) == nil {
		return nil
	}
	return checkFolderFree(path)
}

// checkFolderFree returns an occupiedFolderError unless nothing is at path, or
// an empty directory, which holds nothing to lose. What it can't read counts
// as occupied.
func checkFolderFree(path string) error {
	const look = "A person should look at it first."
	unread := func(err error) error {
		return &occupiedFolderError{path, "can't be read (" + removal.ScrubEvidence(err.Error(), 200) + ")", look}
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return unread(err)
	}
	if !fi.IsDir() {
		return &occupiedFolderError{path, "isn't a folder niwa made: it's a link or a file", look}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return unread(err)
	}
	if len(entries) == 0 {
		return nil
	}
	st, stErr := workspace.LoadState(path)
	what, next := instanceProblem(path, st, stErr, false)
	if what == "" {
		what = "looks like a whole instance"
		next = "A person should look at what's in it first, then restore or rewrite the session's record to use it again, or move the folder out of the workspace root."
	}
	return &occupiedFolderError{path, what, next}
}

// occupiedFolderNotice tells a session that its folder is there but no usable
// record says it's the session's, so nothing was made.
func occupiedFolderNotice(e *occupiedFolderError) string {
	return "niwa made no instance for this session: " + e.path + " is already there, and the session has no usable record of it. " +
		"It " + e.what + ", and it may hold work. Don't work in it or at the launch directory: report this and stop. " +
		"The session's next start makes a new instance once nothing is there. " + e.next
}

// writeMappedInstanceContext tells a session that already has an instance
// where it is and gives it its reap key again. An instance that isn't ready is
// reported instead, with no word to work there. It makes nothing and leaves
// the mapping alone.
func writeMappedInstanceContext(cmd *cobra.Command, workspaceRoot string, payload instanceHookPayload, m workspace.SessionMapping) error {
	st, stErr := workspace.LoadState(m.InstancePath)
	if notice := notReadyMappingNotice(m, st, stErr); notice != "" {
		return writeHookMirrorNotices(cmd, workspaceRoot, notice)
	}
	if err := writeReapKeyEnvFile(os.Getenv("CLAUDE_ENV_FILE"), removalpass.ReapKeyFor(m)); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa: warning: could not give session %s its reap key: %v\n", payload.SessionID, err)
	}
	mirrorNotices := mirrorResultNotices(checkRecordedMirrors(cmd.Context(), workspaceRoot))
	// Nothing was provisioned, so there is no key report or fallback notice.
	out, err := buildSessionStartInjection(m.InstancePath, nil, nil, st.ApprovedMCPServers, mirrorNotices...)
	if err != nil {
		return fmt.Errorf("niwa: error: assembling session context: %w", err)
	}
	if _, err := cmd.OutOrStdout().Write(out); err != nil {
		return fmt.Errorf("niwa: error: writing session context: %w", err)
	}
	return nil
}

// runInstanceHookEnd handles a SessionEnd hook. It is a deliberate NO-OP: it
// never destroys an instance and never deletes a mapping (DESIGN Decision 6,
// revised -- delete-only teardown).
//
// SessionEnd is NOT a deletion signal. Claude Code fires it on idle-suspend
// (`reason: resume`), `/clear`, logout, and similar -- none of which mean the
// session was deleted from the Agent View. A session that finishes a task or
// goes idle is still listed and resumable, and tearing its instance down here
// (as the original code did) reclaimed instances while their sessions were
// still alive. Teardown therefore lives entirely in the reaper, which keys on
// the session's job entry disappearing (the proxy for an explicit delete); this
// handler does nothing.
//
// The case is left wired in runInstanceFromHook's dispatch as defense in depth:
// a workspace whose settings.json was materialized before this change still
// carries a SessionEnd hook entry until it re-applies, and this no-op guarantees
// that stale entry cannot destroy anything. The path always exits 0.
func runInstanceHookEnd(cmd *cobra.Command, payload instanceHookPayload) error {
	// Intentionally a no-op: never resolve a mapping, never destroy, never
	// delete. The reaper is the single teardown path.
	_ = cmd
	_ = payload
	return nil
}

// sessionStartGuardPasses evaluates the three-part SessionStart guard (DESIGN
// Decision 3). All three must hold for provisioning to proceed:
//
//  1. The workspace root is in ephemeral-session mode (the opt-in master
//     switch, default off).
//  2. The session is a dispatched background worker: its job state at
//     <jobsDir>/<session-id-prefix>/state.json exists, its sessionId confirms
//     the match, and its template == "bg". CLAUDE_JOB_DIR is intentionally NOT
//     consulted -- it is not reliably set.
//  3. Re-entrancy: the launch cwd does not already resolve inside a niwa
//     instance (a worker that dispatches sub-sessions must not nest).
func sessionStartGuardPasses(workspaceRoot, cwd, sessionID, jobsDir string) bool {
	// (1) Master switch.
	if !workspace.EphemeralSessionMode(workspaceRoot) {
		return false
	}

	// (2) Background-job detection.
	if !isBackgroundWorker(jobsDir, sessionID) {
		return false
	}

	// (3) Re-entrancy: already inside a genuine instance -> no-op. The
	// discovered dir must be a real instance, not the workspace root, which
	// also carries a .niwa/instance.json (the root state file holding the
	// ephemeral-mode flag). ValidateInstanceDir rejects a workspace root (it
	// also carries .niwa/workspace.toml), so it is the discriminator between
	// "inside an instance" and "at the workspace root that merely has root
	// state".
	if dir, err := workspace.DiscoverInstance(cwd); err == nil {
		if workspace.ValidateInstanceDir(dir) == nil {
			return false
		}
	}

	return true
}

// isBackgroundWorker reports whether sessionID is a dispatched background
// worker by reading its Claude Code job state. The job dir is named by the
// session-id prefix; the full sessionId inside state.json must confirm the
// match before the template is trusted. Any read/parse failure, a sessionId
// mismatch, or template != "bg" yields false (fail safe). An empty jobsDir
// (HOME unresolved) yields false.
func isBackgroundWorker(jobsDir, sessionID string) bool {
	if jobsDir == "" {
		return false
	}
	js, ok := readJobState(jobsDir, sessionID)
	if !ok {
		return false
	}
	// The dir is keyed by the session-id prefix, so confirm the full id inside
	// matches before trusting the template -- a colliding prefix must not be
	// mistaken for this session.
	if js.SessionID != "" && js.SessionID != sessionID {
		return false
	}
	return js.Template == bgJobTemplate
}

// sessionStartInjection is the SessionStart hook output shape Claude Code
// consumes: hookSpecificOutput.additionalContext is injected into the
// session's context.
type sessionStartInjection struct {
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// buildSessionStartInjection assembles the SessionStart hook JSON carrying the
// additionalContext payload: the instance path, the key report when the
// provision was partial, the instance's CLAUDE.md content (so the agent
// operates under the instance's guidance without a re-root), and an explicit
// instruction to cd into the instance before any work (DESIGN Decision 4). A
// missing instance CLAUDE.md is tolerated (the path + cd instruction still
// inject); only the instance path is load-bearing.
//
// The key report goes above the CLAUDE.md content because it describes the
// state of the instance the agent is about to work in, and below the cd
// instruction because that instruction is what makes the instance reachable at
// all. It is placed here rather than emitted as a warning because this JSON is
// the only channel from this process that reaches the session. The fallback
// notices follow the key report for the same reason; on this path they go
// only here, not also to stderr, so each is delivered once.
//
// mcpServers is the instance's recorded ApprovedMCPServers. When it is
// non-empty, ephemeralMCPNotice follows the fallback notices, since it too
// describes what this session has to work with. An empty list adds nothing,
// so a workspace with no MCP servers gets exactly the payload it got before.
//
// mirrorNotices are the Notice lines of the host mirrors the provisioning run
// found broken. They follow the fallback notices, one per line, since the
// hook's stderr, where the run also warned about them, reaches nobody. None
// adds nothing.
func buildSessionStartInjection(instancePath string, keys []keyreport.Entry, notices *fallbacknotice.Collector, mcpServers []string, mirrorNotices ...string) ([]byte, error) {
	return buildSessionStartInjectionWithWarning(instancePath, "", keys, notices, mcpServers, mirrorNotices...)
}

// buildSessionStartInjectionWithWarning is buildSessionStartInjection with the
// launch-floor warning, which follows the cd instruction and precedes the key
// report. An empty warning adds nothing, so the payload is byte-identical to
// the one without it.
func buildSessionStartInjectionWithWarning(instancePath, warning string, keys []keyreport.Entry, notices *fallbacknotice.Collector, mcpServers []string, mirrorNotices ...string) ([]byte, error) {
	claudeMD := ""
	if data, err := os.ReadFile(filepath.Join(instancePath, "CLAUDE.md")); err == nil {
		claudeMD = string(data)
	}

	var b []byte
	b = append(b, "A dedicated niwa instance has been provisioned for this session at:\n\n  "...)
	b = append(b, instancePath...)
	b = append(b, "\n\nBefore doing any work, run this first so all tools operate inside the instance:\n\n  cd "...)
	b = append(b, instancePath...)
	b = append(b, "\n\n"...)
	if warning != "" {
		b = append(b, warning...)
		b = append(b, "\n\n"...)
	}
	if report := keyreport.RenderContext(keys); report != "" {
		b = append(b, report...)
		b = append(b, '\n')
	}
	if text := notices.RenderContext(); text != "" {
		b = append(b, text...)
		b = append(b, '\n')
	}
	if text := mirrorNoticeText(mirrorNotices); text != "" {
		b = append(b, text...)
		b = append(b, '\n')
	}
	if text := ephemeralMCPNotice(mcpServers); text != "" {
		b = append(b, text...)
		b = append(b, "\n\n"...)
	}
	// The same layout facts a session launched at the instance root gets from
	// its own SessionStart hook, for the instance this session was given.
	if text, err := workspace.BuildRootContext(instancePath); err == nil {
		b = append(b, text...)
		b = append(b, '\n')
	}
	if claudeMD != "" {
		b = append(b, "The instance's CLAUDE.md follows; treat it as the authoritative guidance for this session:\n\n"...)
		b = append(b, claudeMD...)
	}

	var inj sessionStartInjection
	inj.HookSpecificOutput.HookEventName = hookEventSessionStart
	inj.HookSpecificOutput.AdditionalContext = string(b)

	encoded, err := json.Marshal(inj)
	if err != nil {
		return nil, fmt.Errorf("marshaling session start injection: %w", err)
	}
	return append(encoded, '\n'), nil
}

// ephemeralMCPNotice is the paragraph telling an ephemeral session which MCP
// servers it did not load and how to get them. names is the instance's
// recorded approval list; only names matching authority.MCPServerNamePattern are
// printed, in backticks, and the rest are counted, so a hand-edited state
// file can't put arbitrary text into the agent's context. Everything else is
// fixed text. It returns "" for an empty list.
func ephemeralMCPNotice(names []string) string {
	if len(names) == 0 {
		return ""
	}
	kept, dropped := filterMCPServerNames(names)

	quoted := make([]string, len(kept))
	for i, name := range kept {
		quoted[i] = "`" + name + "`"
	}
	list := strings.Join(quoted, ", ")
	switch {
	case len(kept) == 0 && len(dropped) == 1:
		list = "1 server"
	case len(kept) == 0:
		list = fmt.Sprintf("%d servers", len(dropped))
	case len(dropped) == 1:
		list += " and 1 other server"
	case len(dropped) > 1:
		list += fmt.Sprintf(" and %d other servers", len(dropped))
	}

	return "This instance declares MCP servers that this session does not have: " + list + ". " +
		"The session started at the workspace root, so it did not load the MCP servers declared " +
		"for the instance, and changing directory won't load them. To work with them, run the task " +
		"as a `niwa dispatch` worker, or start a new Claude Code session inside the instance."
}

// buildStrictFailureInjection assembles the SessionStart hook JSON for a
// provision strict mode refused. It carries no instance path, because no
// instance exists: the agent is told it is working without one, given the keys
// that caused the refusal, and told to stop rather than improvise.
//
// It is a separate builder rather than a flag on buildSessionStartInjection
// because almost nothing is shared. That function's payload is a cd
// instruction and the instance's CLAUDE.md, and both would be wrong here.
//
// The fallback notices follow the report: a refusal can follow a run that
// served some keys from the store and had nothing stored for others, and the
// agent needs both to explain it. The mirror notices come last, for the same
// reason as on buildSessionStartInjection.
func buildStrictFailureInjection(keys []keyreport.Entry, notices *fallbacknotice.Collector, mirrorNotices ...string) ([]byte, error) {
	const lead = "No niwa instance was provisioned for this session. The workspace runs with strict " +
		"secret resolution, which refuses to create an instance missing any environment key it declares. " +
		"You are working at the launch directory with no instance: report this and stop, rather than " +
		"creating one by hand."

	var b []byte
	if report := keyreport.RenderContextLead(lead, keys); report != "" {
		b = append(b, report...)
	} else {
		b = append(b, lead...)
		b = append(b, '\n')
	}
	if text := notices.RenderContext(); text != "" {
		b = append(b, '\n')
		b = append(b, text...)
	}
	if text := mirrorNoticeText(mirrorNotices); text != "" {
		b = append(b, '\n')
		b = append(b, text...)
	}

	var inj sessionStartInjection
	inj.HookSpecificOutput.HookEventName = hookEventSessionStart
	inj.HookSpecificOutput.AdditionalContext = string(b)

	encoded, err := json.Marshal(inj)
	if err != nil {
		return nil, fmt.Errorf("marshaling strict failure injection: %w", err)
	}
	return append(encoded, '\n'), nil
}

// resolveHookWorkspaceRoot resolves the workspace root from the hook's
// reported cwd (the launch root). It returns ok=false when cwd is empty or
// does not classify to a workspace root, so the caller no-ops rather than
// guessing a root.
func resolveHookWorkspaceRoot(cwd string) (string, bool) {
	if cwd == "" {
		return "", false
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return "", false
	}
	if class.WorkspaceRoot == "" {
		return "", false
	}
	return class.WorkspaceRoot, true
}

// realProvisionInstance is the production provisioner: it reuses the same
// applier.Create path `niwa create --json --name <prefix>` drives, cloning an
// instance under workspaceRoot named <config><sep><prefix>. sep is "-" for the
// hook path and "+" for a user-supplied dispatch slug. It is wired into
// provisionInstanceFunc; tests override that variable to avoid a real clone.
func realProvisionInstance(ctx context.Context, workspaceRoot, cwd, namePrefix, sep string, cloneWorkers int) (provisionResult, error) {
	return provisionInstance(ctx, workspaceRoot, cwd, cloneWorkers, true, func(configName string) (string, bool, error) {
		// Asked before anything waits for the instance's lock, so a folder
		// that is already there is reported at once.
		if name, err := computeInstanceName(configName, namePrefix, sep, workspaceRoot); namePrefix != "" && err == nil {
			if err := checkFreeFolderOnly(ctx, filepath.Join(workspaceRoot, name)); err != nil {
				return "", false, err
			}
		}
		// An empty prefix gets a numbered name, claimed so two overlapping
		// provisions can't both take it (issue #1030); Create populates the
		// claimed directory, and removes it if it fails.
		return claimInstanceName(configName, namePrefix, sep, workspaceRoot)
	})
}

// realProvisionInstanceNamed is the production provisionInstanceNamedFunc:
// realProvisionInstance's path, minus the fresh-name step. The caller has
// already checked that name is one path component and that nothing occupies
// it. Create doesn't refuse an existing directory: it builds in it, and keeps
// it if the create fails.
func realProvisionInstanceNamed(ctx context.Context, workspaceRoot, name string) (provisionResult, error) {
	return provisionInstance(ctx, workspaceRoot, workspaceRoot, 0, false, func(string) (string, bool, error) {
		return name, false, nil
	})
}

// provisionInstance is the body both provisioners share. instanceName turns
// the effective workspace name into the name of the instance to create, and
// says whether it made that directory to claim the name.
func provisionInstance(ctx context.Context, workspaceRoot, cwd string, cloneWorkers int, takeLock bool, instanceName func(configName string) (name string, claimed bool, err error)) (provisionResult, error) {
	configPath, configDir, err := config.Discover(cwd)
	if err != nil {
		return provisionResult{}, fmt.Errorf("discovering workspace config from %q: %w", cwd, err)
	}

	result, err := config.Load(configPath)
	if err != nil {
		return provisionResult{}, err
	}

	gh, err := githubclient.New(provision.GitHubToken)
	if err != nil {
		return provisionResult{}, err
	}

	applier := newProvisionApplier(gh)
	provision.ConfigureDeveloperHome(applier)
	applier.ReviewInstance = isReviewProvisioning(ctx)
	// Collected rather than rendered: this path has no terminal. The caller
	// decides where the report and the fallback notices go — into the hook's
	// injected context, or onto dispatch's or watch's stderr.
	keys := keyreport.New()
	applier.Keys = keys
	notices := fallbacknotice.New(nil)
	applier.Notices = notices
	var mirrors []mirror.Result
	applier.MirrorResults = &mirrors
	var borrowNotices []string
	applier.BorrowNotices = &borrowNotices
	if ctx == nil {
		ctx = context.Background()
	}
	if pm, ok := ctx.Value(provisionMirrorKey{}).(provisionMirror); ok {
		applier.MirrorCommand = pm.command
		applier.MirrorLockWait = pm.lockWait
	}

	// Reconcile before the config drives materialization (issue #227). Every
	// dispatched session's instance comes up through here, once, with no apply
	// behind it to correct a stale read.
	result, err = workspace.ReconcileAndReloadConfig(ctx, configPath, gh, applier.Reporter, result)
	if err != nil {
		return provisionResult{}, err
	}
	// No result.Warnings loop here, unlike apply/create/reset: this runs from a
	// Claude hook whose stdout is a protocol, not a terminal someone is reading.
	cfg := result.Config

	configName, err := removalpass.ResolveEffectiveWorkspaceName(workspaceRoot, cfg)
	if err != nil {
		return provisionResult{}, err
	}

	name, claimed, err := instanceName(configName)
	if err != nil {
		return provisionResult{}, err
	}
	applier.ClaimedInstance = claimed

	provision.ConfigurePluginInstall(applier, false)
	// cloneWorkers comes from `niwa dispatch --parallel`; the hook, watch, and
	// reap callers pass 0 (auto). It wins over clone_workers when > 0.
	applier.CloneWorkers = cloneWorkers

	if globalCfg, gErr := config.LoadGlobalConfig(); gErr == nil {
		if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
			applier.GlobalConfigDir = gDir
		}
		if cloneWorkers <= 0 {
			applier.CloneWorkers = globalCfg.CloneWorkers()
		}
		// The same lookup dispatch's authority step uses to find the overlay,
		// so the overlay provisioning applies is the one authority resolved
		// against. Its only error is a tampered name override, which
		// removalpass.ResolveEffectiveWorkspaceName above has already returned on.
		if url, err := removalpass.RegisteredConfigSourceURL(workspaceRoot, cfg, globalCfg); err == nil {
			applier.ConfigSourceURL = url
		}
	}

	// This launch-coupled provisioning path (the Claude SessionStart hook,
	// `niwa dispatch`, and `niwa watch`) launches a Claude worker into the
	// instance, and it no longer has to say so: the instance is prepared for
	// every agent, so the Claude worker finds what it reads whatever else is
	// also there. Which agents can be launched into it is a separate question,
	// answered by the launch path's own declaration lookup.
	// This path has no command line, which is exactly why strict mode is a
	// workspace setting: `niwa dispatch`, the SessionStart hook, `niwa watch`
	// and the reaper all provision through here and all read it with no flag.
	// cfg is the reconciled config loaded above, so nothing further is needed
	// to make the setting reach them.
	applier.StrictSecrets = strictSecretsFor(nil, false, cfg)
	// The create holds the instance's lock until the instance is ready (see
	// runCreate), unless the caller already holds it: resume takes the lock
	// before it restores a missing instance, and the lock isn't reentrant.
	// The name is already claimed or checked free by the caller.
	if takeLock {
		releaseInstance, lockErr := provision.TakeLock(filepath.Join(workspaceRoot, name), "create")
		if lockErr != nil {
			return provisionResult{Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, provision.BusyError(filepath.Join(workspaceRoot, name), lockErr)
		}
		defer releaseInstance()
		// The name was checked before the wait for the lock, and its holder
		// may have built there since (a reset deletes the folder and makes it
		// again), so it is checked again now that nothing else can.
		if err := checkFreeFolderOnly(ctx, filepath.Join(workspaceRoot, name)); err != nil {
			return provisionResult{Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, err
		}
	}
	instancePath, err := applier.Create(ctx, cfg, configDir, workspaceRoot, name)
	if err != nil {
		// The keys collected before the failure travel with it. A strict
		// refusal is the one failure whose explanation is the report, and the
		// hook caller cannot read it off disk: Create removed the instance it made.
		return provisionResult{Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, err
	}

	return provisionResult{Name: name, Path: instancePath, Keys: keys.Report(), Notices: notices, Mirrors: mirrors, BorrowNotices: borrowNotices}, nil
}

// mirrorResultNotices returns the Notice line of each result that has one.
func mirrorResultNotices(results []mirror.Result) []string {
	var notices []string
	for _, res := range results {
		if n := res.Notice(); n != "" {
			notices = append(notices, n)
		}
	}
	return notices
}

// mirrorNoticeText joins mirror notices one per line for a hook's context,
// with a trailing newline; none gives "".
func mirrorNoticeText(notices []string) string {
	if len(notices) == 0 {
		return ""
	}
	return strings.Join(notices, "\n") + "\n"
}

// writeHookMirrorNotices is the mirror check of a SessionStart hook that
// provisions nothing: it checks every mirror recorded for workspaceRoot (see
// checkRecordedMirrors) and, only when one has a notice (it wasn't healthy,
// or its mirror log couldn't be written), prints a SessionStart payload whose
// whole context is the notices. Claude Code discards the hook's stderr, so
// this is the only place the session learns of either. A healthy workspace
// whose log was written, or one with no mirrors, prints nothing, so the
// session starts exactly as it did before. Nothing here fails the hook.
//
// extra holds what the hook tells a session it made no instance for, printed
// after the mirror notices.
func writeHookMirrorNotices(cmd *cobra.Command, workspaceRoot string, extra ...string) error {
	notices := append(mirrorResultNotices(checkRecordedMirrors(cmd.Context(), workspaceRoot)), extra...)
	if len(notices) == 0 {
		return nil
	}
	var inj sessionStartInjection
	inj.HookSpecificOutput.HookEventName = hookEventSessionStart
	inj.HookSpecificOutput.AdditionalContext = strings.Join(notices, "\n")
	encoded, err := json.Marshal(inj)
	if err != nil {
		return nil
	}
	_, _ = cmd.OutOrStdout().Write(append(encoded, '\n'))
	return nil
}

// checkRecordedMirrors checks and restores the mirrors mirror.Recorded finds
// for workspaceRoot, logging as the hook with the hook's lock wait. With no
// repo list to start from, the borrowers it looks at are every clone on disk
// (hostdir.Clones: two levels under each instance at the root and in kept/,
// half-created ones included), the strict walk (hostdir.StrictClones) is the
// scan that alone can authorize removing a retired store, and each repo's URL
// comes from mirrorRepos. Every result comes back, healthy ones included, so
// the caller sees a healthy mirror whose log write failed. A home it can't
// resolve checks nothing.
func checkRecordedMirrors(ctx context.Context, workspaceRoot string) []mirror.Result {
	if ctx == nil {
		ctx = context.Background()
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	clones := hostdir.Clones(home, workspaceRoot)
	ids := mirror.Recorded(home, workspaceRoot, clones)
	if len(ids) == 0 {
		return nil
	}
	opts := mirror.Options{
		Home:          home,
		WorkspaceRoot: workspaceRoot,
		Instances:     clones,
		Scan:          func() ([]string, error) { return hostdir.StrictClones(home, workspaceRoot) },
		LockWait:      hookMirrorLockWait,
		Command:       mirrorCommandHook,
	}
	// The instances with a state file are read only for a URL the config
	// doesn't give.
	instances, _ := workspace.EnumerateInstances(workspaceRoot)
	return mirror.EnsureHealthy(ctx, opts, mirrorRepos(workspaceRoot, instances, ids))
}

// mirrorRepos gives each of ids the URL a restore clones it from, for a
// caller with no classified repos to hand: the workspace config's, through
// RepoCloneURL, or failing that the URL one of instances recorded for the
// repo in its state. A repo neither names keeps an empty URL, which a restore
// reports as restore-failed rather than guessing one.
func mirrorRepos(workspaceRoot string, instances, ids []string) []mirror.Repo {
	var cfg *config.WorkspaceConfig
	if path, _, err := config.Discover(workspaceRoot); err == nil {
		if res, err := config.Load(path); err == nil {
			cfg = res.Config
		}
	}
	var states []*workspace.InstanceState
	statesLoaded := false
	repos := make([]mirror.Repo, 0, len(ids))
	for _, id := range ids {
		url := ""
		if cfg != nil {
			url = workspace.RepoCloneURL(cfg, id, "", "")
		}
		if url == "" {
			if !statesLoaded {
				for _, inst := range instances {
					if st, err := workspace.LoadState(inst); err == nil {
						states = append(states, st)
					}
				}
				statesLoaded = true
			}
			for _, st := range states {
				if rs, ok := st.Repos[id]; ok && rs.URL != "" {
					url = rs.URL
					break
				}
			}
		}
		repos = append(repos, mirror.Repo{ID: id, URL: url})
	}
	return repos
}

// realDestroyInstance is the production teardown: it force-destroys the
// instance directory, equivalent to `niwa destroy --force <instance>`. It
// validates the directory is a destroyable instance (not a workspace root)
// first. It is wired into destroyInstanceFunc; tests override that variable.
func realDestroyInstance(instancePath string) error {
	// The warnings name trust entries and paths read from the instance's own
	// state, which its agent can write, so each line passes
	// removal.ScrubEvidence on its way to stderr.
	w := removalpass.NewScrubLineWriter(os.Stderr, 400)
	defer w.Flush()
	return destroyInstanceWarningTo(instancePath, w)
}

// destroyInstanceWarningTo is realDestroyInstance writing to w. Plugin-record
// prune and Claude trust withdrawal warnings reach w, so a trust entry left
// behind during reap or dispatch cleanup is never silent; their progress
// lines ("pruned N plugin record(s)") don't, since these teardowns run as a
// side effect of another command, the SessionStart hook among them.
func destroyInstanceWarningTo(instancePath string, w io.Writer) error {
	if err := workspace.ValidateInstanceDir(instancePath); err != nil {
		return err
	}
	root, err := destroyWorkspaceRoot(instancePath)
	if err != nil {
		return err
	}
	return workspace.DestroyInstance(root, instancePath,
		workspace.WithDestroyReporter(workspace.NewWarningReporter(w)))
}

// destroyWorkspaceRoot resolves the workspace root a teardown destroys an
// instance under: the directory holding .niwa/workspace.toml found walking
// up from the instance's parent. DestroyInstance then refuses the destroy
// unless the instance sits directly under that root.
func destroyWorkspaceRoot(instancePath string) (string, error) {
	_, configDir, err := config.Discover(filepath.Dir(filepath.Clean(instancePath)))
	if err != nil {
		return "", fmt.Errorf("refusing to destroy %s: no workspace root found above it: %w", instancePath, err)
	}
	return filepath.Dir(configDir), nil
}

// writeReapKeyEnvFile appends `export NIWA_REAP_KEY='<key>'` to the hook's
// env file, which Claude Code sources into the session's environment. An
// empty path writes nothing, and so does a key that doesn't match
// removalpass.ReapKeyPattern: a value with nothing but letters, digits, '_' and '-' needs
// no escaping inside single quotes, and nothing else is written at all. A
// symlink at the path is refused rather than followed.
func writeReapKeyEnvFile(path, key string) error {
	if path == "" || !removalpass.ValidReapKey(key) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "export %s='%s'\n", config.ReapKeyEnv, key); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
