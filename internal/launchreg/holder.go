package launchreg

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// HolderDirName is the directory of the launch store that keeps a record of
// each session a program that hosts Claude Code registered: which program
// holds it, and in which instance. The held directory beside it is about
// waking sessions and isn't related.
const HolderDirName = "holders"

// HolderSchema is the schema every holder record carries.
const HolderSchema = "niwa.holder/v1"

const maxHolderBytes = 64 << 10

// HolderRecord says which program holds a session. The session runs as the
// same person and could write one, so it says who to ask and proves nothing.
type HolderRecord struct {
	Schema  string `json:"schema"`
	Program string `json:"program"`
	// CopyID says which running copy or installation of Program it is. The
	// program chooses the value.
	CopyID    string `json:"copy_id"`
	SessionID string `json:"session_id"`
	// DispatchID is the launch's. An instance PrepareInstance made has no
	// authority record that names one until Compose writes it, and until then
	// its hold goes by the folder. A
	// hold whose instance names another keeps nothing, since nothing tells that
	// from a new instance at the old path. So a registration with another id is
	// refused (checkDispatch), and a hold needs its instance's id to stay as it
	// is for as long as it lasts.
	DispatchID string `json:"dispatch_id"`
	// MappingDispatchID is another launch of this holder's that the session's
	// mapping can still name: the one before, while a registration goes on, or
	// one that failed and couldn't take its mapping back. With it the holder can
	// register the session again.
	MappingDispatchID string `json:"mapping_dispatch_id,omitempty"`
	// Instance is the instance's absolute path, as the program gave it.
	Instance string `json:"instance"`
	// PreparedAt is when registering began, not when the instance was made: a
	// program may register an instance long after that. A record whose
	// registration hasn't finished keeps its instance for the backstop's
	// ordinary wait from here; a zero or future time gives none.
	PreparedAt time.Time `json:"prepared_at"`
	// RegisteredAt is absent until registering finished.
	RegisteredAt *time.Time `json:"registered_at,omitempty"`
	// ReleasedAt is when the program ended its hold, absent until it does.
	ReleasedAt *time.Time `json:"released_at,omitempty"`
}

// Holds reports whether the program holds the session: the registration
// finished and the program hasn't ended its hold. A record that doesn't hold can
// still keep its instance for a while, when its registration never finished:
// removalpass.HeldByProgram knows that wait, so a removal asks it and not Holds
// alone.
func (h HolderRecord) Holds() bool { return h.RegisteredAt != nil && h.ReleasedAt == nil }

// holdsIn reports whether the program holds the session in instance.
func (h HolderRecord) holdsIn(instance string) bool {
	return h.Holds() && workspace.CanonicalPath(h.Instance) == workspace.CanonicalPath(instance)
}

// heldFor reports whether a program holds the session dispatchID launched in
// instance. Its error is a refusal: the record of that can't be read.
func heldFor(root, instance, sessionID, dispatchID string) (bool, error) {
	h, err := ReadHolder(root, sessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, unreadable(sessionID, err)
	}
	return h.holdsIn(instance) && h.DispatchID == dispatchID, nil
}

// check refuses a record no session, dispatch or instance can be told from. The
// writes make it too, so niwa never writes a record it wouldn't read.
func (h HolderRecord) check() error {
	switch {
	case h.Schema != HolderSchema:
		return fmt.Errorf("a holder record has schema %q, want %q", h.Schema, HolderSchema)
	case !workspace.ValidSessionID(h.SessionID):
		return errNotSessionID
	case !authority.ValidDispatchID(h.DispatchID):
		return errors.New("a holder record's dispatch id isn't one")
	case !filepath.IsAbs(h.Instance):
		return errors.New("a holder record's instance isn't an absolute path")
	}
	return nil
}

// UnreadHolder is a holder record that is there and couldn't be read. Which
// instance it holds can't be told from it, only that it counts as a hold.
type UnreadHolder struct {
	// SessionID is the session the file is named for, empty when its name isn't
	// a session id.
	SessionID string
	// File is the file's name.
	File string
	Err  error
}

// FolderError is the error of ReadHolder and ListHolders when the folder of the
// holder records, or the one it is in, is what can't be used. No record can be
// read, written or removed then.
type FolderError struct{ Err error }

func (e *FolderError) Error() string { return e.Err.Error() }
func (e *FolderError) Unwrap() error { return e.Err }

var errNotSessionID = errors.New("not a session id")

// holderPath is the path of a session's holder record. The id is checked before
// a path is built from it.
func holderPath(root, sessionID string) (string, error) {
	if !workspace.ValidSessionID(sessionID) {
		return "", errNotSessionID
	}
	return filepath.Join(workspace.LaunchDir(root), HolderDirName, sessionID+".json"), nil
}

