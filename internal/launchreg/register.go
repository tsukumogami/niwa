package launchreg

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Held is a session a program registers in an instance it had prepared.
type Held struct {
	Root     string
	Instance string // absolute path, directly under Root

	SessionID  string
	DispatchID string // made with the instance
	CallerKey  string
	Program    string
	CopyID     string
	PreparedAt time.Time

	// MCPServers are the tool servers the instance approved, by name.
	MCPServers []string
	// Launch is the launch record. Its ids are filled in here.
	Launch workspace.LaunchRecord
	// ClaudeDir is where Claude Code keeps its data, "" when it can't be told.
	ClaudeDir string
}

// holdPrefix starts the hold's reason, by which clearing knows a hold that
// registering wrote from one a person or a dispatch did.
const holdPrefix = "a program holds session "

var (
	programPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{1,64}$`)
	copyPattern    = regexp.MustCompile(`^[ -~]{1,64}$`)
)

// step names one write of Register, in order.
type step string

const (
	stepHolder        step = "holder"
	stepHold          step = "hold"
	stepAuthority     step = "authority"
	stepAuthorityCopy step = "authority-copy"
	stepLineage       step = "lineage"
	stepLaunch        step = "launch"
	stepMapping       step = "mapping"
	stepFinished      step = "finished"
)

// aroundStep runs before each write of Register, with done false, and after
// it, with done true. Tests replace it to fail a write or to end the process
// between two.
var aroundStep = func(s step, done bool) error { return nil }

// Register ties a session to an instance a program had prepared, and holds the
// instance. The first record written says the registration isn't finished and
// the last that it is; the hold comes before any record of the session, so a
// process that dies in between never leaves a session whose instance a pass
// takes. When a write fails, what this call wrote is undone, last write first.
func Register(h Held) (Held, error) {
	switch {
	case !workspace.ValidSessionID(h.SessionID) || h.SessionID != strings.ToLower(h.SessionID):
		return Held{}, enginebase.Refuse(clidoc.ReasonSessionIDInvalid, "the session id isn't a lowercase UUID")
	case !programPattern.MatchString(h.Program):
		return Held{}, enginebase.Refuse(clidoc.ReasonHolderNameInvalid, "Holder.Program has to be 1 to 64 letters, digits or any of . _ : / @ -")
	case !copyPattern.MatchString(h.CopyID):
		return Held{}, enginebase.Refuse(clidoc.ReasonHolderNameInvalid, "Holder.CopyID has to be 1 to 64 printable ASCII characters")
	}
	if realOwnDir(h.Instance) != nil {
		// With no folder there is no lock to take.
		return Held{}, h.unusable(gone(h.Instance))
	}
	release, err := instancelock.Take(h.Instance, "register")
	if err != nil {
		if realOwnDir(h.Instance) != nil {
			return Held{}, gone(h.Instance)
		}
		return Held{}, enginebase.Refuse("concurrency", "another niwa command holds %s: %s", h.Instance, instancelock.Reason(err))
	}
	defer release()

	// Every command that can change a prepared instance's state holds this lock
	// meanwhile, so what is read here stays true until the last write. The
	// removals that take no lock, a dispatch's rollback and watch's discard of
	// a decided draft, are of instances those commands made themselves.
	if err := whole(h.Instance); err != nil {
		return Held{}, h.unusable(err)
	}
	if err := workspace.PrepareStoreDirs(h.Root, HolderDirName); err != nil {
		return Held{}, err
	}
	registered, err := h.settle()
	if err != nil || registered {
		return h, err
	}
	if err := h.write(); err != nil {
		return Held{}, err
	}
	RemovePending(h.Instance)
	return h, nil
}

// unusable is the answer for an instance whole refuses. A finished
// registration of the session elsewhere comes first, since another instance
// won't help then.
func (h Held) unusable(why error) error {
	if other, err := ReadHolder(h.Root, h.SessionID); err == nil && other.Finished() && !h.sameAs(other) {
		return h.inUseElsewhere()
	}
	var refusal *enginebase.Refusal
	if errors.As(why, &refusal) {
		return why
	}
	return enginebase.Refuse("state-unknown", "niwa can't tell whether %s is whole: %v", h.Instance, why)
}

// sameAs reports whether rec is of this very registration.
func (h Held) sameAs(rec HolderRecord) bool {
	return rec.Instance == h.Instance && rec.DispatchID == h.DispatchID && rec.Program == h.Program && rec.CopyID == h.CopyID
}

func (h Held) inUse(by string) error {
	return enginebase.Refuse(clidoc.ReasonSessionIDInUse, "session id %s is in use: %s", h.SessionID, by)
}

func (h Held) inUseElsewhere() error {
	return h.inUse("it's registered to another instance or holder")
}

// settle decides whether the registration may go on, clearing one that was cut
// short in its way. registered is true when this very registration is there
// already.
func (h Held) settle() (registered bool, err error) {
	inUse := h.inUse
	mine, err := ReadHolder(h.Root, h.SessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return false, enginebase.Refuse("state-unknown", "niwa can't tell whether session id %s is in use: %v", h.SessionID, err)
	case mine.Finished():
		if h.sameAs(mine) {
			RemovePending(h.Instance)
			return true, nil
		}
		return false, h.inUseElsewhere()
	case mine.Program != h.Program || mine.CopyID != h.CopyID:
		return false, inUse("another holder is registering it")
	}

	// One that can't be read isn't another session of this instance: the
	// pending marker below still carries the id made with it, and the first
	// thing done after a finished registration is to remove that marker.
	holders, _, err := ListHolders(h.Root)
	if err != nil {
		return false, err
	}
	var cutShort []HolderRecord
	for _, other := range holders {
		switch {
		case other.Finished() && other.Instance == h.Instance && other.SessionID != h.SessionID:
			return false, enginebase.Refuse("instance-in-use", "session %s is registered in %s", other.SessionID, h.Instance)
		case !other.Finished() && (other.Instance == h.Instance || other.SessionID == h.SessionID):
			cutShort = append(cutShort, other)
		}
	}
	if _, id, ok := removal.ReadPrepared(h.Instance); !ok || id != h.DispatchID {
		return false, enginebase.Refuse("instance-gone", "%s isn't the instance that was prepared", h.Instance)
	}
	for _, other := range cutShort {
		if err := clearCutShort(h.Root, other, h.Instance); err != nil {
			return false, err
		}
	}

	mappings, unread, err := workspace.ReadSessionStore(h.Root)
	if err != nil {
		return false, err
	}
	for _, m := range mappings {
		if m.SessionID == h.SessionID {
			return false, inUse("a session niwa knows has it")
		}
	}
	if _, err := workspace.ReadSessionMapping(h.Root, h.SessionID); len(unread) > 0 && err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, enginebase.Refuse("state-unknown", "niwa can't read the session record of %s: %v", h.SessionID, err)
	}
	records, err := workspace.ListLaunchRecords(h.Root)
	if err != nil {
		return false, err
	}
	for _, r := range records {
		if r.Err == nil && r.Record.SessionID == h.SessionID {
			return false, inUse("a launch record has it")
		}
	}
	has, err := conversationExists(h.ClaudeDir, h.SessionID)
	if err != nil {
		return false, enginebase.Refuse("state-unknown", "niwa can't tell whether a conversation has session id %s: %v", h.SessionID, err)
	}
	if has {
		return false, inUse("a conversation has it")
	}
	return false, nil
}

// write makes registering's writes, in order, or undoes those it made.
func (h Held) write() (err error) {
	var undo []func() error
	defer func() {
		if err == nil {
			return
		}
		for _, u := range slices.Backward(undo) {
			if uErr := u(); uErr != nil {
				err = fmt.Errorf("%w; and undoing the registration of %s stopped part of the way: %v", err, h.Instance, uErr)
				return
			}
		}
	}()
	do := func(s step, write, remove func() error) error {
		if err := aroundStep(s, false); err != nil {
			return fmt.Errorf("registering session %s: writing the %s record: %w", h.SessionID, s, err)
		}
		if err := write(); err != nil {
			return fmt.Errorf("registering session %s: writing the %s record: %w", h.SessionID, s, err)
		}
		if remove != nil {
			undo = append(undo, remove)
		}
		return aroundStep(s, true)
	}

	now := time.Now().UTC()
	name := filepath.Base(h.Instance)
	holder := HolderRecord{
		Program: h.Program, CopyID: h.CopyID, SessionID: h.SessionID, DispatchID: h.DispatchID,
		Instance: h.Instance, PreparedAt: h.PreparedAt.UTC(),
	}
	if err := do(stepHolder, func() error {
		err := createHolder(h.Root, holder)
		if errors.Is(err, fs.ErrExist) {
			return enginebase.Refuse(clidoc.ReasonSessionIDInUse, "session id %s is in use: another registration of it is under way", h.SessionID)
		}
		return err
	}, func() error { return removeHolder(h.Root, h.SessionID) }); err != nil {
		return err
	}
	if err := do(stepHold, func() error { return writeHold(h.Instance, h.SessionID) }, func() error { return removeHold(h.Instance) }); err != nil {
		return err
	}
	auth := StrictRecord(h.DispatchID, h.MCPServers)
	if err := do(stepAuthority, func() error { return WriteAuthorityRecord(h.Instance, auth) },
		func() error { return removeFile(workspace.AuthorityRecordPath(h.Instance)) }); err != nil {
		return err
	}
	if err := do(stepAuthorityCopy, func() error { return workspace.WriteAuthorityCopy(h.Root, auth) },
		func() error { return workspace.RemoveAuthorityCopy(h.Root, h.DispatchID) }); err != nil {
		return err
	}
	entry := LineageEntry(h.DispatchID, name, h.Launch.Agent, now)
	entry.SessionID = h.SessionID
	entry.ParentSession = lineage.Link{Source: lineage.SourceNone}
	entry.ParentDispatch = lineage.Link{Source: lineage.SourceNone}
	entry.Principal = lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone}
	if err := do(stepLineage, func() error {
		err := CreateLineageEntry(h.Root, entry)
		if !errors.Is(err, workspace.ErrLineageEntryExists) {
			return err
		}
		// The id was made for this instance alone, so the entry is one an
		// earlier try couldn't take back, of this session or another.
		if err := workspace.RemoveLineageEntry(h.Root, h.DispatchID); err != nil {
			return err
		}
		return CreateLineageEntry(h.Root, entry)
	}, func() error { return workspace.RemoveLineageEntry(h.Root, h.DispatchID) }); err != nil {
		return err
	}
	launch := h.Launch
	launch.DispatchID, launch.SessionID, launch.InstanceName = h.DispatchID, h.SessionID, name
	if err := do(stepLaunch, func() error { return WriteLaunchRecord(h.Root, launch) },
		func() error { return workspace.RemoveLaunchRecord(h.Root, h.DispatchID) }); err != nil {
		return err
	}
	if err := do(stepMapping, func() error {
		return WriteSessionMapping(h.Root, workspace.SessionMapping{
			SessionID:       h.SessionID,
			InstanceName:    name,
			InstancePath:    h.Instance,
			Agent:           h.Launch.Agent,
			SessionName:     h.Launch.SessionName,
			DispatchID:      h.DispatchID,
			DispatchProfile: h.Launch.DispatchProfile,
			DispatchMode:    h.Launch.DispatchMode,
		}, h.CallerKey, now)
	}, func() error { return workspace.DeleteSessionMapping(h.Root, h.SessionID) }); err != nil {
		return err
	}
	holder.RegisteredAt = &now
	return do(stepFinished, func() error { return replaceHolder(h.Root, holder) }, nil)
}

// clearCutShort takes back a registration that never finished. held is the
// instance whose lock the caller has. When the record names a folder that
// isn't the one it was written for, only the record goes.
func clearCutShort(root string, rec HolderRecord, held string) error {
	if rec.Instance != held && realOwnDir(rec.Instance) == nil {
		release, err := instancelock.TryFunc(rec.Instance, "register")
		if err != nil {
			return enginebase.Refuse("concurrency", "an unfinished registration of session %s is in %s, which is locked: %s", rec.SessionID, rec.Instance, instancelock.Reason(err))
		}
		defer release()
	}
	now, err := ReadHolder(root, rec.SessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if now.Finished() || now.DispatchID != rec.DispatchID {
		return enginebase.Refuse(clidoc.ReasonSessionIDInUse, "session id %s is in use: another registration of it went on", rec.SessionID)
	}

	there := true
	if _, err := os.Lstat(rec.Instance); errors.Is(err, fs.ErrNotExist) {
		there = false
	} else if err != nil {
		return err
	}
	if there {
		ours, err := isInstanceOf(root, rec)
		if err != nil {
			return err
		}
		if !ours {
			return removeHolder(root, rec.SessionID)
		}
	}
	if err := removeRecords(root, rec); err != nil {
		return err
	}
	if there {
		if err := removeFile(workspace.AuthorityRecordPath(rec.Instance)); err != nil {
			return err
		}
		if err := removeHold(rec.Instance); err != nil {
			return err
		}
	}
	return removeHolder(root, rec.SessionID)
}

// isInstanceOf reports whether the folder a holder record names is still the
// instance it was written for, and no other record's.
func isInstanceOf(root string, rec HolderRecord) (bool, error) {
	if filepath.Dir(rec.Instance) != filepath.Clean(root) || realOwnDir(rec.Instance) != nil {
		return false, nil
	}
	if _, id, ok := removal.ReadPrepared(rec.Instance); !ok || id != rec.DispatchID {
		return false, nil
	}
	holders, unread, err := ListHolders(root)
	if err != nil {
		return false, err
	}
	if len(unread) > 0 {
		return false, enginebase.Refuse("state-unknown", "niwa can't tell whether another session holds %s: %v", rec.Instance, unread[0])
	}
	for _, other := range holders {
		if other.Instance == rec.Instance && other.SessionID != rec.SessionID {
			return false, nil
		}
	}
	return true, nil
}

// removeRecords removes the mapping, launch record, lineage entry and
// authority copy a cut-short registration wrote at the workspace root: those
// that carry both its ids.
func removeRecords(root string, rec HolderRecord) error {
	m, err := workspace.ReadSessionMapping(root, rec.SessionID)
	if err == nil && m.DispatchID == rec.DispatchID {
		err = workspace.DeleteSessionMapping(root, rec.SessionID)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	launch, err := workspace.ReadLaunchRecordStrict(root, rec.DispatchID)
	if err == nil && launch.SessionID == rec.SessionID {
		err = workspace.RemoveLaunchRecord(root, rec.DispatchID)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	entry, found, err := workspace.ReadLineageEntry(root, rec.DispatchID)
	if err == nil && found && entry.Parsed.Entry.SessionID == rec.SessionID {
		err = workspace.RemoveLineageEntry(root, rec.DispatchID)
	}
	if err != nil {
		return err
	}
	return workspace.RemoveAuthorityCopy(root, rec.DispatchID)
}

// StrictRecord is the authority record of a session nobody granted anything:
// no grant, the strict level, and dispatching withheld by an explicit field,
// since a missing one reads as allowed. It's built directly, so what the
// workspace's root share gives a session with no parent can't reach it.
func StrictRecord(dispatchID string, mcpServers []string) authority.Record {
	servers := slices.Clone(mcpServers)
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
		MCPServers:           append([]string{}, servers...),
		MCPServersSource:     authority.LayerBuiltIn,
	}
}

func holdPath(instance string) string {
	return filepath.Join(instance, removal.DispatchRetainMarker)
}

// writeHold writes the marker that keeps the instance. One that's there
// already holds it as well and is left as it is.
func writeHold(instance, sessionID string) error {
	if err := realOwnDir(filepath.Join(instance, workspace.StateDir)); err != nil {
		return err
	}
	if _, err := os.Lstat(holdPath(instance)); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return workspace.WriteStoreFile(holdPath(instance), []byte(holdPrefix+sessionID+"\n"))
}

// removeHold removes a hold registering wrote, and no other.
func removeHold(instance string) error {
	data, err := workspace.ReadStoreFile(holdPath(instance), 1<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !strings.HasPrefix(string(data), holdPrefix) {
		return nil
	}
	return removeFile(holdPath(instance))
}

// conversationExists reports whether Claude Code has a conversation of this id
// in any folder. It looks at names only.
func conversationExists(claudeDir, sessionID string) (bool, error) {
	if !filepath.IsAbs(claudeDir) {
		return false, errors.New("the folder Claude Code keeps its data in can't be told")
	}
	projects := filepath.Join(claudeDir, "projects")
	folders, err := os.ReadDir(projects)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, f := range folders {
		switch _, err := os.Lstat(filepath.Join(projects, f.Name(), sessionID+".jsonl")); {
		case err == nil:
			return true, nil
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		default:
			return false, err
		}
	}
	return false, nil
}

func gone(instance string) error {
	return enginebase.Refuse("instance-gone", "%s isn't there any more", instance)
}

// whole checks that the instance is there and that its own state says it was
// made and nothing has begun to remove it. A removal that stopped part of the
// way can leave the pending marker, so the marker alone doesn't say so. The
// error is a refusal, unless the state is there and can't be read.
func whole(instance string) error {
	if realOwnDir(instance) != nil {
		return gone(instance)
	}
	state, err := workspace.LoadState(instance)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return enginebase.Refuse("instance-gone", "%s has lost its state file, so its removal has begun", instance)
	case err != nil:
		return err
	case !state.IsReady():
		return enginebase.Refuse("instance-gone", "%s is half made or half removed", instance)
	}
	return nil
}

// realOwnDir checks that path is a real directory, not a link, of the person
// this process runs as.
func realOwnDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s isn't a folder of this person's", path)
	}
	return nil
}
