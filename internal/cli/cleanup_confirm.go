package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// The two stops [session.removal] confirm_session switches on in niwa
// cleanup: koto has no record of the session, or none niwa can confirm, and
// the session has a second id, or niwa can't tell whether it has one. A
// person gets past them with --confirm and a code typed at a terminal, and
// past nothing else.

// cleanupStop is one of the two stops.
type cleanupStop struct {
	reason string
	// what is the sentence that says what niwa couldn't confirm.
	what string
	// retry is set when running the cleanup later may be enough.
	retry bool
	// ids names both ids of a session that has two.
	ids string
}

// is reports whether s and o stop the cleanup for the same thing. The
// wording can differ: koto may fail one way before the code is typed and
// another way after it.
func (s cleanupStop) is(o cleanupStop) bool {
	if s.reason != o.reason || s.ids != o.ids {
		return false
	}
	return s.reason != clidoc.ReasonSessionUnconfirmed || s.retry == o.retry
}

// detail is the stop's refusal text. A desktop app may show it to a person
// who has no terminal open, so it says what happened before it names a
// command. The command keeps --discard-unpushed when it was given, or a session
// with unpushed work too would send the person from one flag to the other and
// back. The ids come last.
func (s cleanupStop) detail(target string, discard bool) string {
	text := "This session was not removed. " + s.what + " Nothing was deleted. "
	if s.retry {
		text += "Trying again later may be enough. "
	}
	flags := "--" + cleanupConfirmFlag
	if discard {
		flags += " --" + cleanupDiscardUnpushedFlag
	}
	text += fmt.Sprintf("You can leave it as it is. To remove it anyway, a person opens a terminal in the workspace folder and runs niwa cleanup %s %s; niwa then asks for a code before it deletes anything.",
		flags, shellToken(removal.ScrubEvidence(target, 80)))
	if s.ids != "" {
		text += " The two ids: " + s.ids
	}
	return text
}

// cleanupConfirm is what a cleanup was told about the two stops: whether
// --confirm was given and, once a person typed the code, the stops they were
// shown.
type cleanupConfirm struct {
	given     bool
	confirmed []cleanupStop
}

// cleanupNeedsCode is what a cleanup given --confirm returns when every
// other check passed and only stops nobody confirmed yet are left. Nothing
// was removed. cleanupCommand asks for the code and never returns it.
type cleanupNeedsCode struct{ stops []cleanupStop }

func (e *cleanupNeedsCode) Error() string { return "the cleanup needs a person's confirmation" }

// judgeStops looks for the two stops and adds each one nobody confirmed to
// b. nothingLeft says neither the instance, a job directory nor an agent
// entry is there to delete. It returns a cleanupNeedsCode instead when
// --confirm was given and no code was typed yet. With --confirm, something
// else blocking the cleanup comes first, and the stops are named as not
// checked.
func judgeStops(ctx context.Context, c sessionlist.Candidate, p cleanupPlan, nothingLeft bool, b *cleanupBlockers) error {
	if p.confirm.given && b.blocked() {
		b.skip("it is checked only once nothing else blocks the cleanup", cleanupCheckConfirm)
		return nil
	}
	var open []cleanupStop
	for _, s := range findStops(ctx, c, p, nothingLeft) {
		if !slices.ContainsFunc(p.confirm.confirmed, s.is) {
			open = append(open, s)
		}
	}
	if len(open) == 0 {
		return nil
	}
	if p.confirm.given && p.confirm.confirmed == nil {
		return &cleanupNeedsCode{stops: open}
	}
	for _, s := range open {
		b.refuse(s.reason, "%s", s.detail(b.target, p.discard))
	}
	return nil
}

// findStops is the stops that hold for the session, the one about its ids
// last.
func findStops(ctx context.Context, c sessionlist.Candidate, p cleanupPlan, nothingLeft bool) []cleanupStop {
	var stops []cleanupStop
	switch record, why := askKotoRecord(ctx, c.WorkspaceRoot, c.SessionID); record {
	case kotoRecordFound:
	case kotoRecordNone:
		stops = append(stops, cleanupStop{
			reason: clidoc.ReasonSessionUnrecorded,
			what:   "koto has no record of it on this computer, so niwa can't confirm that its work is finished.",
		})
	default:
		stops = append(stops, cleanupStop{
			reason: clidoc.ReasonSessionUnconfirmed,
			what:   "niwa couldn't confirm koto's record of it (" + why + ").",
			retry:  true,
		})
	}
	switch {
	case p.secondID != "":
		stops = append(stops, cleanupStop{
			reason: clidoc.ReasonSessionTwoIDs,
			what:   "It has two ids, and niwa can't rule out that something still belongs to the other one.",
			ids:    c.SessionID + " and " + removal.ScrubEvidence(p.secondID, 80),
		})
	case p.jobRecordGone && !p.removalBegan && !nothingLeft:
		// A removal deletes the job record before the instance, so a gone
		// one says nothing once a removal has begun.
		stops = append(stops, cleanupStop{
			reason: clidoc.ReasonSessionUnconfirmed,
			what:   "Claude Code's record of it is gone, so niwa can't tell whether it has a second id.",
		})
	}
	return stops
}

