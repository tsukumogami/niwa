package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	watchDecideCmd.Flags().Bool("json", false, "print the decision as one niwa.watch.decide/v1 JSON document")
	watchDecideCmd.SetFlagErrorFunc(usageFlagError("watch decide", "json"))
	watchCmd.AddCommand(watchDecideCmd)
}

// watchDecideCmd closes a staged document session: the developer accepts or
// discards the draft it wrote. It is the one way a staged document's
// acceptance question is answered. The developer may run it, and so may the
// one eligible coordinator the staged record names, with dispatcher
// authority (classifyDecideCaller); every other session is refused.
var watchDecideCmd = &cobra.Command{
	Use:   "decide <handle> accept|discard",
	Short: "Accept or discard the draft a staged document session wrote",
	Long: `Accept or discard the draft a staged document session wrote, and end the
session.

The handle is the one niwa watch printed when it staged the document.
decide checks the session's koto store and its instance, stops the
session, checks them again, copies the store into a deciding/ directory
beside it and renames that to decided/ once every check of the copy has
passed. There it records the decision and the answer to the session's
acceptance question with koto. For accept, the instance clone's docs/ tree
is exported to ~/.niwa/w-<key>/watch-drafts/<handle>/ first. live/ is sealed
read-only afterwards.

An interrupted decide is finished only by the verb it recorded, and an
accept only with its export in place. Any other call changes nothing, names
the recorded outcome and says what to do.

The developer may decide, and so may the eligible coordinator, when the
staged record names one: the dispatcher of the one dispatched session whose
clone has the head branch of the merged pull request that accepted the
document checked out at that pull request's head commit, as niwa
authority check binds it. The session that wrote the document can't decide;
only its dispatcher can.
decide refuses a process inside a staged session or its instance, and any
other session a niwa launch started. It refuses a caller with no controlling
terminal too, unless the account's ~/.config/niwa/config.toml lists "watch
decide" in [global] unattended_person_commands, under the same rules as
destroy: see niwa destroy --help.

decide never runs git or an agent in the staged instance, and neither
should you: publish the exported draft from your own clone.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(2)(cmd, args); err != nil {
			jsonOut, _ := cmd.Flags().GetBool("json")
			return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), "watch decide", decideRequest(args),
				&usageRefusal{err: usageError("niwa: error: watch decide: %v", err)})
		}
		return nil
	},
	RunE: runWatchDecide,
}

func decideRequest(args []string) map[string]string {
	req := map[string]string{}
	if len(args) > 0 {
		req["handle"] = args[0]
	}
	if len(args) > 1 {
		req["verb"] = args[1]
	}
	return req
}

// The decide refusal words. busy is the existing word for a lock held by
// another niwa command.
const (
	decideNotEligible     = "not-eligible"
	decideNotWaiting      = "not-waiting"
	decideStopUnconfirmed = "stop-unconfirmed"
	decideStoreTampered   = "store-tampered"
	decideStagedEarlier   = "staged-earlier"
	decideCopyLimit       = "copy-limit"
	decideKotoFailed      = "koto-failed"
	decideAlreadyDecided  = "already-decided"
	decideBusy            = "busy"
	decideFailed          = "failed"
)

// decideRefusal is a decide refusal: its word is the niwa.refusal/v1 reason.
type decideRefusal struct {
	Word, Detail string
}

func (e *decideRefusal) Error() string {
	return fmt.Sprintf("niwa watch decide: %s: %s", e.Word, e.Detail)
}

func (e *decideRefusal) RefusalReason() string { return e.Word }
func (e *decideRefusal) RefusalDetail() string { return e.Detail }

func refuseDecide(word, format string, args ...any) error {
	return &decideRefusal{Word: word, Detail: fmt.Sprintf(format, args...)}
}

// decideWord is the refusal word err carries, or "" for none.
func decideWord(err error) string {
	var r *decideRefusal
	if errors.As(err, &r) {
		return r.Word
	}
	return ""
}

// decideCallerAnswer is the caller's authority answer in niwa authority
// check's words. SessionID is the session a bound answer binds the caller
// to, empty on every other answer.
type decideCallerAnswer struct {
	State     authority.CheckState
	Reason    string
	Detail    string
	SessionID string
}

// decideCaller is who passed the caller check: the developer, or the
// staged record's eligible coordinator. It gives the decision's decider,
// authority and run mode.
type decideCaller struct {
	Coordinator *watch.EligibleCoordinator
}

// developerCaller is the developer at a terminal.
var developerCaller = decideCaller{}

// Decider is koto's --by value: person:owner for the developer, and
// person:<session> for a coordinator, its session name when it has one.
// The person: form for a coordinator is deliberate and documented in
// docs/guides/watch-reviews.md: the decision is recorded in the staged
// handle's koto store, not in the coordinator's own session, and its
// Authority (dispatcher:<id>) is what marks the decider as a session rather
// than the owner. Changing the form changes what readers of decided/ see.
func (c decideCaller) Decider() string {
	if c.Coordinator == nil {
		return "person:owner"
	}
	if c.Coordinator.SessionName != "" && kotoArgForm.MatchString(c.Coordinator.SessionName) {
		return "person:" + c.Coordinator.SessionName
	}
	return "person:" + c.Coordinator.SessionID
}

// Authority is the authority the decider holds: owner for the developer,
// dispatcher:<dispatch id> for a coordinator, the dispatch of the session
// whose branch became the merged pull request that accepted the document.
func (c decideCaller) Authority() string {
	if c.Coordinator == nil {
		return "owner"
	}
	return "dispatcher:" + c.Coordinator.DispatchID
}

// RunMode is koto's --run-mode: a coordinator is a session nobody attends.
func (c decideCaller) RunMode() string {
	if c.Coordinator == nil {
		return "attended"
	}
	return "unattended"
}

// who names the decider in a decision's reason.
func (c decideCaller) who() string {
	if c.Coordinator == nil {
		return "the developer"
	}
	return "coordinator " + strings.TrimPrefix(c.Decider(), "person:")
}

// The seams decide's outside effects go through, so a test drives every
// refusal without a session, a process table or koto.
var (
	decideCallerAuthority = realDecideCallerAuthority
	// decideStagedAncestry walks this process's ancestors for one started
	// with the staged-session marker, so a command a staged session runs
	// through a wrapper that dropped the variable is still caught.
	decideStagedAncestry = func() callerplace.AncestryVerdict {
		return callerplace.EnvAncestry(config.StagedSessionEnv)
	}
	decideListProcesses = func(ctx context.Context, root, home string) *removal.Listing {
		return removal.NewEnv(root, home, os.Getenv("PATH")).ListProcesses(ctx)
	}
	decideKillGroup = func(pgid int) error { return syscall.Kill(-pgid, syscall.SIGKILL) }
	decideKillPID   = func(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }
	decideGetpgid   = syscall.Getpgid
	decideRunKoto   = runKotoFixed
	decideNow       = func() time.Time { return timeNow() }
	decideLockWait  = 60 * time.Second
	decideLockPoll  = 500 * time.Millisecond
	// decideStopSettle is the pause between a kill and the next listing;
	// decideStopRounds the kills tried before the stop is unconfirmed.
	decideStopSettle = 500 * time.Millisecond
	decideStopRounds = 5
)

func runWatchDecide(cmd *cobra.Command, args []string) error {
	handle, verb := args[0], args[1]
	jsonOut, _ := cmd.Flags().GetBool("json")
	out := cmd.OutOrStdout()
	refuse := func(err error) error {
		return emitRefusalIfJSON(jsonOut, out, "watch decide", decideRequest(args), err)
	}
	if verb != "accept" && verb != "discard" {
		return refuse(&usageRefusal{err: usageError("niwa: error: watch decide: the verb is accept or discard, not %q", verb)})
	}
	// The handle is checked before it is joined into any path or any file
	// is read.
	if !watch.ValidDocumentHandle(handle) {
		return refuse(&usageRefusal{err: usageError("niwa: error: watch decide: %q isn't a handle niwa mints for a staged document", handle)})
	}
	cwd, err := os.Getwd()
	if err != nil {
		return refuse(fmt.Errorf("niwa watch decide: getting the working directory: %w", err))
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return refuse(fmt.Errorf("niwa watch decide: classifying the working directory: %w", err))
	}
	if class.WorkspaceRoot == "" {
		return refuse(fmt.Errorf("niwa watch decide: not inside a niwa workspace"))
	}
	home, err := watchHomeDir()
	if err != nil {
		return refuse(err)
	}
	// Human lines go to standard error under --json, so standard output
	// holds the one document.
	human := out
	if jsonOut {
		human = cmd.ErrOrStderr()
	}
	d := &decideRun{
		ctx: cmd.Context(), out: human, errOut: cmd.ErrOrStderr(),
		root: class.WorkspaceRoot, home: home, cwd: cwd, handle: handle, verb: verb,
	}
	if d.ctx == nil {
		d.ctx = context.Background()
	}
	dec, err := d.run()
	if err != nil {
		return refuse(d.withSeedCause(err))
	}
	if jsonOut {
		return clidoc.Encode(out, newWatchDecideDoc(dec))
	}
	return nil
}

// decideRun is one decide.
type decideRun struct {
	ctx         context.Context
	out, errOut io.Writer
	root, home  string
	cwd         string
	handle      string
	verb        string

	// caller is who passed the caller check.
	caller decideCaller

	rec      watch.StagedRecord
	store    watch.KotoStore
	koto     string
	scratch  string
	workflow string
	export   string
}

func (d *decideRun) run() (*watch.DocumentDecision, error) {
	// Step 1: the caller, then the pass lock, held until the decided mark.
	// The record is read here only for the coordinator it names; one that
	// can't be read names none, and loadRecord refuses it under the lock.
	var coord *watch.EligibleCoordinator
	if pre, err := watch.LoadStagedRecord(d.root, d.handle); err == nil {
		coord = pre.EligibleCoordinator
	}
	caller, err := decideCallerCheck(d.root, d.cwd, coord)
	if err != nil {
		return nil, err
	}
	d.caller = caller
	release, err := takeDecideLock(d.home, d.root, d.handle)
	if err != nil {
		return nil, err
	}
	defer release()

	if err := d.loadRecord(); err != nil {
		return nil, err
	}
	// A coordinator passed on the record as read before the lock; it must
	// still be the one the record names.
	if c := d.caller.Coordinator; c != nil {
		if now := d.rec.EligibleCoordinator; now == nil || *now != *c {
			return nil, refuseDecide(decideNotEligible, "the record for %s no longer names this session as its eligible coordinator", d.handle)
		}
	}
	// A deciding/ is an unfinished copy an interrupted run left. No decision is
	// ever recorded in it, so it goes whatever this run does next.
	if err := os.RemoveAll(d.store.Deciding()); err != nil {
		return nil, fmt.Errorf("niwa watch decide: removing the unfinished %s: %w", d.store.Deciding(), err)
	}
	if err := d.resolveKoto(); err != nil {
		return nil, err
	}
	defer os.RemoveAll(d.workflow)

	// A decided/ left by an earlier run: finish it when it holds the
	// decision, start fresh when it doesn't, and touch nothing when niwa can't
	// tell.
	decided := d.store.Decided()
	fi, err := os.Lstat(decided)
	switch {
	case err == nil && !fi.IsDir():
		return nil, refuseDecide(decideStoreTampered, "%s isn't a directory", decided)
	case err == nil:
		listed, found, err := d.listedDecision(decided)
		if err != nil {
			return nil, refuseDecide(decideKotoFailed, "niwa can't tell whether a decision is already recorded in %s: %v; nothing was removed, stopped or recorded; fix that and run niwa watch decide %s %s again", decided, err, d.handle, d.verb)
		}
		if found {
			return nil, d.finish(listed)
		}
		if d.rec.Decided != nil {
			return nil, fmt.Errorf("niwa watch decide: the record for %s says it was decided, but %s holds no decision; nothing is redone", d.handle, decided)
		}
		if err := os.RemoveAll(decided); err != nil {
			return nil, fmt.Errorf("niwa watch decide: removing the unfinished %s: %w", decided, err)
		}
	case errors.Is(err, fs.ErrNotExist):
		if d.rec.Decided != nil {
			return nil, fmt.Errorf("niwa watch decide: the record for %s says it was decided, but %s is missing; nothing is redone", d.handle, decided)
		}
	default:
		return nil, fmt.Errorf("niwa watch decide: reading %s: %w", decided, err)
	}
	// An export with no recorded decision is an unfinished run's.
	if err := os.RemoveAll(d.export); err != nil {
		return nil, fmt.Errorf("niwa watch decide: removing the unfinished export %s: %w", d.export, err)
	}

	// Step 2: what is decided, from niwa's own record only.
	fmt.Fprintf(d.out, "niwa watch decide: %s %s/%s:%s at %s (handle %s)\n",
		d.verb, d.rec.Owner, d.rec.Repo, d.rec.Path, d.rec.Commit, d.handle)

	// Step 3: the session must be waiting on its question.
	q, err := d.waitingCheck()
	if err != nil {
		return nil, err
	}

	// Step 4: the tamper check, before anything changes the session. While
	// the session runs, a pass here proves nothing about the copy taken
	// later, but tampering it finds is tampering: the decide is refused with
	// the session still running.
	if err := d.tamperCheck(); err != nil {
		return nil, withSessionNote(err, decideNoteLeftRunning)
	}

	// Step 5: stop the session and confirm nothing of it is left.
	if err := d.stop(); err != nil {
		return nil, err
	}

	// Steps 6 to 9 run on the stopped session. A refusal there removes what
	// this run made, leaves the record as it was, and says the session was
	// stopped.
	dec, err := d.decideStopped(q, decided)
	if err != nil {
		return nil, withSessionNote(err, decideNoteStopped)
	}

	// Step 10: the mark, then the pins and the seal.
	d.rec.Decided = dec
	if err := watch.SaveStagedRecord(d.root, d.rec); err != nil {
		return nil, fmt.Errorf("niwa watch decide: the decision %s is recorded, but the staged record couldn't be marked (%v); run niwa watch decide %s %s again to finish", dec.DecisionID, err, d.handle, d.verb)
	}
	d.pinAndSeal(dec.Raiser)
	// This run stopped the session, so its settings file goes now, unless the
	// instance is protected. A run that only finishes an earlier one (finish)
	// stops nothing and leaves the file.
	removeLaunchSettings(d.rec.InstancePath)
	d.report(dec)
	return dec, nil
}

// The notes a refusal carries about the session it leaves behind.
const (
	decideNoteLeftRunning = "the session was left running and nothing was recorded"
	decideNoteStopped     = "the session was stopped before this refusal, and its record is unchanged"
)

// withSessionNote adds note to err: a refusal keeps its word, with the note
// at the end of its detail.
func withSessionNote(err error, note string) error {
	var r *decideRefusal
	if errors.As(err, &r) {
		return &decideRefusal{Word: r.Word, Detail: r.Detail + "; " + note}
	}
	return fmt.Errorf("%w; %s", err, note)
}

// withSeedCause adds the cause to a store-tampered refusal of a session whose
// koto store has no config seed: such a store was staged by a niwa older than
// the seed, and discarding it is the one thing that helps, as watch open and
// the pass say. The refusal keeps its word and its detail; any other error,
// and a refusal of a seeded store, is returned as it is.
//
// It wraps the whole of run, so it tags both tamper checks: the one before
// the stop and the one decideStopped makes after it. The cause is still true
// after the stop. HasSeed reads only whether live/ holds the seed, the stop
// writes nothing to the store, and niwa never seeds an existing store, so a
// store with no seed before the stop has none after it, and discarding it is
// still what clears it. The session note decideStopped adds comes first in
// the detail, so the refusal still says the session was stopped.
func (d *decideRun) withSeedCause(err error) error {
	var r *decideRefusal
	if !errors.As(err, &r) || r.Word != decideStoreTampered || d.store.Live == "" || d.store.HasSeed() {
		return err
	}
	return &decideRefusal{Word: r.Word, Detail: r.Detail + "; " + d.store.UnseededStoreReason()}
}

// decideStopped is the part of a decide that runs once the session is
// stopped: the tamper check again, now on a store and an instance nothing
// can write, then the copy, the export for accept, and the decision and the
// answer in decided/. Until the decision is recorded, any error removes
// deciding/, decided/ and the export, and the staged record is never written
// here.
func (d *decideRun) decideStopped(q openQuestion, decided string) (*watch.DocumentDecision, error) {
	recorded := false
	defer func() {
		if !recorded {
			_ = os.RemoveAll(d.store.Deciding())
			_ = os.RemoveAll(decided)
			_ = os.RemoveAll(d.export)
		}
	}()

	// Step 6: the tamper check, on the stopped session.
	if err := d.tamperCheck(); err != nil {
		return nil, err
	}
	// Step 7: the copy, and the export for accept.
	if err := d.copyDecided(q); err != nil {
		return nil, err
	}
	if d.verb == "accept" {
		if err := d.exportDraft(); err != nil {
			return nil, err
		}
	}
	// Steps 8 and 9: the decision and the answer, in decided/.
	dec, err := d.record(q)
	if err != nil {
		return nil, err
	}
	recorded = true
	return dec, nil
}

// decideCallerCheck refuses every caller but the developer and the staged
// record's eligible coordinator, in the design's order: a staged session or
// a process in a staged instance, then any session a niwa launch started
// that isn't the coordinator. It fails closed: the developer is only a
// caller niwa authority check positively finds belongs to no session.
func decideCallerCheck(root, cwd string, coord *watch.EligibleCoordinator) (decideCaller, error) {
	if f := stagedCaller(root, cwd); f != nil {
		return decideCaller{}, refuseDecide(decideNotEligible, "%s", decideStagedCallerDetail(f))
	}
	ans, err := decideCallerAuthority(root, cwd)
	return classifyDecideCaller(ans, err, coord)
}

// decideWorksFrom is where decide works, for a caller it refuses.
const decideWorksFrom = "decide works from a plain terminal outside any agent session"

// decideStagedCallerDetail words decide's refusal of a staged caller.
func decideStagedCallerDetail(f *stagedCallerFinding) string {
	switch f.part {
	case stagedCallerMarked:
		return fmt.Sprintf("this runs in a staged session (%s is set); only the developer or the eligible coordinator decides", config.StagedSessionEnv)
	case stagedCallerAncestor:
		return fmt.Sprintf("an ancestor of this process is a staged session (%s); only the developer or the eligible coordinator decides", f.detail)
	case stagedCallerInInstance:
		return fmt.Sprintf("the working directory is inside the staged instance %s; run decide from a terminal outside it", f.detail)
	case stagedCallerUnreadable:
		return f.detail + "; " + decideWorksFrom
	}
	return f.detail
}

// classifyDecideCaller lets through a caller that belongs to no session
// (not-dispatched with reason no-mapping) as the developer, and a caller
// bound to the record's eligible coordinator as that coordinator. Every
// other answer, an error included, is not-eligible: a bound session that
// isn't the coordinator, or any bound session when the record names none,
// can't pass as the developer.
func classifyDecideCaller(ans decideCallerAnswer, err error, coord *watch.EligibleCoordinator) (decideCaller, error) {
	if err != nil {
		return decideCaller{}, refuseDecide(decideNotEligible, "niwa can't tell whether this is the developer (%v); %s", err, decideWorksFrom)
	}
	if ans.State == authority.StateNotDispatched && ans.Reason == authority.ReasonNoMapping {
		return developerCaller, nil
	}
	switch {
	case ans.State == authority.StateBound && usableCoordinator(coord) && ans.SessionID == coord.SessionID:
		c := *coord
		return decideCaller{Coordinator: &c}, nil
	case ans.State == authority.StateBound && usableCoordinator(coord):
		return decideCaller{}, refuseDecide(decideNotEligible, "this runs in a session a niwa launch started that isn't the eligible coordinator (%s); only the developer or the eligible coordinator decides, and %s", ans.State, decideWorksFrom)
	case ans.State == authority.StateBound || ans.State == authority.StateRecordUnusable:
		return decideCaller{}, refuseDecide(decideNotEligible, "this runs in a session a niwa launch started (%s); only the developer decides, and %s", ans.State, decideWorksFrom)
	case ans.State == authority.StateNotDispatched && ans.Reason == authority.ReasonHookMapping:
		return decideCaller{}, refuseDecide(decideNotEligible, "this runs in a session niwa provisioned an instance for (not-dispatched, hook-mapping); %s", decideWorksFrom)
	case ans.State == authority.StateNotDispatched && ans.Reason == authority.ReasonWatchMapping:
		return decideCaller{}, refuseDecide(decideNotEligible, "this runs in a niwa watch review session (not-dispatched, watch-mapping); %s", decideWorksFrom)
	}
	reason := string(ans.State)
	if ans.Reason != "" {
		reason += ", " + ans.Reason
	}
	return decideCaller{}, refuseDecide(decideNotEligible, "the caller check answered %s, not a terminal outside any session; %s", reason, decideWorksFrom)
}

// usableCoordinator reports whether a record's eligible coordinator has
// the session id and dispatch id forms niwa writes; any other names none.
func usableCoordinator(c *watch.EligibleCoordinator) bool {
	return c != nil && authority.ValidSessionID(c.SessionID) && authority.ValidDispatchID(c.DispatchID)
}

// realDecideCallerAuthority answers who the caller is, by the same checks
// inside an instance as at the workspace root (decideCallerAtRoot). A plain
// terminal is the developer's in both places. Inside an instance a caller
// with a session id is also checked against it as niwa authority check would,
// and both have to name the same session: the answer is then the instance's,
// or, for an id it has no mapping for, the root's. A caller the two place
// differently, or that either can't place, is an error.
func realDecideCallerAuthority(root, cwd string) (decideCallerAnswer, error) {
	c := readCallerSession(callerLaunchSpec(claudeLaunchSpec(), os.Getenv), os.Getenv)
	_, inInstance, err := workspace.FindInstance(cwd)
	if err != nil {
		return decideCallerAnswer{}, err
	}
	if !inInstance {
		ans, _, err := decideCallerAtRoot(root, c, false)
		return ans, err
	}
	id := c.ID()
	var inside decideCallerAnswer
	if id != "" {
		doc, err := checkSession(id, cwd, nil)
		if err != nil {
			return decideCallerAnswer{}, err
		}
		inside = decideCallerAnswer{State: doc.State, Reason: doc.Reason}
		if doc.State == authority.StateBound {
			inside.SessionID = id
		}
		if inside.Reason == authority.ReasonWatchMapping {
			// Refused by decide and by niwa watch review whatever else is
			// true of it, so there is nothing to settle.
			return inside, nil
		}
	}
	atRoot, caller, err := decideCallerAtRoot(root, c, true)
	switch {
	case err != nil:
		return decideCallerAnswer{}, err
	case id == "" && caller != "":
		return decideCallerAnswer{}, errors.New("this runs in an agent session whose id niwa can't read")
	case id == "":
		return atRoot, nil
	}
	mapped := inside.State != authority.StateNotDispatched || inside.Reason != authority.ReasonNoMapping
	switch {
	case caller == "" && mapped:
		return decideCallerAnswer{}, fmt.Errorf("the session variable names session %s, and no caller key, session record or agent process shows that it's the one calling", id)
	case caller != "" && caller != id && !(caller == c.RecordID && c.resumedAs(id)):
		if c.Key != "" {
			return decideCallerAnswer{}, fmt.Errorf("the caller key names session %s and the calling session's variables name %s, so niwa can't tell which session is calling", caller, id)
		}
		return decideCallerAnswer{}, errCallerDisagrees
	case mapped:
		return inside, nil
	}
	return atRoot, nil
}

// errCallerDisagrees is the refusal of a caller whose parts don't name one
// session.
var errCallerDisagrees = errors.New("the calling session's variables and record don't agree on which session is calling")

// unknownCallerKeyError is the refusal of a caller key of the form dispatch
// mints that no session mapping of the workspace records. The key may name a
// session of another workspace, so niwa watch review looks there too.
type unknownCallerKeyError struct{ reason string }

func (e *unknownCallerKeyError) Error() string { return e.reason }

// noTerminalCallerError is the refusal of a caller marked only by having no
// terminal: no agent variable or caller key is set, and the processes above
// it can be read and hold no agent. niwa watch review lets it through.
type noTerminalCallerError struct{ reason string }

func (e *noTerminalCallerError) Error() string { return e.reason }

// decideCallerAtRoot settles the caller c, and names its session, or "" for
// the developer's terminal. atRoot reads the caller, and unlike dispatch, a
// caller it can't tell isn't taken as the developer: no agent
// variable, caller key or agent ancestor, and a controlling terminal, is the
// developer's; a caller key naming a dispatched session is that session; and
// a session record with no key is looked up in the session mappings, and the
// nearest claude process above niwa has to run that session
// (keylessCallerRuns), except for a review's own, which is refused whatever
// runs it. A caller marked only by having no terminal is the developer's when
// the account's machine config lists watch decide. Anything niwa can't verify
// is an error.
//
// Inside an instance a chat with no record of its own is taken by its session
// variable, held to the same process check.
func decideCallerAtRoot(root string, c callerSession, inInstance bool) (ans decideCallerAnswer, caller string, err error) {
	c = c.atRoot(root).attended(os.Stderr, "watch decide", root, unattendedRoute("watch decide"))
	id := c.RecordID
	if inInstance && c.RecordDir == "" {
		id = c.ID()
	}
	switch {
	case !c.RootAgent:
		return decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}, "", nil
	case c.KeySession != "" && inInstance && c.RecordID != "" && c.RecordID != c.KeySession:
		return ans, "", fmt.Errorf("the caller key names session %s and the calling session's record names %s, so niwa can't tell which session is calling", c.KeySession, c.RecordID)
	case c.KeySession != "":
		return decideCallerAnswer{State: authority.StateBound, Detail: "the caller key names session " + c.KeySession, SessionID: c.KeySession}, c.KeySession, nil
	case c.Unattended:
		return ans, "", &noTerminalCallerError{unsettledReason(c)}
	case c.Key != "" && callerKeyUnknown(root, c.Key):
		return ans, "", &unknownCallerKeyError{unsettledReason(c)}
	case c.Key != "" || c.Marker == "":
		return ans, "", errors.New(unsettledReason(c))
	case c.RecordDir == "" && id == "":
		return ans, "", errors.New("the calling session has no session record niwa can check it by")
	case c.RecordElsewhere || id == "" || (c.Var != "" && c.Var != id && !c.resumedAs(c.Var)):
		return ans, "", errCallerDisagrees
	}
	m, err := workspace.ReadSessionMapping(root, id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		ans = decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}
	case err != nil:
		return ans, "", err
	case m.Origin == workspace.MappingOriginDispatch:
		ans = decideCallerAnswer{State: authority.StateBound, Detail: "a dispatch mapping names session " + id, SessionID: id}
	case m.Origin == workspace.MappingOriginWatch:
		// Refused whichever process runs it.
		return decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonWatchMapping}, id, nil
	default:
		ans = decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonHookMapping}
	}
	if err := keylessCallerRuns(root, c, id, ans.State == authority.StateBound); err != nil {
		return decideCallerAnswer{}, "", err
	}
	return ans, id, nil
}

// unsettledReason is why c can't be placed, without the advice for a dispatch
// that atRoot's reasons end in. decide and niwa watch review say their own.
func unsettledReason(c callerSession) string {
	return strings.TrimSuffix(c.RootReason, "; "+callerWayOut)
}

// callerKeyUnknown reports whether key has the form dispatch mints and no
// session mapping under root records it. Mappings that can't be listed, or
// that record it more than once, don't make it unknown.
func callerKeyUnknown(root, key string) bool {
	hash := callerplace.KeyHash(key)
	if hash == "" {
		return false
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return false
	}
	for _, m := range mappings {
		if m.CallerKeySHA256 == hash {
			return false
		}
	}
	return true
}

// keylessCallerRuns checks that the nearest claude process above niwa runs
// session id, or the one c's record says it was resumed as, and otherwise
// says what niwa found. The process's own session record names what it runs.
// A dispatched session may also be placed as niwa stop places one started
// before caller keys, whose processes carry marks NearestSessionRecord
// refuses.
func keylessCallerRuns(root string, c callerSession, id string, dispatched bool) error {
	runs, noProcStart, ok := callerplace.NearestSessionRecord()
	if ok && (runs == id || c.resumedAs(runs)) {
		return nil
	}
	if dispatched && callerplace.PlaceWithSessionRecord(root).Session == id {
		return nil
	}
	why := "no claude process above it has a session record niwa can read"
	switch anc := callerplace.Ancestry(); {
	case ok:
		why = "the claude process above it runs another session"
	case noProcStart:
		why = callerplace.EvidenceNoProcStart
	case anc.Verdict == callerplace.AncestryUnknown:
		why = "the processes above it can't be read: " + anc.Detail
	}
	return fmt.Errorf("the calling session's variables name session %s and niwa can't confirm it (%s)", id, why)
}

// takeDecideLock takes the workspace's pass lock, waiting up to
// decideLockWait for a running pass. Still held after that is busy; a
// platform without the lock is failed, since decide never runs unlocked.
func takeDecideLock(home, root, handle string) (func(), error) {
	holder := watch.DecideLockHolder(handle, os.Getpid(), decideNow())
	deadline := time.Now().Add(decideLockWait)
	for {
		release, err := watch.TakePassLockAs(home, root, holder)
		if err == nil {
			return release, nil
		}
		if errors.Is(err, filelock.ErrLockUnsupported) {
			return nil, refuseDecide(decideFailed, "this platform has no file lock, and decide never runs without the pass lock")
		}
		if !errors.Is(err, filelock.ErrLockHeld) {
			return nil, fmt.Errorf("niwa watch decide: taking the pass lock: %w", err)
		}
		if !time.Now().Before(deadline) {
			return nil, refuseDecide(decideBusy, "another niwa command holds this workspace's watch lock (%s); nothing was recorded, try again once it finishes", watch.HolderFromLockError(err))
		}
		time.Sleep(decideLockPoll)
	}
}

// loadRecord loads the staged record and checks it names this handle's
// store and session, as niwa names them.
func (d *decideRun) loadRecord() error {
	rec, err := watch.LoadStagedRecord(d.root, d.handle)
	if err != nil {
		return fmt.Errorf("niwa watch decide: no staged document session %s: %w", d.handle, err)
	}
	store, err := watch.NewKotoStore(d.home, d.root, watch.DeveloperKotoHome(os.Getenv, d.home), d.handle)
	if err != nil {
		return fmt.Errorf("niwa watch decide: %w", err)
	}
	switch {
	case !rec.IsDocument():
		return fmt.Errorf("niwa watch decide: %s is a pull request review, not a staged document", d.handle)
	case !rec.Launched:
		return fmt.Errorf("niwa watch decide: the document session %s never launched", d.handle)
	case rec.StagedSession != "niwa-staged-"+d.handle || !config.ValidKotoSessionName(rec.StagedSession):
		return fmt.Errorf("niwa watch decide: the record for %s names staged session %q, not niwa-staged-%s", d.handle, rec.StagedSession, d.handle)
	case rec.KotoRoot != store.Dir():
		return fmt.Errorf("niwa watch decide: the record for %s names koto store %s, not %s", d.handle, rec.KotoRoot, store.Dir())
	case rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath):
		return fmt.Errorf("niwa watch decide: the record for %s names no instance", d.handle)
	}
	export, err := watch.DraftsDir(d.home, d.root, d.handle)
	if err != nil {
		return fmt.Errorf("niwa watch decide: %w", err)
	}
	d.rec, d.store, d.export = rec, store, export
	return nil
}

// resolveKoto finds koto by an absolute path, checks its version and makes
// the scratch directory koto's workflows directory lives in.
func (d *decideRun) resolveKoto() error {
	bin, err := lookKoto()
	if err != nil {
		return refuseDecide(decideKotoFailed, "koto isn't on PATH")
	}
	if !filepath.IsAbs(bin) {
		return refuseDecide(decideKotoFailed, "koto resolves to %s, not an absolute path", bin)
	}
	if err := watch.CheckKotoVersion(d.ctx); err != nil {
		return refuseDecide(decideKotoFailed, "%v", err)
	}
	d.koto = bin
	d.scratch = watch.ScratchDir(d.home, d.root)
	if err := os.MkdirAll(d.scratch, 0o700); err != nil {
		return fmt.Errorf("niwa watch decide: creating %s: %w", d.scratch, err)
	}
	w, err := os.MkdirTemp(d.scratch, "workflows-")
	if err != nil {
		return fmt.Errorf("niwa watch decide: creating koto's workflows directory: %w", err)
	}
	d.workflow = w
	return nil
}

// kotoEnv is the whole environment runKotoFixed runs koto in.
type kotoEnv struct {
	Home, KotoHome, WorkflowsDir string
	// Dir is the folder koto starts in, which has to exist; empty is
	// KotoHome.
	Dir string
}

// runKotoFixed runs koto at the absolute path bin with exactly HOME,
// KOTO_HOME and KOTO_WORKFLOWS_DIR set, in env's start folder, under the koto
// command timeout. It returns standard output and the exit code; err is a run that
// didn't finish (a timeout, or a binary that wouldn't start).
func runKotoFixed(ctx context.Context, bin string, env kotoEnv, args ...string) ([]byte, int, error) {
	if !filepath.IsAbs(bin) {
		return nil, -1, fmt.Errorf("koto path %s isn't absolute", bin)
	}
	ctx, cancel := context.WithTimeout(ctx, kotoCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"HOME=" + env.Home, "KOTO_HOME=" + env.KotoHome, "KOTO_WORKFLOWS_DIR=" + env.WorkflowsDir}
	cmd.Dir = env.Dir
	if cmd.Dir == "" {
		cmd.Dir = env.KotoHome
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return stdout.Bytes(), -1, fmt.Errorf("koto %s timed out after %s", strings.Join(args, " "), kotoCommandTimeout)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return stdout.Bytes(), ee.ExitCode(), nil
	}
	if err != nil {
		return stdout.Bytes(), -1, err
	}
	return stdout.Bytes(), 0, nil
}

// kotoIn runs koto against the store copy at dir.
func (d *decideRun) kotoIn(dir string, args ...string) ([]byte, int, error) {
	return decideRunKoto(d.ctx, d.koto, kotoEnv{Home: d.home, KotoHome: dir, WorkflowsDir: d.workflow}, args...)
}

// openQuestion is the acceptance question a staged session waits on.
type openQuestion struct {
	Identity string
	Session  string
	ID       string
}

// kotoArgForm is the form a koto session name or decision id must have
// before it becomes an argument: no leading dash, no space or control.
var kotoArgForm = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:+-]{0,255}$`)

