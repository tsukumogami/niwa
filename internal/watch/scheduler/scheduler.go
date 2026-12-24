// Package scheduler installs, inspects and removes the OS unit that runs
// `niwa watch --once --scheduled` for one workspace: a systemd user timer or a
// marked crontab block on Linux, and a launchd agent on macOS. The same
// drivers install a second job, the login item that starts the session
// observer (login.go), one per user on a host.
//
// A driver is one scheduler. Install calls Render, Load, Prove and Arm in that
// order (Install in install.go); State and LogHint serve status; Disarm and
// Unload serve remove and install's rollback (Remove in remove.go). The
// sequences never look at which driver they hold, so another driver plugs in
// by implementing Driver, adding a case to Probe and ForRecord, and listing
// its units in FindUnits and FindUnitFiles (find.go) and its login item in
// FindLogin. One whose Prove doesn't run the login item to its end needs a
// case in LoginOutcome too.
//
// Every scheduler command goes through a Runner, which tests replace with a
// fake. Every path a driver writes or deletes is computed from the schedule
// id, the workspace key and the home directory, never read from a record.
package scheduler

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Spec is what a driver needs to render, load and remove one schedule.
// Disarm, Unload and State use only Job, ID, Key and Home, which is all
// remove has once the workspace is gone.
type Spec struct {
	// Job is what the unit runs; the zero value is the watch pass. The login
	// item (LoginSpec) leaves ID, Key, Root and Interval empty.
	Job Job
	// ID is the schedule id (ID).
	ID string
	// Key is the workspace key, w-<32 hex>; "" only for an orphan unit whose
	// key can't be read.
	Key string
	// Home is the home directory the units and records live under.
	Home string
	// Root is the workspace root the unit runs in.
	Root string
	// NiwaPath is the niwa the unit runs.
	NiwaPath string
	// Interval is the time between passes.
	Interval time.Duration
	// Env is the captured environment, in the order the unit lists it. The
	// systemd unit carries it; the crontab line never does.
	Env []EnvVar
	// User is the login name the cron proof sets USER and LOGNAME to.
	User string
}

// EnvVar is one captured variable.
type EnvVar struct {
	Name  string
	Value string
}

// File is one file a driver's Load writes.
type File struct {
	Path    string
	Mode    fs.FileMode
	Content []byte
}

// Rendered is everything install would write and run for a schedule, which
// --dry-run prints and Load, Prove and Arm carry out.
type Rendered struct {
	// Files are the unit files Load writes.
	Files []File
	// CrontabBlock is the block Arm writes into the user crontab, cron only.
	CrontabBlock string
	// Commands are the commands Load, Prove and Arm run, in order, for
	// --dry-run; none for the login item, which has no dry run.
	Commands []Command
	// LogPath is the file the unit appends the pass's output to, which
	// install creates at 0600 before arming; "" when the scheduler keeps the
	// output itself (journald).
	LogPath string
	// LogHint says where to read the pass's output.
	LogHint string
}

// State is what the scheduler says about a schedule.
type State struct {
	// Installed is true when the unit (or crontab block) is in place.
	Installed bool
	// Armed is true when the scheduler will start passes on its own.
	Armed bool
	// Unasked is true when the scheduler couldn't be asked, so Armed false
	// says nothing.
	Unasked bool
	// Detail is the scheduler's own words, or why it couldn't be asked.
	Detail string
}

// Driver is one OS scheduler.
type Driver interface {
	// Name is the driver the install record names.
	Name() watch.ScheduleDriver
	// Render checks spec against what the scheduler can carry and returns
	// what Load, Prove and Arm would write and run. It writes nothing.
	Render(spec Spec) (Rendered, error)
	// Load puts the unit in place. systemd: the unit files and
	// daemon-reload, with the timer left disabled. cron: nothing. launchd:
	// the plist and `launchctl bootstrap`, which arms the agent and, through
	// RunAtLoad, starts the proof pass and the agent's own interval.
	Load(ctx context.Context, spec Spec) error
	// Prove starts the proof pass, whose outcome record install then waits
	// for (launchd: nothing, since Load started it). The login item keeps no
	// such record: except on launchd, Prove runs it to its end and returns
	// its failure.
	Prove(ctx context.Context, spec Spec) error
	// Arm makes the scheduler start passes on its own (systemd: enable --now
	// on the timer; cron: the crontab block; launchd: nothing, since Load
	// armed it).
	Arm(ctx context.Context, spec Spec) error
	// State asks the scheduler whether the schedule is installed and armed.
	State(ctx context.Context, spec Spec) (State, error)
	// LogHint says where to read the passes' output, for status and
	// install's last line. It uses only ID, Key and Home.
	LogHint(spec Spec) string
	// Disarm stops the scheduler starting new passes without stopping a
	// running one. Remove and re-install call it before they take the pass
	// lock. It is idempotent.
	Disarm(ctx context.Context, spec Spec) error
	// Unload removes everything Load and Arm put in place, called with the
	// pass lock held. It is idempotent.
	Unload(ctx context.Context, spec Spec) error
}

// Probe picks the driver for this host: launchd on macOS, without running
// anything; on Linux systemd when `systemctl --user show-environment`
// succeeds, cron otherwise.
func Probe(ctx context.Context, goos string, r Runner) (Driver, error) {
	switch goos {
	case "darwin":
		return Launchd{Runner: r, UID: os.Getuid()}, nil
	case "linux":
		res, err := r.Run(ctx, Command{Name: "systemctl", Args: []string{"--user", "show-environment"}})
		if err == nil && res.ExitCode == 0 {
			return Systemd{Runner: r}, nil
		}
		return Cron{Runner: r}, nil
	default:
		return nil, fmt.Errorf("niwa can't schedule passes on %s", goos)
	}
}

