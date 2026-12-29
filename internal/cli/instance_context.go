package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// instanceContextCmd is the SessionStart hook niwa writes into the instance
// root's settings, registered for the startup, resume, clear and compact
// sources so its facts come back after compaction. It prints the instance's
// layout -- what the directory is, its repos, how worktrees are named -- as
// SessionStart additionalContext. For a dispatched session resuming, cleared
// or compacted, the session's authority block follows the layout. Outside an
// instance it prints nothing. It also reports a start to ConfirmHooks
// (reportStart).
var instanceContextCmd = &cobra.Command{
	Use:           "context",
	Short:         "Internal: print session-start context for an instance root (SessionStart hook)",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		// The payload names the session, which the koto dispatcher
		// correction needs. Read it whole, so the harness never blocks
		// writing to a closed pipe; one that doesn't parse names nothing.
		raw, _ := io.ReadAll(io.LimitReader(cmd.InOrStdin(), guardStdinLimit))
		var payload instanceHookPayload
		_ = json.Unmarshal(raw, &payload)
		// Before anything that can fail: the mark says that the hook ran.
		reportStart(payload.SessionID, payload.Source, launchreg.PlaceFolder)
		return writeInstanceContext(cmd.OutOrStdout(), workspace.HookAnchor(), payload)
	},
}

func init() {
	instanceCmd.AddCommand(instanceContextCmd)
}

// reportStart leaves the mark that niwa's start hook from place ran in this start of
// a session a program holds, for the library's ConfirmHooks to find. Any other
// session has no start's id, as in a dispatched one, or no holder record, and
// gets none. A clear or a compaction is no start. The hook says nothing of a mark
// it can't write, since what it prints can reach the session. ConfirmHooks then
// says that this hook didn't report, but not why, unless the store itself can't
// be trusted.
func reportStart(sessionID, source string, place launchreg.Place) {
	startID := os.Getenv(config.StartIDEnv)
	if !launchreg.ValidStartID(startID) || source != "startup" && source != launchplan.ResumedHookMatcher {
		return
	}
	found, ok, err := workspace.FindInstance(workspace.HookAnchor())
	if err != nil || !ok {
		return
	}
	_ = launchreg.MarkStart(found.WorkspaceRoot, found.Instance, sessionID, startID, place)
}

// writeInstanceContext writes the SessionStart JSON for the instance at or
// above dir, or nothing when dir is in no instance.
//
// A dispatched worker starts at its instance root, so this is the niwa hook
// every one of its session starts runs. When payload names a session with a
// launch record in the instance's workspace, the koto dispatcher correction
// runs here (see correctKotoDispatcher). What it reports goes to a log, never
// into the context (see runHookKotoCorrection). On a resume, clear or compact
// the session's authority block follows the layout, once (see
// hookAuthorityBlock). Neither ever fails the hook.
func writeInstanceContext(w io.Writer, dir string, payload instanceHookPayload) error {
	if dir == "" {
		return nil
	}
	instanceRoot, err := workspace.DiscoverHookInstance(dir)
	if err != nil {
		return nil
	}
	text, err := workspace.BuildRootContext(instanceRoot)
	if err != nil {
		return fmt.Errorf("niwa: error: building session context: %w", err)
	}
	if workspaceRoot, ok := resolveHookWorkspaceRoot(instanceRoot); ok && payload.SessionID != "" {
		if payload.Cwd == "" {
			payload.Cwd = instanceRoot
		}
		runHookKotoCorrection(workspaceRoot, payload)
		if block := hookAuthorityBlock(workspaceRoot, instanceRoot, payload); block != "" {
			text = strings.TrimRight(text, "\n") + "\n\n" + block
		}
	}
	var inj sessionStartInjection
	inj.HookSpecificOutput.HookEventName = hookEventSessionStart
	inj.HookSpecificOutput.AdditionalContext = text
	encoded, err := json.Marshal(inj)
	if err != nil {
		return fmt.Errorf("niwa: error: encoding session context: %w", err)
	}
	_, err = fmt.Fprintln(w, string(encoded))
	return err
}

