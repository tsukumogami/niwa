package launchreg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The writes of Compose that aren't in records.go. A test replaces one to make
// it fail, before or after it did its work.
var (
	writeAuthorityCopy = workspace.WriteAuthorityCopy
	writeSettings      = workspace.WriteStoreFile
)

// maxSettingsBytes bounds the settings file of an earlier call that Compose
// keeps to put back.
const maxSettingsBytes = 1 << 20

// NewStartID makes the id of one start.
func NewStartID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("making the start's id: %w", err)
	}
	return hex.EncodeToString(id[:]), nil
}

// StrictRecord is the authority record of a session nobody gave anything: the
// strictest level, no grant and no right to dispatch. mcpServers are the tool
// servers its launch approves.
func StrictRecord(dispatchID string, mcpServers []string) authority.Record {
	servers := append([]string{}, mcpServers...)
	slices.Sort(servers)
	return authority.Record{
		Schema:               authority.SchemaV1,
		Present:              true,
		DispatchID:           dispatchID,
		ParentDispatchSource: authority.ParentSourceNone,
		Level:                authority.Strict,
		LevelSource:          authority.LayerBuiltIn,
		LevelCeiling:         authority.Strict,
		LevelCeilingSource:   authority.LayerBuiltIn,
		GrantCeiling:         []authority.Authority{},
		GrantCeilingSource:   authority.LayerNone,
		Roles:                []string{},
		Grant:                []authority.GrantEntry{},
		UnknownGrant:         []authority.RawGrantEntry{},
		MayDispatch:          false,
		DispatchSource:       authority.LayerBuiltIn,
		MCPServers:           servers,
		MCPServersSource:     authority.LayerBuiltIn,
	}
}

// Composing is a held session whose launch is to be recorded. It holds plain
// values, so a later process that has them can record the same launch.
type Composing struct {
	Root     string
	Instance string // canonical, directly under Root

	SessionID  string
	DispatchID string // made with the instance

	// MCPServers are the tool servers the launch approves.
	MCPServers []string
	// Launch is what the session is started with. Compose sets the ids and the
	// instance's name in it.
	Launch workspace.LaunchRecord
}

// Compose writes the records of a held session's launch: the lineage entry, the
// authority record's copy at the workspace root, the record itself, the launch
// record, and last the launch's settings file, at SettingsPath. The first four are
// written once and left as they are by a later call for the same session, whose
// authority a person can have changed. The settings file is written anew by each.
//
// An instance has one launched session, and Compose refuses any other. The lineage
// entry comes first, so that an authority record is never there without a record
// that says whose it is.
//
// The first call of an instance also removes the session mappings of sessions
// that were registered in it and never launched. niwa resume would take one
// beside the launched session's for a move to a new id that didn't finish.
//
// A write that fails takes back what this call wrote, last first. When one can't be
// taken back, the ones before it stay too. The hold and the session's own mapping
// stay.
//
// The instance's lock is held throughout. It isn't waited for: a taken one is an
// error that wraps the lock's.
func Compose(ctx context.Context, c Composing) error {
	unlock, err := instancelock.TryFunc(c.Instance, instancelock.Holder("compose"))
	if err != nil {
		return err
	}
	defer unlock()
	if err := (Registering{Instance: c.Instance, DispatchID: c.DispatchID}).checkInstance(); err != nil {
		return err
	}
	if err := c.checkHeld(); err != nil {
		return err
	}
	writes, err := c.plan(time.Now())
	if err != nil {
		return err
	}
	// The last look at ctx: from here the call runs to its end.
	if err := ctx.Err(); err != nil {
		return err
	}
	for i, w := range writes {
		if err := w.do(); err != nil {
			why := fmt.Errorf("writing %s: %w", w.what, err)
			// The write that failed too: its error doesn't say that it did nothing.
			for _, w := range slices.Backward(writes[:i+1]) {
				if err := w.undo(); err != nil {
					why = fmt.Errorf("%w; and taking back %s: %v", why, w.what, err)
					break
				}
			}
			return why
		}
	}
	return nil
}

