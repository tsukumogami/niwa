package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The two stops [session.removal] confirm_session switches on in niwa
// cleanup: koto has no record of the session, or none niwa can confirm, and
// the session has a second id, or niwa can't tell whether it has one. A
// person gets past them with --confirm and a code typed at a terminal, and
// past nothing else.

// cleanupStop is one of the two stops.
type cleanupStop struct {
	reason string
	// aboutKoto is set for a stop about koto's record, unset for one about
	// the session's ids.
	aboutKoto bool
	// what is the sentence that says what niwa couldn't confirm.
	what string
	// retry is set when running the cleanup later may be enough.
	retry bool
	// damaged is set when koto said one of its logs is damaged. niwa then
	// doesn't ask koto again, after the code either.
	damaged bool
	// ids names both ids of a session that has two.
	ids string
}

// is reports whether s and o stop the cleanup for the same thing. The
// wording can differ: koto may fail one way before the code is typed and
// another way after it.
func (s cleanupStop) is(o cleanupStop) bool {
	return s.reason == o.reason && s.aboutKoto == o.aboutKoto && s.ids == o.ids
}

// detail is the stop's refusal text. A desktop app may show it to a person
// who has no terminal open, so it says what happened before it names a
// command. The command keeps --discard-unpushed when it was given, or a session
// with unpushed work too would send the person from one flag to the other and
// back. others says something else blocks the cleanup too, which the command
// doesn't get past. The ids come last.
func (s cleanupStop) detail(target string, discard, others bool) string {
	text := "This session was not removed. " + s.what + " Nothing was deleted. "
	if s.retry {
		text += "Trying again later may be enough. "
	}
	anyway := "To remove it anyway"
	if others {
		anyway += ", once nothing else keeps it"
	}
	text += fmt.Sprintf("You can leave it as it is. %s, a person opens a terminal in the workspace folder and runs niwa %s; niwa then asks for a code before it deletes anything",
		anyway, cleanupConfirmCommand(target, discard))
	if s.retry {
		// With nothing left to confirm, --confirm asks only about a list.
		text += ", unless it can confirm the session by then"
		if discard {
			text += " and there is no unpushed work to list"
		}
	}
	text += "."
	if s.ids != "" {
		text += " The two ids: " + s.ids
	}
	return text
}

// cleanupConfirmCommand is the cleanup of target with --confirm, without the
// leading niwa.
func cleanupConfirmCommand(target string, discard bool) string {
	flags := "--" + cleanupConfirmFlag
	if discard {
		flags += " --" + cleanupDiscardUnpushedFlag
	}
	return verbCleanup + " " + flags + " " + shellword.Token(removal.ScrubEvidence(target, 80))
}

// cleanupConfirm is what a cleanup was told about the two stops: whether
// --confirm was given and, once a person typed the code, the stops they were
// shown, if any, and what the checks before the code had found.
type cleanupConfirm struct {
	given     bool
	confirmed []cleanupStop
	seen      *cleanupSeen
}

// cleanupSeen is what the checks before the code read of the instance and the
// session's job directory. Under --discard-unpushed the prompt lists it, and
// nothing else goes.
type cleanupSeen struct {
	// judgment is set only when the instance was on disk.
	judgment handJudgment
	onDisk   bool
	files    removal.FilePrint
	waived   []waivedItem
	// dir is the instance, and jobDirs the session's job directory, if any.
	dir     string
	jobDirs []string
}

// cleanupUnseenWayOut is the way out of a cleanup under --discard-unpushed
// whose instance changed after the prompt.
const cleanupUnseenWayOut = "it changed after the terminal had shown what would be deleted; the same command run again names this too and asks for a new code"

// cleanupLateUnlistedWayOut is the way out when nothing had to be listed and
// work arrived while that cleanup ran.
const cleanupLateUnlistedWayOut = "it arrived while the cleanup ran; the same command run again shows it and asks for a code before it deletes anything"

// cleanupUnlistedWayOut is the way out of a cleanup under --discard-unpushed
// and --confirm with a check that couldn't run.
const cleanupUnlistedWayOut = "so it can't list all the work that would go, and no code is asked for; a person pushes that work, or copies it elsewhere and deletes it here, or makes it readable (a branch on a remote outside GitHub can be deleted here instead, once that remote is seen to have all of it), then " + cleanupRunAgain

// unlistedWayOut is cleanupUnlistedWayOut with what couldn't be checked and
// why before it, since a program may show a person only the detail.
func unlistedWayOut(failed []clidoc.FailedCheck) string {
	var parts []string
	for i, c := range failed {
		if i == maxUnlistedNamed {
			parts = append(parts, fmt.Sprintf("%d more", len(failed)-i))
			break
		}
		parts = append(parts, c.Attempted+" ("+c.Reason+")")
	}
	return "niwa couldn't " + strings.Join(parts, "; ") + "; " + cleanupUnlistedWayOut
}

// maxUnlistedNamed bounds the checks unlistedWayOut names.
const maxUnlistedNamed = 5