// authorityRedeliverySources are the SessionStart sources after which a
// dispatched session's context no longer holds the authority block its
// launch prompt carried: a resumed session, a cleared one and a compacted
// one. A startup gets the block from the launch prompt itself, so the hook
// adds nothing then.
var authorityRedeliverySources = map[string]bool{"resume": true, "clear": true, "compact": true}

// unreadableAuthorityBlock is the block that says the grant couldn't be
// read and names niwa authority check: what a dispatched session gets when
// its answer can't be resolved. It is rendered once, so the recovery path
// renders nothing. The reason passed is only a placeholder: a record-unusable
// answer's block says the grant couldn't be read and prints no reason.
var unreadableAuthorityBlock = authority.RenderBlock(authority.CheckRecordUnusable("", authority.ReasonRecordMalformed, nil), "")

// resolveHookAuthority answers `niwa authority check` for sessionID in the
// instance at instanceRoot, through the lookup the command makes: the
// instance found as check finds it, then check's own authcheck.Bind with niwa's
// reader, resolved now, so the two can't drift apart. It is a seam so a test
// can make the lookup fail or panic.
var resolveHookAuthority = func(sessionID, instanceRoot string) (authority.CheckDoc, error) {
	found, ok, err := workspace.FindInstance(instanceRoot)
	if err != nil {
		return authority.CheckDoc{}, err
	}
	if !ok {
		return authority.CheckDoc{}, fmt.Errorf("%s is in no instance of a niwa workspace", instanceRoot)
	}
	reads := authcheck.NewBindReader()
	reads.Find = config.Discover
	doc, err := authcheck.Bind(sessionID, found, nil, reads)
	if err != nil {
		return authority.CheckDoc{}, readError("%v", err)
	}
	return doc, nil
}

