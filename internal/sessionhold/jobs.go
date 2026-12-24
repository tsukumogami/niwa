package sessionhold

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/jobstate"
)

// jobEntry is what one job entry says of its session's ids.
type jobEntry struct {
	// name is the entry's folder, a leading part of the session's id.
	name string
	// session is the id the session started under and second the one it runs
	// under now, or "".
	session, second string
	unreadable      bool
}

// readJobs reads the job entries among dirs. A folder with no state in it
// isn't an entry, and one that is a symlink is an entry that can't be read,
// as in jobstate.ReadChecked.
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

func decodeJob(data []byte) (session, second string, unreadable bool) {
	var doc struct {
		Session *string `json:"sessionId"`
		Second  *string `json:"resumeSessionId"`
	}
	if json.Unmarshal(data, &doc) != nil || doc.Session == nil || !jobstate.ValidSessionID(*doc.Session) {
		return "", "", true
	}
	if doc.Second == nil || *doc.Second == "" || *doc.Second == *doc.Session {
		return *doc.Session, "", false
	}
	if !jobstate.ValidSessionID(*doc.Second) {
		return *doc.Session, "", true
	}
	return *doc.Session, *doc.Second, false
}

// secondID is the second id the job entries name for the session id, or "".
// ok is false when an entry that is or may be the session's can't be read, when
// one in a folder named for the session names another, or when two name
// different ids.
func secondID(jobs []jobEntry, id string) (second string, ok bool) {
	ok = true
	for _, j := range jobs {
		switch {
		case j.session != id:
			if strings.HasPrefix(id, j.name) {
				ok = false
			}
		case j.unreadable:
			ok = false
		case j.second == "":
		case second != "" && second != j.second:
			return "", false
		default:
			second = j.second
		}
	}
	return second, ok
}