// ReadHolder reads the holder record of a session. One that isn't there is an
// error that wraps fs.ErrNotExist, and every other error is of a record that
// counts as a hold: a link, a file or folder of another kind or owner, another
// version, or text that isn't a record. A *FolderError says that it isn't the
// record that is at fault. Fields this niwa doesn't know are ignored.
func ReadHolder(root, sessionID string) (HolderRecord, error) {
	path, err := holderPath(root, sessionID)
	if err != nil {
		return HolderRecord{}, err
	}
	if err := workspace.CheckStoreDirs(root, HolderDirName); err != nil {
		return HolderRecord{}, &FolderError{err}
	}
	data, err := workspace.ReadStoreFile(path, maxHolderBytes)
	if err != nil {
		// A file that can't even be looked at is in a folder niwa may not use.
		if _, look := os.Lstat(path); look != nil && !errors.Is(look, fs.ErrNotExist) {
			return HolderRecord{}, &FolderError{err}
		}
		return HolderRecord{}, err
	}
	var h HolderRecord
	if err := json.Unmarshal(data, &h); err != nil {
		return HolderRecord{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := h.check(); err != nil {
		return HolderRecord{}, fmt.Errorf("%s: %w", path, err)
	}
	if h.SessionID != sessionID {
		return HolderRecord{}, fmt.Errorf("%s names another session", path)
	}
	return h, nil
}

// ListHolders reads every holder record of a workspace, ended and unfinished
// ones included. unread are those that couldn't be read, and err is a
// *FolderError, with which nothing can be said of any record.
func ListHolders(root string) (holders []HolderRecord, unread []UnreadHolder, err error) {
	if err := workspace.CheckStoreDirs(root, HolderDirName); err != nil {
		return nil, nil, &FolderError{err}
	}
	dir := filepath.Join(workspace.LaunchDir(root), HolderDirName)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, &FolderError{err}
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue // a write's temporary file
		}
		if !workspace.ValidSessionID(id) {
			unread = append(unread, UnreadHolder{File: e.Name(), Err: fmt.Errorf("%s: the name isn't a session id", filepath.Join(dir, e.Name()))})
			continue
		}
		h, err := ReadHolder(root, id)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		// The names can be listed in a folder whose files can't be reached.
		var folder *FolderError
		if errors.As(err, &folder) {
			return nil, nil, err
		}
		if err != nil {
			unread = append(unread, UnreadHolder{SessionID: id, File: e.Name(), Err: err})
			continue
		}
		holders = append(holders, h)
	}
	return holders, unread, nil
}

// createHolder writes the unfinished record of a new registration. It fails
// with fs.ErrExist when the session has one, so of two registrations of one
// session only one goes on. The record appears whole or not at all. The caller
// has the lock of h's instance. A record that was ended is still one, so
// registering that session again is replaceHolder's.
//
// A record that would keep nothing (checkDispatch) is refused before anything is
// written. replaceHolder doesn't ask: it also puts back an earlier record, whose
// instance may be gone or another by now.
func createHolder(root string, h HolderRecord) error {
	if err := checkDispatch(h.Instance, h.DispatchID); err != nil {
		return err
	}
	path, data, err := prepareHolder(root, h)
	if err != nil {
		return err
	}
	draft := path + "." + h.DispatchID + ".tmp"
	if err := workspace.WriteStoreFile(draft, data); err != nil {
		return err
	}
	defer os.Remove(draft)
	return os.Link(draft, path)
}

// replaceHolder writes a session's record over the one it has. The caller has the
// lock of h's instance, and of the one the old record names when that is another:
// a sweep that judges the old record under its lock would remove the new one.
func replaceHolder(root string, h HolderRecord) error {
	path, data, err := prepareHolder(root, h)
	if err != nil {
		return err
	}
	return workspace.WriteStoreFile(path, data)
}

// RemoveHolder removes a session's record. One that isn't there is no error.
// The caller has the lock of the record's instance and has read there that the
// record keeps nothing.
func RemoveHolder(root, sessionID string) error {
	path, err := holderPath(root, sessionID)
	if err != nil {
		return err
	}
	if err := workspace.CheckStoreDirs(root, HolderDirName); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// draftName is what a killed write can leave beside the records: createHolder's
// draft, or the temporary file WriteStoreFile makes for a record or that draft.
var draftName = regexp.MustCompile(`^([0-9a-f-]{36})\.json\.(?:([0-9a-f-]{36})\.tmp(?:\.[0-9]+\.tmp)?|[0-9]+\.tmp)$`)

func isDraft(name string) bool {
	m := draftName.FindStringSubmatch(name)
	return m != nil && workspace.ValidSessionID(m[1]) && (m[2] == "" || authority.ValidDispatchID(m[2]))
}

// RemoveDrafts removes the drafts killed writes left beside the holder records:
// regular files with a draft's name, last written before the given time. It
// touches nothing else there. It takes no lock: a write takes moments, and one
// that was suspended for longer fails when it finds its draft gone.
func RemoveDrafts(root string, before time.Time) error {
	if err := workspace.CheckStoreDirs(root, HolderDirName); err != nil {
		return err
	}
	dir := filepath.Join(workspace.LaunchDir(root), HolderDirName)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failed error
	for _, e := range entries {
		if !isDraft(e.Name()) {
			continue
		}
		// Info is of the entry itself, not of what a link leads to.
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(before) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// prepareHolder checks a record, then its folders, and returns where it goes
// and its text.
func prepareHolder(root string, h HolderRecord) (path string, data []byte, err error) {
	h.Schema = HolderSchema
	if err := h.check(); err != nil {
		return "", nil, err
	}
	if path, err = holderPath(root, h.SessionID); err != nil {
		return "", nil, err
	}
	if data, err = json.MarshalIndent(h, "", "  "); err != nil {
		return "", nil, err
	}
	data = append(data, '\n')
	if len(data) > maxHolderBytes {
		return "", nil, fmt.Errorf("the holder record would be larger than %d bytes", maxHolderBytes)
	}
	return path, data, workspace.PrepareStoreDirs(root, HolderDirName)
}
