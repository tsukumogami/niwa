// Package admission decides whether a new launch may start on this machine.
// Each input reads one resource and returns a verdict; callers decide what a
// short verdict means for them (refuse, defer or warn). The only input today
// is free disk on the volume that holds the workspace root.
package admission

import (
	"fmt"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/diskspace"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// DefaultDiskFloorGiB is the free-disk floor used when no level sets one.
const DefaultDiskFloorGiB = 15

const gib = 1 << 30

// Level names where a floor came from.
type Level string

const (
	// LevelBuiltin is the floor compiled into niwa.
	LevelBuiltin Level = "built-in default"
	// LevelMachine is the floor set in [global.admission] of the machine config.
	LevelMachine Level = "machine"
	// LevelWorkspace is the floor set in [session.admission] of the workspace
	// config. It applies only when the machine sets none.
	LevelWorkspace Level = "workspace"
)

// Settings are the resolved inputs to a check.
type Settings struct {
	// MachineDiskFloorGiB is [global.admission] disk_floor_gib; 0 means unset.
	MachineDiskFloorGiB int
	// WorkspaceDiskFloorGiB is [session.admission] disk_floor_gib; 0 means
	// unset.
	WorkspaceDiskFloorGiB int
	// Disabled is [global.admission] enabled = false: the check reads nothing
	// and reports nothing. Only the machine sets it.
	Disabled bool
}

// DiskFloor returns the disk floor in GiB and the level it came from: the
// machine's when set, else the workspace's, else the built-in default. A value
// of 0 or less at a level means unset at that level.
func (s Settings) DiskFloor() (int, Level) {
	if s.MachineDiskFloorGiB > 0 {
		return s.MachineDiskFloorGiB, LevelMachine
	}
	if s.WorkspaceDiskFloorGiB > 0 {
		return s.WorkspaceDiskFloorGiB, LevelWorkspace
	}
	return DefaultDiskFloorGiB, LevelBuiltin
}

// Verdict is one input's answer.
type Verdict struct {
	// Input names the resource: "disk".
	Input string
	// At is the path the reading was taken on.
	At string
	// AvailableBytes is the reading. Meaningless when Err is set.
	AvailableBytes uint64
	// FloorGiB and FloorFrom are the floor and the level it came from.
	FloorGiB  int
	FloorFrom Level
	// Short is true when the reading is under the floor. A failed read is
	// never short.
	Short bool
	// Err is a failed read. The check fails open: the caller goes ahead.
	Err error
}

// AvailableGiB is the reading in GiB.
func (v Verdict) AvailableGiB() float64 {
	return float64(v.AvailableBytes) / gib
}

// Check reads every input at the path and returns one verdict per input. With
// the check turned off it reads nothing and returns none.
func Check(s Settings, at string) []Verdict {
	if s.Disabled {
		return nil
	}
	floor, from := s.DiskFloor()
	v := Verdict{Input: "disk", At: at, FloorGiB: floor, FloorFrom: from}
	free, err := diskspace.Free(at)
	if err != nil {
		v.Err = err
		return []Verdict{v}
	}
	v.AvailableBytes = free
	v.Short = free < uint64(floor)*gib
	return []Verdict{v}
}

// Read resolves the floor, its level and the off switch from the machine's
// settings and the workspace's configuration, and takes the reading on the
// volume that holds workspaceRoot. It prints nothing: a failed reading is a
// verdict with Err set, and the caller says so in its own words. A workspace
// configuration that can't be read counts as setting no floor.
func Read(gc *config.GlobalConfig, workspaceRoot string) []Verdict {
	settings := Settings{
		MachineDiskFloorGiB: gc.AdmissionDiskFloorGiB(),
		Disabled:            !gc.AdmissionEnabled(),
	}
	if !settings.Disabled {
		if cfg, err := sessionlist.LoadWorkspaceConfig(workspaceRoot); err == nil && cfg != nil {
			settings.WorkspaceDiskFloorGiB = cfg.Session.Admission.DiskFloorGiB
		}
	}
	return Check(settings, workspaceRoot)
}

// FirstShort returns the first short verdict, if any.
func FirstShort(vs []Verdict) (Verdict, bool) {
	for _, v := range vs {
		if v.Short {
			return v, true
		}
	}
	return Verdict{}, false
}

// RefusalText is the message a refused launch ends with. It opens with the
// refusal line and then names the resource, the reading and the floor with
// its level. It has no trailing newline.
func RefusalText(v Verdict) string {
	floorNote := floorLevelNote(v)
	return fmt.Sprintf("niwa: refused: free disk is under this machine's launch floor; nothing was created\n"+
		"  resource: disk, volume holding %s\n"+
		"  reading:  %.1f GiB available\n"+
		"  floor:    %d GiB (%s)",
		v.At, v.AvailableGiB(), v.FloorGiB, floorNote)
}

// floorLevelNote names the level a floor came from, with the setting that
// changes it when it is the built-in default.
func floorLevelNote(v Verdict) string {
	note := string(v.FloorFrom)
	if v.FloorFrom == LevelBuiltin {
		note += "; set [global.admission] disk_floor_gib to change it"
	}
	return note
}

// WarningVerdictLine is the last line of the warning a SessionStart hook adds
// under the floor, pointing at the read-only pass that says what a reap would
// remove.
const WarningVerdictLine = "run 'niwa reap --verdict-only' to see what a reap would remove."

// WarningText is the warning a SessionStart hook adds to the session's context
// when the instance was provisioned under the floor. It opens with the heading,
// then names the resource, the reading and the floor with its level, then the
// workspace's way-out hint when there is one, then the closing line. The caller
// scrubs and caps hint; an empty one adds no line. It has no trailing newline.
func WarningText(v Verdict, hint string) string {
	text := fmt.Sprintf("niwa: warning: free disk is under this machine's launch floor; the instance was provisioned anyway\n"+
		"  resource: %s, volume holding %s\n"+
		"  reading:  %.1f GiB available\n"+
		"  floor:    %d GiB (%s)\n",
		v.Input, v.At, v.AvailableGiB(), v.FloorGiB, floorLevelNote(v))
	if hint != "" {
		text += "  " + hint + "\n"
	}
	return text + "  " + WarningVerdictLine
}

// SkipFlag is the command-line flag that bypasses a refusal. It is the only way
// to bypass: no environment variable or config key turns it on.
const SkipFlag = "--skip-admission"

// LaunchAnywayLine is the line a refusal ends with, naming the way to launch
// anyway.
const LaunchAnywayLine = "launch anyway: add " + SkipFlag

// TurnOffLine is the last line of a refusal, naming the machine setting that
// turns the check off.
const TurnOffLine = "turn the check off on this machine: [global.admission] enabled = false"

// BypassLine is the one line printed when a launch under the floor goes ahead
// because the bypass flag was given.
func BypassLine(v Verdict) string {
	return fmt.Sprintf("niwa: admission bypassed (%s): %s %.1f GiB available, floor %d GiB",
		SkipFlag, v.Input, v.AvailableGiB(), v.FloorGiB)
}

// SkipLine is the one line printed when a reading failed and the check was
// skipped.
func SkipLine(v Verdict) string {
	return fmt.Sprintf("niwa: admission check skipped: could not read free %s on %s: %v", v.Input, v.At, v.Err)
}