// openFound is what parseOpenQuestion made of koto's answer.
type openFound int

const (
	openUnreadable openFound = iota // a document or a matching question niwa can't use
	openNone
	openOne
	openSeveral
)

// parseOpenQuestion reads koto decisions open's v1 document and returns the
// one question addressed to the session named staged. The question is set for
// openOne only. openNone is a document that lists its questions with none of
// them addressed to staged; one with no list says nothing about them.
func parseOpenQuestion(out []byte, staged string) (openQuestion, openFound) {
	var doc struct {
		Questions *[]struct {
			Identity  string `json:"identity"`
			Session   string `json:"session"`
			ID        string `json:"id"`
			Addressee *struct {
				Typed bool   `json:"typed"`
				Kind  string `json:"kind"`
				Name  string `json:"name"`
			} `json:"addressee"`
		} `json:"questions"`
	}
	if json.Unmarshal(out, &doc) != nil || doc.Questions == nil {
		return openQuestion{}, openUnreadable
	}
	var found []openQuestion
	for _, q := range *doc.Questions {
		a := q.Addressee
		if a == nil || !a.Typed || a.Kind != "session" || a.Name != staged {
			continue
		}
		found = append(found, openQuestion{Identity: q.Identity, Session: q.Session, ID: q.ID})
	}
	switch len(found) {
	case 0:
		return openQuestion{}, openNone
	case 1:
	default:
		return openQuestion{}, openSeveral
	}
	q := found[0]
	if q.Identity == "" || !kotoArgForm.MatchString(q.Session) || !kotoArgForm.MatchString(q.ID) {
		return openQuestion{}, openUnreadable
	}
	return q, openOne
}

