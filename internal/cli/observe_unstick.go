package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The observer's acting function and the ledger read behind it. The observer
// package can't reach retask (its import guard fails the build otherwise), so
// the one route from a pass to retask is the function value observerConfig
// puts in Config.Unstick: observerUnstick, which runs retask's core as the
// observe caller.

// Seams over what observerUnstick reads and runs, so a test can answer them.
var (
	// observeRetaskCore is retask's core.
	observeRetaskCore = retaskCore
	// observeFactsNow reads a session's facts as of now.
	observeFactsNow = func(m observe.Marker) observe.SessionFacts {
		return observerFacts(m, time.Now())
	}
	// observeAuthorityCheck answers niwa's authority check for an act on
	// m's session.
	observeAuthorityCheck = observerAuthority
	// observePromptOwnerNow reads whether m's session's permission prompts
	// have another owner.
	observePromptOwnerNow = observerPromptOwner
)

// promptOwnerRefusal refuses the stop of a session on a dialog whose dialogs
// have another owner, or whose owner can't be read, read again before the
// stop. Both dialog classes are covered, since a
// PermissionRequest hook with matcher `*` gets question and plan dialogs too.
// It never refuses a wake: once the session is stopped, the dialog is gone,
// and a wake left unsent would leave it stopped.
func promptOwnerRefusal(m observe.Marker, req observe.UnstickRequest) error {
	if req.Finish {
		return nil
	}
	switch observePromptOwnerNow(m) {
	case observe.PromptOwnerOther:
		return &retaskHookRefusal{Reason: string(observe.WhyPromptOwned), Detail: "a PermissionRequest hook in the session's plugin directories owns the prompt"}
	case observe.PromptOwnerUnreadable:
		return &retaskHookRefusal{Reason: string(observe.WhyPromptOwnerUnreadable), Detail: "the session's launch record or plugin directories couldn't be read"}
	}
	return nil
}

// observeUnstickPoint is the decision point the observer asks the authority
// check about before it stops or wakes a session.
const observeUnstickPoint = "observe-unstick"

// observerAuthority asks niwa's authority check, the lookup niwa authority
// check makes, who decides observeUnstickPoint for m's session. Only a
// session bound to its instance's record whose level leaves the point to the
// session itself may be acted on: the watcher is neither its dispatcher nor a
// person, so a supervised or strict session, one nobody dispatched and one
// whose record can't be used are refused no-authority. A lookup that fails is
// refused authority-unreadable.
func observerAuthority(m observe.Marker) error {
	doc, err := checkSession(m.SessionID, m.Instance, []string{observeUnstickPoint})
	if err != nil {
		return &retaskHookRefusal{Reason: string(observe.WhyAuthorityUnreadable), Detail: fmt.Sprintf("the authority check couldn't answer for the session: %v", err)}
	}
	if doc.State != authority.StateBound {
		return &retaskHookRefusal{Reason: string(observe.WhyNoAuthority), Detail: fmt.Sprintf("the authority check reads the session as %s", doc.State)}
	}
	for _, p := range doc.Points {
		if p.Point == observeUnstickPoint {
			if p.Decider == authority.Session.String() {
				return nil
			}
			return &retaskHookRefusal{Reason: string(observe.WhyNoAuthority), Detail: fmt.Sprintf("the session's authority gives %s to its %s", observeUnstickPoint, p.Decider)}
		}
	}
	return &retaskHookRefusal{Reason: string(observe.WhyAuthorityUnreadable), Detail: "the authority check gave no answer for " + observeUnstickPoint}
}

// ledgerActor is the ledger's name for the act's actor, nil for a request
// that names none, so the entry carries no by rather than an empty watcher.
func ledgerActor(a observe.Actor) *workspace.LedgerActor {
	if a == (observe.Actor{}) {
		return nil
	}
	return &workspace.LedgerActor{Watcher: a.Watcher(), ArmedByUser: a.ArmedBy.User, ArmedByPrincipal: a.ArmedBy.Principal}
}

