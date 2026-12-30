package observe

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// An act stops a session in the middle of its work and then owes it a wake.
// When that wake is given up on, the session's state keeps a mark
// (UnstickState.DroppedWake) until the session has run a turn again, so that
// it can still be told from one that ended by itself. The mark is for whoever
// asks about the session later: the watcher never stops or wakes one because
// of it.

// The words a mark gives for why its wake was dropped. A reader counts a mark
// whose word it doesn't know. Three more come from a niwa stop that stands, or
// may: WhyStoppedOnPurpose, WhyReleaseUnknown and WhyStopNoteUnreadable.
const (
	// DropTooOld is a wake PendingWakeMaxAge old.
	DropTooOld = "too-old"
	// DropTurnUnknown is a stop whose last turn couldn't be read.
	DropTurnUnknown = "turn-unknown"
	// DropTranscriptUnreadable is a transcript that couldn't be read right
	// before the wake.
	DropTranscriptUnreadable = "transcript-unreadable"
	// DropTurnUnproven is a transcript that ended on another line than the
	// stop left it on, with no turn shown to have run, or an act whose stop
	// can't be told from a person's: its outcome was lost (recoverLostAct), or
	// its stop command failed (settleAct).
	DropTurnUnproven = "turn-unproven"
	// DropNotStopped is a session that was running again.
	DropNotStopped = "not-stopped"
	// DropFinished is a session that read finished.
	DropFinished = "finished"
	// DropEntryGone is a session with no job entry left to wake.
	DropEntryGone = "entry-gone"
	// DropWakeUnconfirmed is a wake that was sent, with nothing to show that
	// the session took it.
	DropWakeUnconfirmed = "wake-unconfirmed"
	// DropWokeWithDrift is a wake that arrived, after which retask stopped the
	// session again because its saved options had changed.
	DropWokeWithDrift = "woke-with-drift"
)

// readTurnAfter is sources.ReadTurnAfter; a test counts its calls.
var readTurnAfter = sources.ReadTurnAfter

// markLook is the transcript a mark was last held against, by its path, size
// and time, and the stop the mark is about. While none of them changes, the
// answer doesn't either, and the read can go back 64 MiB.
type markLook struct {
	path    string
	size    int64
	mod     int64
	turnID  string
	stopped int64
}

// dropWake gives up on the wake owed after stop, whose StoppedAt, TurnID and
// UnconfirmedStop are set: st owes none any more, and keeps a mark naming why.
// Whether a turn has run since the stop is for checkMark, which the pass that
// dropped the wake asks next.
//
// A stop that wasn't confirmed leaves an older mark as it is (cutBefore), even
// when it did stop the session: the state holds one mark, and the older one
// keeps the session all the same. That holds only while no wake arrived since
// the older stop, whose turn would end that mark (settleAct sees to it).
func (st *UnstickState) dropWake(stop DroppedWake, why string, now time.Time) {
	st.PendingWake = nil
	if stop.UnconfirmedStop && st.cutBefore() {
		return
	}
	stop.DroppedAt, stop.Why = now, why
	st.DroppedWake = &stop
}

// oweWake owes st the wake pw. An older mark goes, since pw's stop takes its
// place, but not before that stop is confirmed (confirmStop).
func (st *UnstickState) oweWake(pw PendingWake) {
	if !pw.UnconfirmedStop || !st.cutBefore() {
		st.DroppedWake = nil
	}
	st.PendingWake = &pw
}

// cutBefore reports whether st holds a mark whose stop took effect. Only a turn
// that ran, or a later stop that took effect too, may end that one.
func (st *UnstickState) cutBefore() bool {
	return st.DroppedWake != nil && !st.DroppedWake.UnconfirmedStop
}

// sinceAct is what m's transcript shows since a lost act began.
type sinceAct int

const (
	// sinceNothing is no turn shown: none came, or the transcript doesn't settle
	// it or can't be read.
	sinceNothing sinceAct = iota
	// sinceEnded is a turn that ended by itself.
	sinceEnded
	// sinceCut is a turn that didn't.
	sinceCut
	// sinceUnproven is a person's interruption, or a turn nothing dates.
	sinceUnproven
)

