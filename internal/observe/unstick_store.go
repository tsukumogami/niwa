package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// The unstick store keeps, per watched session, what the observer has to
// remember across its own restarts to decide about a dialog, which dialog the
// session stands on and since when, and its attempt count, and to decide
// about a stop: its cause and first-seen time, what the session was last seen
// doing, and the last decision recorded for it. One private file
// per session lives at ~/.niwa/observer/unstick/<session id>.json, beside the
// record. The pass is its only writer.

// UnstickSchema is the schema every unstick state file carries.
const UnstickSchema = "niwa.observe.unstick/v1"

// unstickDirName is the store's directory under the observer directory.
const unstickDirName = "unstick"

// unstickMax bounds a state file read. A real one is a few hundred bytes.
const unstickMax = 64 << 10

// UnstickState is one session's kept state. Class is the dialog the session
// stands on and FirstSeen the time of the first pass that classed it there;
// both are empty when it stands on none. LastDialog is the time of the latest
// pass that classed it as standing on a dialog, which no dialog's end clears.
// Attempts is how many delivered wakes count against the session, and
// LastAttempt the time of the latest; the count goes back to zero as
// resetAttempts says, and LastAttempt stays. Wakes
// are the times of its delivered wakes in the last DailyWindow, which no
// reset of the count clears. InFlight is the start of an act whose outcome
// isn't drained yet, zero when none is. PendingWake is set while the session
// is stopped by an act whose wake wasn't delivered. DroppedWake is for such a
// wake once it was given up on: the watcher writes and clears it
// (dropped_wake.go), and a removal reads it. Both are set when a later act's
// stop wasn't confirmed: the wake is about that stop, and the mark about the
// earlier one, which stays until the later one is.
type UnstickState struct {
	Schema      string       `json:"schema"`
	Class       Class        `json:"class,omitempty"`
	FirstSeen   time.Time    `json:"first_seen,omitzero"`
	LastDialog  time.Time    `json:"last_dialog,omitzero"`
	Attempts    int          `json:"attempts"`
	LastAttempt time.Time    `json:"last_attempt,omitzero"`
	Wakes       []time.Time  `json:"wakes,omitempty"`
	InFlight    time.Time    `json:"in_flight,omitzero"`
	PendingWake *PendingWake `json:"pending_wake,omitempty"`
	DroppedWake *DroppedWake `json:"dropped_wake,omitempty"`
	Updated     time.Time    `json:"updated"`
	// PromptID is the identity of the permission prompt FirstSeen is about
	// (PromptLook.ID), "" on a question and when niwa couldn't tell which
	// prompt it was. Another one is a new dialog, whose wait starts again.
	PromptID string `json:"prompt_id,omitempty"`
	// CallID is the pending call of the dialog the session stands on, ""
	// when it couldn't be read. A changed call is a new dialog for the
	// workspace's answers and for RefusedAt. On a question FirstSeen, and so
	// niwa's own dialog wait, doesn't move with it. AnswerHold is a hold a
	// leave-standing command gave for this dialog, and AnswerReleased the
	// dialog whose hold a gone answer dropped (answers.go). All three go when
	// the dialog does.
	CallID         string         `json:"call_id,omitempty"`
	AnswerHold     *AnswerHold    `json:"answer_hold,omitempty"`
	AnswerReleased *AnswerRelease `json:"answer_released,omitempty"`
	// Orphan is the orphan path's note for a worker classed as idle: the
	// last decision written for it and when its parent was first seen gone
	// (orphan.go). It goes when the worker leaves the idle class.
	Orphan *OrphanNote `json:"orphan,omitempty"`
	// ModeAnswer is the last answer the workspace's mode command gave
	// about the session on a dialog or owed a wake, or why it couldn't
	// (answers.go). It is kept whatever the session's class, until the next
	// such answer replaces it. An answer about any other stop goes on its
	// decision line alone: keeping it here would write every stopped
	// session's state each pass.
	ModeAnswer *ModeNote `json:"mode_answer,omitempty"`
	// AutoSince is when the session's mode last turned auto, as the last
	// pass under a mode command with final_say read it (ModeAnswer.AutoSince).
	// The dialog wait counts from the later of it and FirstSeen, an owed
	// wake waits as long from it, and an act refuses with mode-changed when
	// its re-check reads a later one.
	AutoSince time.Time `json:"auto_since,omitzero"`
	// RefusedAt is when an act on this dialog was last refused before it
	// stopped or woke anything. The dialog isn't acted on again until
	// RefusedWait later. It goes when the dialog does, or its call changes.
	RefusedAt time.Time `json:"refused_at,omitzero"`
	// BringBack is what the bring-back decision keeps about a stopped or
	// stalled session (bringback.go). No dialog field moves with it, and
	// nothing that clears those touches it.
	BringBack *BringBackState `json:"bring_back,omitempty"`

	// extra are the members of the file niwa doesn't know, written back as
	// they were read (extra_members.go).
	extra *extraMembers
}

