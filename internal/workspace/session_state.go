package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
)

// The session-state store keeps what niwa records about a dispatched session
// after its launch: the session's current mode, once someone changes it, and
// the ledger of prompts niwa itself put into its transcript. It lives in the
// launch store beside the holds, outside every instance; a program inside the
// session finds its own file through NIWA_SESSION_STATE_DIR, which dispatch
// and resume set, and reads it without a lock. The launch record and the
// settings Claude Code saved with the job are never touched by it: resume and
// retask compare those against what they relaunch with, and a mode switch
// must not look like drift to them.
//
// The file is created lazily, by the first change. Until it exists a reader
// takes the mode from the launch record, so a session dispatched before this
// store existed reads without anything being written for it.

// SessionStateSchema is the first schema, which every write produces while
// the file holds no fact that needs v2.
const SessionStateSchema = "niwa.session-state/v1"

// SessionStateSchemaV2 is the schema a write produces when the file holds a
// fact only v2 has a field for: an attribution on the mode, a via on an
// agent's change, or an outside-resume ledger entry (see needsV2). A file
// that holds none of them is written as v1, so the niwa releases before this
// one that read only v1 keep writing it. A release that reads v2 but doesn't
// write it refuses any write to a v2 file rather than setting it aside, and
// so is the floor for a downgrade.
const SessionStateSchemaV2 = "niwa.session-state/v2"

// sessionStateSchemaNewest is the newest schema this niwa writes. A write
// against a file of a later one is refused (see ErrSessionStateNewer).
const sessionStateSchemaNewest = SessionStateSchemaV2

// sessionStateSchemaPrefix is what every session-state schema starts with,
// followed by its version number.
const sessionStateSchemaPrefix = "niwa.session-state/v"

// SessionStateDirName is the directory under the launch store that holds the
// session-state files, one per session, and their lock files.
const SessionStateDirName = "session-state"

// MaxSessionStateBytes bounds a session-state read.
const MaxSessionStateBytes = 64 << 10

// Who set a session's mode, as the state file records it. The dispatch-time
// mode is never written here: it is read from the launch record.
const (
	ModeSetByPerson = "person"
	ModeSetByAgent  = "agent"
)

// How a mode change arrived: from outside any session, or in a turn a person
// typed in the session. A v1 file gives it only on a person's change; a v2
// file can give an agent's change in-session-turn.
const (
	ModeViaOutside       = "outside"
	ModeViaInSessionTurn = "in-session-turn"
)

// sessionStateLockTimeout is how long a writer waits for a session's lock
// before giving up. A package variable so tests can shorten it.
var sessionStateLockTimeout = 5 * time.Second

// ErrSessionStateNoChange is what an UpdateSessionState callback returns to
// say there is nothing to write. The update then leaves the file as it is.
var ErrSessionStateNoChange = errors.New("no change to the session state")

// ErrSessionStateNewer is wrapped by the error a write returns when the file
// on disk has a schema newer than any this niwa writes. The write is refused
// and the file is left byte for byte as it was: writing it in an older schema
// would drop the newer fields, and setting it aside would lose the mode it
// records.
var ErrSessionStateNewer = errors.New("the session state's schema is newer than the one this niwa writes")

// ErrSessionStateBusy wraps a failure to take a session's state lock: another
// writer held it past the timeout, or the platform has no file locking.
var ErrSessionStateBusy = errors.New("the session state is locked by another writer")

// ModeFact is a session's current mode as a change recorded it.
type ModeFact struct {
	Value string `json:"value"`
	SetBy string `json:"set_by"`
	// Via is how the change arrived. A person's change always gives one; an
	// agent's gives in-session-turn or nothing, and only in a v2 file.
	Via   string    `json:"via,omitempty"`
	SetAt time.Time `json:"set_at"`
	// Attribution is who made the change, as niwa placed the caller. Nil on
	// a fact written before niwa placed callers: such a person's fact reads
	// as a person's, unverified (see Unverified). Only a v2 file carries one,
	// and its kind matches SetBy.
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
}

// Unverified reports whether m is a person's change with no attribution:
// one niwa recorded from the caller's environment, before it placed callers.
// It still reads as a person's, and is shown with the word "unverified".
func (m ModeFact) Unverified() bool {
	return m.SetBy == ModeSetByPerson && m.Attribution == nil
}

