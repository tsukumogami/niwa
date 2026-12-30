package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
)

// The launch store keeps, for each worker `niwa dispatch` launched, what it
// launched the worker with: the permission mode, the session name, the model,
// the settings document and the environment niwa set. It exists so a worker
// can be brought back in the posture it was dispatched with after its
// instance is gone, which is why it lives beside the lineage store, outside
// every instance and outside the configuration directory: `niwa destroy`
// removes an instance and a refresh replaces the configuration directory, and
// neither may take a record with it.
//
// A record is kept for as long as Claude Code still holds the session's
// transcript, since without a transcript there is nothing to resume. The reap
// removes the rest (see the reap's launch-record pass).

// LaunchDirName is the launch store's directory under the workspace root.
const LaunchDirName = ".niwa-launch"

// LaunchRecordSchema is the schema every launch record carries.
const LaunchRecordSchema = "niwa.launch/v1"

// MaxLaunchRecordBytes is the most a launch record read takes from one file.
const MaxLaunchRecordBytes = 64 << 10

// LaunchRecord is what one dispatch launched a worker with, or what niwa
// composed for a program to start a session with.
type LaunchRecord struct {
	Schema       string `json:"schema"`
	DispatchID   string `json:"dispatch_id"`
	SessionID    string `json:"session_id"`
	Agent        string `json:"agent"`
	InstanceName string `json:"instance_name"`
	// PermissionMode is the mode the worker launched with, "" when none was
	// passed.
	PermissionMode string `json:"permission_mode,omitempty"`
	SessionName    string `json:"session_name,omitempty"`
	Model          string `json:"model,omitempty"`
	// Settings is the settings document passed to the agent's settings flag,
	// verbatim, "" when none was.
	Settings string `json:"settings,omitempty"`
	// Env holds the names and values niwa set in the worker's environment.
	Env map[string]string `json:"env,omitempty"`
	// DispatchProfile is the [session.dispatch_profiles] name the worker was
	// launched with, "" when it had none. Resume checks the recorded settings
	// document and env against what this name resolves to in the workspace's
	// current config. omitempty keeps records written without a profile, and
	// before the field existed, byte-identical.
	DispatchProfile string `json:"dispatch_profile,omitempty"`
	// DispatchMode is the NIWA_DISPATCH_MODE value the worker was launched
	// with, "interactive" or "auto". It is "" only on a record written before
	// dispatch set the mode: resume and retask then put none back and refuse
	// any recorded value, and with one they put exactly this value back.
	DispatchMode string `json:"dispatch_mode,omitempty"`
	// DispatchRole is the --dispatch-role the worker was dispatched with,
	// "director", "manager" or "worker", and "" when it had none. Resume
	// writes it back into the session mapping it rebuilds. omitempty keeps
	// records written without a role, and before the field existed,
	// byte-identical.
	DispatchRole string `json:"dispatch_role,omitempty"`
	// Environment is the PATH and plugin directories the worker was launched
	// with: the caller's --environment and, under [claude] leave_user_config,
	// the declared plugins and niwa's own. It is nil when there were none.
	// omitempty keeps records written without
	// one, and before the field existed, byte-identical.
	Environment *LaunchEnvironment `json:"environment,omitempty"`
	// Attribution is who ran the dispatch, as niwa placed its caller, so
	// the dispatch mode has a setter the way a later change does. It is nil
	// on a record written before niwa placed callers, and omitempty keeps
	// such a record byte-identical.
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
	// RecordParentDispatch is the dispatch id of the session that ran the
	// dispatch, when niwa placed that caller by its Claude Code session
	// record: a manager dispatched before caller keys, which carries no key
	// and so leaves the lineage entry's parent links stripped or none. It is
	// "" for every other caller. The dispatch subtree follows it only for a
	// worker whose lineage entry names no other parent, and only to a
	// session whose mapping holds no caller key hash (see
	// callerplace.ReadLinks). omitempty keeps records without one
	// byte-identical.
	RecordParentDispatch string    `json:"record_parent_dispatch,omitempty"`
	WrittenAt            time.Time `json:"written_at"`
}