// PendingWake is the wake still owed to a session an act stopped without
// delivering one: when the stop settled, the uuid of the transcript's last
// turn then (empty when it couldn't be read, which no later pass can match),
// and the dialog the act was for. A later pass finishes it only while the
// session is still stopped on that turn, and drops it once it is
// PendingWakeMaxAge old. RefusedAt is when a try at it was last refused with
// no wake sent; the next try waits until RefusedWait later. A try refused
// disarmed doesn't set it. UnconfirmedStop says the stop wasn't seen to settle,
// and no pass has read the session as stopped since.
type PendingWake struct {
	StoppedAt time.Time `json:"stopped_at"`
	TurnID    string    `json:"turn_id"`
	Class     Class     `json:"class,omitempty"`
	RefusedAt time.Time `json:"refused_at,omitzero"`

	UnconfirmedStop bool `json:"unconfirmed_stop,omitempty"`

	extra *extraMembers
}

// PendingWakeMaxAge is how long a pending wake is kept before it is dropped
// and the session left stopped for a person.
const PendingWakeMaxAge = 24 * time.Hour

// DroppedWake is the mark a wake leaves when it is given up on: the session
// was stopped in the middle of its work and nobody woke it. StoppedAt and
// TurnID are the dropped wake's, DroppedAt is when it was dropped and Why a
// word for the reason (the Drop words, dropped_wake.go). UnconfirmedStop is
// PendingWake's, and set for a stop command that failed too; Standing doesn't
// look at it. The mark stands until a turn ran after the stop, or a later stop
// that took effect takes its place. One with UnconfirmedStop also goes when a
// pass sees the session running (checkMark), or when any later act stops the
// session (cutBefore). A removal finds the mark through the session's marker,
// or through the session's own id when no marker is there, so whoever writes it
// keeps the marker and this file for as long as it stands, also for a session
// that is gone or finished. Both go once a pass reads the session finished or
// gone, with no act under way and none of its instances there, since nothing is
// left to protect then. An instance is gone when its folder is, or when another
// dispatch's is at its path. While niwa can't tell, both stay (keepsWatching,
// hasInstance).
type DroppedWake struct {
	StoppedAt time.Time `json:"stopped_at"`
	TurnID    string    `json:"turn_id"`
	DroppedAt time.Time `json:"dropped_at"`
	Why       string    `json:"why"`

	UnconfirmedStop bool `json:"unconfirmed_stop,omitempty"`

	extra *extraMembers
}

// WakeStanding is whether a session is still cut off where niwa stopped it. A
// removal keeps the session's instance on every answer but WakeOver, and a
// writer may clear a DroppedWake on WakeOver only, but for one whose stop was
// never confirmed: that one goes too when a pass sees the session running
// (checkMark).
type WakeStanding int