// The kinds of prompt a ledger entry records: a retask, a watch continuation
// and the session observer's wake (all three through the shared retask core),
// and a resume with a prompt. A session observer outside niwa that puts
// prompts of its own into a session writes LedgerKindObserve too; niwa reads
// and claims every kind alike.
const (
	LedgerKindRetask        = "retask"
	LedgerKindWatchContinue = "watch-continue"
	LedgerKindResume        = "resume"
	LedgerKindObserve       = "observe"
)

// LedgerKindOutsideResume is the ledger kind recorded when a session is
// resumed from outside niwa. It appears only in a v2 file, so appending one
// moves the file to v2.
const LedgerKindOutsideResume = "outside-resume"

// MaxLedgerEntries is how many of its own ledger entries niwa keeps: the
// newest ones. Outside-resume entries are bounded apart from it
// (AppendOutsideResume).
// A file another writer left longer still reads; niwa's next append trims it.
const MaxLedgerEntries = 32

// LedgerEntry records that a program put a prompt into the session's
// transcript at At. It never holds the prompt's text.
type LedgerEntry struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	// By names who put the prompt there, when the writer says: niwa's
	// observer names its watcher and who armed the host. Other writers leave
	// it out.
	By *LedgerActor `json:"by,omitempty"`
}

// LedgerActor names who put a ledger entry's prompt into the transcript:
// Watcher names the watcher process, ArmedByUser and ArmedByPrincipal who
// armed the host it acted on.
type LedgerActor struct {
	Watcher          string `json:"watcher,omitempty"`
	ArmedByUser      string `json:"armed_by_user,omitempty"`
	ArmedByPrincipal string `json:"armed_by_principal,omitempty"`
}

// ValidLedgerKind reports whether kind is one of the ledger kinds this niwa
// writes: the four a v1 file holds, and outside-resume, which only a v2 file
// holds.
func ValidLedgerKind(kind string) bool {
	switch kind {
	case LedgerKindRetask, LedgerKindWatchContinue, LedgerKindResume, LedgerKindObserve, LedgerKindOutsideResume:
		return true
	}
	return false
}

// needsV2 reports whether st holds a fact only v2 has a field for: an
// attribution on the mode, a via on an agent's change, an outside-resume
// ledger entry, or a checkpoint's last unattributed turn. The last keeps a
// niwa that reads v2 but doesn't write it from rewriting the checkpoint
// without it.
func needsV2(st SessionState) bool {
	if m := st.Mode; m != nil && (m.Attribution != nil || (m.SetBy == ModeSetByAgent && m.Via != "")) {
		return true
	}
	if cp := st.Checkpoint; cp != nil && cp.LastUnattributedAt != nil {
		return true
	}
	if st.HookEvictedThrough != nil {
		return true
	}
	for _, e := range st.Ledger {
		if e.Kind == LedgerKindOutsideResume {
			return true
		}
	}
	return false
}

// schemaFor is the schema a write of st produces: v2 exactly when st holds a
// fact that needs it, and v1 otherwise, so a file moves to v2 only when it
// gains such a fact.
func schemaFor(st SessionState) string {
	if needsV2(st) {
		return SessionStateSchemaV2
	}
	return SessionStateSchema
}

// Checkpoint is the activity a writing command resolved from the session's
// transcript, saved so a later read whose 8 MiB tail no longer reaches the
// person's last turn still knows it. LastPersonAt is nil when the command
// found no person's activity at all; LastUnattributedAt, likewise, when it
// found no unattributed turn (one a resume claimed), and only a v2 file
// carries it. ScannedSize is the transcript's size when it was scanned, and
// At is when the checkpoint was saved.
type Checkpoint struct {
	LastPersonAt       *time.Time `json:"last_person_at,omitempty"`
	LastUnattributedAt *time.Time `json:"last_unattributed_at,omitempty"`
	ScannedSize        int64      `json:"scanned_size"`
	At                 time.Time  `json:"at"`
}

