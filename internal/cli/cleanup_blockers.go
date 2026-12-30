package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The checks niwa cleanup makes, as its refusal names one it didn't make.
const (
	cleanupCheckState     = "the session's state"
	cleanupCheckListed    = "other sessions Claude Code lists in the instance"
	cleanupCheckSharing   = "other sessions recorded for the instance"
	cleanupCheckGate      = "the before-removal gate"
	cleanupCheckProcesses = "processes in the instance"
	cleanupCheckUnpushed  = "unpushed work in the instance"
	cleanupCheckWorktrees = "unpushed work in the instance's worktrees"
	cleanupCheckRule      = "the removal rule's other checks of the instance"
	cleanupCheckJobDir    = "the session's job directory"
	cleanupCheckJobWork   = "unpushed work in the session's job directory"
	// cleanupCheckConfirm is made only where the workspace switches it on.
	cleanupCheckConfirm = "koto's record of the session and its second id"
)

// cleanupChecks is every check a cleanup makes, for a refusal that comes
// before all of them. A workspace that declares no before-removal command
// (gate false) has no such check. With the instance directory gone (onDisk
// false) there is nothing in it to check, and an agent that keeps no job
// directory has none.
func cleanupChecks(gate, onDisk, jobDir bool) []string {
	checks := []string{cleanupCheckState, cleanupCheckSharing}
	if gate {
		checks = append(checks, cleanupCheckGate)
	}
	if onDisk {
		checks = append(checks, cleanupCheckProcesses, cleanupCheckUnpushed)
	}
	if jobDir {
		checks = append(checks, cleanupCheckJobDir)
	}
	return checks
}

// The ways out of a state cleanup couldn't read.
const (
	cleanupRunAgain       = "run niwa cleanup again"
	cleanupRunAgainPerson = cleanupRunAgain + ", and if this stays, a person looks at the session in Claude Code"
)

// cleanupStoreWayOut is the way out when niwa can't find the store r
// describes (removal.StoreRootUnresolved). It never says to unset the
// agent's variable: niwa would then read the default store, where a session
// that lives in another one isn't found.
func cleanupStoreWayOut(r agentplan.SessionRecords) string {
	if removal.HomeOverrideRefused(r, os.Getenv) {
		return "set " + r.HomeEnv + " to the absolute path of the agent's directory, then " + cleanupRunAgain
	}
	return "set HOME, then " + cleanupRunAgain
}

// cleanupRecordWayOut is the way out of a session record that fails a check.
const cleanupRecordWayOut = "a person looks at the session's record in .niwa/sessions under the workspace root, and once nobody needs the session removes its instance with niwa destroy"

// callerProcesses is the processes niwa runs under, from its parent up: the
// shell the command was typed in, and what started that. The walk stops at
// one whose parent can't be read, or after maxHelperAncestors; cut then says
// where, and the processes further up are unknown. cut is empty when the walk
// reached the top or came back to a process it had seen.
func callerProcesses() (above map[int]bool, cut string) {
	above = map[int]bool{}
	pid := helperParentPID()
	for pid > 1 && !above[pid] {
		if len(above) == maxHelperAncestors {
			return above, fmt.Sprintf("the walk up from this cleanup stopped after %d processes", maxHelperAncestors)
		}
		above[pid] = true
		next, err := helperReadParent(pid)
		if err != nil {
			return above, fmt.Sprintf("process %d's parent can't be read", pid)
		}
		pid = next
	}
	return above, ""
}

// cleanupBlockers collects what keeps one cleanup from going ahead, so a run
// reports every blocker it can safely check and not only the first. Each is
// the refusal the check alone would give. A check an earlier one left unable
// to run is kept apart, by name and with the reason.
type cleanupBlockers struct {
	target   string
	instance string

	// stopPrefix is the stop command a blocker suggests, up to the session.
	stopPrefix string

	found   []cleanupBlocker
	skipped []clidoc.NotChecked

	// running is set once the session itself is found running. named holds
	// the other sessions a blocker already names, and pids the process of
	// each session a blocker names: ending the session ends it, so the
	// processes blocker leaves it out.
	running bool
	named   map[string]bool
	pids    map[int]bool
}

// cleanupBlocker is one thing that keeps the cleanup: the refusal it gives
// alone and, for instance-in-use, the processes.
type cleanupBlocker struct {
	err   error
	procs []clidoc.BlockingProcess
}

func newCleanupBlockers(target, instance string) *cleanupBlockers {
	return &cleanupBlockers{
		target:     target,
		instance:   instance,
		stopPrefix: "niwa stop",
		named:      map[string]bool{},
		pids:       map[int]bool{},
	}
}

// add records err as a blocker. One that says what an earlier one said (two
// records the same unreadable store keeps from being read) is left out.
func (b *cleanupBlockers) add(err error) {
	for _, f := range b.found {
		if cleanupBlockerText(f.err) == cleanupBlockerText(err) {
			return
		}
	}
	b.found = append(b.found, cleanupBlocker{err: err})
}