const (
	// WakeCantTell is a transcript that doesn't settle it.
	WakeCantTell WakeStanding = iota
	// WakeCounts is a session that did nothing since the stop.
	WakeCounts
	// WakeOver is a session that had a turn since.
	WakeOver
)

// Standing is whether the dropped wake still counts, from what
// sources.ReadTurnAfter read for its TurnID and StoppedAt. Why, DroppedAt and
// the mark's age have no say, so a word this version doesn't know counts like
// any other.
func (d DroppedWake) Standing(after sources.TurnAfter, readErr error) WakeStanding {
	return standing(after, readErr)
}

// Standing is DroppedWake.Standing for a wake that is still owed.
func (p PendingWake) Standing(after sources.TurnAfter, readErr error) WakeStanding {
	return standing(after, readErr)
}

// InFlightStanding is the same question for an act whose outcome isn't
// recorded, from what sources.ReadTurnAfter read for InFlight's time and no
// turn id. The act may have stopped nothing, so it is never WakeCounts. The
// watcher clears InFlight on its next pass after the act ended, whatever came
// of it (settleAct), and a watcher started after one that died does it for an
// act whose outcome was lost (recoverLostAct). It stays only while no watcher
// runs, or while the session can't be classed.
func InFlightStanding(after sources.TurnAfter, readErr error) WakeStanding {
	if standing(after, readErr) == WakeOver {
		return WakeOver
	}
	return WakeCantTell
}

func standing(after sources.TurnAfter, readErr error) WakeStanding {
	switch {
	case readErr != nil:
		return WakeCantTell
	case after == sources.TurnRanAfter:
		return WakeOver
	case after == sources.NoLineAfter:
		return WakeCounts
	}
	return WakeCantTell
}

// UnstickDir is the store's directory for home.
func UnstickDir(home string) string {
	return filepath.Join(hostdir.ObserverDir(home), unstickDirName)
}

// unstickPath is the state file for sessionID, refused for an id that isn't a
// bare name so the path can't leave the store, and for the host file's name.
func unstickPath(home, sessionID string) (string, error) {
	if !runner.BareName(sessionID) || sessionID == unstickHostName {
		return "", fmt.Errorf("session id %q is not a bare name", sessionID)
	}
	return filepath.Join(UnstickDir(home), sessionID+".json"), nil
}

// ReadUnstickState reads sessionID's kept state. A session with no file, or a
// store not made yet, has no history: a zero state and no error. A file that
// isn't a private regular file of the user's, is too large, doesn't parse or
// carries another schema is an error, and the caller treats the state as
// unreadable.
func ReadUnstickState(home, sessionID string) (UnstickState, error) {
	path, err := unstickPath(home, sessionID)
	if err != nil {
		return UnstickState{}, err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return UnstickState{Schema: UnstickSchema}, nil
	}
	if err := hostdir.CheckPrivateDir(UnstickDir(home)); err != nil {
		return UnstickState{}, err
	}
	data, err := readPrivateFile(path, unstickMax)
	if err != nil {
		return UnstickState{}, fmt.Errorf("the unstick state %s: %w", path, err)
	}
	var st UnstickState
	if err := json.Unmarshal(data, &st); err != nil {
		return UnstickState{}, fmt.Errorf("the unstick state %s doesn't parse", path)
	}
	if st.Schema != UnstickSchema {
		return UnstickState{}, fmt.Errorf("the unstick state %s has schema %q, want %q", path, st.Schema, UnstickSchema)
	}
	if st.Attempts < 0 {
		return UnstickState{}, fmt.Errorf("the unstick state %s has a negative attempt count", path)
	}
	if st.BringBack != nil {
		for cause, n := range st.BringBack.Attempts {
			if n < 0 {
				return UnstickState{}, fmt.Errorf("the unstick state %s has a negative attempt count for %q", path, cause)
			}
		}
	}
	return st, nil
}

