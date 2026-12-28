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
	"github.com/tsukumogami/niwa/internal/filelock"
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

// StartIDEnv is the variable that names one start of a session. A composed
// launch sets it, and it's in no file.
const StartIDEnv = "NIWA_START_ID"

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

// Compose writes the records of a held session's launch: the authority record,
// its copy at the workspace root, the lineage entry, the launch record, and
// last the launch's settings file, at SettingsPath. The first four are written
// once and left as they are by a later call for the same session. The settings
// file is written anew by each.
//
// Records of another session, one that was held in this instance before, are
// replaced, and this one starts with the strictest authority. This session's own
// authority record is never replaced, since a person can have changed it.
//
// A write that fails takes back what this call wrote, last first, and puts back
// what it replaced. When one can't be taken back, the ones before it stay too: the
// authority record is the first, so an earlier session's is never put back beside
// records that name this one. The hold and the session mapping stay.
//
// The instance's lock is held throughout, and the authority record's while an
// earlier session's is replaced. Neither is waited for: a taken one is an error
// that wraps the lock's.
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
	writes, release, err := c.plan(time.Now())
	if err != nil {
		return err
	}
	defer release()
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

// plan reads what is there and gives the writes that are still to be made, in
// their order. It makes none of them. release is for when they have been made.
func (c Composing) plan(now time.Time) (writes []composeWrite, release func(), err error) {
	entry, err := c.planEntry(now)
	if err != nil {
		return nil, nil, err
	}
	record, err := c.planRecord()
	if err != nil {
		return nil, nil, err
	}
	settings, err := c.planSettings()
	if err != nil {
		return nil, nil, err
	}
	// The authority record stays as it is when it's this session's already. It
	// isn't yet after a call that was killed before the launch record: what it
	// wrote is written anew.
	owner, _, err := workspace.AuthorityRecordSession(c.Root, c.DispatchID)
	if err != nil {
		return nil, nil, err
	}
	same := owner == c.SessionID
	release = func() {}
	if !same {
		if release, err = c.lockAuthority(); err != nil {
			return nil, nil, err
		}
	}
	authorityWrites, err := c.planAuthority(same)
	if err != nil {
		release()
		return nil, nil, err
	}
	return slices.Concat(authorityWrites, entry, record, []composeWrite{settings}), release, nil
}

// lockAuthority takes the lock that a change of the authority record holds, so
// that one to an earlier session's isn't written over this session's. With no
// copy at the root there is nothing to change, and so nothing to lock.
func (c Composing) lockAuthority() (release func(), err error) {
	if _, err := os.Lstat(workspace.AuthorityCopyPath(c.Root, c.DispatchID)); errors.Is(err, fs.ErrNotExist) {
		return func() {}, nil
	}
	return filelock.TryFileLock(workspace.AuthorityLockPath(c.Root, c.DispatchID), "compose")
}

// planAuthority gives the writes of the authority record and its copy: both,
// when what is there isn't of the same session. When only one of the two is
// there, the other is made from it.
func (c Composing) planAuthority(same bool) ([]composeWrite, error) {
	inInstance, haveRecord, err := workspace.ReadAuthorityRecord(c.Instance)
	if err != nil {
		return nil, fmt.Errorf("the instance's %w", err)
	}
	atRoot, haveCopy, err := workspace.ReadAuthorityCopy(c.Root, c.DispatchID)
	if err != nil {
		return nil, fmt.Errorf("the workspace's copy of the instance's %w", err)
	}
	strict := StrictRecord(c.DispatchID, c.MCPServers)
	rec := strict
	switch {
	case haveRecord:
		rec = inInstance
	case haveCopy:
		rec = atRoot
	}
	if rec.DispatchID != c.DispatchID {
		return nil, errors.New("the instance's authority record has no dispatch id, or another one")
	}
	if !same {
		rec = strict
	}
	var writes []composeWrite
	if !haveRecord || !same {
		path := workspace.AuthorityRecordPath(c.Instance)
		w := composeWrite{
			what: "the session's authority record",
			do:   func() error { return WriteAuthorityRecord(c.Instance, rec) },
			undo: func() error { return removeIfThere(path) },
		}
		if haveRecord {
			if w.undo, err = workspace.KeepAuthorityRecord(path); err != nil {
				return nil, fmt.Errorf("the instance's %w", err)
			}
		}
		writes = append(writes, w)
	}
	if !haveCopy || !same {
		w := composeWrite{
			what: "the copy of the session's authority record",
			do:   func() error { return writeAuthorityCopy(c.Root, rec) },
			undo: func() error { return workspace.RemoveAuthorityCopy(c.Root, c.DispatchID) },
		}
		if haveCopy {
			if w.undo, err = workspace.KeepAuthorityRecord(workspace.AuthorityCopyPath(c.Root, c.DispatchID)); err != nil {
				return nil, fmt.Errorf("the workspace's copy of the instance's %w", err)
			}
		}
		writes = append(writes, w)
	}
	return writes, nil
}

func (c Composing) planEntry(now time.Time) ([]composeWrite, error) {
	old, found, err := workspace.ReadLineageEntry(c.Root, c.DispatchID)
	if err != nil {
		return nil, fmt.Errorf("the session's %w", err)
	}
	if found && old.Parsed.Entry.SessionID == c.SessionID {
		return nil, nil
	}
	if found && old.Parsed.LaterVersion {
		return nil, errors.New("the session's lineage entry was written by a later niwa")
	}
	entry := LineageEntry(c.DispatchID, filepath.Base(c.Instance), c.Launch.Agent, now)
	entry.SessionID = c.SessionID
	entry.ParentSession = lineage.Link{Source: lineage.SourceNone}
	entry.ParentDispatch = lineage.Link{Source: lineage.SourceNone}
	entry.Principal = lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone}
	remove := func() error { return workspace.RemoveLineageEntry(c.Root, c.DispatchID) }
	w := composeWrite{
		what: "the session's lineage entry",
		do:   func() error { return CreateLineageEntry(c.Root, entry) },
		undo: remove,
	}
	if found {
		w.do = func() error {
			if err := remove(); err != nil {
				return err
			}
			return CreateLineageEntry(c.Root, entry)
		}
		w.undo = func() error { return workspace.RestoreLineageEntry(c.Root, c.DispatchID, old.Raw) }
	}
	return []composeWrite{w}, nil
}

func (c Composing) planRecord() ([]composeWrite, error) {
	rec := c.Launch
	rec.DispatchID, rec.SessionID, rec.InstanceName = c.DispatchID, c.SessionID, filepath.Base(c.Instance)
	w := composeWrite{
		what: "the session's launch record",
		do:   func() error { return WriteLaunchRecord(c.Root, rec) },
		undo: func() error { return workspace.RemoveLaunchRecord(c.Root, c.DispatchID) },
	}
	switch old, err := workspace.ReadLaunchRecordStrict(c.Root, c.DispatchID); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("reading the session's launch record: %w", err)
	case old.SessionID == c.SessionID:
		return nil, nil
	default:
		w.undo = func() error { return workspace.WriteLaunchRecord(c.Root, old) }
	}
	return []composeWrite{w}, nil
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