// storeCopyOptions copies a koto store: private modes, links and
// non-regular files refused, and koto's trust and identity names refused,
// apart from the config niwa seeded, which is left out of the copy while it
// is still exactly what niwa wrote.
func storeCopyOptions() watch.CopyOptions {
	return watch.CopyOptions{FileMode: 0o600, DirMode: 0o700, DeniedNames: watch.IsDeniedStoreName, LeaveOut: watch.IsKotoStoreSeedAt}
}

// copyRefusal turns a copy or check error into its refusal word.
func copyRefusal(err error, what string) error {
	switch {
	case errors.Is(err, watch.ErrCopyLimit):
		return refuseDecide(decideCopyLimit, "%s: %v", what, err)
	case errors.Is(err, watch.ErrTampered):
		return refuseDecide(decideStoreTampered, "%s: %v", what, err)
	}
	return fmt.Errorf("niwa watch decide: %s: %w", what, err)
}

// waitingCheck finds the question the staged session waits on. koto never
// runs against live/, which the session can still write: live/ is copied
// to a scratch snapshot under the caps and read there.
//
// koto status shows a workflow, not who a question waits on, so the check
// runs koto decisions open --at <staged session> to find the question
// addressed to it, then koto status on the session that raised it.
func (d *decideRun) waitingCheck() (openQuestion, error) {
	snapParent, err := os.MkdirTemp(d.scratch, "snap-")
	if err != nil {
		return openQuestion{}, fmt.Errorf("niwa watch decide: creating the snapshot directory: %w", err)
	}
	defer os.RemoveAll(snapParent)
	snap := filepath.Join(snapParent, "store")
	if _, err := watch.CopyTree(d.store.Dir(), "live", snap, storeCopyOptions()); err != nil {
		return openQuestion{}, copyRefusal(err, "copying live/ to a snapshot")
	}
	if err := watch.RewriteTemplatePaths(snap, d.store.Live, snap); err != nil {
		return openQuestion{}, copyRefusal(err, "the snapshot's workflow state")
	}
	out, code, err := d.kotoIn(snap, "decisions", "open", "--at", d.rec.StagedSession)
	if err != nil || code != 0 {
		return openQuestion{}, refuseDecide(decideNotWaiting, "koto can't read an open question for %s (%s)", d.rec.StagedSession, kotoOutcome(code, err))
	}
	q, found := parseOpenQuestion(out, d.rec.StagedSession)
	if found != openOne {
		return openQuestion{}, refuseDecide(decideNotWaiting, "no open question is addressed to %s; the session hasn't asked for a decision yet, or stopped without one. If what it wrote says it stopped before finishing, it won't ask. In that case: %s", d.rec.StagedSession, discardDocumentAdvice(d.rec))
	}
	if _, code, err := d.kotoIn(snap, "status", q.Session); err != nil || code != 0 {
		return openQuestion{}, refuseDecide(decideNotWaiting, "koto status on %s didn't succeed (%s)", q.Session, kotoOutcome(code, err))
	}
	return q, nil
}