// WriteUnstickState writes sessionID's state, made private first: the store
// directory 0700 and the file 0600, written beside its final name and renamed
// into place so a reader never sees half a file. Wakes older than
// DailyWindow before the state's Updated time are dropped.
func WriteUnstickState(home, sessionID string, st UnstickState) error {
	path, err := unstickPath(home, sessionID)
	if err != nil {
		return err
	}
	st.Schema = UnstickSchema
	st.FirstSeen = st.FirstSeen.UTC()
	st.LastDialog = st.LastDialog.UTC()
	st.LastAttempt = st.LastAttempt.UTC()
	st.InFlight = st.InFlight.UTC()
	st.RefusedAt = st.RefusedAt.UTC()
	if st.PendingWake != nil {
		pw := *st.PendingWake
		pw.StoppedAt = pw.StoppedAt.UTC()
		pw.RefusedAt = pw.RefusedAt.UTC()
		st.PendingWake = &pw
	}
	if st.DroppedWake != nil {
		dw := *st.DroppedWake
		dw.StoppedAt = dw.StoppedAt.UTC()
		dw.DroppedAt = dw.DroppedAt.UTC()
		st.DroppedWake = &dw
	}
	if st.Orphan != nil {
		n := *st.Orphan
		n.GoneSince = n.GoneSince.UTC()
		st.Orphan = &n
	}
	if st.BringBack != nil {
		b := st.BringBack.utc()
		st.BringBack = &b
	}
	st.Updated = st.Updated.UTC()
	st.Wakes = keepWithin(st.Wakes, st.Updated, DailyWindow)
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := writeUnstickFile(home, path, data); err != nil {
		return fmt.Errorf("writing the unstick state of session %s: %w", sessionID, err)
	}
	return nil
}

// writeUnstickFile writes data to path in the store, made private first: the
// store directory 0700 and the file 0600, written beside its final name and
// renamed into place so a reader never sees half a file.
func writeUnstickFile(home, path string, data []byte) error {
	return writePrivateFile(UnstickDir(home), path, data)
}

// writePrivateFile writes data to path, a file in dir, made private first:
// dir 0700 and the file 0600, written beside its final name and renamed into
// place so a reader never sees half a file.
func writePrivateFile(dir, path string, data []byte) error {
	if err := hostdir.EnsurePrivateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	werr := tmp.Chmod(0o600)
	if werr == nil {
		_, werr = tmp.Write(append(data, '\n'))
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmpPath, path)
	}
	if werr != nil {
		_ = os.Remove(tmpPath)
		return werr
	}
	return nil
}

// keepWithin is ts without the times window or more before now, in UTC.
func keepWithin(ts []time.Time, now time.Time, window time.Duration) []time.Time {
	var kept []time.Time
	for _, t := range ts {
		if now.Sub(t) < window {
			kept = append(kept, t.UTC())
		}
	}
	return kept
}

// RemoveUnstickState removes sessionID's state; one already gone is no error.
func RemoveUnstickState(home, sessionID string) error {
	path, err := unstickPath(home, sessionID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the unstick state of session %s: %w", sessionID, err)
	}
	return nil
}

// moveUnstickState files from's state under to, replacing one already there:
// the state that is moved is the older, and its counts stand. It is one
// rename, so a crash leaves the state under one id or the other, never both,
// and a state that can't be read moves as it is. No state under from is no
// error, which makes a move that was cut short safe to run again.
//
// The replaced state's owed wake and mark aren't lost: when their stop is the
// later confirmed one, or the moved state has neither, they are written into
// the moved state before the rename. A move cut short between the two finds
// them there.
func moveUnstickState(home, from, to string) error {
	src, err := unstickPath(home, from)
	if err != nil {
		return err
	}
	dst, err := unstickPath(home, to)
	if err != nil {
		return err
	}
	if err := keepLaterCut(home, from, to); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("moving the unstick state of session %s to %s: %w", from, to, err)
	}
	return nil
}

