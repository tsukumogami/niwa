package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
)

// LoginRecordSchema is the schema of the login item's install record.
const LoginRecordSchema = "niwa.observe.at-login/v1"

const loginRecordName = "at-login.json"

// LoginRecord is what `niwa observe at-login on` installed for this user on
// this host, ~/.niwa/observer/at-login.json. It is a type of its own rather
// than a kind of watch.ScheduleRecord, so every schedule record on disk still
// reads as a watch schedule.
type LoginRecord struct {
	Schema string `json:"schema"`
	// Driver is the OS scheduler the item was installed with.
	Driver watch.ScheduleDriver `json:"driver"`
	// NiwaPath is the niwa the item runs, as PATH resolved it.
	NiwaPath string `json:"niwa_path"`
	// EnvNames are the captured variables' names.
	EnvNames []string `json:"env_names,omitempty"`
	// EnvValues holds the captured values on the cron driver only, whose
	// line can't carry them; the other drivers' units do.
	EnvValues   map[string]string `json:"env_values,omitempty"`
	NiwaVersion string            `json:"niwa_version"`
	InstalledAt time.Time         `json:"installed_at"`
}

// ErrNoLoginRecord is LoadLoginRecord's answer when no record exists.
var ErrNoLoginRecord = errors.New("no login item is recorded on this host")

// LoginRecordPath is the login item's install record.
func LoginRecordPath(home string) string {
	return filepath.Join(hostdir.ObserverDir(home), loginRecordName)
}

// LoadLoginRecord reads the login item's record. A missing record is
// ErrNoLoginRecord; one that doesn't parse, has another schema or holds a
// value no install writes is an error naming the file.
func LoadLoginRecord(home string) (*LoginRecord, error) {
	path := LoginRecordPath(home)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoLoginRecord
	}
	if err != nil {
		return nil, fileError("reading", path, err)
	}
	var rec LoginRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fileError("reading", path, err)
	}
	if err := rec.validate(); err != nil {
		return nil, fileError("reading", path, err)
	}
	return &rec, nil
}

func (r *LoginRecord) validate() error {
	if r.Schema != LoginRecordSchema {
		return fmt.Errorf("schema %q isn't %s", r.Schema, LoginRecordSchema)
	}
	switch r.Driver {
	case watch.DriverLaunchd, watch.DriverSystemd, watch.DriverCron:
	default:
		return fmt.Errorf("unknown driver %q", r.Driver)
	}
	if r.Driver != watch.DriverCron && len(r.EnvValues) > 0 {
		return fmt.Errorf("the %s driver keeps no captured values in the record", r.Driver)
	}
	return nil
}

// SaveLoginRecord writes the record atomically at 0600 in the observer
// directory, making the directory when it is missing.
func SaveLoginRecord(home string, rec LoginRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the login item's record: %w", err)
	}
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return watch.ShowPathIn(err, home)
	}
	return writeFileAtomic(LoginRecordPath(home), append(data, '\n'), 0o600)
}

// RemoveLoginRecordFiles deletes the record and the log, each only when it is
// a regular file. The saved crontab stays.
func RemoveLoginRecordFiles(home string) error {
	var errs []error
	for _, p := range []string{LoginRecordPath(home), LoginLogPath(home)} {
		if _, err := RemoveRegular(p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