func kotoOutcome(code int, err error) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("exit %d", code)
}

// stop ends the staged session and confirms no process keeps a working
// directory or an open file in its instance or live/. A process group is
// killed whole only when every listed member is one of those processes, so
// a group shared with something else (a Claude Code daemon) is never taken
// down; otherwise each process is killed alone. A process of another user
// can't be listed, and can't write the developer's private store either.
func (d *decideRun) stop() error {
	// What the stop did, for a refusal to say: how claude stop went, and
	// every process a kill was sent to.
	claudeStop := claudeStopNotRun
	signalled := map[int]bool{}
	if safeShortID(d.rec.ShortID) {
		if err := stopSessionFunc(d.ctx, d.rec.ShortID); err != nil {
			claudeStop = claudeStopFailed
			fmt.Fprintf(d.errOut, "niwa watch decide: Claude Code's stop of %s: %v; checking the processes instead\n", d.rec.ShortID, err)
		} else {
			claudeStop = claudeStopRan
		}
	}
	self, _ := decideGetpgid(os.Getpid())
	dirs := []string{d.rec.InstancePath, d.store.Live}
	for round := 0; ; round++ {
		l := decideListProcesses(d.ctx, d.root, d.home)
		if l == nil || l.Err != nil {
			why := "no listing"
			if l != nil {
				why = l.Err.Error()
			}
			return refuseDecide(decideStopUnconfirmed, "the process listing failed (%s), so niwa can't confirm the session stopped; %s", why, stopUnconfirmedNote(claudeStop, len(signalled)))
		}
		inside := map[int]bool{}
		for _, dir := range dirs {
			for _, p := range l.Within(dir) {
				inside[p.PID] = true
			}
		}
		if len(inside) == 0 {
			return nil
		}
		if round >= decideStopRounds {
			return refuseDecide(decideStopUnconfirmed, "%d process(es) still use %s or its koto store after %d attempts to stop them; %s", len(inside), d.rec.InstancePath, decideStopRounds, stopUnconfirmedNote(claudeStop, len(signalled)))
		}
		groups := map[int]bool{}
		for pid := range inside {
			if pg, err := decideGetpgid(pid); err == nil {
				groups[pg] = true
			}
		}
		killed := map[int]bool{}
		for pg := range groups {
			if pg <= 1 || pg == self || !groupContained(l, pg, inside) {
				continue
			}
			if decideKillGroup(pg) == nil {
				for _, p := range l.Procs {
					if g, err := decideGetpgid(p.PID); err == nil && g == pg {
						killed[p.PID] = true
						signalled[p.PID] = true
					}
				}
			}
		}
		for pid := range inside {
			if !killed[pid] {
				if decideKillPID(pid) == nil {
					signalled[pid] = true
				}
			}
		}
		time.Sleep(decideStopSettle)
	}
}