// onDialog is the state after a pass classes the session as standing on
// class at now: the same dialog keeps its first-seen time, and a new one, or
// one the state has no time for, starts it at now. Either way now is the
// latest dialog pass.
//
// prompt is a permission prompt's identity as this pass read it. One prompt
// can follow another with no pass in between, so one not known to be the
// kept one (SamePrompt) is a new dialog. A question's isn't kept: any
// question that follows another shares its wait.
//
// callID is the dialog's pending call as this pass read it. A new dialog, or
// a call that changed under the same one, drops the answers' hold and
// release and the time an act was refused, since they are about another dialog.
func (st UnstickState) onDialog(class Class, callID, prompt string, now time.Time) UnstickState {
	if class != ClassPermissionPrompt {
		prompt = ""
	}
	another := class == ClassPermissionPrompt && !SamePrompt(st.PromptID, prompt)
	if st.Class != class || st.FirstSeen.IsZero() || another {
		st.Class, st.PromptID = class, prompt
		st.FirstSeen = now
		st.AnswerHold, st.AnswerReleased = nil, nil
		st.RefusedAt = time.Time{}
	}
	if st.CallID != callID {
		st.CallID = callID
		st.AnswerHold, st.AnswerReleased = nil, nil
		st.RefusedAt = time.Time{}
	}
	st.LastDialog = now
	st.Updated = now
	return st
}

// resetAttempts puts the attempt count back at zero, as the PRD's R8 says,
// for a pass at now after the latest attempt: one that classes the session
// as a turn that ended with nothing waiting on a person (endedFree), or one
// AttemptLapse or more after the latest attempt with no pass since classing
// the session as standing on a dialog. It runs before the pass's own dialog
// is noted, so that pass doesn't count. A pass classing the session as
// working resets nothing, so a worker that returns to the same prompt after
// every wake reaches the limit. Only the count goes: the wakes and the
// host's acts keep counting toward their limits. It reports whether the
// count changed.
func (st *UnstickState) resetAttempts(endedFree bool, now time.Time) bool {
	if st.Attempts == 0 || !now.After(st.LastAttempt) {
		return false
	}
	if !endedFree && (now.Sub(st.LastAttempt) < AttemptLapse || st.LastDialog.After(st.LastAttempt)) {
		return false
	}
	st.Attempts = 0
	return true
}

// resetAttemptsOnActivity puts the attempt count back at zero when a person
// was active in the session after its latest attempt (R8). An activity time
// that couldn't be read resets nothing.
func (st *UnstickState) resetAttemptsOnActivity(activity Fact[time.Time]) {
	if st.Attempts > 0 && activity.OK && activity.Value.After(st.LastAttempt) {
		st.Attempts = 0
	}
}

// clearDialog drops everything the state keeps about the dialog the session
// stood on: its class and first-seen time, its prompt's identity, its call id,
// the answers' hold and release, and the time an act on it was refused.
func (st *UnstickState) clearDialog() {
	st.Class, st.FirstSeen = "", time.Time{}
	st.PromptID, st.CallID = "", ""
	st.AnswerHold, st.AnswerReleased = nil, nil
	st.RefusedAt = time.Time{}
}

// refusedLately reports whether an act refused at at is less than RefusedWait
// before now. A time after now, as a clock set back leaves, doesn't count, so
// it can't hold a session longer than the wait.
func refusedLately(at, now time.Time) bool {
	return !at.IsZero() && !at.After(now) && now.Sub(at) < RefusedWait
}

// offDialog is the state after a pass classes the session as standing on no
// dialog: the dialog and its time are dropped, so the next one counts from
// its own first pass. changed is false when there was nothing to drop.
func (st UnstickState) offDialog(now time.Time) (UnstickState, bool) {
	if st.Class == "" && st.FirstSeen.IsZero() && st.PromptID == "" && st.CallID == "" && st.AnswerHold == nil && st.AnswerReleased == nil && st.RefusedAt.IsZero() {
		return st, false
	}
	st.clearDialog()
	st.Updated = now
	return st, true
}
