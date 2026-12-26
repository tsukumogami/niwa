package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The install record, ~/.niwa/w-<key>/watch-schedule.json, is what
// `niwa watch schedule install` wrote for one workspace: the driver and
// interval, the niwa it put in the unit, the binaries it resolved and the
// environment it captured. A scheduled pass reads it at the key of its own
// working directory: a pass with no record there isn't one install set up,
// and on the cron driver, which has no unit to carry an environment, the
// record holds the captured values the pass applies to itself.

// ScheduleSchemaVersion is the install record's schema. A reader refuses any
// other version rather than guess at fields it doesn't know.
const ScheduleSchemaVersion = 1

// scheduleRecordName is the install record's file name in the workspace's
// host directory.
const scheduleRecordName = "watch-schedule.json"

// ScheduleDriver is the OS scheduler a schedule was installed with.
type ScheduleDriver string

const (
	DriverLaunchd ScheduleDriver = "launchd"
	DriverSystemd ScheduleDriver = "systemd"
	DriverCron    ScheduleDriver = "cron"
)

// ScheduleBinary is one binary install resolved on the developer's PATH:
// niwa, claude, gh or git. A scheduled pass checks each again before it runs.
type ScheduleBinary struct {
	// Name is the command name: niwa, claude, gh or git.
	Name string `json:"name"`
	// Path is where PATH found it at install.
	Path string `json:"path"`
	// RealPath is Path with its symlinks resolved; the pass refuses a binary
	// whose real path moved.
	RealPath string `json:"real_path"`
	// UID is the real file's owner at install. It is shown to the person and
	// never compared: CheckBinary applies its own owner rule at each pass, so
	// an upgrade that keeps the path and a safe owner still passes.
	UID int `json:"uid"`
	// Mode is the real file's permission bits at install. Like UID it is for
	// display; CheckBinary refuses a file another user can write whatever
	// was recorded.
	Mode fs.FileMode `json:"mode"`
}

// ScheduleRecord is the install record.
type ScheduleRecord struct {
	Schema int `json:"schema"`
	// ID is the schedule id, <registry name>-<first 8 hex of the key>.
	ID string `json:"id"`
	// Root is the workspace root, canonical.
	Root         string         `json:"root"`
	RegistryName string         `json:"registry_name,omitempty"`
	Driver       ScheduleDriver `json:"driver"`
	// IntervalSeconds is the time between passes.
	IntervalSeconds int64 `json:"interval_seconds"`
	// NiwaPath is the niwa the unit runs, as PATH resolved it at install.
	NiwaPath string `json:"niwa_path"`
	// WrotePaths are the files install wrote, for status to show. Remove
	// recomputes its paths from the id and the key rather than reading these.
	WrotePaths []string `json:"wrote_paths,omitempty"`
	// EnvNames are the captured variables' names.
	EnvNames []string `json:"env_names,omitempty"`
	// EnvValues holds the captured values on the cron driver only, where the
	// pass applies them itself; on launchd and systemd the unit carries them.
	EnvValues map[string]string `json:"env_values,omitempty"`
	// ClaudeConfigDir is the CLAUDE_CONFIG_DIR captured at install, empty
	// when none was set. It is kept on every driver, since the preflight
	// compares the pass's own value against it.
	ClaudeConfigDir string `json:"claude_config_dir,omitempty"`
	// Binaries are the resolved niwa, claude, gh and git.
	Binaries []ScheduleBinary `json:"binaries"`
	// AllowUncontained records `--allow-uncontained`, which has no effect: with
	// watch_sandbox = "off" no pass stages anything.
	AllowUncontained bool `json:"allow_uncontained"`
	// AllowEndpoints records `--allow-endpoints`: the developer accepted a
	// non-default GitHub host or a proxy.
	AllowEndpoints bool      `json:"allow_endpoints"`
	NiwaVersion    string    `json:"niwa_version"`
	InstalledAt    time.Time `json:"installed_at"`
}

// Interval is the record's interval as a duration.
func (r *ScheduleRecord) Interval() time.Duration {
	if r == nil || r.IntervalSeconds <= 0 {
		return 0
	}
	return time.Duration(r.IntervalSeconds) * time.Second
}