// SessionState is the session-state file. Mode is nil until someone changes
// the session's mode. Ledger records the prompts programs put into the
// session's transcript, oldest first, so the activity read never counts one
// of them as a person's turn; a file written before the ledger existed has
// none, and a mode switch leaves it as it is. Checkpoint is nil until a
// writing command saves one.
type SessionState struct {
	Schema     string        `json:"schema"`
	SessionID  string        `json:"session_id"`
	Mode       *ModeFact     `json:"mode,omitempty"`
	Ledger     []LedgerEntry `json:"ledger,omitempty"`
	Checkpoint *Checkpoint   `json:"checkpoint,omitempty"`
	// HookEvictedThrough is the newest time of an outside-resume entry the
	// ledger dropped without proof that no turn's reading rested on it
	// (AppendOutsideResume's backstop), or nil when none was. Readers take
	// every turn no entry claims, dated at or before it plus the claim
	// window, as unattributed, so a dropped entry's turn never reads as a
	// person's. Only a v2 file carries it.
	HookEvictedThrough *time.Time `json:"hook_evicted_through,omitempty"`
}

// SessionStateDir is the session-state directory under root.
func SessionStateDir(root string) string {
	return filepath.Join(LaunchDir(root), SessionStateDirName)
}

// SessionStatePath is the path of sessionID's state file under root. The
// session id is validated before any path is built from it, so no id can name
// a path outside the directory.
func SessionStatePath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(SessionStateDir(root), sessionID+".json"), nil
}

func sessionStateLockPath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(SessionStateDir(root), sessionID+".lock"), nil
}