// turnSince reads what m's transcript shows since at, when a lost act began.
//
// owed is the wake m is still owed, if any. The dates may not show a turn that
// this wake's turn id does, when a line has none or the clock was set back, and
// the wake would later end on it. So the look that would end it is made too. A
// turn only that look shows is unproven, however the transcript ends: one cut
// off or interrupted may be among the lines.
func (w *Watcher) turnSince(m Marker, at time.Time, owed *PendingWake) (sinceAct, error) {
	path, err := w.transcriptPath(m)
	if err != nil {
		return sinceNothing, err
	}
	after, err := readTurnAfter(path, "", at)
	if err != nil {
		return sinceNothing, err
	}
	switch after {
	case sources.TurnInterruptedAfter:
		return sinceUnproven, nil
	case sources.TurnCutAfter:
		return sinceCut, nil
	case sources.TurnRanAfter:
		return sinceEnded, nil
	}
	if owed == nil {
		return sinceNothing, nil
	}
	byID, err := readTurnAfter(path, owed.TurnID, owed.StoppedAt)
	if err != nil || byID != sources.TurnRanAfter {
		return sinceNothing, err
	}
	return sinceUnproven, nil
}

// stoppedByAct reports whether m's stop note shows that the lost act which began
// at started stopped the session: the note is the observer's own, written since
// then, and no turn is known or suspected after it. The observer writes it right
// before it stops a session, after its last look at the dialog. Nothing else
// that is kept says who stopped one.
func (w *Watcher) stoppedByAct(m Marker, started, now time.Time) bool {
	if w.cfg.StopFacts == nil {
		return false
	}
	note := w.cfg.StopFacts(m, now).StopNote
	return note.Kind == NoteRetask && note.ByObserver && !note.TurnUnknown && !note.WrittenAt.Before(started)
}

// lookAtMark clears st's mark once the transcript shows a turn after the stop
// it is about, and reports whether it did. A transcript that hasn't changed
// since the last look isn't read again.
func (w *Watcher) lookAtMark(m Marker, st *UnstickState) (cleared bool) {
	d := st.DroppedWake
	path, err := w.transcriptPath(m)
	if err != nil {
		return false
	}
	// Taken before the read, so a line written during it is read next time.
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	look := markLook{path: path, size: info.Size(), mod: info.ModTime().UnixNano(), turnID: d.TurnID, stopped: d.StoppedAt.UnixNano()}
	if w.markLooks[m.SessionID] == look {
		return false
	}
	after, err := readTurnAfter(path, d.TurnID, d.StoppedAt)
	if d.Standing(after, err) == WakeOver {
		st.DroppedWake = nil
		delete(w.markLooks, m.SessionID)
		return true
	}
	if err == nil {
		if w.markLooks == nil {
			w.markLooks = map[string]markLook{}
		}
		w.markLooks[m.SessionID] = look
	}
	return false
}

// checkMark brings st's mark up to date with a pass that classed the session
// as class, and reports whether st changed. A mark whose stop was never seen
// to take effect goes when the session is running: an answer to its prompt
// carries the turn on without a new one, so nothing else would end the mark.
// That is the one case a mark goes without a turn shown.
func (w *Watcher) checkMark(m Marker, class Class, st *UnstickState) bool {
	if st.DroppedWake == nil {
		return false
	}
	if st.DroppedWake.UnconfirmedStop && class.State() != StateStopped {
		st.DroppedWake = nil
		return true
	}
	return w.lookAtMark(m, st)
}

// confirmStop notes that a pass classed the session as stopped: a stop that
// wasn't confirmed took effect after all, and an owed wake's takes the place of
// an older mark. It reports whether st changed.
func (st *UnstickState) confirmStop(class Class) (changed bool) {
	if class.State() != StateStopped {
		return false
	}
	if p := st.PendingWake; p != nil && p.UnconfirmedStop {
		p.UnconfirmedStop, st.DroppedWake, changed = false, nil, true
	}
	if d := st.DroppedWake; d != nil && d.UnconfirmedStop {
		d.UnconfirmedStop, changed = false, true
	}
	return changed
}

// staleWord is why finishPending gives up on pw for a session classed as
// class, "" when it doesn't.
func staleWord(pw PendingWake, class Class, now time.Time) string {
	switch {
	case pw.TurnID == "":
		return DropTurnUnknown
	case class == ClassGone:
		return DropEntryGone
	case class == ClassFinished:
		return DropFinished
	case class.State() != StateStopped:
		return DropNotStopped
	case now.Sub(pw.StoppedAt) >= PendingWakeMaxAge:
		return DropTooOld
	}
	return ""
}

