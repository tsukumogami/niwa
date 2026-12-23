package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// workspaceKeptSet is the kept set of the workspace at root, with the size
// limit cfg sets (the default when cfg is nil).
func workspaceKeptSet(workspaceRoot string, cfg *config.WorkspaceConfig, holder string) removal.KeptSet {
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
	}
}

// keptDiskFloor is the free-disk floor a move into the kept set must leave
// its volume above: launch admission's own, resolved the same way (the
// machine's [global.admission] disk_floor_gib, else the workspace's
// [session.admission] one, else the built-in default), and the level it came
// from. Turning admission off on the machine turns off the launch check
// only: the kept set's floor applies whatever that setting says, since a
// reap filling the disk harms the machine whether or not launches are
// checked. A machine config that can't be read leaves the workspace's or the
// built-in floor in place.
func keptDiskFloor(cfg *config.WorkspaceConfig) (int64, string) {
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

// keptRestoreWindow is the restore window the kept set's due dates use:
// cleanupPeriodDays from Claude Code's user settings, read in
// removal.RestoreWindow.
func keptRestoreWindow() time.Duration {
	return removal.RestoreWindow(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), 0)
}

// moveKept moves the files the unit's keep record names, and the ones its
// discard record released, into the workspace's kept set and returns the
// entry it made, "" when there is none to move. When a discard record counts
// and its files are gone from the unit, an earlier pass moved them and its
// removal didn't finish: the entry holding them is returned. A refusal is a
// *removal.KeptRefusal, every source in place.
func (a *passActor) moveKept(t passUnit, unit removal.Unit, v removal.Verdict, created time.Time) (string, error) {
	m := removal.KeptMove{
		Base:      removal.Base{Instance: t.InstancePath, JobDir: unit.JobDir},
		Instance:  filepath.Base(t.InstancePath),
		Created:   created,
		Discarded: v.Discard.Files,
		Now:       time.Now(),
		Window:    keptRestoreWindow(),
	}
	if v.Discard.Record != nil {
		m.Patch = v.Discard.Record.Patch
	}
	if k := v.Keep; k.Err == nil && k.Record != nil && len(k.Record.Files) > 0 {
		m.Keep, m.Files, m.Review = k.Record, k.Record.Files, k.Review
	}
	ks := workspaceKeptSet(a.root, a.cfg, a.lockHolder)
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
	ks.FloorBytes, ks.FloorFrom = keptDiskFloor(a.cfg)
	return ks.Move(a.ctx, m)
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
		held, err := workspaceKeptSet(workspaceRoot, cfg, "reap").Holds(filepath.Base(u.InstancePath), created, files)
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
	res, err := workspaceKeptSet(workspaceRoot, cfg, "reap").Expire(ctx, now)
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

// keptSummary reads the kept set of the workspace at root for the listing
// and the dispatch line. A store that can't be read counts as empty.
func keptSummary(workspaceRoot string, now time.Time) removal.KeptSummary {
	cfg, _ := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	s, _ := workspaceKeptSet(workspaceRoot, cfg, "list").Summary(now)
	return s
}

// keptListFile is one file of a kept-set entry in niwa list --kept --json:
// its path in the unit and its size, never its contents.
type keptListFile struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// keptListPart is one part of an entry in niwa list --kept --json.
type keptListPart struct {
	Due           string `json:"due"`
	State         string `json:"state"`
	FirstShownDue string `json:"first_shown_due,omitempty"`
	// Review is the keep record's review day when the review ceiling
	// capped Due; left out otherwise.
	Review string `json:"review,omitempty"`
	// Held is why a removal would keep this due part: a file that is
	// missing or doesn't match entry.json. Left out otherwise.
	Held  string         `json:"held,omitempty"`
	Files []keptListFile `json:"files"`
}

// keptListEntry is one kept-set entry in niwa list --kept --json.
type keptListEntry struct {
	Instance  string        `json:"instance"`
	Entry     string        `json:"entry"`
	Path      string        `json:"path"`
	Moved     string        `json:"moved,omitempty"`
	State     string        `json:"state"`
	Files     *keptListPart `json:"files,omitempty"`
	Discarded *keptListPart `json:"discarded,omitempty"`
	Error     string        `json:"error,omitempty"`
}

// The due states the kept-set listing shows. A part is due once its due
// date has come, removable once a pass showed it due at least a day ago (the
// next acting pass removes it), and held when it is due but its files don't
// match entry.json, so no removal takes it. An entry takes the most pressing
// of its parts' states.
const (
	keptStateNotDue     = "not-due"
	keptStateDue        = "due"
	keptStateRemovable  = "removable"
	keptStateHeld       = "held"
	keptStateUnreadable = "unreadable"
)

// keptStateRank orders the states for an entry's own state.
var keptStateRank = map[string]int{keptStateNotDue: 0, keptStateDue: 1, keptStateRemovable: 2, keptStateHeld: 3}

// keptScrub is the listing's scrub of a string from the kept set.
func keptScrub(s string) string { return removal.ScrubEvidence(s, 400) }

func keptPartView(ks removal.KeptSet, e removal.KeptEntry, part string, p removal.KeptPart, now time.Time) *keptListPart {
	if !p.Present {
		return nil
	}
	v := &keptListPart{Due: p.Due.UTC().Format(time.RFC3339), State: keptStateNotDue, Files: []keptListFile{}}
	if p.IsDue {
		v.State = keptStateDue
		// Only a due part is checked: the removal checks it the same way
		// before it removes anything.
		if err := ks.CheckPart(e, part); err != nil {
			v.State, v.Held = keptStateHeld, keptScrub(err.Error())
		} else if p.Removable(now) {
			v.State = keptStateRemovable
		}
	}
	if !p.FirstShownDue.IsZero() {
		v.FirstShownDue = p.FirstShownDue.UTC().Format(time.RFC3339)
	}
	if !p.ReviewCapped.IsZero() {
		v.Review = p.ReviewCapped.UTC().Format(time.DateOnly)
	}
	for _, f := range p.Files {
		v.Files = append(v.Files, keptListFile{Path: keptScrub(f.Path), Bytes: f.Bytes})
	}
	return v
}

func keptEntryView(ks removal.KeptSet, e removal.KeptEntry, now time.Time) keptListEntry {
	v := keptListEntry{Instance: keptScrub(e.Instance), Entry: keptScrub(e.Name), Path: keptScrub(e.Dir), State: keptStateNotDue}
	if e.Err != "" {
		v.State, v.Error = keptStateUnreadable, keptScrub(e.Err)
		return v
	}
	v.Moved = e.Moved.UTC().Format(time.RFC3339)
	v.Files = keptPartView(ks, e, "files", e.Files, now)
	v.Discarded = keptPartView(ks, e, "discarded", e.Discarded, now)
	for _, p := range []*keptListPart{v.Files, v.Discarded} {
		if p != nil && keptStateRank[p.State] > keptStateRank[v.State] {
			v.State = p.State
		}
	}
	return v
}

// runListKept is niwa list --kept: every kept-set entry of the workspace by
// instance, moved time and due state, with each file's path and size.
func runListKept(w io.Writer, workspaceRoot string, asJSON bool, now time.Time) error {
	cfg, _ := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	ks := workspaceKeptSet(workspaceRoot, cfg, "list")
	entries, err := ks.List(now)
	if err != nil {
		return fmt.Errorf("reading the kept set: %s", keptScrub(err.Error()))
	}
	views := make([]keptListEntry, 0, len(entries))
	for _, e := range entries {
		views = append(views, keptEntryView(ks, e, now))
	}
	if asJSON {
		enc := json.NewEncoder(w)
		if err := enc.Encode(views); err != nil {
			return fmt.Errorf("encoding the kept set as JSON: %w", err)
		}
		return nil
	}
	size, _ := ks.Size()
	fmt.Fprintf(w, "kept set: %s (%s of its %s limit)\n", keptScrub(ks.Dir), formatSize(size), formatSize(ks.MaxBytes))
	if len(views) == 0 {
		fmt.Fprintln(w, "No kept-set entries.")
	}
	for _, v := range views {
		if v.Error != "" {
			fmt.Fprintf(w, "%s/%s: unreadable, so nothing in it is removed: %s\n", v.Instance, v.Entry, v.Error)
			continue
		}
		fmt.Fprintf(w, "%s/%s moved %s, %s\n", v.Instance, v.Entry, v.Moved, v.State)
		for _, part := range []struct {
			name string
			p    *keptListPart
		}{{"files", v.Files}, {"discarded", v.Discarded}} {
			if part.p == nil {
				continue
			}
			line := fmt.Sprintf("  %s/ due %s, %s", part.name, part.p.Due, part.p.State)
			if part.p.Review != "" {
				line += ", review date capped at " + part.p.Due + " (the keep record gave " + part.p.Review + ")"
			}
			if part.p.FirstShownDue != "" {
				line += ", first shown due " + part.p.FirstShownDue
			}
			switch part.p.State {
			case keptStateRemovable:
				line += "; the next pass removes it"
			case keptStateHeld:
				line += "; no removal takes it: " + part.p.Held
			}
			fmt.Fprintln(w, line)
			for _, f := range part.p.Files {
				fmt.Fprintf(w, "    %s %s\n", f.Path, formatSize(f.Bytes))
			}
		}
	}
	if warn := (removal.KeptSummary{Size: size, Max: ks.MaxBytes}).LimitWarning(); warn != "" {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
	return nil
}

// keptListFooter is the line niwa list ends with, and the size warning on a
// line of its own when the kept set is at or past its limit.
func keptListFooter(w io.Writer, workspaceRoot string, now time.Time) {
	s := keptSummary(workspaceRoot, now)
	fmt.Fprintf(w, "kept set: %d %s, %d due (niwa list --kept)\n", s.Entries, plural(s.Entries, "entry", "entries"), s.Due)
	if warn := s.LimitWarning(); warn != "" {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
}