// LaunchEnvironment is the PATH and plugin directories niwa dispatch launched
// a worker with: those its --environment document named and, under [claude]
// leave_user_config, the declared plugins' and niwa's own copies after them.
// Each directory is the string as given, not a resolved path.
type LaunchEnvironment struct {
	// PathDirs are the directories put first on the worker's PATH, in order.
	PathDirs []string `json:"path_dirs,omitempty"`
	// BasePath is the PATH the worker would have had without PathDirs. The
	// worker's PATH is PathDirs joined by ":", then ":", then BasePath.
	BasePath string `json:"base_path,omitempty"`
	// PluginDirs are the plugin directories the worker loads, in the order
	// they were passed.
	PluginDirs []string `json:"plugin_dirs,omitempty"`
}

// LaunchDir returns the launch store's directory for a workspace root.
func LaunchDir(root string) string {
	return filepath.Join(root, LaunchDirName)
}

// errLaunchDispatchID refuses a dispatch id that isn't one before it can name
// a file.
var errLaunchDispatchID = errors.New("not a dispatch id")

// ErrLaunchRecordUnchecked marks a launch record file that failed the file
// checks every read makes: reached through a symlink, not a regular file, not
// owned by the current user with mode 0600, or not opened at all for any
// reason but its absence (permission denied, say). Its contents were not read,
// so a caller can say a record failed its checks without naming anything
// inside it.
var ErrLaunchRecordUnchecked = errors.New("launch record fails its file checks")

// The other marks a launch record's error can carry, for a caller that says
// why a file couldn't be used in words of its own. An error's text can quote
// the file.
var (
	// ErrLaunchRecordName marks a file whose name isn't a record's.
	ErrLaunchRecordName = errLaunchDispatchID
	// ErrLaunchRecordTooLarge marks a file over MaxLaunchRecordBytes.
	ErrLaunchRecordTooLarge = errors.New("launch record is too large")
	// ErrLaunchRecordLater marks a file whose schema is a later version of
	// LaunchRecordSchema.
	ErrLaunchRecordLater = errors.New("launch record is of a later version")
	// ErrLaunchRecordMalformed marks a file that was read and holds no
	// record this niwa takes.
	ErrLaunchRecordMalformed = errors.New("launch record is malformed")
)

// markedError is err with a mark errors.Is finds, while the text stays err's
// own.
type markedError struct{ err, mark error }

func (e markedError) Error() string        { return e.err.Error() }
func (e markedError) Unwrap() error        { return e.err }
func (e markedError) Is(target error) bool { return target == e.mark }

// uncheckedError marks a file-check failure.
func uncheckedError(err error) error { return markedError{err, ErrLaunchRecordUnchecked} }

// laterLaunchSchema reports whether schema is LaunchRecordSchema with a
// higher version.
func laterLaunchSchema(schema string) bool {
	name, own, _ := strings.Cut(LaunchRecordSchema, "/v")
	ours, err := strconv.Atoi(own)
	if err != nil {
		return false
	}
	version, ok := strings.CutPrefix(schema, name+"/v")
	n, err := strconv.Atoi(version)
	return ok && err == nil && n > ours && strconv.Itoa(n) == version
}

func launchRecordPath(root, dispatchID string) (string, error) {
	if !authority.ValidDispatchID(dispatchID) {
		return "", errLaunchDispatchID
	}
	return filepath.Join(LaunchDir(root), dispatchID+".json"), nil
}

// recordableLaunchEnvName reports whether a launch environment name may be
// written into a record: one of the names niwa sets itself, or a name the
// session lists would accept, which excludes anything shaped like a
// credential.
func recordableLaunchEnvName(name string) bool {
	for _, own := range config.LaunchSettingsEnvNames {
		if name == own {
			return true
		}
	}
	return config.ValidateSessionEnvName(name) == nil
}