// stop is the stop p's wake is owed for, as a mark names it.
func (p PendingWake) stop() DroppedWake {
	return DroppedWake{StoppedAt: p.StoppedAt, TurnID: p.TurnID, UnconfirmedStop: p.UnconfirmedStop}
}

// actStop is the wake o's act left its session owed, or would have: the one it
// was finishing, or the one its own stop made. ok is false when the act
// stopped nothing. An act that ended without noting when its stop settled
// gives the act's start, or its end when the transcript's last turn can't be
// read either: with no turn to compare, only the time tells a later turn from
// an earlier one.
func (w *Watcher) actStop(o actOutcome) (pw PendingWake, ok bool) {
	switch {
	case o.req.Finish:
		return PendingWake{StoppedAt: o.req.StoppedAt, TurnID: o.req.TurnID, Class: o.req.Class}, true
	case !o.res.Stopped:
		return PendingWake{}, false
	case !o.res.StoppedAt.IsZero():
		return PendingWake{StoppedAt: o.res.StoppedAt, TurnID: o.res.TurnID, Class: o.req.Class}, true
	}
	pw = PendingWake{StoppedAt: o.started, TurnID: w.lastTurnID(o.m), Class: o.req.Class, UnconfirmedStop: true}
	if pw.TurnID == "" {
		pw.StoppedAt = o.at
	}
	return pw, true
}

// dropActWake drops the wake o's act was finishing, or the one its own stop
// would have left. An act that stopped nothing leaves no mark.
func (w *Watcher) dropActWake(o actOutcome, st *UnstickState, why string, now time.Time) {
	pw, ok := w.actStop(o)
	if !ok {
		st.PendingWake = nil
		return
	}
	st.dropWake(pw.stop(), why, now)
}

// keepsWatching reports whether m, a finished or gone session, keeps its
// marker and its state: while an instance of it is there (hasInstance) and the
// state holds a mark, a wake still owed or an act not settled yet, or can't be
// read. An act still under way keeps both whatever the instance, since its
// outcome would write the state again with no marker left to find it by.
func (w *Watcher) keepsWatching(m Marker) bool {
	if w.actor.holds(m.SessionID) {
		return true
	}
	st, err := ReadUnstickState(w.cfg.Home, m.SessionID)
	if err == nil && st.DroppedWake == nil && st.PendingWake == nil && st.InFlight.IsZero() {
		return false
	}
	if !w.hasInstance(m) {
		return false
	}
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the unstick state of session %s couldn't be read: %v", m.SessionID, err))
	}
	return true
}

// hasInstance reports whether an instance of m's session is there: the one m
// names, or another the session was in (Config.OtherInstance). One that can't
// be looked at counts as there, and one another dispatch has made at the same
// path since counts as gone (Config.InstanceRetaken).
func (w *Watcher) hasInstance(m Marker) bool {
	_, err := os.Lstat(m.Instance)
	if !errors.Is(err, os.ErrNotExist) && (w.cfg.InstanceRetaken == nil || !w.cfg.InstanceRetaken(m)) {
		return true
	}
	if w.cfg.OtherInstance == nil {
		return false
	}
	there, err := w.cfg.OtherInstance(m)
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("session %s has work left open and is watched on, since niwa can't tell whether an instance of it is there: %v", m.SessionID, err))
		return true
	}
	return there
}

// lastCut is the stop st's owed wake or mark is about: the later confirmed one
// of the two, or the later one when neither is confirmed. ok is false when st
// has neither.
func (st UnstickState) lastCut() (stop DroppedWake, ok bool) {
	if st.PendingWake != nil {
		stop, ok = st.PendingWake.stop(), true
	}
	if d := st.DroppedWake; d != nil && (!ok || d.cutLater(stop)) {
		stop, ok = *d, true
	}
	return stop, ok
}

// cutLater reports whether d's stop outranks other's: a confirmed one does
// before one that isn't, and else the later one.
func (d DroppedWake) cutLater(other DroppedWake) bool {
	if d.UnconfirmedStop != other.UnconfirmedStop {
		return !d.UnconfirmedStop
	}
	return d.StoppedAt.After(other.StoppedAt)
}