// checkHeld refuses a session the instance isn't held for by this launch.
func (c Composing) checkHeld() error {
	h, err := ReadHolder(c.Root, c.SessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return unreadable(c.SessionID, err)
	case h.Holds() && h.DispatchID == c.DispatchID && workspace.CanonicalPath(h.Instance) == c.Instance:
		return nil
	}
	return enginebase.Refuse(clidoc.ReasonHoldEnded, "session %s isn't held in %s any more", c.SessionID, c.Instance)
}

// composeWrite is one write of Compose. undo leaves things as they were before
// do, whether do did its work or not.
type composeWrite struct {
	what     string
	do, undo func() error
}

// checkLaunched refuses sessionID when another session was launched in the
// instance, which is so once Compose wrote a record that names it, or when that
// can't be told. launched says whether sessionID itself was. A session that a
// resume gave a new id counts under that one only, also while the records above
// still name the old id: when the resume was cut short, or the launch record that
// had the new one is gone. The new id's session mapping tells then, since the first
// Compose left no other in the instance that it could read. The caller has the
// instance's lock.
func checkLaunched(root, instance, dispatchID, sessionID string) (launched bool, err error) {
	id, _, err := workspace.AuthorityRecordSession(root, dispatchID)
	var unread *workspace.AuthoritySessionError
	another := func(id string) error {
		return enginebase.Refuse(clidoc.ReasonInstanceUsed, "session %s was launched in %s already; prepare a new instance for another session", id, instance)
	}
	switch {
	case errors.As(err, &unread):
		return false, fmt.Errorf("niwa can't read %s, the record of the session launched in %s (%s); have a person repair it, or prepare a new instance", unread.Path, instance, unread.Class)
	case err != nil:
		return false, err
	case id == "":
		return false, nil
	case id != sessionID:
		return false, another(id)
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return false, fmt.Errorf("reading the workspace's session records: %w", err)
	}
	for _, m := range mappings {
		if m.DispatchID == dispatchID && m.SessionID != sessionID {
			return false, another(m.SessionID)
		}
	}
	return true, nil
}

// plan reads what is there and gives the writes that are still to be made, in
// their order. It makes none of them.
func (c Composing) plan(now time.Time) ([]composeWrite, error) {
	launched, err := checkLaunched(c.Root, c.Instance, c.DispatchID, c.SessionID)
	if err != nil {
		return nil, err
	}
	var first []composeWrite
	if !launched {
		if first, err = c.planFirst(now); err != nil {
			return nil, err
		}
	}
	records, err := c.planAuthority()
	if err != nil {
		return nil, err
	}
	record, err := c.planRecord()
	if err != nil {
		return nil, err
	}
	settings, err := c.planSettings()
	if err != nil {
		return nil, err
	}
	return slices.Concat(first, records, record, []composeWrite{settings}), nil
}

// planFirst gives the writes only the first call of an instance makes: the
// mappings of sessions that were never launched go, and the lineage entry says
// from then on which session was. An authority record that is there before that
// is nobody's niwa knows of, and isn't taken for this session's.
func (c Composing) planFirst(now time.Time) ([]composeWrite, error) {
	for _, path := range []string{
		workspace.AuthorityRecordPath(c.Instance), workspace.AuthorityCopyPath(c.Root, c.DispatchID),
		filepath.Join(workspace.LineageDir(c.Root), c.DispatchID+".json"),
	} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s is there and niwa can't tell which session it belongs to; prepare a new instance", path)
		}
	}
	mappings, err := workspace.ListSessionMappings(c.Root)
	if err != nil {
		return nil, fmt.Errorf("reading the workspace's session records: %w", err)
	}
	var writes []composeWrite
	for _, m := range mappings {
		if m.DispatchID != c.DispatchID || m.SessionID == c.SessionID {
			continue
		}
		writes = append(writes, composeWrite{
			what: "the removal of session " + m.SessionID + "'s record",
			do: func() error {
				// It can have been registered in another instance since.
				if current, err := workspace.ReadSessionMapping(c.Root, m.SessionID); err == nil && current.DispatchID != c.DispatchID {
					return nil
				}
				return deleteMapping(c.Root, m.SessionID)
			},
			undo: func() error {
				if _, err := workspace.ReadSessionMapping(c.Root, m.SessionID); err == nil {
					return nil
				}
				return restoreMapping(c.Root, m)
			},
		})
	}
	entry := LineageEntry(c.DispatchID, filepath.Base(c.Instance), c.Launch.Agent, now)
	entry.SessionID = c.SessionID
	entry.ParentSession = lineage.Link{Source: lineage.SourceNone}
	entry.ParentDispatch = lineage.Link{Source: lineage.SourceNone}
	entry.Principal = lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone}
	return append(writes, composeWrite{
		what: "the session's lineage entry",
		do:   func() error { return CreateLineageEntry(c.Root, entry) },
		undo: func() error { return workspace.RemoveLineageEntry(c.Root, c.DispatchID) },
	}), nil
}