// WriteLaunchRecord writes rec under root, atomically, as a 0600 file in a
// 0700 directory. Environment entries whose names aren't recordable are left
// out rather than written. The dispatch id is validated before any path is
// built from it, and WrittenAt is stamped when zero.
func WriteLaunchRecord(root string, rec LaunchRecord) error {
	target, err := launchRecordPath(root, rec.DispatchID)
	if err != nil {
		return err
	}
	if a := rec.Attribution; a != nil {
		if err := a.Check(ValidSessionID); err != nil {
			return fmt.Errorf("launch record: %w", err)
		}
	}
	if err := checkRecordParentDispatch(rec); err != nil {
		return err
	}
	rec.Schema = LaunchRecordSchema
	if rec.WrittenAt.IsZero() {
		rec.WrittenAt = time.Now().UTC()
	}
	if len(rec.Env) > 0 {
		kept := make(map[string]string, len(rec.Env))
		for name, value := range rec.Env {
			if recordableLaunchEnvName(name) {
				kept[name] = value
			}
		}
		rec.Env = kept
	}

	dir := LaunchDir(root)
	if err := prepareLaunchStore(root); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding launch record: %w", err)
	}
	tmp, err := os.CreateTemp(dir, rec.DispatchID+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing launch record: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing launch record: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing launch record: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing launch record: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("finalizing launch record: %w", err)
	}
	return nil
}

// ReadLaunchRecord is ReadLaunchRecordChecked under its older name: the two
// are the same read. It once opened the file without the file checks, so a
// record a check would refuse read as valid here; every read of a record now
// makes them, and checks the store directory (CheckLaunchStore) first.
func ReadLaunchRecord(root, dispatchID string) (LaunchRecord, error) {
	return ReadLaunchRecordChecked(root, dispatchID)
}

// CheckLaunchStore refuses a launch store that isn't a real directory owned
// by the current user with mode 0700. A record is only as trustworthy as the
// directory that holds it, so every read of the store (ListLaunchRecords and
// the record reads) checks it first; a symlink in its place counts as not a
// directory. A missing store returns an error that is fs.ErrNotExist.
func CheckLaunchStore(root string) error {
	dir := LaunchDir(root)
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("launch store %s is not a directory", dir)
	}
	if err := checkOwnerMode(info, 0o700); err != nil {
		return fmt.Errorf("launch store %s: %w", dir, err)
	}
	return nil
}

// ReadLaunchRecordChecked reads the record for dispatchID the way a reader
// about to act on it must: the file is opened without following a symlink,
// and the open descriptor must be a regular file owned by the current user
// with mode 0600. Then it checks the schema and that the record names the
// dispatch id its file is named for.
func ReadLaunchRecordChecked(root, dispatchID string) (LaunchRecord, error) {
	f, err := openLaunchRecordChecked(root, dispatchID)
	if err != nil {
		return LaunchRecord{}, err
	}
	defer f.Close()
	return decodeLaunchRecord(f, dispatchID)
}

// readRecordInCheckedStore is ReadLaunchRecordChecked without the store
// check, for ListLaunchRecords, which has just made it.
func readRecordInCheckedStore(root, dispatchID string) (LaunchRecord, error) {
	f, err := openRecordInCheckedStore(root, dispatchID)
	if err != nil {
		return LaunchRecord{}, err
	}
	defer f.Close()
	return decodeLaunchRecord(f, dispatchID)
}