// sessionStateSchemaVersion is the version number schema names, and false
// when schema isn't a session-state schema at all.
func sessionStateSchemaVersion(schema string) (int, bool) {
	digits, ok := strings.CutPrefix(schema, sessionStateSchemaPrefix)
	if !ok || digits == "" || digits[0] == '0' || len(digits) > 9 {
		return 0, false
	}
	n := 0
	for _, c := range digits {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// newerSessionStateSchema reports whether schema is a session-state schema
// newer than any this niwa writes.
func newerSessionStateSchema(schema string) bool {
	n, ok := sessionStateSchemaVersion(schema)
	writes, _ := sessionStateSchemaVersion(sessionStateSchemaNewest)
	return ok && n > writes
}

// refuseNewerSessionState is the error a write returns for a file whose
// schema is newer than any this niwa writes. It names the schema.
func refuseNewerSessionState(schema string) error {
	return fmt.Errorf("%w: the file is %s and this niwa writes up to %s, so it was left as it is; upgrade niwa to change it", ErrSessionStateNewer, schema, sessionStateSchemaNewest)
}

// checkSessionState reports why st can't be sessionID's state, or nil. It
// takes a v1 or a v2 file, and holds each to its own schema: a v1 file can't
// carry a v2 field. A write sets the schema from what the state holds
// (schemaFor) before it checks, so it never fails here for the schema.
func checkSessionState(st SessionState, sessionID string) error {
	var v2 bool
	switch st.Schema {
	case SessionStateSchema:
	case SessionStateSchemaV2:
		v2 = true
	default:
		return fmt.Errorf("the session state's schema is not %s or %s", SessionStateSchema, SessionStateSchemaV2)
	}
	if st.SessionID != sessionID {
		return errors.New("the session state names another session")
	}
	if m := st.Mode; m != nil {
		if m.Value != config.DispatchModeInteractive && m.Value != config.DispatchModeAuto {
			return errors.New("the session state's mode is not interactive or auto")
		}
		switch m.SetBy {
		case ModeSetByPerson:
			if m.Via != ModeViaOutside && m.Via != ModeViaInSessionTurn {
				return errors.New("the session state's mode has no valid via for a person's change")
			}
		case ModeSetByAgent:
			if m.Via != "" && (!v2 || m.Via != ModeViaInSessionTurn) {
				return errors.New("the session state's mode has a via for an agent's change")
			}
		default:
			return errors.New("the session state's mode has no valid set_by")
		}
		if m.SetAt.IsZero() {
			return errors.New("the session state's mode has no set_at")
		}
		if a := m.Attribution; a != nil {
			if !v2 {
				return errors.New("the session state's mode has an attribution, which only v2 carries")
			}
			if err := a.Check(ValidSessionID); err != nil {
				return fmt.Errorf("the session state's mode: %w", err)
			}
			if string(a.Kind) != m.SetBy {
				return errors.New("the session state's mode has an attribution of another kind than its set_by")
			}
		}
	}
	for _, e := range st.Ledger {
		if !ValidLedgerKind(e.Kind) || (!v2 && e.Kind == LedgerKindOutsideResume) {
			return errors.New("the session state's ledger holds an entry of no known kind")
		}
		if e.At.IsZero() {
			return errors.New("the session state's ledger holds an entry with no at")
		}
	}
	if w := st.HookEvictedThrough; w != nil {
		if !v2 {
			return errors.New("the session state has a hook_evicted_through, which only v2 carries")
		}
		if w.IsZero() {
			return errors.New("the session state has an empty hook_evicted_through")
		}
	}
	if cp := st.Checkpoint; cp != nil {
		if cp.ScannedSize < 0 {
			return errors.New("the session state's checkpoint has a negative scanned_size")
		}
		if cp.At.IsZero() {
			return errors.New("the session state's checkpoint has no at")
		}
		if cp.LastPersonAt != nil && cp.LastPersonAt.IsZero() {
			return errors.New("the session state's checkpoint has an empty last_person_at")
		}
		if u := cp.LastUnattributedAt; u != nil {
			if !v2 {
				return errors.New("the session state's checkpoint has a last_unattributed_at, which only v2 carries")
			}
			if u.IsZero() {
				return errors.New("the session state's checkpoint has an empty last_unattributed_at")
			}
		}
	}
	return nil
}

// ReadSessionState reads sessionID's state the way the hold is read: opened
// without following a symlink or blocking on a FIFO, a regular file owned by
// the current user with mode 0600, bounded in size, of schema v1 or v2,
// naming the session its file is named for, with a well-formed mode. It takes
// no lock. A session with no state file gets an error that wraps
// fs.ErrNotExist; any other error means a file is there and can't be trusted,
// which a caller shows as unreadable and never reads as no state.
func ReadSessionState(root, sessionID string) (SessionState, error) {
	st, _, err := readSessionStateFile(root, sessionID)
	return st, err
}

// CheckSessionStateFile reports whether the next write to sessionID's state
// would build on what its file holds. It returns nil when the file passes its
// strict read, and when there is none. A file of a schema newer than any this
// niwa writes gets the error a write would, wrapping ErrSessionStateNewer; any
// other error counts as a damaged file, and says what is wrong: most often its
// contents, owner or mode, where a write would set it aside and start from an
// empty state (UpdateSessionState), but also a directory it sits in, where the
// write would fail. It takes no lock and changes nothing.
func CheckSessionStateFile(root, sessionID string) error {
	_, schema, err := readSessionStateFile(root, sessionID)
	switch {
	case newerSessionStateSchema(schema):
		return refuseNewerSessionState(schema)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	}
	return err
}

// readSessionStateFile is ReadSessionState that also returns the schema the
// file names, whenever the file is one this niwa may open and its schema
// field can be read, even when the rest fails its strict read. A writer uses
// it to leave a newer niwa's file alone.
func readSessionStateFile(root, sessionID string) (SessionState, string, error) {
	path, err := SessionStatePath(root, sessionID)
	if err != nil {
		return SessionState{}, "", err
	}
	if err := checkLaunchStore(root, SessionStateDirName); err != nil {
		return SessionState{}, "", err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return SessionState{}, "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return SessionState{}, "", err
	}
	if !info.Mode().IsRegular() {
		return SessionState{}, "", errors.New("the session state is not a regular file")
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return SessionState{}, "", fmt.Errorf("the session state: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSessionStateBytes+1))
	if err != nil {
		return SessionState{}, "", err
	}
	if len(data) > MaxSessionStateBytes {
		return SessionState{}, "", fmt.Errorf("the session state is larger than %d bytes", MaxSessionStateBytes)
	}
	var head struct {
		Schema string `json:"schema"`
	}
	_ = json.Unmarshal(data, &head)
	var st SessionState
	if err := json.Unmarshal(data, &st); err != nil {
		return SessionState{}, head.Schema, errors.New("the session state does not parse")
	}
	if err := checkSessionState(st, sessionID); err != nil {
		return SessionState{}, head.Schema, err
	}
	return st, head.Schema, nil
}

// UpdateSessionState changes sessionID's state under the session's lock: it
// reads the current state, hands it to fn and writes what fn leaves, by temp
// file and rename, as a 0600 file in 0700 directories. holder names the
// writer in the lock file.
//
// The file is written as v1 or v2, whichever what fn leaves needs
// (schemaFor): it moves to v2 only when it gains a fact that needs v2, and a
// v2 file left with none goes back to v1. A file whose schema is newer than
// v2 is never written: the update is refused, before fn runs, with an error wrapping
// ErrSessionStateNewer, and the file is left byte for byte as it was. A
// missing file starts from an empty state. Any other file that fails its
// strict read is renamed aside to <id>.json.unreadable and the update starts
// from an empty state too, so the next write repairs a damaged record instead
// of being stuck behind it, and the bad bytes stay for a person to look at.
// When fn returns ErrSessionStateNoChange nothing is written and the current
// state comes back, except that an unreadable file is still set aside and
// replaced with that state; any other error from fn is returned as it is.
//
// The lock is waited for up to sessionStateLockTimeout; an error wrapping
// ErrSessionStateBusy says it wasn't taken. Readers never lock.
func UpdateSessionState(ctx context.Context, root, sessionID, holder string, fn func(*SessionState) error) (SessionState, error) {
	return updateSessionState(ctx, root, sessionID, holder, false, fn)
}

// updateSessionState is UpdateSessionState. With keepUnreadable, a file that
// fails its strict read is left as it is and its read error returned, before
// fn runs, instead of being set aside.
func updateSessionState(ctx context.Context, root, sessionID, holder string, keepUnreadable bool, fn func(*SessionState) error) (SessionState, error) {
	path, err := SessionStatePath(root, sessionID)
	if err != nil {
		return SessionState{}, err
	}
	release, err := lockSessionState(ctx, root, sessionID, holder)
	if err != nil {
		return SessionState{}, err
	}
	defer release()

	unreadable := false
	st, schema, err := readSessionStateFile(root, sessionID)
	if newerSessionStateSchema(schema) {
		return SessionState{}, refuseNewerSessionState(schema)
	}
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		st = SessionState{}
	case keepUnreadable:
		return SessionState{}, err
	default:
		unreadable = true
		st = SessionState{}
	}
	st.Schema = schemaFor(st)
	st.SessionID = sessionID
	current := st
	if fn != nil {
		if err := fn(&st); err != nil {
			if !errors.Is(err, ErrSessionStateNoChange) {
				return SessionState{}, err
			}
			if !unreadable {
				return current, nil
			}
			// Nothing to change, but the record on disk can't be read:
			// repair it with the empty state, so readers stop seeing it
			// unreadable.
			st = current
		}
	}
	st.Schema = schemaFor(st)
	st.SessionID = sessionID
	if err := checkSessionState(st, sessionID); err != nil {
		return SessionState{}, err
	}
	if unreadable {
		if err := os.Rename(path, path+".unreadable"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return SessionState{}, fmt.Errorf("setting the unreadable session state aside: %w", err)
		}
	}
	if err := writeSessionStateFile(path, st); err != nil {
		return SessionState{}, err
	}
	return st, nil
}

// RefreshCheckpoint saves an activity checkpoint under sessionID's state lock.
// fn gets the state as it stands (an empty one when there's no file) and
// returns the checkpoint to save, or false to leave the state untouched. One
// that matches the saved checkpoint's scanned_size and last_person_at writes
// nothing, so a repeat command over an unchanged transcript leaves the file
// byte for byte. Unlike
// UpdateSessionState it never sets an unreadable file aside: a file it can't
// read is left as it is and the error is returned, since an empty state would
// hide the ledger and let fn count niwa's own prompts as a person's. A file of
// a newer schema is refused as UpdateSessionState refuses it, before fn runs.
// The lock is waited for as UpdateSessionState waits for it.
func RefreshCheckpoint(ctx context.Context, root, sessionID, holder string, fn func(SessionState) (Checkpoint, bool)) error {
	path, err := SessionStatePath(root, sessionID)
	if err != nil {
		return err
	}
	release, err := lockSessionState(ctx, root, sessionID, holder)
	if err != nil {
		return err
	}
	defer release()

	st, schema, err := readSessionStateFile(root, sessionID)
	if newerSessionStateSchema(schema) {
		return refuseNewerSessionState(schema)
	}
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		st = SessionState{Schema: SessionStateSchema, SessionID: sessionID}
	default:
		return err
	}
	cp, ok := fn(st)
	if !ok {
		return nil
	}
	cp.At = cp.At.UTC()
	if cp.LastPersonAt != nil {
		at := cp.LastPersonAt.UTC()
		cp.LastPersonAt = &at
	}
	if cp.LastUnattributedAt != nil {
		at := cp.LastUnattributedAt.UTC()
		cp.LastUnattributedAt = &at
	}
	// A checkpoint that says what the saved one says, over the same bytes,
	// adds nothing; the file is left as it was rather than rewritten for a
	// newer at.
	if old := st.Checkpoint; old != nil && old.ScannedSize == cp.ScannedSize && sameTimePtr(old.LastPersonAt, cp.LastPersonAt) && sameTimePtr(old.LastUnattributedAt, cp.LastUnattributedAt) {
		return nil
	}
	st.Checkpoint = &cp
	st.Schema = schemaFor(st)
	if err := checkSessionState(st, sessionID); err != nil {
		return err
	}
	return writeSessionStateFile(path, st)
}

// sameTimePtr reports whether a and b are both nil or name the same instant.
func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// AppendSessionLedger records, under sessionID's state lock, that a prompt of
// kind is about to go into the session's transcript, dated at. It keeps the
// newest MaxLedgerEntries entries and leaves the mode as it was. A caller
// appends before it delivers and doesn't deliver when the append fails, so
// no prompt of niwa's reaches a transcript unrecorded; an error wrapping
// ErrSessionStateBusy says the lock wasn't taken within the timeout.
func AppendSessionLedger(ctx context.Context, root, sessionID, holder, kind string, at time.Time) error {
	return AppendSessionLedgerBy(ctx, root, sessionID, holder, kind, at, nil)
}

// AppendSessionLedgerBy is AppendSessionLedger with the entry naming who put
// the prompt there; a nil by leaves the entry's by out.
func AppendSessionLedgerBy(ctx context.Context, root, sessionID, holder, kind string, at time.Time, by *LedgerActor) error {
	if !ValidLedgerKind(kind) {
		return fmt.Errorf("%q is not a ledger kind", kind)
	}
	_, err := UpdateSessionState(ctx, root, sessionID, holder, appendLedgerEntry(LedgerEntry{At: at.UTC(), Kind: kind, By: by}))
	return err
}

// AppendOutsideResume records, under sessionID's state lock, an
// outside-resume ledger entry dated at: the session was resumed, by niwa or
// by anyone else. The file moves to v2. Unlike AppendSessionLedger it never
// sets an unreadable file aside: the entry comes from a hook that fires on
// every resume, and setting the file aside would drop the mode a person set,
// so a file that fails its strict read is left as it is and its error
// returned. A newer schema is refused as every write refuses it.
//
// Anyone who can run the hook can call it, so it limits what a run of calls
// can do to the ledger without ever dropping an entry a turn's reading rests
// on. An entry is skipped when the ledger's newest entry is an outside-resume
// entry less than OutsideResumeSpacing before it: the kept entry is earlier,
// has no niwa entry after it, and so claims the same next turn the skipped
// one would have, which still reads unattributed. Hook entries don't count
// toward MaxLedgerEntries, so they never push niwa's own entries out. Once
// the entry is added, spent, when not nil, is asked which ledger entries can
// go (activity.Spent over the session's transcript: hook entries whose window
// has passed and whose removal changes no turn's reading), and those go.
//
// Past MaxOutsideResumeEntries hook entries, which spent pruning keeps a
// session from reaching unless its transcript can't be read (or spent is
// nil), the oldest hook entries go without that proof, and
// HookEvictedThrough moves up to the newest of them. Readers then take every
// turn no entry claims, dated up to it plus the claim window, as
// unattributed, so whatever a caller controls, a dropped entry's turn never
// reads as a person's.
func AppendOutsideResume(ctx context.Context, root, sessionID, holder string, at time.Time, spent func(SessionState) []bool) error {
	_, err := updateSessionState(ctx, root, sessionID, holder, true, appendOutsideResumeEntry(at.UTC(), spent))
	return err
}

// OutsideResumeSpacing is the least time between two outside-resume entries
// with nothing between them; a closer one is skipped.
const OutsideResumeSpacing = 5 * time.Second

// MaxOutsideResumeEntries is the most outside-resume entries the ledger
// keeps, a backstop for a session whose spent entries can't be found.
const MaxOutsideResumeEntries = 256

// appendOutsideResumeEntry is the update AppendOutsideResume makes. A skipped
// entry leaves the state unchanged, so nothing is written.
func appendOutsideResumeEntry(at time.Time, spent func(SessionState) []bool) func(*SessionState) error {
	return func(st *SessionState) error {
		if n := len(st.Ledger); n > 0 {
			last := st.Ledger[n-1]
			if last.Kind == LedgerKindOutsideResume && !at.Before(last.At) && at.Sub(last.At) < OutsideResumeSpacing {
				return ErrSessionStateNoChange
			}
		}
		if err := appendLedgerEntry(LedgerEntry{At: at, Kind: LedgerKindOutsideResume})(st); err != nil {
			return err
		}
		if spent != nil {
			view := *st
			view.Ledger = slices.Clone(st.Ledger)
			if drop := spent(view); len(drop) == len(st.Ledger) {
				kept := st.Ledger[:0:0]
				for i, e := range st.Ledger {
					if drop[i] && e.Kind == LedgerKindOutsideResume && !e.At.Equal(at) {
						continue
					}
					kept = append(kept, e)
				}
				st.Ledger = kept
			}
		}
		count := 0
		for _, e := range st.Ledger {
			if e.Kind == LedgerKindOutsideResume {
				count++
			}
		}
		if count > MaxOutsideResumeEntries {
			drop := count - MaxOutsideResumeEntries
			kept := st.Ledger[:0:0]
			for _, e := range st.Ledger {
				if drop > 0 && e.Kind == LedgerKindOutsideResume {
					drop--
					if w := st.HookEvictedThrough; w == nil || e.At.After(*w) {
						evicted := e.At.UTC()
						st.HookEvictedThrough = &evicted
					}
					continue
				}
				kept = append(kept, e)
			}
			st.Ledger = kept
		}
		return nil
	}
}

// appendLedgerEntry is the update that adds e to the ledger, keeps it oldest
// first and keeps the newest MaxLedgerEntries niwa entries. Outside-resume
// entries don't count toward that limit and aren't dropped by it:
// AppendOutsideResume bounds them.
func appendLedgerEntry(e LedgerEntry) func(*SessionState) error {
	return func(st *SessionState) error {
		st.Ledger = append(st.Ledger, e)
		sort.SliceStable(st.Ledger, func(i, j int) bool { return st.Ledger[i].At.Before(st.Ledger[j].At) })
		drop := NiwaLedgerEntries(st.Ledger) - MaxLedgerEntries
		if drop > 0 {
			kept := make([]LedgerEntry, 0, len(st.Ledger)-drop)
			for _, l := range st.Ledger {
				if drop > 0 && l.Kind != LedgerKindOutsideResume {
					drop--
					continue
				}
				kept = append(kept, l)
			}
			st.Ledger = kept
		}
		return nil
	}
}

// NiwaLedgerEntries is how many entries of ledger niwa wrote itself: every
// entry but the outside-resume ones.
func NiwaLedgerEntries(ledger []LedgerEntry) int {
	n := 0
	for _, e := range ledger {
		if e.Kind != LedgerKindOutsideResume {
			n++
		}
	}
	return n
}

// lockSessionState makes the session-state store's directories, 0700, and
// takes sessionID's lock, waiting up to sessionStateLockTimeout. An error
// wrapping ErrSessionStateBusy says the lock wasn't taken.
func lockSessionState(ctx context.Context, root, sessionID, holder string) (func(), error) {
	lockPath, err := sessionStateLockPath(root, sessionID)
	if err != nil {
		return nil, err
	}
	if err := prepareLaunchStore(root, SessionStateDirName); err != nil {
		return nil, err
	}
	release, err := filelock.WaitFileLock(ctx, lockPath, holder, sessionStateLockTimeout)
	if err != nil {
		if errors.Is(err, filelock.ErrLockHeld) || errors.Is(err, filelock.ErrLockUnsupported) ||
			errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: %v", ErrSessionStateBusy, err)
		}
		return nil, err
	}
	return release, nil
}

// removeStateFile is the removal MoveSessionState makes, a seam for tests.
var removeStateFile = os.Remove

// MoveSessionState moves fromID's state file to toID, for a resume that
// Claude Code reported under a new session id: the mode, its set_by, via and
// set_at, and the ledger move unchanged, and only the file's session id
// changes. The retask turns (RetaskTurnsPath) name the session they were sent
// to, so they go rather than move. It takes the old id's lock and then the new
// id's, so a writer of either waits for it. A session with no state file has
// nothing to move and gets nil. A file under fromID that fails its strict read
// is left where it is, with an error, and so is one of a newer schema than this
// niwa writes, with an error wrapping ErrSessionStateNewer, and so is
// everything when anything already sits at toID's path: the move never
// overwrites. After a move the old file and its lock file are gone. A move
// whose old file can't be removed removes the copy it wrote under toID again,
// so a failed move leaves the state under fromID alone; the error says when
// that removal fails too. holder names the mover in the lock files.
func MoveSessionState(ctx context.Context, root, fromID, toID, holder string) error {
	from, err := SessionStatePath(root, fromID)
	if err != nil {
		return err
	}
	to, err := SessionStatePath(root, toID)
	if err != nil {
		return err
	}
	if fromID == toID {
		return nil
	}
	if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	releaseFrom, err := lockSessionState(ctx, root, fromID, holder)
	if err != nil {
		return err
	}
	moved := false
	defer func() {
		releaseFrom()
		if moved {
			if lockPath, err := sessionStateLockPath(root, fromID); err == nil {
				_ = os.Remove(lockPath)
			}
			if turnsPath, err := RetaskTurnsPath(root, fromID); err == nil {
				_ = os.Remove(turnsPath)
			}
		}
	}()
	releaseTo, err := lockSessionState(ctx, root, toID, holder)
	if err != nil {
		return err
	}
	defer releaseTo()

	st, schema, err := readSessionStateFile(root, fromID)
	if newerSessionStateSchema(schema) {
		return fmt.Errorf("session %s's state wasn't moved: %w", fromID, refuseNewerSessionState(schema))
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("session %s's state can't be read, so it wasn't moved: %w", fromID, err)
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("session %s already has a state file, so session %s's wasn't moved onto it", toID, fromID)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	st.SessionID = toID
	st.Schema = schemaFor(st)
	if err := checkSessionState(st, toID); err != nil {
		return err
	}
	if err := writeSessionStateFile(to, st); err != nil {
		return err
	}
	if err := removeStateFile(from); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// The move is all or nothing: the copy just written goes again, so
		// the state is left under fromID alone, as it was.
		if undoErr := removeStateFile(to); undoErr != nil {
			return fmt.Errorf("removing session %s's state after copying it to %s: %w; the copy under %s couldn't be removed either (%v), so both ids have one", fromID, toID, err, toID, undoErr)
		}
		return fmt.Errorf("removing session %s's state after copying it to %s: %w; the copy was removed again", fromID, toID, err)
	}
	moved = true
	return nil
}

// RemoveSessionState removes sessionID's state file, its lock file, its
// wake-authority marker (MarkWakeAuthority) and its retask turns
// (RecordRetaskTurn), for a session that was reaped or destroyed. A file that
// is already gone is no error, and a symlink in any of those places is
// removed, never followed. A session-state store that is a symlink, isn't a
// directory or belongs to another user is an error, and nothing is removed.
func RemoveSessionState(root, sessionID string) error {
	path, err := SessionStatePath(root, sessionID)
	if err != nil {
		return err
	}
	if err := checkLaunchStore(root, SessionStateDirName); err != nil {
		return err
	}
	lockPath, err := sessionStateLockPath(root, sessionID)
	if err != nil {
		return err
	}
	markerPath, err := WakeAuthorityPath(root, sessionID)
	if err != nil {
		return err
	}
	turnsPath, err := RetaskTurnsPath(root, sessionID)
	if err != nil {
		return err
	}
	for _, p := range []string{path, lockPath, markerPath, turnsPath} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// writeSessionStateFile writes st to path by temp file and rename.
func writeSessionStateFile(path string, st SessionState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the session state: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), st.SessionID+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the session state: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the session state: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the session state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the session state: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("finalizing the session state: %w", err)
	}
	return nil
}