// refuse records a blocker in state.
func (b *cleanupBlockers) refuse(state, format string, args ...any) {
	b.add(workerRefuse(verbCleanup, b.target, state, format, args...))
}

// refuseAnswered is refuse with the removal answer the blocker gives.
func (b *cleanupBlockers) refuseAnswered(answer, state, format string, args ...any) {
	b.add(removalpass.WithAnswer(workerRefuse(verbCleanup, b.target, state, format, args...), answer))
}

// skip records that checks weren't made, and why.
func (b *cleanupBlockers) skip(why string, checks ...string) {
	for _, c := range checks {
		b.skipped = append(b.skipped, clidoc.NotChecked{Check: c, Reason: why})
	}
}

// blocked reports whether anything was found.
func (b *cleanupBlockers) blocked() bool { return len(b.found) > 0 }

// namesSession records that a blocker names the session row lists, or its
// own when it is running.
func (b *cleanupBlockers) namesSession(row removalpass.ClaudeSessionRow) {
	if row.SessionID != "" {
		b.named[row.SessionID] = true
	}
	if row.PID != 0 {
		b.pids[row.PID] = true
	}
}

// processes records an instance-in-use blocker naming each of procs by its
// pid and command, less those of the sessions other blockers name. Cleanup
// ends none of them: the text holds the command a person runs. That command
// leaves out the processes niwa itself runs under, since it would end the
// person's own shell; those are to leave the directory instead. When the walk
// up from niwa was cut short, the command says it may still name one.
func (b *cleanupBlockers) processes(procs []removal.Process) {
	var docs []clidoc.BlockingProcess
	var names, pids, callers []string
	above, cut := callerProcesses()
	for _, p := range procs {
		if b.pids[p.PID] {
			continue
		}
		command, _ := clidoc.Clean(processCommandFunc(p.PID))
		docs = append(docs, clidoc.BlockingProcess{PID: p.PID, Command: command})
		pid := strconv.Itoa(p.PID)
		if above[p.PID] {
			callers = append(callers, pid)
		} else {
			pids = append(pids, pid)
		}
		if command == "" {
			command = "command can't be read"
		}
		names = append(names, pid+" ("+command+")")
	}
	if len(docs) == 0 {
		return
	}
	count := "1 process is"
	if len(docs) > 1 {
		count = fmt.Sprintf("%d processes are", len(docs))
	}
	var steps []string
	if len(callers) > 0 {
		steps = append(steps, "this cleanup runs under "+strings.Join(callers, " and ")+", so leave the instance's directory there rather than end it")
	}
	if len(pids) > 0 {
		which, them := "it", "it"
		if len(callers) > 0 {
			which = "the other one"
		}
		if len(pids) > 1 {
			which, them = "them", "them"
			if len(callers) > 0 {
				which = "the others"
			}
		}
		first := ""
		if b.running {
			first = "stop the session first, which may end " + which + ", and "
		}
		step := fmt.Sprintf("%send %s by hand with kill %s once nobody needs %s", first, which, strings.Join(pids, " "), them)
		if cut != "" {
			step += " (" + cut + ", so the list may include a process this cleanup runs under: check before ending any)"
		}
		steps = append(steps, step)
	}
	err := workerRefuse(verbCleanup, b.target, cleanupInstanceInUse, "%s still using instance %s: %s; nothing was removed; %s, then %s",
		count, b.instance, strings.Join(names, ", "), strings.Join(steps, "; "), cleanupRunAgain)
	b.found = append(b.found, cleanupBlocker{err: err, procs: docs})
}

// otherSession is how a blocker names another session: by its id when that
// passes the check niwa makes before it quotes one.
func otherSession(id string) string {
	if workspace.ValidSessionID(id) {
		return "session " + id
	}
	return "another session"
}

// sharedWayOut says what a person does about the instance of two sessions, m the
// one the command wasn't given. niwa stop needs the short id m's record holds.
func sharedWayOut(stopPrefix, instance string, m workspace.SessionMapping) string {
	stop := "in Claude Code's agent view if it is running there"
	if m.Handle != "" {
		stop = "with " + stopPrefix + " " + m.SessionID + " if it is running"
	}
	return fmt.Sprintf("stop it %s, and once neither session is needed a person runs niwa destroy %s, which removes the instance and the sessions Claude Code still lists", stop, shellword.Token(instance))
}

// strayWayOut says what a person does about another session Claude Code lists
// in the instance, or about one a session record, mapped, names there.
func (b *cleanupBlockers) strayWayOut(id, shortID string, mapped *workspace.SessionMapping) string {
	switch {
	case mapped != nil && workspace.ValidSessionID(id):
		return sharedWayOut(b.stopPrefix, b.instance, *mapped)
	case shortID != "" && safeRetaskHandle(shortID):
		return fmt.Sprintf("once nobody needs it, a person stops session %s and removes it in Claude Code's agent view, then %s", shortID, cleanupRunAgain)
	}
	return "once nobody needs it, a person ends and removes it in Claude Code, then " + cleanupRunAgain
}