// stopUnconfirmedNote says what a stop that couldn't be confirmed did to the
// session before it gave up: a kill already sent means some of its processes
// can be gone, so the session is never said to be left as it is then.
func stopUnconfirmedNote(claudeStop claudeStopOutcome, signalled int) string {
	switch {
	case signalled > 0:
		return fmt.Sprintf("niwa sent SIGKILL to %d of the session's processes before giving up, so some of them can already be gone and the session may be partly stopped; nothing was recorded", signalled)
	case claudeStop == claudeStopRan:
		return "Claude Code's stop ran, but niwa killed none of the session's processes, so the session may have stopped or may still be running; nothing was recorded"
	case claudeStop == claudeStopFailed:
		return "Claude Code's stop failed and niwa killed none of the session's processes, so the session may still be running; nothing was recorded"
	default:
		return "niwa neither ran Claude Code's stop nor killed any of the session's processes, so the session was left as it is; nothing was recorded"
	}
}

// claudeStopOutcome is what decide's claude stop call did.
type claudeStopOutcome int

const (
	claudeStopNotRun claudeStopOutcome = iota
	claudeStopRan
	claudeStopFailed
)

// groupContained reports whether every listed process in group pg is one
// of the processes inside.
func groupContained(l *removal.Listing, pg int, inside map[int]bool) bool {
	for _, p := range l.Procs {
		if g, err := decideGetpgid(p.PID); err == nil && g == pg && !inside[p.PID] {
			return false
		}
	}
	return true
}

// tamperCheck checks that the session's launch settings are still the ones
// niwa wrote and its store holds nothing it may not. decide runs it twice:
// before the stop, so tampering already there refuses with the session
// untouched, and after it, where a pass holds because nothing can write the
// instance or live/ any more.
func (d *decideRun) tamperCheck() error {
	inst := d.rec.InstancePath
	merged, err := readReviewSettings(inst)
	if err != nil {
		return refuseDecide(decideStoreTampered, "the instance's settings can't be read: %v", err)
	}
	digest, err := watch.ReviewSettingsDigest(inst)
	if err != nil || d.rec.SettingsDigest == "" || digest != d.rec.SettingsDigest {
		return refuseDecide(decideStoreTampered, "the instance's settings changed since niwa staged the session")
	}
	// The settings are the ones niwa staged, so the path recorded with them is
	// the one their hooks name niwa by. That niwa may be gone: decide runs no
	// hook. When they still don't verify, an older niwa staged them, and nobody
	// tampered with anything.
	if d.rec.GuardPath != "" {
		watch.RenameGuardPath(merged, d.rec.GuardPath)
	}
	if err := watch.VerifyDocumentSettings(merged, inst, d.store, d.rec.ReadPlaces); err != nil {
		return refuseDecide(decideStagedEarlier, "%s", stagedEarlierText(d.rec))
	}
	if staged := d.rec.ReadPlaces.OtherKotoHome(d.store); staged != "" {
		return refuseDecide(decideFailed, "%s", otherKotoHomeAdvice(staged, d.store.KotoHome, "decide"))
	}
	if err := watch.CheckStoreTree(d.store.Live); err != nil {
		return copyRefusal(err, "checking live/")
	}
	return nil
}