// retaskWakeSent are the state words of a run that sent its wake and couldn't
// confirm the same session took it: the session is owed no other wake.
var retaskWakeSent = map[string]bool{
	retaskCopyStarted:     true,
	retaskCopyLeft:        true,
	retaskCopyKept:        true,
	retaskWakeUnconfirmed: true,
	retaskWokeWithDrift:   true,
}

// observerUnstick gets m's session moving through retask as the observer: the
// fixed message, the CLI's option and policy checks, AdmitHeld
// (observerAdmitHeld), PreStop and PreDeliver hooks that read the
// session's facts again and refuse with the decision table's reason word, and
// a last look right before the stop at the dialog the act is for
// (dialogRefusal).
// Finishing a pending wake (req.Finish) runs the same path on a session that
// must still be stopped, with its job entry, on the turn the stop recorded;
// a session that moved on, or whose instance is gone, refuses with wake-stale.
//
// The view is built through resolveRetaskTarget, so the host's dispatch
// permission mode applies as it does to niwa retask. It is asked for by the id
// niwa's records name the session by, and has to name the running id m does,
// so a session Claude Code goes on with under an id the pass didn't read, or
// whose two ids can't be tied, is refused before anything runs. retask ties
// them again under the instance's lock, and the hooks before the stop and
// before the wake (runsAsMarked).
//
// Nothing here approves, denies or answers a call: retask declines every open
// call by stopping the session, and its wake is a prompt the ledger records as
// the observer's.
func observerUnstick(ctx context.Context, m observe.Marker, req observe.UnstickRequest) observe.UnstickResult {
	if req.Finish && instanceGone(m.Instance) {
		return observe.UnstickResult{State: string(observe.WhyWakeStale), Reason: string(observe.WhyWakeStale), Stale: observe.DropEntryGone}
	}
	// The authority check comes before retask's path reads or runs anything
	// (only a finishing wake whose instance is gone, which acts on nothing,
	// returns first), and again before the stop and before the wake.
	if err := observeAuthorityCheck(m); err != nil {
		return unstickResult(retaskResult{Outcome: retaskRefused}, err)
	}
	v, err := resolveRetaskTarget(m.WorkspaceRoot, m.Recorded())
	if err != nil {
		return unstickResult(retaskResult{Outcome: retaskRefused, State: refusalWord(err)}, err)
	}
	if v.SessionID != m.Recorded() || v.running() != m.SessionID {
		return observe.UnstickResult{State: retaskStateUnknown}
	}
	// Each hook asks the workspace's commands again through a gate of its
	// own, with its own budget: the act runs on the actor's goroutine and may
	// outlive the pass that started it, and PreDeliver's asks must never be
	// starved by PreStop's once the session is stopped.
	var answers []string
	check := func(ctx context.Context, s workerSnapshot) error {
		// Acting turned off on the host while this act waited or ran
		// refuses it before the stop and before the wake.
		if !req.Armed() {
			return &retaskHookRefusal{Reason: string(observe.WhyDisarmed), Detail: "acting is off on this host"}
		}
		if err := runsAsMarked(m); err != nil {
			return err
		}
		if err := observeAuthorityCheck(m); err != nil {
			return err
		}
		// The workspace's mode command, when one is configured, is asked
		// before niwa's own mode row: its answer is the session's mode, and
		// one it couldn't give refuses the act.
		g := newActAnswerGate(enginebase.HomeDir(), req.Finish)
		facts := observeFactsNow(m)
		mode, err := actMode(g, m, req, time.Now())
		answers = append(answers, mode.Answers...)
		if err != nil {
			return err
		}
		// An own-record answer leaves niwa's own record to decide.
		if mode.Decides() {
			facts.Mode = observe.Fact[string]{Value: mode.Mode, OK: true}
		}
		var dialog *actDialog
		if !req.Finish && g.NeedsConnected(m.WorkspaceRoot) {
			dialog = newActDialog(g, m, s.View, req)
		}
		if err := observeFactsRefusal(facts, req.Class, time.Now(), dialog); err != nil {
			if hr, ok := err.(*retaskHookRefusal); ok && mode.Decides() && hr.Reason == string(observe.WhyInteractive) {
				hr.Answer, hr.Question, hr.Command = true, observe.QuestionMode, mode.Command
			}
			return err
		}
		v, err := actAnswers(g, m, req, time.Now())
		answers = append(answers, v.Answers...)
		return err
	}
	c := retaskCaller{
		Kind:      retaskCallerObserve,
		Prompt:    observeUnstickPrompt,
		Target:    m.Recorded(),
		AdmitHeld: observerAdmitHeld(m, req),
		PreStop: func(ctx context.Context, s workerSnapshot) error {
			if req.Finish {
				if err := pendingWakeStale(s, req); err != nil {
					return err
				}
			}
			if err := check(ctx, s); err != nil {
				return err
			}
			// The owner is read after check's re-ask of the workspace
			// answers. Only the look at the dialog itself comes later.
			return promptOwnerRefusal(m, req)
		},
		PreDeliver: check,
		Actor:      ledgerActor(req.Actor),
	}
	// A finishing wake stops nothing, and its dialog is gone.
	if !req.Finish {
		c.PreStopFinal = func(_ context.Context, s workerSnapshot) error {
			return dialogRefusal(m, req, s)
		}
	}
	res, err := observeRetaskCore(ctx, v, c)
	out := unstickResult(res, err)
	out.Answers = answers
	return out
}