// refusal is the error for everything found, or nil when nothing was. With
// one blocker and every check made it reads as that blocker alone does;
// otherwise it lists the blockers and the checks not made. Either way its
// document's reason is the first blocker's, its answer, losses and checks are
// those of all of them, and each is listed in the document's blockers.
func (b *cleanupBlockers) refusal() error {
	if len(b.found) == 0 {
		if len(b.skipped) == 0 {
			return nil
		}
		// A check is skipped only for something found, so this isn't
		// reached; were it, the removal must not go ahead without the check.
		b.refuse(retaskStateUnknown, "a check of instance %s wasn't made; nothing was removed; %s", b.instance, cleanupRunAgain)
	}
	e := &cleanupBlockedError{refusal: b.found[0].err, notChecked: b.skipped}
	var docLines []string
	var answers []string
	for i, f := range b.found {
		reason, detail := refusalReasonAndDetail(f.err)
		e.blockers = append(e.blockers, clidoc.Blocker{Reason: reason, Detail: detail, Processes: f.procs})
		docLines = append(docLines, fmt.Sprintf("%d. %s", i+1, detail))
		answers = append(answers, removalAnswerOf(verbCleanup, reason, f.err))
		var ex refusalExtras
		if errors.As(f.err, &ex) {
			e.losses = append(e.losses, ex.RefusalLosses()...)
			e.records = append(e.records, ex.RefusalRecords()...)
		}
		var an removalpass.RefusalAnswerer
		if errors.As(f.err, &an) {
			e.checks = append(e.checks, an.RefusalChecks()...)
		}
	}
	e.answer = removalpass.CombineAnswers(answers...)
	if len(b.found) == 1 && len(b.skipped) == 0 {
		return e
	}

	var text, doc strings.Builder
	if len(b.found) == 1 {
		text.WriteString(cleanupBlockerText(b.found[0].err))
		doc.WriteString(e.blockers[0].Detail)
	} else {
		head := fmt.Sprintf("%d things block the cleanup of instance %s; nothing was removed", len(b.found), removal.ScrubEvidence(b.instance, 80))
		text.WriteString(head + ":")
		for i, f := range b.found {
			fmt.Fprintf(&text, "\n%d. %s", i+1, strings.ReplaceAll(cleanupBlockerText(f.err), "\n", "\n   "))
		}
		doc.WriteString(head + "\n" + strings.Join(docLines, "\n"))
	}
	for _, line := range notCheckedLines(b.skipped) {
		text.WriteString("\n" + line)
		doc.WriteString("\n" + line)
	}
	e.refusal = &workerRefusal{Verb: verbCleanup, Target: b.target, State: e.blockers[0].Reason, Detail: text.String(), DocDetail: doc.String()}
	return e
}

// cleanupBlockerText is what a blocker's refusal says, without the line that
// names the command and its target.
func cleanupBlockerText(err error) string {
	var wr *workerRefusal
	if errors.As(err, &wr) {
		return wr.Detail
	}
	return err.Error()
}

// notCheckedLines is one line for each reason in skipped, naming the checks
// it kept from being made.
func notCheckedLines(skipped []clidoc.NotChecked) []string {
	var reasons []string
	checks := map[string][]string{}
	for _, s := range skipped {
		if checks[s.Reason] == nil {
			reasons = append(reasons, s.Reason)
		}
		checks[s.Reason] = append(checks[s.Reason], s.Check)
	}
	var lines []string
	for _, r := range reasons {
		lines = append(lines, "not checked: "+strings.Join(checks[r], ", ")+" ("+r+")")
	}
	return lines
}

// cleanupBlockedError is a cleanup refusal with everything that blocks it.
// Its text and what it unwraps to are refusal's: the one blocker's own error,
// or the one that lists them all.
type cleanupBlockedError struct {
	refusal    error
	blockers   []clidoc.Blocker
	notChecked []clidoc.NotChecked
	answer     string
	losses     []clidoc.Loss
	records    []clidoc.RecordOutcome
	checks     []clidoc.FailedCheck
}

func (e *cleanupBlockedError) Error() string { return e.refusal.Error() }
func (e *cleanupBlockedError) Unwrap() error { return e.refusal }

func (e *cleanupBlockedError) RefusalLosses() []clidoc.Loss           { return e.losses }
func (e *cleanupBlockedError) RefusalRecords() []clidoc.RecordOutcome { return e.records }
func (e *cleanupBlockedError) RefusalAnswer() string                  { return e.answer }
func (e *cleanupBlockedError) RefusalChecks() []clidoc.FailedCheck    { return e.checks }

func (e *cleanupBlockedError) RefusalBlockers() []clidoc.Blocker      { return e.blockers }
func (e *cleanupBlockedError) RefusalNotChecked() []clidoc.NotChecked { return e.notChecked }
