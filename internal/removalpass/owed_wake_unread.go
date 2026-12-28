package removalpass

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// OwedWakesUnread is everything a look for owed wakes in the workspace at root can
// stop at because niwa can't read it, less what told, the reasons somebody was given
// already, names. Such a reason names the first obstacle its session met, and the
// others only show once that one is repaired. A destroy of the whole workspace names
// them all at once instead. What the files that can't be read hold isn't known: a
// session one of them names may turn out to be owed a wake.
//
// A state file or a transcript counts unless everything that can be read puts its
// session outside the workspace. The other records may be of any session.
func OwedWakesUnread(root string, told []string) []PreflightItem {
	home := enginebase.HomeDir()
	if home == "" {
		return nil
	}
	root = filepath.Clean(root)
	noWay := func() string { return "" }
	r := wakeReading{home: home, root: root, dir: root, want: workspace.CanonicalPath(root), past: noWay}
	r.claude = newClaudeRecords(home, noWay)
	markers, bad := readMarkersFunc(hostdir.ObserverWatchedDir(home))
	r.markers = markers

	var found []PreflightItem
	// about is what a reason has to hold for it to name o.
	add := func(before string, o obstacle, about string) {
		text := removal.ScrubEvidence(before+o.text(before), VerdictEvidenceMax)
		about = removal.ScrubEvidence(about, VerdictEvidenceMax)
		if slices.ContainsFunc(told, func(s string) bool { return strings.Contains(s, about) }) ||
			slices.ContainsFunc(found, func(it PreflightItem) bool { return it.Reason == text }) {
			return
		}
		found = append(found, PreflightItem{Check: removal.CheckHold, Reason: text, Answer: clidoc.AnswerCouldNotCheck, Repair: o.repair})
	}

	_, launchesWhys := r.launches(true)
	for _, o := range launchesWhys {
		add("", o, o.path)
	}
	stored, err := workspace.ReadStoredSessions(root)
	if err != nil {
		add("", obstacle{step: "the session store can't be read (" + err.Error() + "); make it readable", repair: true}, "the session store")
	}
	mapped := map[string]bool{}
	for _, s := range stored {
		mapped[strings.TrimSuffix(s.File, ".json")] = true
		if o := mappingUnread(root, s, s.Mapping.PathUnread != ""); o != (obstacle{}) {
			// The preflight names the first damaged record without its folder.
			add("", o, s.File)
		}
	}
	for _, err := range bad {
		if !errors.Is(err, fs.ErrNotExist) {
			add("", obstacle{step: "one of the watcher's markers can't be read (" + err.Error() + "); repair it", repair: true}, err.Error())
		}
	}
	_, jobsWhy := r.claude.jobEntries()
	_, runningWhy := r.claude.sessions()
	_, transcriptsWhy := r.claude.transcripts("")
	for _, whys := range [][]obstacle{r.claude.jobs.whys, r.claude.running.whys, r.claude.folders.whys} {
		for _, o := range whys {
			if o.repair {
				add("", o, o.path)
			}
		}
	}
	states, err := stateIDsFunc(home)
	if err != nil {
		add("", obstacle{step: err.Error(), repair: true}, err.Error())
	}
	traceless := false
	for _, id := range states {
		st, err := readStateFunc(home, id)
		if err == nil && owesNothing(st) {
			continue
		}
		ids := r.linked(id)
		if !slices.ContainsFunc(ids, func(id string) bool { return mapped[id] }) && r.outside(ids) {
			continue
		}
		if err != nil {
			add("", obstacle{step: "a state file of the watcher's can't be read (" + err.Error() + "); repair it", repair: true}, err.Error())
		}
		paths := r.transcriptsOf(ids)
		traceless = traceless || len(paths) == 0
		for _, path := range paths {
			var o obstacle
			if _, broken, err := transcriptDirs(path); err != nil {
				o = transcriptUnread(path, err)
			} else if broken {
				o = brokenLine(path)
			} else {
				continue
			}
			add("session "+id+": ", o, path)
		}
	}
	// Without a transcript niwa looks whether a session is gone for good, which it
	// can't tell while one of Claude Code's folders isn't there or isn't the only one.
	if traceless {
		whys := []obstacle{jobsWhy, transcriptsWhy, runningWhy}
		if r.claude.elsewhere {
			whys = append(whys, r.claude.moved())
		}
		for _, o := range whys {
			if o != (obstacle{}) && !o.repair {
				add("", o, o.path)
			}
		}
	}
	return found
}

// outside reports whether something says where the session known under ids worked,
// and all of it is outside the workspace r.dir.
func (r wakeReading) outside(ids []string) bool {
	var dirs []string
	for _, m := range r.markers {
		if m.Instance != "" && slices.ContainsFunc(ids, func(id string) bool { return markerNames(m, id) }) {
			dirs = append(dirs, m.Instance)
		}
	}
	jobs, _ := r.claude.jobEntries()
	for _, j := range jobs {
		if slices.ContainsFunc(ids, j.names) {
			dirs = append(dirs, j.dirs...)
		}
	}
	for _, path := range r.transcriptsOf(ids) {
		in, _, _ := transcriptDirs(path)
		dirs = append(dirs, in...)
	}
	return len(dirs) > 0 && !slices.ContainsFunc(dirs, r.inside)
}