// copyDecided copies live/ into a fresh deciding/ and checks the copy: the
// tree again, no decision already in the staged session, and the same
// question still open. Once every check has passed it renames the copy to
// decided/, where the copy's workflow states already name their template.
func (d *decideRun) copyDecided(q openQuestion) error {
	deciding, decided := d.store.Deciding(), d.store.Decided()
	if _, err := watch.CopyTree(d.store.Dir(), "live", deciding, storeCopyOptions()); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return refuseDecide(decideStoreTampered, "%s appeared during the decide", deciding)
		}
		return copyRefusal(err, "copying live/ to deciding/")
	}
	if err := watch.RewriteTemplatePaths(deciding, d.store.Live, decided); err != nil {
		return copyRefusal(err, "deciding/'s workflow state")
	}
	if err := watch.CheckStoreTree(deciding); err != nil {
		return copyRefusal(err, "checking deciding/")
	}
	out, code, err := d.kotoIn(deciding, "decisions", "list", d.rec.StagedSession, "--format", "v1")
	if err != nil || code != 0 {
		return refuseDecide(decideKotoFailed, "koto decisions list in deciding/ (%s)", kotoOutcome(code, err))
	}
	decisions, ok := parseListedDecisions(out)
	if !ok {
		return refuseDecide(decideKotoFailed, "koto decisions list printed a document niwa can't read")
	}
	if len(decisions) > 0 {
		return refuseDecide(decideStoreTampered, "%s already holds decision %s, which niwa didn't record", d.rec.StagedSession, decisions[0].ID)
	}
	out, code, err = d.kotoIn(deciding, "decisions", "open", "--at", d.rec.StagedSession)
	if err != nil || code != 0 {
		return refuseDecide(decideKotoFailed, "koto decisions open in deciding/ (%s)", kotoOutcome(code, err))
	}
	if again, found := parseOpenQuestion(out, d.rec.StagedSession); found != openOne || again != q {
		return refuseDecide(decideStoreTampered, "the question the session waited on isn't open in the copy")
	}
	// A rename replaces an empty directory without an error, so decided/ is
	// looked for first.
	if _, err := os.Lstat(decided); !errors.Is(err, fs.ErrNotExist) {
		return refuseDecide(decideStoreTampered, "%s appeared during the decide", decided)
	}
	if err := os.Rename(deciding, decided); err != nil {
		return fmt.Errorf("niwa watch decide: renaming %s to %s: %w", deciding, decided, err)
	}
	return nil
}

// exportDraft copies the instance clone's docs/ tree to the drafts
// directory: no link followed, regular files only, a hard-linked file
// refused, the developer's default modes, and nothing read outside docs/.
// No git runs.
func (d *decideRun) exportDraft() error {
	rel, err := decideCloneRel(d.root, d.rec.InstancePath, d.rec.Owner, d.rec.Repo)
	if err != nil {
		return fmt.Errorf("niwa watch decide: finding the %s/%s clone in %s: %w", d.rec.Owner, d.rec.Repo, d.rec.InstancePath, err)
	}
	if err := os.MkdirAll(filepath.Dir(d.export), 0o700); err != nil {
		return fmt.Errorf("niwa watch decide: creating %s: %w", filepath.Dir(d.export), err)
	}
	opts := watch.CopyOptions{FileMode: 0o666, DirMode: 0o777, SkipNonRegular: true}
	if _, err := watch.CopyTree(d.rec.InstancePath, filepath.Join(rel, "docs"), d.export, opts); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("niwa watch decide: the %s/%s clone has no docs/ directory to export", d.rec.Owner, d.rec.Repo)
		}
		return copyRefusal(err, "exporting docs/")
	}
	return nil
}

// decideCloneRel is the clone's path relative to the instance: the repo
// the workspace config gives the record's owner/repo URL, else the repo of
// that name.
func decideCloneRel(root, inst, owner, repo string) (string, error) {
	names := []string{}
	if cfgPath, _, err := config.Discover(root); err == nil {
		if res, err := config.Load(cfgPath); err == nil && res.Config != nil {
			for name, ov := range res.Config.Repos {
				if o, r, ok := ownerRepoFromGitURL(ov.URL); ok && strings.EqualFold(o, owner) && strings.EqualFold(r, repo) {
					names = append(names, name)
				}
			}
		}
	}
	names = append(names, repo)
	var lastErr error
	for _, n := range names {
		dir, err := findRepoDir(inst, n)
		if err != nil {
			lastErr = err
			continue
		}
		rel, err := filepath.Rel(inst, dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			lastErr = fmt.Errorf("%s isn't inside the instance", dir)
			continue
		}
		return rel, nil
	}
	return "", lastErr
}

// listedDecision is an accept decision koto lists for the staged session.
type listedDecision struct {
	ID, Outcome, Time string
	// Unread is koto's reason when it can't read the decision's file.
	Unread string
	// Several says that koto lists more than this one decision. decide records
	// one, so niwa can't tell which of them to finish.
	Several bool
}

// outcomeAndVerb is niwa's word for the recorded outcome and the decide verb
// that records it.
func (l listedDecision) outcomeAndVerb() (outcome, verb string) {
	if l.Outcome == "accepted" {
		return watch.DecisionAccepted, "accept"
	}
	return watch.DecisionDiscarded, "discard"
}

// decideFinishGuide is where the guide says what a person can do about an
// interrupted decide.
const decideFinishGuide = `"Finishing an interrupted decide" in docs/guides/watch-reviews.md`

// howToFinish says how a decision whose record isn't marked is finished. It
// names the outcome and leaves the choice to the person: the command is right
// only if that outcome is their decision.
func (l listedDecision) howToFinish(handle string) string {
	if l.Several {
		return "it holds more than one decision, so niwa can't finish it; see " + decideFinishGuide
	}
	outcome, verb := l.outcomeAndVerb()
	return fmt.Sprintf("it holds the outcome %s; if that is your decision, run niwa watch decide %s %s to finish it", outcome, handle, verb)
}

// parseListedDecisions reads koto decisions list's v1 document. One without a
// decisions list isn't an empty one, and can't be read.
func parseListedDecisions(out []byte) ([]listedDecision, bool) {
	var doc struct {
		Decisions *[]struct {
			ID       string `json:"id"`
			Detail   string `json:"detail"`
			Decision struct {
				ID      string `json:"id"`
				Kind    string `json:"kind"`
				Outcome string `json:"outcome"`
				Time    string `json:"time"`
			} `json:"decision"`
		} `json:"decisions"`
	}
	if json.Unmarshal(out, &doc) != nil || doc.Decisions == nil {
		return nil, false
	}
	var got []listedDecision
	for _, e := range *doc.Decisions {
		id := e.Decision.ID
		if id == "" {
			id = e.ID
		}
		got = append(got, listedDecision{ID: id, Outcome: e.Decision.Outcome, Time: e.Decision.Time, Unread: e.Detail})
	}
	return got, true
}

// listedDecision reads the person's accept decision in a decided/ an
// earlier run left. found is false when there is none; err means niwa can't
// tell.
func (d *decideRun) listedDecision(decided string) (listed listedDecision, found bool, err error) {
	listed, found, err = readDecidedDecision(d.ctx, d.koto, kotoEnv{Home: d.home, KotoHome: decided, WorkflowsDir: d.workflow}, d.rec.StagedSession)
	if err != nil && copyBrokeOff(decided, d.rec.StagedSession) {
		return listedDecision{}, false, nil
	}
	return listed, found, err
}

// copyBrokeOff reports whether decided/ is a copy of live/ that stopped before
// it reached the staged session's state file. koto can't list such a session's
// decisions, so without this decide would refuse on it every time.
//
// A true answer lets decide remove decided/, so a wrong one deletes a recorded
// decision. That's why both paths are asked. koto keeps the state file and the
// decisions at these paths in every version CheckKotoVersion accepts, and
// decide records a decision only in a complete copy: with the state file
// missing, no decision was recorded unless the file was lost later, and then
// the decisions folder still holds the decision. Anything but "missing" for
// the first, and "missing or an empty directory" for the second, is false.
func copyBrokeOff(decided, staged string) bool {
	state, err := lstatUnder(decided, "sessions", staged, "koto-"+staged+".state.jsonl")
	if err != nil || state != nil {
		return false
	}
	decisions, err := lstatUnder(decided, "sessions", staged, "ctx", "koto", "decisions")
	if err != nil {
		return false
	}
	if decisions == nil {
		return true
	}
	if !decisions.IsDir() {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(decided, "sessions", staged, "ctx", "koto", "decisions"))
	return err == nil && len(entries) == 0
}