// ForRecord is the driver a record or a found unit names.
func ForRecord(d watch.ScheduleDriver, r Runner) (Driver, error) {
	switch d {
	case watch.DriverSystemd:
		return Systemd{Runner: r}, nil
	case watch.DriverCron:
		return Cron{Runner: r}, nil
	case watch.DriverLaunchd:
		return Launchd{Runner: r, UID: os.Getuid()}, nil
	default:
		return nil, fmt.Errorf("the %s driver isn't available in this niwa", d)
	}
}

// MaxIDLen is the longest schedule id: a 40-character name, a hyphen and 8
// hex digits.
const MaxIDLen = 49

// maxIDName is the longest name part of an id.
const maxIDName = 40

var (
	idPattern  = regexp.MustCompile(`^[a-z0-9-]{1,49}$`)
	keyPattern = regexp.MustCompile(`^w-[0-9a-f]{32}$`)
)

// ValidID reports whether id has the charset and length install generates.
// Remove refuses any other id before it computes a path from it.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// ValidKey reports whether key is a workspace key, w-<32 hex>.
func ValidKey(key string) bool { return keyPattern.MatchString(key) }

// ID is the schedule id for a workspace: the registry name (or, for a root
// that isn't registered, the root's base name) lowercased, every character
// outside [a-z0-9-] replaced with '-', cut to 40 characters, then '-' and the
// first 8 hex digits of the workspace key.
func ID(registryName, key string) string {
	name := registryName
	if name == "" {
		name = "workspace"
	}
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(name))
	if len(name) > maxIDName {
		name = name[:maxIDName]
	}
	return name + "-" + strings.TrimPrefix(key, "w-")[:8]
}

// IDName is the name an id is built from for root: its registry name when it
// has one, else the root's base name.
func IDName(registryName, root string) string {
	if registryName != "" {
		return registryName
	}
	return filepath.Base(root)
}

// KeyFor is the workspace key of root.
func KeyFor(root string) string { return hostdir.WorkspaceKey(root) }

// KeyDir is the workspace key directory, ~/.niwa/<key>.
func KeyDir(home, key string) string { return filepath.Join(home, ".niwa", key) }

// The files in the key directory a schedule owns. Remove deletes the first
// four and keeps crontab.bak.
const (
	LogName       = "watch.log"
	OldLogName    = "watch.log.1"
	CrontabBackup = "crontab.bak"
)

// RecordFiles are the key-directory files remove and a failed install's
// rollback delete: the install record, the log and its rotation, and the
// outcome record.
func RecordFiles(home, key string) []string {
	dir := KeyDir(home, key)
	return []string{
		filepath.Join(dir, watch.ScheduleRecordName),
		filepath.Join(dir, LogName),
		filepath.Join(dir, OldLogName),
		filepath.Join(dir, watch.PassStatusName),
	}
}

// LogPath is the log the cron and launchd units append to.
func LogPath(home, key string) string { return filepath.Join(KeyDir(home, key), LogName) }

// CrontabBackupPath is where install and remove save the crontab they read
// before rewriting it.
func CrontabBackupPath(home, key string) string {
	return filepath.Join(KeyDir(home, key), CrontabBackup)
}

// unitComment is the comment every unit carries, naming the root and key so
// an orphan can be identified without its record. Callers check root for
// control characters first.
func unitComment(spec Spec) string {
	return fmt.Sprintf("# niwa watch schedule %s: root %s key %s", spec.ID, spec.Root, spec.Key)
}

// checkSpec refuses a spec a unit can't carry safely: an id or key of the
// wrong shape, and any value or path holding a control character. It runs
// before anything, unit comments included, is rendered.
func checkSpec(spec Spec) error {
	switch spec.Job {
	case JobWatch:
		if err := checkWatchSpec(spec); err != nil {
			return err
		}
	case JobObserveAtLogin:
	default:
		return fmt.Errorf("unknown job %q", spec.Job)
	}
	if !filepath.IsAbs(spec.NiwaPath) {
		return fmt.Errorf("niwa path %q is not an absolute path", spec.NiwaPath)
	}
	if err := watch.CheckPathChars("the niwa path", spec.NiwaPath); err != nil {
		return err
	}
	if err := watch.CheckPathChars("the home directory", spec.Home); err != nil {
		return err
	}
	for _, e := range spec.Env {
		if err := watch.CheckNoControl(e.Name, e.Value); err != nil {
			return err
		}
	}
	return nil
}

// checkWatchSpec is checkSpec for the fields only a watch pass has.
func checkWatchSpec(spec Spec) error {
	if !ValidID(spec.ID) {
		return fmt.Errorf("schedule id %q is not 1 to %d characters of a-z, 0-9 and -", spec.ID, MaxIDLen)
	}
	if !ValidKey(spec.Key) {
		return fmt.Errorf("workspace key %q is not w- and 32 hex digits", spec.Key)
	}
	if !filepath.IsAbs(spec.Root) {
		return fmt.Errorf("workspace root %q is not an absolute path", spec.Root)
	}
	return watch.CheckPathChars("the workspace root", spec.Root)
}
