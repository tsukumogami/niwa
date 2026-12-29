package sessionhold

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// jobEntry is what one job entry says of its session's ids.
type jobEntry struct {
	// name is the entry's folder, normally a leading part of the session's id.
	name string
	// session is the id the session started under, or "" when the entry gives
	// none, and second the one it runs under now, or "".
	session, second string
	unreadable      bool
}

// readJobs reads the job entries among dirs. A folder with no state in it, or
// one that has gone since it was listed, isn't an entry. One that is a symlink
// is an entry that can't be read, as in jobstate.ReadChecked. An entry isn't
// read again in case it was being written, as a process record is: Claude Code
// puts a new file in its place.
func readJobs(jobsDir string, dirs []os.DirEntry) []jobEntry {
	var jobs []jobEntry
	for _, d := range dirs {
		if !d.IsDir() && d.Type()&os.ModeSymlink == 0 {
			continue
		}
		j := jobEntry{name: d.Name(), unreadable: true}
		if d.IsDir() {
			f, err := readFile(filepath.Join(jobsDir, d.Name(), "state.json"), jobstate.MaxBytes)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err == nil {
				j.session, j.second, j.unreadable = decodeJob(f.data)
			}
		}
		jobs = append(jobs, j)
	}
	return jobs
}

// JobEntryOf looks in jobsDir for an entry that says it is the session id's, and
// for one that can't be read and so may be. own and unreadable are the folder
// names of the first of each, safe to show, or empty. An error means jobsDir
// couldn't be listed.
func JobEntryOf(jobsDir, id string) (own, unreadable string, err error) {
	dirs, err := listDir(jobsDir)
	if err != nil {
		return "", "", err
	}
	for _, j := range readJobs(jobsDir, dirs) {
		switch {
		case own == "" && (j.session == id || j.second == id):
			own = shownName(j.name)
		case unreadable == "" && j.unreadable:
			unreadable = shownName(j.name)
		}
	}
	return own, unreadable, nil
}

// shownName is a folder's name made safe to show, and never empty.
func shownName(name string) string {
	if s := scrub.ScrubEvidence(name, maxNameRunes); s != "" {
		return s
	}
	return strconv.Quote(name)
}

func decodeJob(data []byte) (session, second string, unreadable bool) {
	var doc struct {
		Session json.RawMessage `json:"sessionId"`
		Second  json.RawMessage `json:"resumeSessionId"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return "", "", true
	}
	if session = text(doc.Session); !jobstate.ValidSessionID(session) {
		return "", "", true
	}
	// Decoded apart from the first id, so that a second one of the wrong type
	// doesn't hide whose entry it is.
	if len(doc.Second) > 0 && json.Unmarshal(doc.Second, &second) != nil {
		return session, "", true
	}
	if second == "" || second == session {
		return session, "", false
	}
	if !jobstate.ValidSessionID(second) {
		return session, "", true
	}
	return session, second, false
}

// secondID is the second id the job entries name for the session id, or "". bad
// is an entry that leaves it undecided, or nil. An entry that gives no session
// id does so for every session, whatever its folder is called and even beside a
// good entry of the session's own: it could be a later one of that session's.
// So does the session's own entry when its second id can't be read, and the
// later of two that name different ids.
func secondID(jobs []jobEntry, id string) (second string, bad *jobEntry) {
	for i := range jobs {
		j := &jobs[i]
		own := j.session == id
		switch {
		case j.session == "", own && j.unreadable:
			if bad == nil {
				bad = j
			}
		case !own || j.second == "":
		case second != "" && second != j.second:
			return "", j
		default:
			second = j.second
		}
	}
	return second, bad
}

// misnamedJob is an entry in a folder named for one of a session's ids that
// names a session that is none of them, or nil. ids has to be complete: until
// then an entry of the session's own can look like another's.
func misnamedJob(jobs []jobEntry, ids map[string]bool) *jobEntry {
	for i := range jobs {
		j := &jobs[i]
		if j.session == "" || ids[j.session] {
			continue
		}
		for id := range ids {
			if strings.HasPrefix(id, j.name) {
				return j
			}
		}
	}
	return nil
}