// lstatUnder is Lstat of the path parts name under dir, nil when it or a
// directory on the way is missing. A link or anything else that isn't a
// directory on the way is an error, so no link is followed.
func lstatUnder(dir string, parts ...string) (fs.FileInfo, error) {
	at := dir
	for i, part := range parts {
		at = filepath.Join(at, part)
		fi, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 {
			return fi, nil
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("%s isn't a directory", at)
		}
	}
	return nil, fmt.Errorf("no path under %s was named", dir)
}

// readDecidedDecision asks koto, at the absolute path bin and in env (a
// decided/ copy as its KotoHome), for the person's accept decision on the
// staged session. found is false when koto lists none; err is a list that
// didn't run, failed, printed a document niwa can't read or names a decision
// koto can't read, so what decided/ holds is unknown.
func readDecidedDecision(ctx context.Context, bin string, env kotoEnv, staged string) (listedDecision, bool, error) {
	out, code, err := decideRunKoto(ctx, bin, env, "decisions", "list", staged, "--format", "v1", "--kind", "accept", "--decider", "person")
	if err != nil {
		return listedDecision{}, false, err
	}
	if code != 0 {
		return listedDecision{}, false, fmt.Errorf("koto decisions list exited %d", code)
	}
	got, ok := parseListedDecisions(out)
	if !ok {
		return listedDecision{}, false, fmt.Errorf("koto decisions list printed a document niwa can't read")
	}
	if len(got) == 0 {
		return listedDecision{}, false, nil
	}
	// koto lists a decision whose file it can't read with exit 0, whatever its
	// kind, and without an outcome. Taking that for a discard would turn an
	// accepted draft into a discarded one.
	for _, l := range got {
		known := l.Outcome == "accepted" || l.Outcome == "rejected"
		usable := kotoArgForm.MatchString(l.ID)
		switch {
		case known && usable:
		case !known && l.Unread != "" && usable:
			return listedDecision{}, false, fmt.Errorf("koto can't read decision %s: %s", l.ID, watch.SanitizeErrorLine(l.Unread))
		case !known && l.Unread != "":
			// The whole decisions folder, say, which has no id.
			return listedDecision{}, false, fmt.Errorf("koto can't read a decision: %s", watch.SanitizeErrorLine(l.Unread))
		case !usable:
			return listedDecision{}, false, fmt.Errorf("koto decisions list named a decision id niwa can't use")
		default:
			return listedDecision{}, false, fmt.Errorf("koto lists decision %s without an outcome niwa knows", l.ID)
		}
	}
	got[0].Several = len(got) > 1
	return got[0], true, nil
}

// decidedHolds is what prune finds in a handle's decided/ copy.
type decidedHolds int

const (
	decidedHoldsNothing  decidedHolds = iota // no decided/, or one koto lists no decision in
	decidedHoldsDecision                     // koto lists the person's decision
	decidedHoldsUnknown                      // decided/ is there but couldn't be read
)

// pruneReadDecided reads the decision a handle's decided/ copy holds, for
// prune. It runs koto as decide does: an absolute koto in range, exactly
// HOME, KOTO_HOME (the decided/ copy, never live/) and a fresh scratch
// KOTO_WORKFLOWS_DIR, removed afterwards. The string is why an unknown
// answer is unknown.
func pruneReadDecided(ctx context.Context, home, root string, store watch.KotoStore, staged string) (listedDecision, decidedHolds, string) {
	decided := store.Decided()
	fi, err := os.Lstat(decided)
	if errors.Is(err, fs.ErrNotExist) {
		return listedDecision{}, decidedHoldsNothing, ""
	}
	if err != nil {
		return listedDecision{}, decidedHoldsUnknown, err.Error()
	}
	if !fi.IsDir() {
		return listedDecision{}, decidedHoldsUnknown, decided + " isn't a directory"
	}
	if !config.ValidKotoSessionName(staged) {
		return listedDecision{}, decidedHoldsUnknown, "the record names no staged session"
	}
	bin, err := lookKoto()
	if err != nil || !filepath.IsAbs(bin) {
		return listedDecision{}, decidedHoldsUnknown, "koto isn't on PATH as an absolute path"
	}
	if err := watch.CheckKotoVersion(ctx); err != nil {
		return listedDecision{}, decidedHoldsUnknown, err.Error()
	}
	scratch := watch.ScratchDir(home, root)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return listedDecision{}, decidedHoldsUnknown, err.Error()
	}
	wf, err := os.MkdirTemp(scratch, "workflows-")
	if err != nil {
		return listedDecision{}, decidedHoldsUnknown, err.Error()
	}
	defer os.RemoveAll(wf)
	listed, found, err := readDecidedDecision(ctx, bin, kotoEnv{Home: home, KotoHome: decided, WorkflowsDir: wf}, staged)
	switch {
	case err != nil:
		return listedDecision{}, decidedHoldsUnknown, err.Error()
	case found:
		return listed, decidedHoldsDecision, ""
	}
	return listedDecision{}, decidedHoldsNothing, ""
}

// kotoV1Write is what koto decisions record and answer print.
type kotoV1Write struct {
	V       int    `json:"v"`
	Session string `json:"session"`
	ID      string `json:"id"`
}

func parseKotoWrite(out []byte) (kotoV1Write, bool) {
	var w kotoV1Write
	if json.Unmarshal(out, &w) != nil || w.V != 1 || !kotoArgForm.MatchString(w.ID) {
		return kotoV1Write{}, false
	}
	return w, true
}

// decideOutcomes maps the verb to niwa's outcome and koto's. koto's accept
// kind takes only accepted and rejected, so a discard is recorded in koto
// as rejected.
func decideOutcomes(verb string) (niwa, koto string) {
	if verb == "accept" {
		return watch.DecisionAccepted, "accepted"
	}
	return watch.DecisionDiscarded, "rejected"
}

// record records the decision and the answer that ends the staged
// workflow, both in decided/. The answer is recorded in the staged session,
// which isn't the session that asked. decide never runs koto next.
func (d *decideRun) record(q openQuestion) (*watch.DocumentDecision, error) {
	decided := d.store.Decided()
	outcome, kotoOutcomeWord := decideOutcomes(d.verb)
	at := decideNow().UTC()
	stamp := at.Format("2006-01-02T15:04:05.000Z07:00")
	reason := fmt.Sprintf("niwa watch decide %s: %s by %s, authority %s, at %s", d.handle, outcome, d.caller.who(), d.caller.Authority(), stamp)
	out, code, err := d.kotoIn(decided, "decisions", "record", d.rec.StagedSession,
		"--kind", "accept", "--outcome", kotoOutcomeWord,
		"--subject", "repository="+d.rec.Owner+"/"+d.rec.Repo,
		"--subject", "path="+d.rec.Path,
		"--subject", "commit="+d.rec.Commit,
		"--by", d.caller.Decider(), "--surface", "terminal", "--run-mode", d.caller.RunMode(),
		"--reason", reason)
	if err != nil || code != 0 {
		return nil, refuseDecide(decideKotoFailed, "koto decisions record (%s)", kotoOutcome(code, err))
	}
	w, ok := parseKotoWrite(out)
	if !ok {
		return nil, refuseDecide(decideKotoFailed, "koto decisions record printed a document niwa can't read")
	}
	answerID, err := d.answer(q, w.ID, outcome, reason)
	if err != nil {
		return nil, err
	}
	dec := &watch.DocumentDecision{
		Handle:           d.handle,
		Repository:       d.rec.Owner + "/" + d.rec.Repo,
		Path:             d.rec.Path,
		Commit:           d.rec.Commit,
		Outcome:          outcome,
		KotoOutcome:      kotoOutcomeWord,
		Decider:          d.caller.Decider(),
		Authority:        d.caller.Authority(),
		Surface:          "terminal",
		DecidedAt:        stamp,
		KotoSession:      d.rec.StagedSession,
		Raiser:           q.Session,
		QuestionIdentity: q.Identity,
		DecisionID:       w.ID,
		AnswerID:         answerID,
		DecidedDir:       decided,
	}
	if d.verb == "accept" {
		dec.ExportPath = d.export
	}
	return dec, nil
}

// answer records the answer to q in the staged session, citing the
// decision.
func (d *decideRun) answer(q openQuestion, decisionID, outcome, reason string) (string, error) {
	out, code, err := d.kotoIn(d.store.Decided(), "decisions", "answer", q.Session, q.ID,
		"--in", d.rec.StagedSession, "--by", "session", "--text", outcome,
		"--basis", d.rec.StagedSession+":"+decisionID, "--run-mode", d.caller.RunMode(), "--reason", reason)
	if err != nil || code != 0 {
		return "", refuseDecide(decideKotoFailed, "koto decisions answer (%s)", kotoOutcome(code, err))
	}
	w, ok := parseKotoWrite(out)
	if !ok {
		return "", refuseDecide(decideKotoFailed, "koto decisions answer printed a document niwa can't read")
	}
	return w.ID, nil
}

