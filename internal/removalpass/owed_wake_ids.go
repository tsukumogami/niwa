package removalpass

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The watcher's state file names its session and no instance. This file finds
// the instance of one that neither a marker nor a mapping puts there: the
// session went on under another id, or its mapping names another instance.

// stateIDs is the sessions the watcher keeps a state file for, sorted.
func stateIDs(home string) ([]string, error) {
	entries, err := os.ReadDir(observe.UnstickDir(home))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("the watcher's state files can't be listed; make this folder readable: " + observe.UnstickDir(home))
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && workspace.ValidSessionID(id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// StatesUnlisted is why the watcher's state files can't be listed, or nil. Which
// wakes niwa owes is in them, so nothing can be told of any directory then.
func StatesUnlisted() error {
	home := enginebase.HomeDir()
	if home == "" {
		return nil
	}
	_, err := stateIDsFunc(home)
	return err
}

// owesNothing reports whether st holds no wake and no act without an outcome.
func owesNothing(st observe.UnstickState) bool {
	return st.PendingWake == nil && st.DroppedWake == nil && st.InFlight.IsZero()
}

// obstacle is what keeps niwa from telling something: step says what it is and
// what a person can do about it, path is the file or folder it is about, and
// then is the way out where nothing can be repaired. unread is whether niwa
// couldn't read all it needed, rather than found the session. repair is whether
// step names something a person can repair, after which niwa can tell. absent is
// whether path is a folder that isn't there. The zero one is no obstacle.
type obstacle struct {
	step, path, then       string
	unread, repair, absent bool
}

// reasonEnding is how much of a reason's length is kept for what the removal rule
// adds after it: when to look again, or that there is no date for it.
const reasonEnding = 40

// text is o for a reason that begins with before. The step comes first, and a
// path that wouldn't fit is left out whole: cut short, it could read as another
// one.
func (o obstacle) text(before string) string {
	then := ""
	if o.then != "" {
		then = "; " + o.then
	}
	if o.path == "" {
		return o.step + then
	}
	if s := o.step + ": " + o.path + then; utf8.RuneCountInString(before+s)+reasonEnding <= VerdictEvidenceMax {
		return s
	}
	return o.step + ": its path is too long to show and ends in " + filepath.Base(o.path) + then
}

// worded is w, the wake of session id, with what else keeps niwa from telling in
// its reason. What a person can repair comes first, since niwa can tell more once it
// is, and then no way past is named: it could remove an instance nothing is owed
// for any more, or give up a wake. The others follow as far as the reason's length
// allows, one that can't be repaired by the first clause of its step if need be.
// Beside a wake that counts only a repair is worth saying.
func worded(id string, w removal.OwedWake, whys []obstacle) removal.OwedWake {
	var repairs, rest []obstacle
	for _, o := range whys {
		switch {
		case o == (obstacle{}) || slices.Contains(repairs, o) || slices.Contains(rest, o):
		case o.repair:
			repairs = append(repairs, o)
		default:
			rest = append(rest, o)
		}
	}
	lead, text := "session "+id+": ", w.Reason
	if w.State != removal.OwedWakeCantTell {
		if len(repairs) == 0 {
			return w
		}
		rest, lead = nil, "held by "+lead
		if text == "" {
			text = wakeOwed
			if w.State == removal.OwedWakeDropped {
				text = wakeGivenUp
			}
		}
		text += wakeMayBeOver
	}
	// The reason names something already when it can be repaired itself.
	named, left := w.Repair, false
	w.Repair = w.Repair || len(repairs) > 0
	fits := func(text string) bool {
		return utf8.RuneCountInString(lead+text)+reasonEnding <= VerdictEvidenceMax
	}
	for _, o := range append(repairs, rest...) {
		if w.Repair {
			o.then = ""
		}
		before := text
		if !strings.HasSuffix(text, ": ") {
			before += "; "
		}
		brief, _, _ := strings.Cut(o.step, ", ")
		switch full := before + o.text(lead+before); {
		case !named || fits(full):
			text, named = full, true
		case !o.repair && fits(before+brief):
			text = before + brief
		default:
			left = true
		}
	}
	if left && w.Repair && fits(text+wakeMoreLater) {
		text += wakeMoreLater
	}
	w.Reason = text
	return w
}

// place looks for the instance session id worked in. here is whether it's this
// one. With here false, whys says what keeps niwa from telling, and is empty for
// a session that worked somewhere else or is gone for good.
//
// Any one record that puts the session here is enough, whatever the others say,
// so a session that worked in two instances counts in both. elsewhere is whether
// a marker or a mapping names another instance. It rules this one out only when
// the session's transcripts could be looked for and read, and, where none is
// found, Claude Code's records lie in one place and every job entry could be
// read. A job entry that can't be read leaves the doubt too when the transcripts
// alone name another place. A launch record (launches), a session mapping
// (damagedMappings) or a marker that can't be read may be the only record that puts
// the session here, so each leaves the doubt whatever the others say, but a marker
// not beside one that names the session. A jobs folder that isn't there leaves none
// beside a transcript. An instance a mapping names has an entry
// for a marker that can't be read already (read).
//
// Each time a session is woken it can go on under a new id, and a record keeps the
// one it was written with. So a record puts the session here by any of ids, which
// is what linked gives. Another instance is ruled in by id's own records alone:
// under an id before, the session may have worked somewhere else.
func (r wakeReading) place(id string, ids []string, elsewhere bool) (here bool, whys []obstacle) {
	launches, launchesWhy := r.launches()
	for _, rec := range launches {
		if !slices.Contains(ids, rec.SessionID) || rec.InstanceName == "" {
			continue
		}
		if r.is(filepath.Join(r.root, rec.InstanceName)) {
			return true, nil
		}
		elsewhere = elsewhere || rec.SessionID == id
	}
	if slices.ContainsFunc(ids, func(id string) bool { return r.mapped[id] != "" }) {
		return true, nil
	}
	marked := false
	for _, m := range r.markers {
		if !slices.ContainsFunc(ids, func(id string) bool { return markerNames(m, id) }) {
			continue
		}
		if r.is(m.Instance) {
			return true, nil
		}
		marked = marked || markerNames(m, id)
	}
	jobs, jobsWhy := r.claude.jobEntries()
	for _, j := range jobs {
		if !slices.ContainsFunc(ids, j.names) {
			continue
		}
		if slices.ContainsFunc(j.dirs, r.inside) {
			return true, nil
		}
		elsewhere = elsewhere || j.names(id) && len(j.dirs) > 0
	}
	own, transcriptsWhy := r.claude.transcripts(id)
	for _, path := range r.transcriptsOf(ids) {
		in, doubt := r.holds(path)
		if in {
			return true, nil
		}
		if doubt != (obstacle{}) {
			whys = append(whys, doubt)
		}
	}
	records := launchesWhy
	damaged, damagedWhy := r.damaged()
	for _, id := range ids {
		if records == (obstacle{}) {
			records = damaged[id]
		}
	}
	if records == (obstacle{}) {
		records = damagedWhy
	}
	if records == (obstacle{}) && r.badMarker != nil && len(r.mapped) == 0 && !marked {
		records = r.markerWhy()
	}
	var why obstacle
	switch {
	case len(whys) > 0:
		why = records
	case records != (obstacle{}) && r.claude.stillThere(ids...) != (obstacle{}):
		why = records
	case len(own) > 0 && !elsewhere && jobsWhy.repair && !jobsWhy.absent:
		why = jobsWhy
	case len(own) > 0:
	case !elsewhere:
		why = r.claude.stillThere(id)
	case r.claude.elsewhere:
		why = r.claude.moved()
	case transcriptsWhy != (obstacle{}):
		why = transcriptsWhy
	default:
		why = jobsWhy
	}
	if why != (obstacle{}) {
		whys = append(whys, why)
	}
	return false, whys
}

// markerNames reports whether m is of the session that runs or ran under id.
func markerNames(m observe.Marker, id string) bool {
	return id != "" && (id == m.SessionID || id == m.Recorded() || id == m.PreviousID)
}

// linked is id and every other id its session is known under. Only a marker and a
// job entry hold two of them, an earlier one and a later one, so a session woken
// more than once takes several to follow. An id in between that none of them
// names breaks the chain.
func (r wakeReading) linked(id string) []string {
	ids := []string{id}
	jobs, _ := r.claude.jobEntries()
	for i := 0; i < len(ids); i++ {
		var more []string
		for _, m := range r.markers {
			if markerNames(m, ids[i]) {
				more = append(more, m.SessionID, m.Recorded(), m.PreviousID)
			}
		}
		for _, j := range jobs {
			if j.names(ids[i]) {
				more = append(more, j.id, j.resumed)
			}
		}
		for _, id := range more {
			if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// transcriptsOf is the transcripts under any of ids.
func (r wakeReading) transcriptsOf(ids []string) (paths []string) {
	for _, id := range ids {
		under, _ := r.claude.transcripts(id)
		paths = append(paths, under...)
	}
	return paths
}

// launches is the readable launch records. why names the first that can't be read
// and may be of a session of this instance, or their folder. The lineage entry of
// the same dispatch says which instance the record is of, so one broken record
// raises the doubt in that instance only, where there is such an entry. A directory
// without instance state may be that instance when its folder is gone.
func (r wakeReading) launches() (recs []workspace.LaunchRecord, why obstacle) {
	entries, err := workspace.ListLaunchRecords(r.root)
	if err != nil {
		return nil, obstacle{step: "the launch records can't be read; make this folder one of your own with mode 0700", path: workspace.LaunchDir(r.root), unread: true, repair: true}
	}
	for _, e := range entries {
		switch {
		case e.Err == nil:
			recs = append(recs, e.Record)
			continue
		case errors.Is(e.Err, workspace.ErrLaunchRecordName), errors.Is(e.Err, fs.ErrNotExist), why != (obstacle{}):
			continue
		}
		of, _, err := workspace.ReadLineageEntry(r.root, strings.TrimSuffix(e.Name, ".json"))
		if name := of.Parsed.Entry.Instance; err == nil && name != "" && !r.is(filepath.Join(r.root, name)) {
			if _, err := os.Lstat(filepath.Join(r.root, name)); !r.noState || !errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		err = e.Err
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		do := "repair it"
		if errors.Is(e.Err, workspace.ErrLaunchRecordLater) {
			do = "a newer niwa wrote it, so use that niwa"
		}
		why = obstacle{step: "a launch record can't be read (" + err.Error() + "); " + do, path: filepath.Join(workspace.LaunchDir(r.root), e.Name), unread: true, repair: true}
	}
	return recs, why
}

// damagedMappings is why niwa can't tell which instance the mapping of a session
// names, for each session that has such a mapping, by its id, and why for every
// session when the store can't be read. The mapping's file is named for the session.
// One whose path can't be resolved counts only when it may name this instance.
func (r wakeReading) damagedMappings() (map[string]obstacle, obstacle) {
	damaged := map[string]obstacle{}
	stored, err := workspace.ReadStoredSessions(r.root)
	if err != nil {
		return nil, obstacle{step: "the session mappings can't be read (" + err.Error() + "); make them readable", unread: true, repair: true}
	}
	for _, s := range stored {
		var why string
		switch {
		case s.Unread != nil:
			why = s.Unread.Err.Error()
		case s.Mapping.InstancePath == "":
			why = "it names no instance"
		case s.Mapping.MayName(filepath.Base(r.dir)) && !r.is(s.Mapping.InstancePath):
			why = "its instance path can't be resolved: " + s.Mapping.PathUnread
		default:
			continue
		}
		path := filepath.Join(workspace.SessionsDir(r.root), s.File)
		damaged[strings.TrimSuffix(s.File, ".json")] = obstacle{step: "a session mapping can't be read (" + why + "); repair it", path: path, unread: true, repair: true}
	}
	return damaged, obstacle{}
}

// settled reports whether the wake st holds for session id, known under ids, whose
// instance can't be told, is over wherever it worked. Only its transcripts say so,
// and only when each of them could be read whole.
func (r wakeReading) settled(id string, ids []string, st observe.UnstickState) bool {
	paths := r.transcriptsOf(ids)
	if _, why := r.claude.transcripts(id); len(paths) == 0 || why != (obstacle{}) {
		return false
	}
	for _, path := range paths {
		if eachLine(path, func([]byte) {}) != nil {
			return false
		}
	}
	wake, _ := r.standing(st, observe.Marker{SessionID: id, Instance: r.dir}, ids...)
	return wake.State == removal.OwedWakeNone
}

func (r wakeReading) inside(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	dir = removal.NormalizePath(dir)
	return removal.PathWithin(dir, r.want) || r.was != "" && removal.PathWithin(dir, r.was)
}

// holds reports whether the transcript at path is of a session that worked in
// this instance. doubt says why niwa can't tell. The name of the transcript's
// folder can stand for two directories, so on its own it only raises the doubt,
// except for the instance root's own folder, where niwa starts its sessions. A
// session can move between instances anywhere in its transcript, so one that
// can't be read raises the doubt whatever its folder.
func (r wakeReading) holds(path string) (in bool, doubt obstacle) {
	folder := filepath.Base(filepath.Dir(path))
	own, fits := false, false
	for _, root := range []string{r.dir, r.want, r.recorded, r.was} {
		if root == "" {
			continue
		}
		name := claudeconfig.EncodeProjectDir(root)
		own = own || folder == name
		fits = fits || folder == name || strings.HasPrefix(folder, name+"-")
	}
	dirs, broken, err := transcriptDirs(path)
	if err != nil {
		return false, transcriptUnread(path, err)
	}
	if slices.ContainsFunc(dirs, r.inside) {
		return true, obstacle{}
	}
	named := slices.ContainsFunc(dirs, func(d string) bool { return claudeconfig.EncodeProjectDir(d) == folder })
	switch {
	case own && !named:
		return true, obstacle{}
	case broken:
		return false, obstacle{step: "a line of its transcript doesn't parse, and may name the folder it worked in", path: path, then: r.claude.past(), unread: true}
	case named || !fits:
		return false, obstacle{}
	}
	return false, obstacle{step: "its transcript doesn't name the folder it was in", path: path, then: r.claude.past()}
}

// transcriptUnread is the obstacle of a transcript that can't be read. The path has
// a place of its own in it, so the error goes without it.
func transcriptUnread(path string, err error) obstacle {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return obstacle{step: "its transcript can't be read (" + err.Error() + "); repair it or make it readable", path: path, unread: true, repair: true}
}

// transcriptDirs is the distinct working directories the lines of the transcript
// at path name. broken is whether a line of it doesn't decode, so that it may have
// named another.
func transcriptDirs(path string) (dirs []string, broken bool, err error) {
	err = eachLine(path, func(raw []byte) {
		var line struct {
			Cwd string `json:"cwd"`
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return
		}
		if json.Unmarshal(raw, &line) != nil {
			broken = true
		} else if line.Cwd != "" && !slices.Contains(dirs, line.Cwd) {
			dirs = append(dirs, line.Cwd)
		}
	})
	return dirs, broken, err
}

// holdsStop reports whether the transcript at path holds the line of a turn st
// says was stopped, or can't be read. A line that only points at that turn, as
// the next prompt does, isn't it. One that names it and doesn't decode may be.
func holdsStop(path string, st observe.UnstickState) bool {
	var turns []string
	if p := st.PendingWake; p != nil && p.TurnID != "" {
		turns = append(turns, p.TurnID)
	}
	if d := st.DroppedWake; d != nil && d.TurnID != "" {
		turns = append(turns, d.TurnID)
	}
	found := false
	err := eachLine(path, func(raw []byte) {
		if found || !slices.ContainsFunc(turns, func(id string) bool { return bytes.Contains(raw, []byte(id)) }) {
			return
		}
		var line struct {
			UUID string `json:"uuid"`
		}
		found = json.Unmarshal(raw, &line) != nil || slices.Contains(turns, line.UUID)
	})
	return found || err != nil
}

// eachLine hands line every line of the transcript at path. It reads the whole
// file: a session can move between instances anywhere in it.
func eachLine(path string, line func(raw []byte)) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("it is not a regular file")
	}
	for br := bufio.NewReader(f); ; {
		raw, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		line(raw)
		if err == io.EOF {
			return nil
		}
	}
}

// otherIDs is the ids m's session may have a transcript under besides the one it
// runs under.
func (r wakeReading) otherIDs(m observe.Marker) []string {
	ids := []string{m.Recorded(), m.PreviousID}
	for id := range r.mapped {
		ids = append(ids, id)
	}
	jobs, _ := r.claude.jobEntries()
	for _, j := range jobs {
		if j.names(m.SessionID) {
			ids = append(ids, j.id, j.resumed)
		}
	}
	slices.Sort(ids)
	return slices.DeleteFunc(slices.Compact(ids), func(id string) bool { return id == "" || id == m.SessionID })
}

// ownIDs is every id m's session is known under. A mapped session's don't take in
// the instance's other sessions, which go on without it.
func (r wakeReading) ownIDs(m observe.Marker) []string {
	own := []string{m.SessionID, m.Recorded(), m.PreviousID}
	mapped := r.mapped[m.SessionID] != "" || r.mapped[m.Recorded()] != ""
	return append(slices.DeleteFunc(r.otherIDs(m), func(id string) bool {
		return mapped && r.mapped[id] != "" && !slices.Contains(own, id)
	}), m.SessionID)
}

// claudeRecords is what Claude Code keeps of its sessions, whatever instance
// they are in. Each part is read once, when it is first asked for: most
// readings meet no owed wake and need none of it.
type claudeRecords struct {
	// dir is Claude Code's directory, elsewhere is whether its records may lie
	// in another place as well, and past is the way out where nothing can be
	// repaired, or empty. instanceGone is whether the instance asked about is
	// gone for good.
	dir          string
	elsewhere    bool
	past         func() string
	instanceGone bool

	jobs    *listed[jobEntry]
	folders *listed[string]
	running *listed[runningProcess]
}

// listed is one folder's reading. why is empty when all of it was read.
type listed[T any] struct {
	items []T
	why   obstacle
}

// jobEntry is a job entry's sessions and the folders it names.
type jobEntry struct {
	path, id, resumed string
	dirs              []string
}

func (j jobEntry) names(id string) bool { return id != "" && (j.id == id || j.resumed == id) }

type runningProcess struct {
	pid int
	id  string
}

func newClaudeRecords(home string, past func() string) *claudeRecords {
	c := &claudeRecords{dir: claudeconfig.Dir(home, os.Getenv), past: past}
	c.elsewhere = claudeconfig.IgnoredRelative(os.Getenv) || filepath.Clean(c.dir) != filepath.Join(home, ".claude")
	return c
}

// moved says that Claude Code's records may lie in another place as well. It
// gives no advice to unset the variable: read from the default folder, a session
// that ran under the other one looks gone.
func (c *claudeRecords) moved() obstacle {
	then := "check the other one too"
	if past := c.past(); past != "" {
		then += "; " + past
	}
	return obstacle{step: claudeconfig.EnvVar + " is set, and niwa looked in this folder only", path: c.dir, then: then, unread: true}
}

// jobEntries is the readable job entries. why names the folder when it can't be
// listed, or else the first entry that can't be read.
func (c *claudeRecords) jobEntries() ([]jobEntry, obstacle) {
	if c.jobs != nil {
		return c.jobs.items, c.jobs.why
	}
	c.jobs = &listed[jobEntry]{}
	dir := filepath.Join(c.dir, "jobs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.jobs.why = c.folderWhy(dir, err)
	}
	for _, e := range entries {
		if e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, e.Name(), "state.json")
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var doc struct {
			SessionID       string `json:"sessionId"`
			ResumeSessionID string `json:"resumeSessionId"`
			Cwd             string `json:"cwd"`
			WorktreePath    string `json:"worktreePath"`
		}
		if err == nil {
			err = json.Unmarshal(data, &doc)
		}
		if err == nil && doc.SessionID == "" && doc.ResumeSessionID == "" {
			err = errors.New("it names no session")
		}
		if err != nil {
			if c.jobs.why == (obstacle{}) {
				c.jobs.why = obstacle{step: "a job entry can't be read; repair it", path: path, unread: true, repair: true}
			}
			continue
		}
		j := jobEntry{path: path, id: doc.SessionID, resumed: doc.ResumeSessionID}
		for _, d := range []string{doc.Cwd, doc.WorktreePath} {
			if filepath.IsAbs(d) {
				j.dirs = append(j.dirs, d)
			}
		}
		c.jobs.items = append(c.jobs.items, j)
	}
	return c.jobs.items, c.jobs.why
}

// transcripts is the files named for session id in any project folder. why is
// set when the project folders can't be listed.
func (c *claudeRecords) transcripts(id string) (paths []string, why obstacle) {
	if c.folders == nil {
		c.folders = &listed[string]{}
		dir := filepath.Join(c.dir, "projects")
		entries, err := os.ReadDir(dir)
		if err != nil {
			c.folders.why = c.folderWhy(dir, err)
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				c.folders.items = append(c.folders.items, filepath.Join(dir, e.Name()))
			}
		}
	}
	for _, folder := range c.folders.items {
		path := filepath.Join(folder, id+".jsonl")
		// One that can't be looked up may be there.
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			paths = append(paths, path)
		}
	}
	return paths, c.folders.why
}

// sessions is the sessions live processes run, from the record Claude Code keeps
// for each process. why names the folder or the first record of a live process
// that can't be read.
func (c *claudeRecords) sessions() ([]runningProcess, obstacle) {
	if c.running != nil {
		return c.running.items, c.running.why
	}
	c.running = &listed[runningProcess]{}
	dir := filepath.Join(c.dir, "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.running.why = c.folderWhy(dir, err)
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		pid, err := strconv.Atoi(name)
		if !ok || err != nil || pid <= 0 {
			continue
		}
		if _, err := callerplace.ReadProc(pid); errors.Is(err, callerplace.ErrNoProcess) {
			continue
		}
		id, err := callerplace.ProcessSession(dir, pid)
		if err != nil {
			if c.running.why == (obstacle{}) {
				c.running.why = obstacle{step: fmt.Sprintf("the record of running process %d can't be read; repair it", pid), path: filepath.Join(dir, e.Name()), unread: true, repair: true}
			}
			continue
		}
		if id != "" {
			c.running.items = append(c.running.items, runningProcess{pid: pid, id: id})
		}
	}
	return c.running.items, c.running.why
}

// folderWhy is why the folder dir of Claude Code's couldn't be listed. An empty one in
// the place of one that isn't there looks like one Claude Code cleaned up, and the
// session then reads as gone for good, so the step warns of that. Where the instance
// is gone, only discard asks, and it says itself what to do about a missing folder of
// process records (goneReviewHold in internal/cli).
func (c *claudeRecords) folderWhy(dir string, err error) obstacle {
	if errors.Is(err, fs.ErrNotExist) {
		if c.instanceGone && filepath.Base(dir) == "sessions" {
			return obstacle{step: "Claude Code's folder of process records isn't there", path: dir, unread: true, absent: true}
		}
		return obstacle{step: "a folder of Claude Code's isn't there; put it back with what it held, as an empty one can lose the wake", path: dir, unread: true, repair: true, absent: true}
	}
	return obstacle{step: "a folder of Claude Code's records can't be read; make it readable", path: dir, unread: true, repair: true}
}

// stillThere is why the session that runs or ran under ids can't be called gone
// for good. It is empty only when no job entry, no transcript and no process of
// it is left and all three places were read. Nothing can wake such a session.
func (c *claudeRecords) stillThere(ids ...string) obstacle {
	if c.elsewhere {
		return c.moved()
	}
	jobs, jobsWhy := c.jobEntries()
	running, runningWhy := c.sessions()
	var transcriptsWhy obstacle
	for _, id := range ids {
		for _, j := range jobs {
			if j.names(id) {
				return obstacle{step: "its job entry doesn't name the folder it worked in", path: j.path, then: c.past()}
			}
		}
		paths, why := c.transcripts(id)
		if len(paths) > 0 {
			return obstacle{step: "its transcript is there", path: paths[0]}
		}
		transcriptsWhy = why
		for _, p := range running {
			if p.id == id {
				return obstacle{step: fmt.Sprintf("process %d still runs it; let it finish its work first", p.pid)}
			}
		}
	}
	for _, why := range []obstacle{jobsWhy, transcriptsWhy, runningWhy} {
		if why != (obstacle{}) {
			return why
		}
	}
	return obstacle{}
}