// runsAsMarked refuses with state-unknown unless the session niwa's records
// name runs under m's id for certain. Both reads of Claude Code's own records
// have to say so: the pass's, in the folder the watcher reads job states from,
// which has to be certain, and retask's, under the account's home. A failed
// lookup of retask's answers with the recorded id, so for a session with one id
// it can't tell a failure from an answer; the pass's read can. retask's keeps
// $HOME and CLAUDE_CONFIG_DIR from naming a new id on their own. Between the
// stop and the wake a refusal leaves the session stopped and its wake owed: one
// sent to an id the session has left would start a copy.
func runsAsMarked(m observe.Marker) error {
	id, certain := removalpass.ObservedRunningID(m.Recorded(), m.Instance, m.WorkspaceRoot, observerRecordsRoot(enginebase.HomeDir()))
	if certain && id == m.SessionID && removalpass.ResumedRunningID(m.Recorded(), m.Instance, m.WorkspaceRoot) == m.SessionID {
		return nil
	}
	return &retaskHookRefusal{Reason: observe.OutcomeStateUnknown, Detail: "niwa can't be certain the session still runs under the id the pass read"}
}

// unstickResult is what the observer records of a retask run: its state word,
// or delivered, the hook's reason word when a hook refused, and the stop.
func unstickResult(res retaskResult, err error) observe.UnstickResult {
	out := observe.UnstickResult{
		Stopped:   res.Stopped,
		StoppedAt: res.StoppedAt,
		TurnID:    res.TurnID,
		Drifted:   res.State == retaskWokeWithDrift,
	}
	if out.Drifted {
		out.SecondStop = res.SecondStop
	}
	var hr *retaskHookRefusal
	switch {
	case err == nil && res.Outcome == retaskDelivered:
		out.State = observe.OutcomeDelivered
		out.Sent = true
	case errors.As(err, &hr):
		out.State, out.Reason, out.Stale = hr.Reason, hr.Reason, hr.Stale
		if hr.Answer {
			out.Question, out.Command, out.Detail = hr.Question, hr.Command, hr.Detail
		} else if hr.Doubt != "" {
			out.Detail = string(hr.Doubt)
		}
	default:
		// A hold refusal carries its reason word: blocking-need when the
		// needs read names a blocking need, hold-unreadable when the
		// hold, or what its dialog asks, can't be read.
		out.State, out.Reason = res.State, res.Reason
		if out.State == "" {
			out.State = refusalWord(err)
		}
		out.Sent = res.Outcome == retaskCopyRemoved || res.Outcome == retaskUnconfirmed || retaskWakeSent[out.State]
	}
	return out
}

// refusalWord is the state word a refusal carries, state-unknown when it
// carries none.
func refusalWord(err error) string {
	var wr *workerRefusal
	if errors.As(err, &wr) && wr.State != "" {
		return wr.State
	}
	return retaskStateUnknown
}