// unlisted is the refusal of the items the checks after the code would let go
// and the prompt didn't list, or nil. An item can be new with no file changed:
// a commit whose branch went from the remote, say.
func (s *cleanupSeen) unlisted(dir string, items []waivedItem) *handRefusal {
	var checks []removal.Check
	for _, it := range items {
		if !slices.ContainsFunc(s.waived, func(o waivedItem) bool { return reflect.DeepEqual(o, it) }) {
			checks = append(checks, removal.Check{Name: removal.CheckName(it.Check), Class: removal.KeepHeld, Evidence: it.Evidence, Paths: it.Paths})
		}
	}
	return refuseUnseen(dir, checks)
}

// refuseUnseen is the refusal of checks, or nil for none.
func refuseUnseen(dir string, checks []removal.Check) *handRefusal {
	if len(checks) == 0 {
		return nil
	}
	return newHandRefusal(filepath.Base(dir), workspace.InstanceScan{}, removal.Verdict{Checks: checks}).withWayOut("nothing was removed", cleanupUnseenWayOut)
}

// unseen is the refusal of what changed in the instance at dir or in jobDirs
// since s, or nil. It runs as the last thing before the first deletion.
// onDisk says whether the instance is there now.
func (s *cleanupSeen) unseen(ctx context.Context, dir string, onDisk bool, jobDirs []string) *handRefusal {
	var checks []removal.Check
	if onDisk && s.onDisk {
		checks = s.judgment.lookAgain(ctx).Checks()
	}
	files, err := removal.ReadFilePrint(ctx, onDiskDir(dir, onDisk), jobDirs)
	if err != nil {
		checks = append(checks, removal.Check{Name: removal.CheckOutside, Class: removal.KeepCouldNotCheck, Evidence: "the files couldn't be read again: " + err.Error()})
	} else if changed := files.NewSince(s.files); len(changed) > 0 {
		for i, p := range changed {
			if rel, err := filepath.Rel(dir, p); err == nil && filepath.IsLocal(rel) {
				changed[i] = rel
			}
		}
		checks = append(checks, removal.Check{Name: removal.CheckOutside, Class: removal.KeepHeld, Paths: changed, Evidence: "changed after the terminal had shown it: " + removal.NameSome(changed)})
	}
	return refuseUnseen(dir, checks)
}

// onDiskDir is dir, or "" when the instance isn't there.
func onDiskDir(dir string, onDisk bool) string {
	if !onDisk {
		return ""
	}
	return dir
}

// cleanupNeedsCode is what a cleanup given --confirm returns when every
// other check passed and only stops nobody confirmed yet are left, or work
// --discard-unpushed lets go that nobody was shown yet. Nothing was removed.
// cleanupCommand asks for the code and never returns it.
type cleanupNeedsCode struct {
	stops []cleanupStop
	seen  *cleanupSeen
}

func (e *cleanupNeedsCode) Error() string { return "the cleanup needs a person's confirmation" }

// judgeStops looks for the two stops and adds each one nobody confirmed to
// b. nothingLeft says neither the instance, a job directory nor an agent
// entry is there to delete. work says --discard-unpushed lets something go,
// which a person has to be shown first. It returns a cleanupNeedsCode instead
// when --confirm was given and no code was typed yet, for such work with no
// stop too: koto may have failed only when the person was told to use the
// flags. With --confirm, something else blocking the cleanup comes first, and
// the stops are named as not checked.
func judgeStops(ctx context.Context, c sessionlist.Candidate, p cleanupPlan, nothingLeft, work bool, b *cleanupBlockers) error {
	if p.confirm.given && b.blocked() {
		b.skip("it is checked only once nothing else blocks the cleanup", cleanupCheckConfirm)
		return nil
	}
	stops := findStops(ctx, c, p, nothingLeft)
	var open []cleanupStop
	for _, s := range stops {
		if !slices.ContainsFunc(p.confirm.confirmed, s.is) {
			open = append(open, s)
		}
	}
	if p.confirm.given && p.confirm.seen == nil && (len(open) > 0 || work) {
		return &cleanupNeedsCode{stops: open}
	}
	others := b.blocked()
	for _, s := range open {
		// Trying again can't be enough when another stop holds beside it,
		// confirmed or not.
		s.retry = s.retry && len(stops) == 1
		b.refuse(s.reason, "%s", s.detail(b.target, p.discard, others))
	}
	return nil
}