// kotoRecord is koto's answer about its record of a session.
type kotoRecord int

const (
	kotoRecordUnconfirmed kotoRecord = iota
	kotoRecordFound
	kotoRecordNone
)

// kotoNoAnchor is the exit status of koto session workflows when koto never
// opened an anchor for the id.
const kotoNoAnchor = 4

// kotoRecordLimit bounds the question. A variable so a test needn't wait.
var kotoRecordLimit = kotoCommandTimeout

// askKotoRecord asks koto whether this computer's store has a record of the
// session, one that never ran a workflow included. The command only reads.
// Only an answer that names the record counts as one. why says, for
// kotoRecordUnconfirmed, what kept niwa from an answer.
func askKotoRecord(ctx context.Context, root, sessionID string) (record kotoRecord, why string) {
	bin, err := lookKoto()
	if err != nil {
		return kotoRecordUnconfirmed, "koto isn't on PATH"
	}
	ctx, cancel := context.WithTimeout(ctx, kotoRecordLimit)
	defer cancel()
	// The local store whatever backend koto is set to, so the answer needs
	// no network and means this computer.
	out, code, err := runKotoEnv(ctx, bin, root, []string{"KOTO_SESSION_BACKEND=local"},
		"session", "workflows", "--harness-session", sessionID, "--json")
	switch {
	case err != nil:
		return kotoRecordUnconfirmed, removal.ScrubEvidence(err.Error(), 200)
	case code == kotoNoAnchor:
		return kotoRecordNone, ""
	case code != 0:
		return kotoRecordUnconfirmed, fmt.Sprintf("koto session workflows ended with exit status %d", code)
	}
	var doc struct {
		Anchors []struct {
			Name string `json:"name"`
		} `json:"anchors"`
	}
	if json.Unmarshal(out, &doc) != nil || len(doc.Anchors) == 0 {
		return kotoRecordUnconfirmed, "koto's answer names no record"
	}
	return kotoRecordFound, ""
}

// resumedUnderID is the id in a Claude Code job record's data that differs
// from the session's own, or "". path is where the record keeps it.
func resumedUnderID(data []byte, path []string, sessionID string) string {
	var doc map[string]any
	if len(path) == 0 || json.Unmarshal(data, &doc) != nil {
		return ""
	}
	if id := removal.StringAt(doc, path); id != sessionID {
		return id
	}
	return ""
}

// confirmCleanup shows the person at the terminal what niwa couldn't confirm
// about c and asks for a code. nil means they typed it. An agent is refused
// before it is asked: it can give itself a terminal, so a terminal alone
// isn't enough. A caller niwa can't place gets no-terminal when it has none.
func confirmCleanup(c sessionlist.Candidate, target string, stops []cleanupStop) error {
	refuse := func(state, format string, args ...any) error {
		return workerRefuse(verbCleanup, target, state, format+"; nothing was removed", args...)
	}
	const decision = "removing a session niwa couldn't confirm is a person's decision"
	place := cleanupPlace(c.WorkspaceRoot)
	switch {
	case place.Kind == attribution.Agent:
		return refuse(clidoc.ReasonSessionContext, "%s, and this runs in an agent session (%s); ask a person", decision, place.Evidence)
	case !place.IsPerson():
		tty, err := openTerminalFunc()
		if err != nil {
			return refuse(clidoc.ReasonNoTerminal, "%s, and there is no terminal to ask for the code on", decision)
		}
		tty.Close()
		return refuse(clidoc.ReasonCallerUnplaced, "%s, and niwa can't place this caller as a person at a terminal (%s)", decision, place.Evidence)
	}

	var show strings.Builder
	fmt.Fprintf(&show, "niwa: session %s in instance %s:\n", c.SessionID, removal.ScrubEvidence(c.InstanceName, 80))
	for _, s := range stops {
		show.WriteString("  " + s.what)
		if s.ids != "" {
			show.WriteString(" The two ids: " + s.ids)
		}
		show.WriteString("\n")
	}
	switch err := confirmOnTerminal(show.String(), "remove it anyway"); {
	case errors.Is(err, errNoTerminal):
		return refuse(clidoc.ReasonNoTerminal, "%s, and there is no terminal to ask for the code on", decision)
	case errors.Is(err, errNotConfirmed):
		return refuse(clidoc.ReasonNotConfirmed, "the code typed didn't match")
	case err != nil:
		return refuse(clidoc.ReasonFailed, "%v", err)
	}
	return nil
}