// keepLaterCut carries the owed wake and the mark of the state under to into
// the one under from, which is about to replace it (moveUnstickState), when
// their stop outranks from's (lastCut, cutLater) or from's state has neither.
// The two go together, whichever state they come from. With no state under
// from, or one of the two unreadable, it changes nothing.
func keepLaterCut(home, from, to string) error {
	src, err := unstickPath(home, from)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(src); err != nil {
		return nil
	}
	moved, err := ReadUnstickState(home, from)
	if err != nil {
		return nil
	}
	there, err := ReadUnstickState(home, to)
	if err != nil {
		return nil
	}
	theirs, has := there.lastCut()
	ours, both := moved.lastCut()
	if !has || both && !theirs.cutLater(ours) {
		return nil
	}
	moved.PendingWake, moved.DroppedWake = there.PendingWake, there.DroppedWake
	return WriteUnstickState(home, from, moved)
}

// unstickSessions lists the sessions that have a kept state. A store not made
// yet holds none.
func unstickSessions(home string) ([]string, error) {
	dir := UnstickDir(home)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", dir, err)
	}
	var ids []string
	for _, e := range entries {
		name := e.Name()
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || strings.HasPrefix(name, ".") || id == unstickHostName {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// unmarked reports whether session has no marker. One that can't be looked for
// isn't said to be missing.
func unmarked(home, session string) bool {
	_, err := os.Lstat(filepath.Join(hostdir.ObserverWatchedDir(home), session+markerSuffix))
	return errors.Is(err, os.ErrNotExist)
}

// clearUnmarkedStates removes the kept states no marker leads to, which a
// watcher killed between a marker's removal and its state's left behind. One
// that says its session was cut off stays, and the log names it: no pass reads
// it, so only a person can see to it. One that can't be read stays too.
//
// It runs once, under the watcher's lock and before the first pass, so no act
// is under way. A marker counts as there when it can't be read. The state under
// an earlier id some marker still names isn't removed either, since that
// session's move may not be finished, and while any marker can't be read nothing
// is, since it could name such an id.
func clearUnmarkedStates(cfg Config) {
	say := func(err error) { fmt.Fprintf(cfg.Log, "niwa observe: %v\n", err) }
	ids, err := unstickSessions(cfg.Home)
	if err != nil {
		say(err)
		return
	}
	now := map[string]string{} // the id each earlier one's session has now
	markers, bad := ReadMarkers(hostdir.ObserverWatchedDir(cfg.Home))
	for _, m := range markers {
		now[m.PreviousID] = m.SessionID
	}
	for _, id := range ids {
		if !unmarked(cfg.Home, id) {
			continue
		}
		st, err := ReadUnstickState(cfg.Home, id)
		if err != nil {
			say(fmt.Errorf("session %s has no marker, and its state is left as it is: %w", id, err))
			continue
		}
		if owed := st.owed(); owed != "" {
			what := "so it isn't watched"
			if now[id] != "" {
				what = "since it is watched as " + now[id]
			}
			say(fmt.Errorf("session %s has no marker, %s, but %s says %s; look at the session, if its instance is still there, and remove the file once nothing is owed", id, what, filepath.Join(UnstickDir(cfg.Home), id+".json"), owed))
			continue
		}
		if now[id] != "" || len(bad) > 0 {
			continue
		}
		if err := RemoveUnstickState(cfg.Home, id); err != nil {
			say(err)
		}
	}
}

// owed says in words what st holds of work an act cut off, "" for nothing.
func (st UnstickState) owed() string {
	var parts []string
	if p := st.PendingWake; p != nil {
		parts = append(parts, "it is owed a wake for its stop at "+p.StoppedAt.UTC().Format(time.RFC3339))
	}
	if d := st.DroppedWake; d != nil {
		parts = append(parts, fmt.Sprintf("the wake for its stop at %s was given up on (%s)", d.StoppedAt.UTC().Format(time.RFC3339), oneLine(d.Why, 64)))
	}
	if !st.InFlight.IsZero() {
		parts = append(parts, "an act on it began at "+st.InFlight.UTC().Format(time.RFC3339)+" and its end was never recorded")
	}
	return strings.Join(parts, ", and ")
}
