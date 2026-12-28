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

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The watcher's state file names its session and no instance. This file finds
// the instance of one that neither a marker nor a mapping puts there: the
// session went on under another id, or its mapping names another instance.

// stateIDs is the sessions the watcher keeps a state file for, sorted.
func stateIDs(home string) ([]string, error) {
	entries, err := os.ReadDir(observe.UnstickDir(home))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the watcher's state files can't be listed: %w", err)
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && workspace.ValidSessionID(id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// mayOweWake reports whether id's state file holds a wake, an act with no
// outcome, or something niwa can't read.
func mayOweWake(home, id string) bool {
	st, err := observe.ReadUnstickState(home, id)
	return err != nil || st.PendingWake != nil || st.DroppedWake != nil || !st.InFlight.IsZero()
}

// place looks for the instance session id worked in. here is whether it's this
// one. With here false, why says what keeps niwa from telling, and is empty for
// a session that worked somewhere else or is gone for good.
//
// Any one record that puts the session here is enough, whatever the others say,
// so a session that worked in two instances counts in both. elsewhere is whether
// a marker or a mapping names another instance.
func (r wakeReading) place(id string, elsewhere bool) (here bool, why string) {
	for _, rec := range sessionlist.CheckedLaunchRecords(r.root) {
		if rec.SessionID != id || rec.InstanceName == "" {
			continue
		}
		if workspace.CanonicalPath(filepath.Join(r.root, rec.InstanceName)) == r.want {
			return true, ""
		}
		elsewhere = true
	}
	jobs, _ := r.claude.jobEntries()
	for _, j := range jobs {
		if !j.names(id) {
			continue
		}
		if r.mapped[j.id] != "" || r.mapped[j.resumed] != "" || slices.ContainsFunc(j.dirs, r.inside) {
			return true, ""
		}
		elsewhere = elsewhere || len(j.dirs) > 0
	}
	paths, _ := r.claude.transcripts(id)
	for _, path := range paths {
		in, doubt := r.holds(path)
		if in {
			return true, ""
		}
		if doubt != "" {
			why = doubt
		}
	}
	if why != "" || elsewhere || len(paths) > 0 {
		return false, why
	}
	return false, r.claude.stillThere(id)
}

func (r wakeReading) inside(dir string) bool {
	return filepath.IsAbs(dir) && removal.PathWithin(removal.NormalizePath(dir), r.want)
}

// holds reports whether the transcript at path is of a session that worked in
// this instance. doubt says why niwa can't tell. The name of the transcript's
// folder can stand for two directories, so on its own it only raises the doubt,
// except for the instance root's own folder, where niwa starts its sessions.
func (r wakeReading) holds(path string) (in bool, doubt string) {
	folder := filepath.Base(filepath.Dir(path))
	own, fits := false, false
	for _, root := range []string{r.dir, r.want} {
		name := claudeconfig.EncodeProjectDir(root)
		own = own || folder == name
		fits = fits || folder == name || strings.HasPrefix(folder, name+"-")
	}
	dirs, err := transcriptDirs(path)
	if err != nil {
		if fits {
			doubt = "its transcript " + path + " can't be read: " + err.Error()
		}
		return false, doubt
	}
	if slices.ContainsFunc(dirs, r.inside) {
		return true, ""
	}
	named := slices.ContainsFunc(dirs, func(d string) bool { return claudeconfig.EncodeProjectDir(d) == folder })
	switch {
	case named || !fits:
		return false, ""
	case own:
		return true, ""
	}
	return false, "its transcript " + path + " doesn't name the folder it was in"
}

// transcriptDirs is the distinct working directories the lines of the transcript
// at path name.
func transcriptDirs(path string) ([]string, error) {
	var dirs []string
	err := eachLine(path, func(raw []byte) {
		var line struct {
			Cwd string `json:"cwd"`
		}
		if bytes.Contains(raw, []byte(`"cwd"`)) && json.Unmarshal(raw, &line) == nil && line.Cwd != "" && !slices.Contains(dirs, line.Cwd) {
			dirs = append(dirs, line.Cwd)
		}
	})
	return dirs, err
}

// holdsStop reports whether the transcript at path names a turn st says was
// stopped, or can't be read.
func holdsStop(path string, st observe.UnstickState) bool {
	var turns [][]byte
	if p := st.PendingWake; p != nil && p.TurnID != "" {
		turns = append(turns, []byte(p.TurnID))
	}
	if d := st.DroppedWake; d != nil && d.TurnID != "" {
		turns = append(turns, []byte(d.TurnID))
	}
	found := false
	err := eachLine(path, func(raw []byte) {
		found = found || slices.ContainsFunc(turns, func(id []byte) bool { return bytes.Contains(raw, id) })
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

// claudeRecords is what Claude Code keeps of its sessions, whatever instance
// they are in. Each part is read once, when it is first asked for: most
// readings meet no owed wake and need none of it.
type claudeRecords struct {
	// dir is Claude Code's directory, and moved says why its records may lie
	// in another place as well.
	dir, moved string

	jobs    *listed[jobEntry]
	folders *listed[string]
	running *listed[runningSession]
}

// listed is one folder's reading. why is empty when all of it was read.
type listed[T any] struct {
	items []T
	why   string
}

// jobEntry is a job entry's sessions and the folders it names.
type jobEntry struct {
	path, id, resumed string
	dirs              []string
}

func (j jobEntry) names(id string) bool { return id != "" && (j.id == id || j.resumed == id) }

type runningSession struct {
	pid int
	id  string
}

func newClaudeRecords(home string) *claudeRecords {
	c := &claudeRecords{dir: claudeconfig.Dir(home, os.Getenv)}
	if own := filepath.Join(home, ".claude"); claudeconfig.IgnoredRelative(os.Getenv) || filepath.Clean(c.dir) != own {
		c.moved = claudeconfig.EnvVar + " is set, so Claude Code's records may lie in another place than " + own + "; run this without it"
	}
	return c
}

// jobEntries is the readable job entries. why names the folder when it can't be
// listed, or else the first entry that can't be read.
func (c *claudeRecords) jobEntries() ([]jobEntry, string) {
	if c.jobs != nil {
		return c.jobs.items, c.jobs.why
	}
	c.jobs = &listed[jobEntry]{}
	dir := filepath.Join(c.dir, "jobs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.jobs.why = folderWhy(dir, err)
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
			if c.jobs.why == "" {
				c.jobs.why = "the job entry " + path + " can't be read; repair it or have Claude Code remove it"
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
func (c *claudeRecords) transcripts(id string) (paths []string, why string) {
	if c.folders == nil {
		c.folders = &listed[string]{}
		dir := filepath.Join(c.dir, "projects")
		entries, err := os.ReadDir(dir)
		if err != nil {
			c.folders.why = folderWhy(dir, err)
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
func (c *claudeRecords) sessions() ([]runningSession, string) {
	if c.running != nil {
		return c.running.items, c.running.why
	}
	c.running = &listed[runningSession]{}
	dir := filepath.Join(c.dir, "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.running.why = folderWhy(dir, err)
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
			if c.running.why == "" {
				c.running.why = "the record " + filepath.Join(dir, e.Name()) + " of a running process can't be read; end that process or repair the record"
			}
			continue
		}
		if id != "" {
			c.running.items = append(c.running.items, runningSession{pid: pid, id: id})
		}
	}
	return c.running.items, c.running.why
}

func folderWhy(dir string, err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "the folder " + dir + " isn't there, so whether the session is gone can't be told"
	}
	return "the folder " + dir + " can't be read; make it readable"
}

// stillThere is why the session that runs or ran under ids can't be called gone
// for good. It is empty only when no job entry, no transcript and no process of
// it is left and all three places were read. Nothing can wake such a session.
func (c *claudeRecords) stillThere(ids ...string) string {
	if c.moved != "" {
		return c.moved
	}
	jobs, jobsWhy := c.jobEntries()
	running, runningWhy := c.sessions()
	transcriptsWhy := ""
	for _, id := range ids {
		for _, j := range jobs {
			if j.names(id) {
				return "its job entry " + j.path + " doesn't name the folder it worked in"
			}
		}
		paths, why := c.transcripts(id)
		if len(paths) > 0 {
			return "its transcript is " + paths[0]
		}
		transcriptsWhy = why
		for _, p := range running {
			if p.id == id {
				return fmt.Sprintf("process %d still runs it", p.pid)
			}
		}
	}
	for _, why := range []string{jobsWhy, transcriptsWhy, runningWhy} {
		if why != "" {
			return why
		}
	}
	return ""
}
