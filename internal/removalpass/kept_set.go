package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// WorkspaceKeptSet is the kept set of the workspace at root, with the size
// limit cfg sets (the default when cfg is nil). It keeps the files of an instance
// on the workspace's list of protected ones.
func WorkspaceKeptSet(workspaceRoot string, cfg *config.WorkspaceConfig, holder string) removal.KeptSet {
	var rc config.SessionRemovalConfig
	if cfg != nil {
		rc = cfg.Session.Removal
	}
	home := enginebase.HomeDir()
	return removal.KeptSet{
		Dir:      hostdir.KeptFilesDir(home, workspaceRoot),
		LockPath: hostdir.KeptFilesLockPath(home, workspaceRoot),
		MaxBytes: rc.KeptSetMaxBytes(),
		Holder:   holder,
		LogPath:  hostdir.KeptFilesLogPath(home, workspaceRoot),
		Keeps: func(instance string, created time.Time) error {
			list := workspace.ReadProtected(workspaceRoot)
			// A later instance may have the name of one that is gone.
			list.Entries = slices.DeleteFunc(list.Entries, func(e protect.Entry) bool {
				return !created.IsZero() && !e.Created.IsZero() && !e.Created.Equal(created)
			})
			return list.Check(
				protect.Facts{Folder: instance, Name: instance, Created: created, Readable: true},
				func() ([]protect.Facts, error) { return workspace.AllProtectFacts(workspaceRoot) })
		},
	}
}

// KeptDiskFloor is the free-disk floor a move into the kept set must leave
// its volume above: launch admission's own, resolved the same way (the
// machine's [global.admission] disk_floor_gib, else the workspace's
// [session.admission] one, else the built-in default), and the level it came
// from. Turning admission off on the machine turns off the launch check
// only: the kept set's floor applies whatever that setting says, since a
// reap filling the disk harms the machine whether or not launches are
// checked. A machine config that can't be read leaves the workspace's or the
// built-in floor in place.
func KeptDiskFloor(cfg *config.WorkspaceConfig) (int64, string) {
	var s admission.Settings
	if gc, err := config.LoadGlobalConfig(); err == nil && gc != nil {
		s.MachineDiskFloorGiB = gc.AdmissionDiskFloorGiB()
	}
	if cfg != nil {
		s.WorkspaceDiskFloorGiB = cfg.Session.Admission.DiskFloorGiB
	}
	floor, from := s.DiskFloor()
	return int64(floor) << 30, string(from)
}

// KeptRestoreWindow is the restore window the kept set's due dates use:
// cleanupPeriodDays from Claude Code's user settings, read in
// removal.RestoreWindow.
func KeptRestoreWindow() time.Duration {
	return removal.RestoreWindow(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), 0)
}

// moveKept moves the files the unit's keep record names, and the ones its
// discard record released, into the workspace's kept set and returns the
// entry it made, "" when there is none to move. When a discard record counts
// and its files are gone from the unit, an earlier pass moved them and its
// removal didn't finish: the entry holding them is returned. A refusal is a
// *removal.KeptRefusal, every source in place.
func (a *PassActor) moveKept(t PassUnit, unit removal.Unit, v removal.Verdict, created time.Time) (string, error) {
	m := removal.KeptMove{
		Base:      removal.Base{Instance: t.InstancePath, JobDir: unit.JobDir},
		Instance:  filepath.Base(t.InstancePath),
		Created:   created,
		Discarded: v.Discard.Files,
		Now:       time.Now(),
		Window:    KeptRestoreWindow(),
	}
	if v.Discard.Record != nil {
		m.Patch = v.Discard.Record.Patch
	}
	if k := v.Keep; k.Err == nil && k.Record != nil && len(k.Record.Files) > 0 {
		m.Keep, m.Files, m.Review = k.Record, k.Record.Files, k.Review
	}
	ks := WorkspaceKeptSet(a.Root, a.Cfg, a.LockHolder)
	if len(m.Files) == 0 && len(m.Discarded) == 0 {
		if v.Discard.Record == nil {
			return "", nil
		}
		// Only the entry's name is wanted here: there is nothing to move, so
		// a kept set that can't be read stops nothing.
		entry, _ := ks.HeldDiscard(m.Instance, created, func(f removal.KeptEntryFile) bool {
			return v.Discard.Record.Covers(f.Path, unit.SessionID)
		})
		return entry, nil
	}
	ks.FloorBytes, ks.FloorFrom = KeptDiskFloor(a.Cfg)
	return ks.Move(a.Ctx, m)
}

// movedPaths are the paths moveKept takes from the unit.
func movedPaths(v removal.Verdict) []string {
	paths := append([]string(nil), v.Discard.Files...)
	if v.Keep.Err == nil && v.Keep.Record != nil {
		for _, f := range v.Keep.Record.Files {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// keptHoldsFor is the rule's read of what the workspace's kept set already
// holds for a unit's instance, so a unit whose move finished and whose
// removal didn't is finished by a later pass. The instance is matched by its
// name and the creation time its state records; a kept set or a state that
// can't be read holds nothing, and the missing file keeps the unit.
func keptHoldsFor(workspaceRoot string, cfg *config.WorkspaceConfig) func(removal.Unit, []removal.KeepFile) map[string]bool {
	return func(u removal.Unit, files []removal.KeepFile) map[string]bool {
		created, err := removal.InstanceCreated(u.InstancePath)
		if err != nil {
			return nil
		}
		held, err := WorkspaceKeptSet(workspaceRoot, cfg, "reap").Holds(filepath.Base(u.InstancePath), created, files)
		if err != nil {
			return nil
		}
		out := make(map[string]bool, len(held))
		for p := range held {
			out[p] = true
		}
		return out
	}
}

// keptRefusalAnswer is the answer a refused move keeps the unit with: held
// for what was at a path or the size limit, could-not-check for a step
// that couldn't run.
func keptRefusalAnswer(err error) string {
	var r *removal.KeptRefusal
	if errors.As(err, &r) && !r.CouldNotCheck {
		return clidoc.AnswerHeld
	}
	return clidoc.AnswerCouldNotCheck
}

// expireKeptSet runs the kept set's day's-notice rule for an acting pass,
// under the kept-set lock: a part past its due date, first shown due at
// least a day before, goes once its files match entry.json. What it held,
// couldn't read or couldn't remove is named on w.
func expireKeptSet(ctx context.Context, workspaceRoot string, cfg *config.WorkspaceConfig, now time.Time, w io.Writer) {
	res, err := WorkspaceKeptSet(workspaceRoot, cfg, "reap").Expire(ctx, now)
	if err != nil {
		fmt.Fprintf(w, "niwa: the kept set was not checked for due entries: %s\n", removal.ScrubEvidence(err.Error(), 300))
	}
	for _, h := range res.Held {
		fmt.Fprintf(w, "niwa: kept-set part left in place: %s\n", removal.ScrubEvidence(h, 300))
	}
	for _, p := range res.Problems {
		fmt.Fprintf(w, "niwa: kept-set entry left in place: %s\n", removal.ScrubEvidence(p, 300))
	}
}