// ErrNoScheduleRecord is LoadScheduleRecord's answer when no record exists:
// no schedule is installed for the workspace.
var ErrNoScheduleRecord = errors.New("no schedule is installed for this workspace")

// ScheduleRecordError is a record that exists but can't be used: it doesn't
// parse, or it holds a value no install writes.
type ScheduleRecordError struct {
	Path string
	Err  error
}

func (e *ScheduleRecordError) Error() string {
	return fmt.Sprintf("the schedule install record %s is malformed: %v", e.Path, e.Err)
}

func (e *ScheduleRecordError) Unwrap() error { return e.Err }

// ScheduleSchemaError is a record written under a schema this niwa doesn't
// know, by a newer niwa or by hand.
type ScheduleSchemaError struct {
	Path   string
	Schema int
}

func (e *ScheduleSchemaError) Error() string {
	return fmt.Sprintf("the schedule install record %s has schema %d; this niwa reads schema %d", e.Path, e.Schema, ScheduleSchemaVersion)
}

// ScheduleRecordPath is the workspace's install record path.
func ScheduleRecordPath(home, workspaceRoot string) string {
	return filepath.Join(hostdir.WorkspaceDir(home, workspaceRoot), scheduleRecordName)
}

// LoadScheduleRecord reads the workspace's install record. A missing record
// is ErrNoScheduleRecord; one that doesn't parse or holds an impossible value
// is a *ScheduleRecordError; one under an unknown schema is a
// *ScheduleSchemaError.
func LoadScheduleRecord(home, workspaceRoot string) (*ScheduleRecord, error) {
	return loadScheduleRecordFile(ScheduleRecordPath(home, workspaceRoot))
}

// ScheduleRecordName is the install record's file name in a workspace key
// directory, for a reader that has only the key: status and remove find
// schedules by scanning ~/.niwa/w-*/ after the workspace may be gone.
const ScheduleRecordName = scheduleRecordName

// LoadScheduleRecordForKey is LoadScheduleRecord for the workspace whose key
// directory is ~/.niwa/<key>, with the same answers.
func LoadScheduleRecordForKey(home, key string) (*ScheduleRecord, error) {
	return loadScheduleRecordFile(filepath.Join(home, ".niwa", key, scheduleRecordName))
}

func loadScheduleRecordFile(path string) (*ScheduleRecord, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoScheduleRecord
	}
	if err != nil {
		return nil, fmt.Errorf("reading the schedule install record: %w", err)
	}
	// The schema is read on its own first, so a newer record whose other
	// fields changed shape still reports its schema rather than a parse error.
	var head struct {
		Schema int `json:"schema"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, &ScheduleRecordError{Path: path, Err: err}
	}
	if head.Schema != ScheduleSchemaVersion {
		return nil, &ScheduleSchemaError{Path: path, Schema: head.Schema}
	}
	var rec ScheduleRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, &ScheduleRecordError{Path: path, Err: err}
	}
	if err := rec.validate(); err != nil {
		return nil, &ScheduleRecordError{Path: path, Err: err}
	}
	return &rec, nil
}

// validate refuses a record holding a value no install writes.
func (r *ScheduleRecord) validate() error {
	switch r.Driver {
	case DriverLaunchd, DriverSystemd, DriverCron:
	default:
		return fmt.Errorf("unknown driver %q", r.Driver)
	}
	if r.IntervalSeconds <= 0 {
		return fmt.Errorf("interval %d is not positive", r.IntervalSeconds)
	}
	if r.Driver != DriverCron && len(r.EnvValues) > 0 {
		return fmt.Errorf("the %s driver keeps no captured values in the record", r.Driver)
	}
	return nil
}

// SaveScheduleRecord writes the install record atomically: a 0600 temp file
// in the workspace's 0700 host directory, renamed over the record.
func SaveScheduleRecord(home, workspaceRoot string, rec ScheduleRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the schedule install record: %w", err)
	}
	return writeHostFile(home, workspaceRoot, scheduleRecordName, append(data, '\n'), "the schedule install record")
}