// observeFactsRefusal checks a session's facts, read again just before the
// stop or the wake, against the decision table's rows that depend on them, in
// the table's order: an unreadable fact names itself, a session not in auto
// mode is interactive, a held session on a question dialog is held, and a
// person active within the window is person-active, and an unattributed turn
// within it is unattributed-active. A permission prompt on a
// held session is left to AdmitHeld, which reads the pending calls.
//
// With the workspace's needs read connected, the held row gives way to the
// needs rows, checked at its place in the same order as the pass: dialog
// reads the needs and the pending calls again (only once the earlier rows
// pass, so a session they refuse runs no command), and a case that can't be
// read refuses needs-unreadable, one that differs from the case the pass
// decided on refuses case-changed, and a blocking need refuses blocking-need.
func observeFactsRefusal(f observe.SessionFacts, class observe.Class, now time.Time, dialog *actDialog) error {
	refuse := func(why observe.DecisionReason) error {
		return &retaskHookRefusal{Reason: string(why), Detail: "the observer read the session's facts again", Doubt: f.DoubtFor(why)}
	}
	switch {
	case !f.Mode.OK:
		return refuse(observe.WhyModeUnreadable)
	case !f.Wait.OK:
		return refuse(observe.WhyHoldUnreadable)
	case !f.LastPersonActivity.OK:
		return refuse(observe.WhyActivityUnreadable)
	case !f.LastUnattributedActivity.OK:
		return refuse(f.UnattributedUnknown())
	case f.Mode.Value != observe.ModeAuto:
		return refuse(observe.WhyInteractive)
	case dialog != nil:
		if err := dialog.refusal(); err != nil {
			return err
		}
	case f.Wait.Value && class == observe.ClassQuestionDialog:
		return refuse(observe.WhyHeld)
	}
	if at := f.LastPersonActivity.Value; !at.IsZero() && now.Sub(at) < observe.PersonWindow {
		return refuse(observe.WhyPersonActive)
	}
	if at := f.LastUnattributedActivity.Value; !at.IsZero() && now.Sub(at) < observe.PersonWindow {
		return refuse(observe.WhyUnattributedActive)
	}
	return nil
}

// pendingWakeStale refuses to finish a pending wake on a session that isn't
// stopped with its job entry, or whose transcript no longer ends on the turn
// the stop recorded: it moved on, and the wake isn't owed any more. The
// refusal's Stale word says which, for the mark the watcher keeps.
func pendingWakeStale(s workerSnapshot, req observe.UnstickRequest) error {
	stale := &retaskHookRefusal{Reason: string(observe.WhyWakeStale)}
	switch {
	case req.TurnID == "":
		stale.Stale, stale.Detail = observe.DropTurnUnknown, "the turn the stop left the session on isn't known"
		return stale
	case s.State != stoppedWithEntry:
		stale.Stale, stale.Detail = observe.DropNotStopped, "the session is no longer stopped"
		return stale
	}
	id, err := sources.ReadLastTurnID(sessionlist.TranscriptPath(enginebase.HomeDir(), s.View.InstancePath, s.View.running(), s.View.SessionID))
	if err != nil || id != req.TurnID {
		stale.Stale = observe.DropTurnUnproven
		if err != nil {
			stale.Stale = observe.DropTranscriptUnreadable
		}
		stale.Detail = "the session's transcript no longer ends on the turn the stop recorded"
		return stale
	}
	return nil
}

// observerWakeLedgered reports whether m's session's ledger holds an observe
// entry dated from from to to. ok is false when the session's state can't be
// read, a missing file included: a delivered wake always leaves one.
func observerWakeLedgered(m observe.Marker, from, to time.Time) (found, ok bool) {
	st, err := workspace.ReadSessionState(m.WorkspaceRoot, m.SessionID)
	if err != nil {
		return false, false
	}
	for _, e := range st.Ledger {
		if e.Kind == workspace.LedgerKindObserve && !e.At.Before(from) && !e.At.After(to) {
			return true, true
		}
	}
	return false, true
}
