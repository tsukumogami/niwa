// Package jobstate is the checked read of a Claude Code job's state.json
// (~/.claude/jobs/<id>/state.json), for every caller that treats the file as
// data a compromised worker could have shaped.
//
// It is a leaf: it imports no niwa package, so the commands that act on a
// session (retask, watch's continuation) and the session watcher, which must
// not import any of them, read the file through the same rules. What a caller
// decodes from the bytes is its own business; this package checks where the
// file is, what kind of file it is, who owns it, how big it is and which
// session it names.
//
// It also holds State and the lenient Find and Decode (state.go), the read
// the removal rule's liveness reading and its callers in package cli share.
package jobstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// MaxBytes bounds the checked read. Real state files are a few kilobytes.
const MaxBytes = 1 << 20

// Entry is one job state that passed the checked read: the path it was read
// from and its bytes, unchanged.
type Entry struct {
	Path string
	Data []byte
}

// ReadChecked locates the job state for sessionID under jobsDir and reads it
// under the checked rules.
//
// It looks in the directory named by the full id, then in each directory whose
// name is a leading slice of the id, the layout Claude Code writes. The job
// directory must be a real directory, and state.json is opened without
// following a symlink and without blocking on a FIFO, then must be a regular
// file owned by ownerUID and no larger than MaxBytes. Its sessionId must be
// non-empty and equal sessionID.
//
// A missing entry returns an error for which errors.Is(err, fs.ErrNotExist) is
// true; every other failure does not, so a caller can tell "the job entry is
// gone" from "the job state can't be trusted".
func ReadChecked(jobsDir, sessionID string, ownerUID int) (Entry, error) {
	if jobsDir == "" {
		return Entry{}, errors.New("no Claude Code jobs directory")
	}
	if !usableID(sessionID) {
		return Entry{}, errors.New("not a usable session id")
	}

	candidates := []string{sessionID}
	if entries, err := os.ReadDir(jobsDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			if name == "" || name == sessionID || len(name) > len(sessionID) || sessionID[:len(name)] != name {
				continue
			}
			candidates = append(candidates, name)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Entry{}, fmt.Errorf("reading the Claude Code jobs directory: %w", err)
	}

	// The first entry whose state names this session wins. An entry that
	// exists but can't be trusted is reported only when no other candidate
	// matches, so a stray prefix directory can't hide the real entry.
	var firstErr error
	for _, name := range candidates {
		entry, err := readEntry(filepath.Join(jobsDir, name), sessionID, ownerUID)
		if err == nil {
			return entry, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return Entry{}, firstErr
	}
	return Entry{}, fmt.Errorf("no Claude Code job entry for session %s: %w", sessionID, fs.ErrNotExist)
}

// ReadResumed reads the job state of a session Claude Code goes on with under
// another id than the one it started under. The entry keeps the first id,
// recorded, in sessionId and names the other, running, in resumeSessionId, so
// no directory is named after running.
//
// It wants exactly one entry under jobsDir that names running at all, as
// either id, and that one filed under recorded, and it reads each under
// ReadChecked's rules for the directory and the file. An entry that breaks
// them names nobody. Every other outcome, no entry among them, is an error for
// which errors.Is(err, fs.ErrNotExist) is false: a session known to go on
// under a second id has an entry, so one that isn't found was missed and isn't
// gone.
func ReadResumed(jobsDir, running, recorded string, ownerUID int) (Entry, error) {
	if jobsDir == "" {
		return Entry{}, errors.New("no Claude Code jobs directory")
	}
	if !usableID(running) || !usableID(recorded) || running == recorded {
		return Entry{}, errors.New("not a usable pair of session ids")
	}
	dirs, err := os.ReadDir(jobsDir)
	if err != nil {
		return Entry{}, fmt.Errorf("reading the Claude Code jobs directory: %v", err)
	}
	var found []Entry
	filed := false
	for _, d := range dirs {
		entry, err := readState(filepath.Join(jobsDir, d.Name()), ownerUID)
		if err != nil {
			continue
		}
		var doc struct {
			SessionID       string `json:"sessionId"`
			ResumeSessionID string `json:"resumeSessionId"`
		}
		if json.Unmarshal(entry.Data, &doc) != nil || (doc.SessionID != running && doc.ResumeSessionID != running) {
			continue
		}
		found = append(found, entry)
		filed = doc.SessionID == recorded
	}
	switch {
	case len(found) == 0:
		return Entry{}, fmt.Errorf("no readable Claude Code job entry names session %s", running)
	case len(found) > 1:
		return Entry{}, fmt.Errorf("%d Claude Code job entries name session %s", len(found), running)
	case !filed:
		return Entry{}, fmt.Errorf("%s names session %s but belongs to another one", found[0].Path, running)
	}
	return found[0], nil
}

// usableID reports whether id can name a job directory.
func usableID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `/\`) && id != "." && id != ".."
}

// readEntry reads one job directory's state.json under the checked rules and
// checks that it names sessionID.
func readEntry(dir, sessionID string, ownerUID int) (Entry, error) {
	entry, err := readState(dir, ownerUID)
	if err != nil {
		return Entry{}, err
	}
	// Only the session id is decoded here; every other field is the caller's
	// to read from the bytes.
	var doc struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(entry.Data, &doc); err != nil {
		// The decoder's message can quote the file's content, so it is not
		// passed on.
		return Entry{}, fmt.Errorf("%s is not a valid job state", entry.Path)
	}
	if doc.SessionID == "" {
		return Entry{}, fmt.Errorf("%s records no session id", entry.Path)
	}
	if doc.SessionID != sessionID {
		return Entry{}, fmt.Errorf("%s belongs to another session", entry.Path)
	}
	return entry, nil
}

// readState reads one job directory's state.json under the checked rules for
// where the file is, what it is, who owns it and how big it is. What it says
// isn't looked at.
func readState(dir string, ownerUID int) (Entry, error) {
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return Entry{}, err
	}
	if !dirInfo.IsDir() {
		if dirInfo.Mode()&fs.ModeSymlink != 0 {
			return Entry{}, fmt.Errorf("job directory %s is a symlink", dir)
		}
		return Entry{}, fmt.Errorf("job directory %s is not a directory", dir)
	}

	path := filepath.Join(dir, "state.json")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Entry{}, err
		}
		return Entry{}, fmt.Errorf("opening %s (only a regular file is read, never through a symlink): %w", path, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return Entry{}, fmt.Errorf("inspecting %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return Entry{}, fmt.Errorf("%s is not a regular file (mode %s)", path, info.Mode().Type())
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != ownerUID {
		return Entry{}, fmt.Errorf("%s is not owned by the current user", path)
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return Entry{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(data) > MaxBytes {
		return Entry{}, fmt.Errorf("%s is larger than %d bytes", path, MaxBytes)
	}
	return Entry{Path: path, Data: data}, nil
}