// planAuthority gives the writes of the authority record's copy at the workspace
// root and of the record in the instance, each when it isn't there. The copy is the
// one niwa's checks go by. So it's written first, a missing record is made from it,
// and a missing copy is made from nothing: a record alone is refused.
func (c Composing) planAuthority() ([]composeWrite, error) {
	inInstance, haveRecord, err := workspace.ReadAuthorityRecord(c.Instance)
	if err != nil {
		return nil, fmt.Errorf("the instance's %w", err)
	}
	atRoot, haveCopy, err := workspace.ReadAuthorityCopy(c.Root, c.DispatchID)
	if err != nil {
		return nil, fmt.Errorf("the workspace's copy of the instance's %w", err)
	}
	if haveRecord && !haveCopy {
		return nil, fmt.Errorf("%s, the workspace's copy of the instance's authority record, is gone; prepare a new instance", workspace.AuthorityCopyPath(c.Root, c.DispatchID))
	}
	rec := StrictRecord(c.DispatchID, c.MCPServers)
	if haveCopy {
		rec = atRoot
	}
	if rec.DispatchID != c.DispatchID || haveRecord && inInstance.DispatchID != c.DispatchID {
		return nil, errors.New("the instance's authority record has no dispatch id, or another one")
	}
	var writes []composeWrite
	if !haveCopy {
		writes = append(writes, composeWrite{
			what: "the copy of the session's authority record",
			do:   func() error { return writeAuthorityCopy(c.Root, rec) },
			undo: func() error { return workspace.RemoveAuthorityCopy(c.Root, c.DispatchID) },
		})
	}
	if !haveRecord {
		writes = append(writes, composeWrite{
			what: "the session's authority record",
			do:   func() error { return WriteAuthorityRecord(c.Instance, rec) },
			undo: func() error { return removeIfThere(workspace.AuthorityRecordPath(c.Instance)) },
		})
	}
	return writes, nil
}

// planRecord gives the write of the launch record when it isn't there. One that
// is there names this session: checkLaunched refused any other.
func (c Composing) planRecord() ([]composeWrite, error) {
	switch _, err := workspace.ReadLaunchRecordStrict(c.Root, c.DispatchID); {
	case err == nil:
		return nil, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("reading the session's launch record: %w", err)
	}
	rec := c.Launch
	rec.DispatchID, rec.SessionID, rec.InstanceName = c.DispatchID, c.SessionID, filepath.Base(c.Instance)
	return []composeWrite{{
		what: "the session's launch record",
		do:   func() error { return WriteLaunchRecord(c.Root, rec) },
		undo: func() error { return workspace.RemoveLaunchRecord(c.Root, c.DispatchID) },
	}}, nil
}

// SettingsPath is where the settings file of an instance's launch is.
func SettingsPath(instance string) string {
	return filepath.Join(instance, workspace.StateDir, workspace.LaunchSettingsFile)
}

func (c Composing) planSettings() (composeWrite, error) {
	path := SettingsPath(c.Instance)
	w := composeWrite{
		what: "the launch's settings file",
		do:   func() error { return writeSettings(path, []byte(c.Launch.Settings)) },
		undo: func() error { return removeIfThere(path) },
	}
	if info, err := os.Lstat(filepath.Dir(path)); err != nil || !info.IsDir() {
		return w, fmt.Errorf("%s isn't a folder", filepath.Dir(path))
	}
	switch old, err := workspace.ReadStoreFile(path, maxSettingsBytes); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return w, fmt.Errorf("reading the settings file of an earlier launch: %w", err)
	default:
		w.undo = func() error {
			if is, err := workspace.ReadStoreFile(path, maxSettingsBytes); err == nil && bytes.Equal(is, old) {
				return nil
			}
			return workspace.WriteStoreFile(path, old)
		}
	}
	return w, nil
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