// hookMappedDispatch is the dispatch sessionID's session mapping names, when
// dispatch wrote that mapping: the mapping the check binds through, read by
// the reader it reads with. A session with no mapping of its own is tied to
// the dispatch of the session it resumes under a new id, through the tie the
// check follows too (removalpass.ResumedTie). ok is false for a session neither names,
// a mapping a hook wrote included, and for any read that fails.
func hookMappedDispatch(workspaceRoot, instanceRoot, sessionID string) (string, bool) {
	m, err := removalpass.AuthorityReadSessionMapping(workspaceRoot, sessionID)
	if err == nil {
		if m.Origin == workspace.MappingOriginDispatch && m.DispatchID != "" {
			return m.DispatchID, true
		}
		return "", false
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if _, rm, ok := removalpass.ResumedTie(sessionID, workspace.CanonicalPath(instanceRoot), workspaceRoot); ok && rm.DispatchID != "" {
		return rm.DispatchID, true
	}
	return "", false
}

// hookLaunchStore reads what the launch store under workspaceRoot holds for
// sessionID. held is true when the store has an entry for the session: the
// file of dispatchID, the dispatch its mapping names ("" for none), whether
// or not it reads, or else a readable record that names the session.
// unreadable is true when that dispatch's file is there but can't be read as
// its record, or when the store can't be listed. A file that doesn't parse
// is the session's only when it is dispatchID's: the store names its files
// by dispatch id and nothing inside a broken one can be trusted, so without
// a mapping it is nobody's. It is a seam so a test can make the read panic.
var hookLaunchStore = func(workspaceRoot, sessionID, dispatchID string) (held, unreadable bool) {
	if dispatchID != "" {
		_, err := workspace.ReadLaunchRecordChecked(workspaceRoot, dispatchID)
		if err == nil {
			return true, false
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return true, true
		}
	}
	entries, err := workspace.ListLaunchRecords(workspaceRoot)
	if err != nil {
		return false, true
	}
	for _, e := range entries {
		if e.Err == nil && e.Record.SessionID == sessionID {
			return true, false
		}
	}
	return false, false
}

// hookAuthorityBlock is the authority block the instance-root hook hands a
// dispatched session back on a resume, clear or compact, "" for none.
//
// Only a dispatched session gets one, and only on those sources: a startup,
// an unknown source and a payload with no valid session id get nothing. A
// session is dispatched here when its dispatch-written session mapping names
// a dispatch (or it resumes, under a new id, a session whose mapping does;
// see hookMappedDispatch), or when the launch store holds an entry for it
// (see hookLaunchStore). A session with neither, a person's chat at the
// instance root among them, gets nothing.
//
// When the session's launch record is there but doesn't read, or the store
// can't be listed, a dispatched session gets the block saying the grant
// couldn't be read. Otherwise the block is rendered from the answer the
// check gives the session now, with the permission mode that answer reads
// from the launch record, so it is the block the launch delivered with
// whatever has changed since. A not-dispatched answer gets no block. A
// record-unusable answer gets the can't-read block, and so does a lookup
// that fails or panics. The mapping is read before the launch store, so a
// panic in the store read, once the mapping has named a dispatch, gives the
// can't-read block too: a dispatched session is never left with nothing to
// go on. A panic before anything has named the session dispatched gives no
// block. No panic fails the hook, and nothing but the check's own answer
// ever renders a bound block.
//
// A resume that follows a retask wake which carried the block in its prompt
// gets nothing: the wake left a fresh marker (see wakeAuthorityWindow), which
// this resume consumes, so a Claude Code build that fires the hook on the
// wake hands the session the block once, not twice. A clear or compact never
// reads the marker.
func hookAuthorityBlock(workspaceRoot, instanceRoot string, payload instanceHookPayload) string {
	if !authorityRedeliverySources[payload.Source] || !workspace.ValidSessionID(payload.SessionID) {
		return ""
	}
	if payload.Source == "resume" && workspace.TakeWakeAuthority(workspaceRoot, payload.SessionID, time.Now(), wakeAuthorityWindow) {
		return ""
	}
	return sessionAuthorityBlock(workspaceRoot, instanceRoot, payload.SessionID)
}

// wakeAuthorityWindow is how long after a retask wake carried the block a
// resume hook still takes the wake's marker as its own. The hook runs as the
// woken session starts, seconds after the wake; past the window the marker
// is stale, and the resume gets the block from the hook. It is short so a
// later resume that isn't the wake's (a person's own claude --resume) loses
// nothing.
const wakeAuthorityWindow = 2 * time.Minute

// sessionAuthorityBlock is the authority block for the session sessionID in
// the instance at instanceRoot, as the instance-root hook hands it back and
// a Claude Code retask wake puts it ahead of its task: "" for a session
// that isn't dispatched. The rules are hookAuthorityBlock's.
func sessionAuthorityBlock(workspaceRoot, instanceRoot, sessionID string) (block string) {
	if !workspace.ValidSessionID(sessionID) {
		return ""
	}
	dispatched := false
	defer func() {
		if recover() != nil {
			block = ""
			if dispatched {
				block = unreadableAuthorityBlock
			}
		}
	}()
	// The mapping comes first and sets the flag before the store is read,
	// so the recovery above hands a mapped session the can't-read block
	// whatever the store read does.
	dispatchID, mapped := hookMappedDispatch(workspaceRoot, instanceRoot, sessionID)
	dispatched = mapped
	held, unreadable := hookLaunchStore(workspaceRoot, sessionID, dispatchID)
	if !dispatched && !held {
		return ""
	}
	dispatched = true
	if unreadable {
		return unreadableAuthorityBlock
	}
	doc, err := resolveHookAuthority(sessionID, instanceRoot)
	if err != nil {
		return unreadableAuthorityBlock
	}
	if doc.State == authority.StateNotDispatched {
		return ""
	}
	return authority.RenderBlock(doc, authority.AnswerPermissionMode(doc))
}