// ReadLaunchRecordStrict reads the record for dispatchID as
// ReadLaunchRecordChecked does, and decodes it strictly besides: every field
// must be one LaunchRecord declares, and nothing may follow the record. It is
// the read a removal makes before it lets a unit go on its record.
func ReadLaunchRecordStrict(root, dispatchID string) (LaunchRecord, error) {
	f, err := openLaunchRecordChecked(root, dispatchID)
	if err != nil {
		return LaunchRecord{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxLaunchRecordBytes+1))
	if err != nil {
		return LaunchRecord{}, err
	}
	if len(data) > MaxLaunchRecordBytes {
		return LaunchRecord{}, fmt.Errorf("launch record is larger than %d bytes", MaxLaunchRecordBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var strict LaunchRecord
	if err := dec.Decode(&strict); err != nil {
		return LaunchRecord{}, fmt.Errorf("launch record does not parse: %w", err)
	}
	if err := dec.Decode(&json.RawMessage{}); !errors.Is(err, io.EOF) {
		return LaunchRecord{}, errors.New("trailing data after the launch record")
	}
	return decodeLaunchRecord(bytes.NewReader(data), dispatchID)
}

// openLaunchRecordChecked opens the record for dispatchID without following
// a symlink and checks the open descriptor is a regular file owned by the
// current user with mode 0600. The store that holds it is checked first
// (CheckLaunchStore), since the file checks alone pass a record reached
// through a symlinked store. O_NONBLOCK keeps the open from waiting on a
// FIFO left in a record's place; the regular-file check then refuses it
// before anything reads. Every failure of the open or of those checks,
// except a missing file or a missing store, carries
// ErrLaunchRecordUnchecked.
func openLaunchRecordChecked(root, dispatchID string) (*os.File, error) {
	// A malformed id is refused as one before the store is looked at.
	if _, err := launchRecordPath(root, dispatchID); err != nil {
		return nil, err
	}
	if err := CheckLaunchStore(root); errors.Is(err, fs.ErrNotExist) {
		return nil, err
	} else if err != nil {
		return nil, uncheckedError(err)
	}
	return openRecordInCheckedStore(root, dispatchID)
}

// openRecordInCheckedStore is openLaunchRecordChecked without the store
// check, for a caller that has just made it (ListLaunchRecords).
func openRecordInCheckedStore(root, dispatchID string) (*os.File, error) {
	path, err := launchRecordPath(root, dispatchID)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		// ELOOP on Linux and macOS; FreeBSD reports EMLINK.
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, uncheckedError(fmt.Errorf("launch record is a symlink: %w", err))
		}
		// A record that isn't there is not one that failed its checks.
		// Any other refused open (EACCES on a mode 0000 file or another
		// user's 0600 file) left a file nothing could check or read.
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, uncheckedError(err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, uncheckedError(err)
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, uncheckedError(errors.New("launch record is not a regular file"))
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		f.Close()
		return nil, uncheckedError(fmt.Errorf("launch record: %w", err))
	}
	return f, nil
}

// LaunchRecordPath is the path the record for dispatchID has under root, or
// an error when dispatchID isn't a dispatch id.
func LaunchRecordPath(root, dispatchID string) (string, error) {
	return launchRecordPath(root, dispatchID)
}

// currentUID is the user checkOwnerMode expects to own a file. Only a test
// replaces it: a file another user owns can't be made without root, so a
// test makes the files its own and names another user here instead.
var currentUID = os.Getuid

// checkOwnerMode refuses info unless the current user owns it and its
// permission bits are exactly want.
func checkOwnerMode(info fs.FileInfo, want fs.FileMode) error {
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != currentUID() {
		return errors.New("not owned by the current user")
	}
	if got := info.Mode().Perm(); got != want {
		return fmt.Errorf("mode is %04o, want %04o", got, want)
	}
	return nil
}

// decodeLaunchRecord reads the record in f. An error about what f holds, and
// not about reading it, carries one of the marks above.
func decodeLaunchRecord(f io.Reader, dispatchID string) (LaunchRecord, error) {
	data, err := io.ReadAll(io.LimitReader(f, MaxLaunchRecordBytes+1))
	if err != nil {
		return LaunchRecord{}, err
	}
	if len(data) > MaxLaunchRecordBytes {
		return LaunchRecord{}, markedError{fmt.Errorf("launch record is larger than %d bytes", MaxLaunchRecordBytes), ErrLaunchRecordTooLarge}
	}
	rec, err := parseLaunchRecord(data, dispatchID)
	if err != nil {
		// A later version may give a member another type, so its schema is
		// read by itself.
		var head struct {
			Schema string `json:"schema"`
		}
		if json.Unmarshal(data, &head) == nil && laterLaunchSchema(head.Schema) {
			return LaunchRecord{}, markedError{err, ErrLaunchRecordLater}
		}
		return LaunchRecord{}, markedError{err, ErrLaunchRecordMalformed}
	}
	return rec, nil
}

func parseLaunchRecord(data []byte, dispatchID string) (LaunchRecord, error) {
	var rec LaunchRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return LaunchRecord{}, fmt.Errorf("launch record does not parse: %w", err)
	}
	if rec.Schema != LaunchRecordSchema {
		return LaunchRecord{}, fmt.Errorf("launch record has schema %q, want %q", rec.Schema, LaunchRecordSchema)
	}
	if rec.DispatchID != dispatchID {
		return LaunchRecord{}, fmt.Errorf("launch record names dispatch %q in a file for %q", rec.DispatchID, dispatchID)
	}
	if a := rec.Attribution; a != nil {
		if err := a.Check(ValidSessionID); err != nil {
			return LaunchRecord{}, fmt.Errorf("launch record: %w", err)
		}
	}
	if err := checkRecordParentDispatch(rec); err != nil {
		return LaunchRecord{}, err
	}
	return rec, nil
}

