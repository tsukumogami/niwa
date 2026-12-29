package removalpass

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// WakeWay is the two ways on from a wake that keeps a directory. Both are empty
// when niwa can't read the directory's instance state or won't follow a link to
// it: then no session can be resumed in it and no command removes it, and a person
// moves it out of the workspace root.
type WakeWay struct {
	// Resume is how the session's work goes on.
	Resume string
	// Remove is the command that removes the instance anyway.
	Remove string
}

// WaysOnFromWake is the ways on for the instance at dir under root, by its state.
// niwa destroy <name> takes the first instance whose state holds that name. So
// Remove gives the name only when it is the folder's own and no other instance
// holds it, and else has the command run inside the folder. Somebody who renamed
// the folder has to undo that first, since resuming looks for the old one. several
// is whether the text before it names more than one session. A program can have
// registered a session it never started, and niwa resume doesn't take that one.
func WaysOnFromWake(root, dir string, several bool) WakeWay {
	st, err := workspace.LoadState(dir)
	if err != nil || workspace.ValidateInstanceDir(dir) != nil {
		return WakeWay{}
	}
	resume, so := "resume the session, or have the program that registered it launch it if it never ran", ", so that its work goes on"
	if several {
		resume, so = "resume each session named above, or have the program that registered one launch it if it never ran", ", so that their work goes on"
	}
	base := filepath.Base(dir)
	folder := SanitizeRemovalGateText(base, 80)
	way := WakeWay{Resume: resume + so,
		Remove: "niwa destroy --force (with no name, inside the folder " + folder + ")"}
	if st.InstanceName != base {
		if _, err := os.Lstat(filepath.Join(root, st.InstanceName)); errors.Is(err, fs.ErrNotExist) {
			way.Resume = "rename the folder " + folder + " back to " + SanitizeRemovalGateText(st.InstanceName, 80) + " and then " + resume
		}
		return way
	}
	if cmd, ok := DestroyPasteCommand(base, "--force"); ok && onlyOneNamed(root, base) {
		way.Remove = cmd + " from the workspace root"
	}
	return way
}

// onlyOneNamed reports whether at most one instance under root holds name in its
// state.
func onlyOneNamed(root, name string) bool {
	instances, err := workspace.EnumerateInstances(root)
	if err != nil {
		return false
	}
	n := 0
	for _, dir := range instances {
		if st, err := workspace.LoadState(dir); err == nil && st.InstanceName == name {
			n++
		}
	}
	return n <= 1
}

// wayPast is the way past a keep that nothing can repair, as a reason names it.
// It leaves out the instance's name, which could be too long for a reason or
// another instance's too. It is empty while a program holds the instance, since
// nothing goes past that but what the hold's own reason names.
func wayPast(root, dir string) string {
	if HeldByProgram(root, dir, time.Now()).Reason != "" {
		return ""
	}
	if WaysOnFromWake(root, dir, false).Remove == "" {
		return "a person can move the directory out of the workspace root, its git clones as niwa's guide reference-clones.md says, which gives up the wake"
	}
	return "`niwa destroy --force` inside the instance's folder removes it anyway, unpushed work too"
}

// missingFolder is a folder directly under the workspace root that a record of the
// session known under ids names and that is gone, or "". It looks only for a directory whose
// instance state is missing or can't be read: a readable one holds its earlier path. A half-removed
// instance has none either, but there is nothing left in it to lose.
func (r wakeReading) missingFolder(ids []string) string {
	if !r.noState {
		return ""
	}
	var paths []string
	for _, id := range ids {
		paths = append(paths, r.others[id])
	}
	for _, m := range r.markers {
		if slices.ContainsFunc(ids, func(id string) bool { return markerNames(m, id) }) {
			paths = append(paths, m.Instance)
		}
	}
	for _, rec := range sessionlist.CheckedLaunchRecords(r.root) {
		if slices.Contains(ids, rec.SessionID) && rec.InstanceName != "" {
			paths = append(paths, filepath.Join(r.root, rec.InstanceName))
		}
	}
	jobs, _ := r.claude.jobEntries()
	for _, j := range jobs {
		if slices.ContainsFunc(ids, j.names) {
			paths = append(paths, j.dirs...)
		}
	}
	for _, path := range r.transcriptsOf(ids) {
		dirs, _, _ := transcriptDirs(path)
		paths = append(paths, dirs...)
	}
	root := workspace.CanonicalPath(r.root)
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			continue
		}
		rest, ok := strings.CutPrefix(removal.NormalizePath(p), root+string(filepath.Separator))
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, string(filepath.Separator))
		if name == workspace.StateDir {
			continue
		}
		dir := filepath.Join(root, name)
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			return dir
		}
	}
	return ""
}