// pinAndSeal pins the sessions in decided/ and seals live/. A failure is a
// warning: the decision is recorded, and decide run again finishes it. The
// command to run again has the verb of the recorded outcome, whichever verb
// this run was given.
func (d *decideRun) pinAndSeal(raiser string) {
	verb := "discard"
	if d.rec.Decided.Outcome == watch.DecisionAccepted {
		verb = "accept"
	}
	reason := fmt.Sprintf("niwa watch decide %s: kept with its decision", d.handle)
	for _, s := range []string{raiser, d.rec.StagedSession} {
		if s == "" || !kotoArgForm.MatchString(s) {
			continue
		}
		if _, code, err := d.kotoIn(d.store.Decided(), "session", "pin", "--reason", reason, s); err != nil || code != 0 {
			fmt.Fprintf(d.errOut, "niwa watch decide: warning: koto couldn't pin %s (%s); run niwa watch decide %s %s again to finish\n", s, kotoOutcome(code, err), d.handle, verb)
		}
	}
	// A live/ prune already removed (its decided/ held the decision) has
	// nothing left to seal.
	if _, err := os.Lstat(d.store.Live); errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err := watch.SealTree(d.store.Live); err != nil {
		fmt.Fprintf(d.errOut, "niwa watch decide: warning: live/ couldn't be sealed (%v); run niwa watch decide %s %s again to finish\n", err, d.handle, verb)
	}
}

// mayFinish refuses to finish a decision the record isn't marked with unless
// it is the only one, this run was given the verb that recorded it and, for an
// accept, the export is in place. A refusal changes nothing. A marked record
// already has its outcome, so the rest of it is finished whatever the verb.
func (d *decideRun) mayFinish(listed listedDecision) error {
	if d.rec.Decided != nil {
		return nil
	}
	decided := d.store.Decided()
	outcome, verb := listed.outcomeAndVerb()
	if listed.Several {
		return refuseDecide(decideFailed, "%s can't be finished: %s; nothing was changed", decided, listed.howToFinish(d.handle))
	}
	if verb != d.verb {
		return refuseDecide(decideFailed, "%s holds decision %s of an interrupted decide: %s; if it isn't, see %s; nothing was changed",
			decided, listed.ID, listed.howToFinish(d.handle), decideFinishGuide)
	}
	if verb == "accept" {
		if fi, err := os.Lstat(d.export); err != nil || !fi.IsDir() {
			return refuseDecide(decideFailed, "%s holds decision %s of an interrupted decide with the outcome %s, but there is no export folder %s, and an accept is finished only with its export; see %s; nothing was changed",
				decided, listed.ID, outcome, d.export, decideFinishGuide)
		}
	}
	return nil
}

// finish completes a decide whose decision decided/ already holds, when
// mayFinish allows it: it answers a question still open, marks the record,
// pins and seals, and records no new decision. It ends already-decided, or
// with a refusal that leaves the rest to another run. A record it marks gets
// the caller that finishes it as decider, one who passed the same caller
// check.
//
// A record that names its answer has no question left, so koto isn't asked for
// one. One marked without an answer, as an older niwa did after a failed read,
// gets the question and the answer added when the question is still open, and
// keeps everything else.
func (d *decideRun) finish(listed listedDecision) error {
	if err := d.mayFinish(listed); err != nil {
		return err
	}
	decided := d.store.Decided()
	raiser := ""
	if d.rec.Decided != nil {
		raiser = d.rec.Decided.Raiser
	}
	outcome, _ := listed.outcomeAndVerb()
	answerID := ""
	q := openQuestion{}
	if d.rec.Decided == nil || d.rec.Decided.AnswerID == "" {
		open, isOpen, err := d.stillOpen(listed.ID, outcome)
		if err != nil {
			return err
		}
		if isOpen {
			q = open
			raiser = q.Session
			reason := fmt.Sprintf("niwa watch decide %s: %s by %s, authority %s, finishing decision %s", d.handle, outcome, d.caller.who(), d.caller.Authority(), listed.ID)
			id, err := d.answer(q, listed.ID, outcome, reason)
			if err != nil {
				return err
			}
			answerID = id
		}
	}
	if dec := d.rec.Decided; dec != nil && answerID != "" {
		dec.Raiser, dec.QuestionIdentity, dec.AnswerID = raiser, q.Identity, answerID
		if err := watch.SaveStagedRecord(d.root, d.rec); err != nil {
			// No later run learns who asked, so the asker is pinned now.
			d.pinAndSeal(raiser)
			return fmt.Errorf("niwa watch decide: the question about the draft is answered (answer %s, decision %s), but the staged record couldn't be updated to name it: %w", answerID, listed.ID, err)
		}
	}
	if d.rec.Decided == nil {
		kotoWord := "rejected"
		if outcome == watch.DecisionAccepted {
			kotoWord = "accepted"
		}
		dec := &watch.DocumentDecision{
			Handle:           d.handle,
			Repository:       d.rec.Owner + "/" + d.rec.Repo,
			Path:             d.rec.Path,
			Commit:           d.rec.Commit,
			Outcome:          outcome,
			KotoOutcome:      kotoWord,
			Decider:          d.caller.Decider(),
			Authority:        d.caller.Authority(),
			Surface:          "terminal",
			DecidedAt:        listed.Time,
			KotoSession:      d.rec.StagedSession,
			Raiser:           raiser,
			QuestionIdentity: q.Identity,
			DecisionID:       listed.ID,
			AnswerID:         answerID,
			DecidedDir:       decided,
		}
		if outcome == watch.DecisionAccepted {
			dec.ExportPath = d.export
		}
		d.rec.Decided = dec
		if err := watch.SaveStagedRecord(d.root, d.rec); err != nil {
			return fmt.Errorf("niwa watch decide: the decision %s is recorded, but the staged record couldn't be marked: %w", listed.ID, err)
		}
	}
	d.pinAndSeal(raiser)
	return refuseDecide(decideAlreadyDecided, "%s was already decided: decision %s, %s; no new decision was recorded", d.handle, listed.ID, outcome)
}

// stillOpen returns the question finish still has to answer, if one is open.
// When niwa can't tell, it refuses: marking the record then would hide that the
// question may be open.
func (d *decideRun) stillOpen(decisionID, outcome string) (openQuestion, bool, error) {
	cause := ""
	out, code, err := d.kotoIn(d.store.Decided(), "decisions", "open", "--at", d.rec.StagedSession)
	if err != nil || code != 0 {
		cause = fmt.Sprintf("koto decisions open failed (%s)", kotoOutcome(code, err))
	} else {
		q, found := parseOpenQuestion(out, d.rec.StagedSession)
		switch found {
		case openNone:
			return openQuestion{}, false, nil
		case openOne:
			return q, true, nil
		case openSeveral:
			cause = fmt.Sprintf("koto lists more than one open question addressed to %s in %s, and niwa answers only a single one, so look at them there first", d.rec.StagedSession, d.store.Decided())
		default:
			cause = "koto decisions open printed a document niwa can't read"
		}
	}
	return openQuestion{}, false, refuseDecide(decideKotoFailed, "decision %s, %s, stands, but the question about the draft may still be open: %s; run niwa watch decide %s %s again to try once more", decisionID, outcome, cause, d.handle, d.verb)
}

// report prints the recorded decision.
func (d *decideRun) report(dec *watch.DocumentDecision) {
	fmt.Fprintf(d.out, "niwa watch decide: %s %s:%s at %s (decision %s, answer %s)\n",
		dec.Outcome, dec.Repository, dec.Path, dec.Commit, dec.DecisionID, dec.AnswerID)
	if dec.ExportPath != "" {
		fmt.Fprintf(d.out, "niwa watch decide: the draft's docs/ tree is exported to %s\n", dec.ExportPath)
	}
	fmt.Fprintf(d.out, "niwa watch decide: the decision is kept in %s\n", dec.DecidedDir)
	fmt.Fprintf(d.out, "niwa watch decide: don't run git or an agent in %s; publish from your own clone\n", d.rec.InstancePath)
}

// watchDecideDoc is the niwa.watch.decide/v1 document: schema first, then
// the decision record.
type watchDecideDoc struct {
	Schema string `json:"schema"`
	watch.DocumentDecision
}

// newWatchDecideDoc builds the document, leaving out any value that fails
// clidoc.Clean.
func newWatchDecideDoc(dec *watch.DocumentDecision) watchDecideDoc {
	c := *dec
	for _, f := range []*string{&c.Handle, &c.Repository, &c.Path, &c.Commit, &c.Outcome, &c.KotoOutcome,
		&c.Decider, &c.Authority, &c.Surface, &c.DecidedAt, &c.KotoSession, &c.Raiser,
		&c.QuestionIdentity, &c.DecisionID, &c.AnswerID, &c.ExportPath, &c.DecidedDir} {
		if v, ok := clidoc.Clean(*f); ok {
			*f = v
		} else {
			*f = ""
		}
	}
	return watchDecideDoc{Schema: clidoc.KindWatchDecide, DocumentDecision: c}
}