// checkRecordParentDispatch refuses a record whose RecordParentDispatch is
// set but isn't a dispatch id, or names the record's own dispatch.
func checkRecordParentDispatch(rec LaunchRecord) error {
	p := rec.RecordParentDispatch
	if p == "" {
		return nil
	}
	if !authority.ValidDispatchID(p) {
		return errors.New("launch record: record_parent_dispatch is not a dispatch id")
	}
	if p == rec.DispatchID {
		return errors.New("launch record: record_parent_dispatch names the record's own dispatch")
	}
	return nil
}

// LaunchRecordEntry is one file in the launch store as ListLaunchRecords
// found it: the record, or why it couldn't be read.
type LaunchRecordEntry struct {
	// Name is the file's base name.
	Name   string
	Record LaunchRecord
	Err    error
}

// ListLaunchRecords lists the launch store under root, sorted by file name.
// A store that doesn't exist lists nothing. A store that fails
// CheckLaunchStore (a symlink, not a directory, another owner, a mode other
// than 0700) is an error and nothing in it is read; that error is
// CheckLaunchStore's own and doesn't carry ErrLaunchRecordUnchecked, which
// marks a file that failed. Each record is read as
// ReadLaunchRecordChecked reads it. A file that fails those checks (a
// symlink, not a regular file, another owner, a mode other than 0600, an
// open refused for any reason but the file's absence), doesn't parse, or
// whose name isn't a dispatch id, is listed with its error and no record
// rather than left out, so a caller can say which file it skipped. A file
// that fails the file checks carries ErrLaunchRecordUnchecked. Temporary
// files from an interrupted write are ignored.
func ListLaunchRecords(root string) ([]LaunchRecordEntry, error) {
	return ListLaunchRecordsContext(context.Background(), root)
}

// ListLaunchRecordsContext is ListLaunchRecords, except that once ctx has
// ended it returns ctx's error and no list. It looks at ctx before each file.
func ListLaunchRecordsContext(ctx context.Context, root string) ([]LaunchRecordEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := CheckLaunchStore(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return listCheckedStore(ctx, root)
}

// listCheckedStore is ListLaunchRecords after the store check: it reads
// each file in the store with the file checks only.
func listCheckedStore(ctx context.Context, root string) ([]LaunchRecordEntry, error) {
	entries, err := os.ReadDir(LaunchDir(root))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []LaunchRecordEntry
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := e.Name()
		if e.IsDir() || strings.HasSuffix(name, ".tmp") {
			continue
		}
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || !authority.ValidDispatchID(id) {
			out = append(out, LaunchRecordEntry{Name: name, Err: errLaunchDispatchID})
			continue
		}
		rec, err := readRecordInCheckedStore(root, id)
		out = append(out, LaunchRecordEntry{Name: name, Record: rec, Err: err})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// RemoveLaunchRecord removes the record for dispatchID. A record that is
// already gone is not an error; a store that is a symlink, isn't a directory
// or belongs to another user is (checkLaunchStore).
func RemoveLaunchRecord(root, dispatchID string) error {
	path, err := launchRecordPath(root, dispatchID)
	if err != nil {
		return err
	}
	if err := checkLaunchStore(root); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