// findStops is the stops that hold for the session, the one about its ids
// last.
func findStops(ctx context.Context, c sessionlist.Candidate, p cleanupPlan, nothingLeft bool) []cleanupStop {
	var stops []cleanupStop
	record, why := kotoRecordUnconfirmed, kotoLogDamaged
	if !slices.ContainsFunc(p.confirm.confirmed, func(s cleanupStop) bool { return s.damaged }) {
		record, why = askKotoRecord(ctx, c.WorkspaceRoot, c.SessionID)
	}
	switch record {
	case kotoRecordFound:
	case kotoRecordNone:
		stops = append(stops, cleanupStop{
			reason:    clidoc.ReasonSessionUnrecorded,
			aboutKoto: true,
			what:      "koto has no record of it on this computer, so niwa can't check it.",
		})
	default:
		stops = append(stops, cleanupStop{
			reason:    clidoc.ReasonSessionUnconfirmed,
			aboutKoto: true,
			what:      "niwa couldn't confirm koto's record of it (" + why + ").",
			retry:     why != kotoNotOnPath && why != kotoLogDamaged,
			damaged:   why == kotoLogDamaged,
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

// kotoNotOnPath is why koto gave no answer when there is none to ask, which
// trying again later doesn't change.
const kotoNotOnPath = "koto isn't on PATH"

// kotoLogDamaged is why koto's answer doesn't count when it says one of its
// logs ends in half a line. Trying again doesn't mend the log.
const kotoLogDamaged = "koto couldn't be read: one of its logs ends in half a line"

// kotoDamagedSigns are the words koto says so with, on its standard error.
// The first comes with an answer and exit status 0. Its other warnings, about
// its configuration say, don't touch the answer.
var kotoDamagedSigns = [][]byte{[]byte("truncated final line"), []byte("failed to parse last event line")}

// kotoRecordLimit bounds the question. A variable so a test needn't wait.
var kotoRecordLimit = kotoCommandTimeout

// askKotoRecord asks koto whether this computer's store has a record of the
// session, one that never ran a workflow included. The command only reads.
// Only an answer that names the record counts as one. why says, for
// kotoRecordUnconfirmed, what kept niwa from an answer.
func askKotoRecord(ctx context.Context, root, sessionID string) (record kotoRecord, why string) {
	bin, err := lookKoto()
	if err != nil {
		return kotoRecordUnconfirmed, kotoNotOnPath
	}
	ctx, cancel := context.WithTimeout(ctx, kotoRecordLimit)
	defer cancel()
	// The local store whatever backend koto is set to, so the answer needs
	// no network and means this computer.
	out, warned, code, err := runKotoEnv(ctx, bin, root, []string{"KOTO_SESSION_BACKEND=local"},
		"session", "workflows", "--harness-session", sessionID, "--json")
	damaged := func(sign []byte) bool { return bytes.Contains(warned, sign) }
	switch {
	case slices.ContainsFunc(kotoDamagedSigns, damaged):
		return kotoRecordUnconfirmed, kotoLogDamaged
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

// confirmRefusal refuses a cleanup whose stops nobody confirmed: why, that
// nothing was removed, then, if there are any, what niwa couldn't confirm, so
// a caller that never saw the prompt learns it too.
func confirmRefusal(c sessionlist.Candidate, target string, stops []cleanupStop, reason, why, next string) error {
	text := why + "; nothing was removed" + next + "."
	if len(stops) > 0 {
		text += " What niwa couldn't confirm about session " + c.SessionID + ":"
	}
	for _, s := range stops {
		text += " " + s.what
	}
	b := newCleanupBlockers(target, c.InstanceName)
	b.refuse(reason, "%s", text)
	return b.refusal()
}

// confirmCleanup shows the person at the terminal what niwa couldn't confirm
// about c, and the work --discard-unpushed lets go, and asks for a code. nil
// means they typed it. An agent is refused before it is asked: it can give
// itself a terminal, so a terminal alone isn't enough. The caller is placed
// here by cleanupPlace alone, so one that only unplacedAsPerson takes as the
// person is refused too.
func confirmCleanup(c sessionlist.Candidate, target string, need *cleanupNeedsCode) error {
	refuse := func(reason, why string) error {
		return confirmRefusal(c, target, need.stops, reason, why, "")
	}
	decision := "removing a session niwa couldn't confirm is a person's decision"
	if len(need.stops) == 0 {
		decision = "with --" + cleanupConfirmFlag + ", deleting unpushed work is a person's decision"
	}
	place := cleanupPlace(c.WorkspaceRoot)
	switch {
	case place.Kind == attribution.Agent:
		return refuse(clidoc.ReasonSessionContext, decision+", and this runs in an agent session ("+place.Evidence+"); ask a person")
	case !place.IsPerson():
		return refuse(clidoc.ReasonCallerUnplaced, decision+", and niwa can't place this caller as a person at a terminal ("+place.Evidence+")")
	}

	var show strings.Builder
	fmt.Fprintf(&show, "niwa: session %s in instance %s:\n", c.SessionID, removal.ScrubEvidence(c.InstanceName, 80))
	for _, s := range need.stops {
		show.WriteString("  " + s.what)
		if s.ids != "" {
			show.WriteString(" The two ids: " + s.ids)
		}
		show.WriteString("\n")
	}
	show.WriteString(need.seen.lines())
	switch err := confirmOnTerminal(show.String(), "remove it anyway"); {
	case errors.Is(err, errNoTerminal):
		return refuse(clidoc.ReasonNoTerminal, decision+", and there is no terminal to ask for the code on")
	case errors.Is(err, errNotConfirmed):
		return refuse(clidoc.ReasonNotConfirmed, "the code typed didn't match")
	case err != nil:
		return refuse(clidoc.ReasonFailed, err.Error())
	}
	return nil
}
