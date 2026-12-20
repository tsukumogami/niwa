// Package sessiontranscript finds a session's transcript wherever Claude Code
// keeps it, for a session niwa started at an instance's root.
//
// Claude Code keeps a transcript in a project folder named after a directory
// of the session's (claudeconfig.ProjectDir), at first the one it started in.
// It can move the transcript to the folder of a worktree the session used, so
// the folder of the instance root isn't the only place to look. The folder's name
// doesn't say which directory it stands for, since the encoding turns every
// character but a letter or digit into "-": two directories can share one
// folder. So a file outside the checks below is never taken on its name
// alone.
//
// Find accepts <folder>/<session id>.jsonl when a record of the session's own
// names the directory the folder stands for and that directory is inside the
// instance. The records are the cwd the transcript's lines carry and the
// directories in Claude Code's job state for the session. Both are data the
// session could have shaped, so neither is used before its directory passes
// the containment check, symlinks resolved.
package sessiontranscript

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
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/jobstate"
)

// windowBytes is how much of a transcript's start, and of its end, is read
// before anything longer is.
const windowBytes = 64 << 10

// Query names the session to look for.
type Query struct {
	// ClaudeDir is the directory Claude Code keeps its data in
	// (claudeconfig.Dir). The transcripts are under its projects/, the job
	// state under its jobs/.
	ClaudeDir string
	// Instance is the instance directory the session was started in.
	Instance string
	// SessionID is the id the transcript is named for.
	SessionID string
	// JobID is the id the job state is kept under, when the session runs
	// under another one since a resume. Empty means SessionID.
	JobID string
	// Deep also lists the project folders whose names start as the
	// instance's does, and reads a transcript whole when its ends don't name
	// its directory. Without it Find looks only where the instance root and
	// the job state point and reads only a file's ends, which is what a
	// caller asking about every session on every pass uses.
	Deep bool
}

// Found is a session's transcript.
type Found struct {
	// Path is the transcript's file.
	Path string
	// Dir is the directory whose folder holds it: the instance as the query
	// named it, or a directory inside. A wake has to start there, since
	// Claude Code looks for a session in its working directory's folder.
	Dir string
	// DirGone reports that Dir is inside the instance and is no longer a
	// directory, as after its worktree was removed. It is never set for the
	// instance itself, whose absence callers check on their own.
	DirGone bool
}

// Rejected is a file with the session's name that wasn't accepted.
type Rejected struct {
	Path   string
	Reason string
}

// NotFoundError says no acceptable transcript exists. It is fs.ErrNotExist.
type NotFoundError struct {
	// Looked holds the folders looked in.
	Looked []string
	// Rejected holds the files of the session's name found in them.
	Rejected []Rejected
}

func (e *NotFoundError) Error() string {
	var b strings.Builder
	b.WriteString("niwa looked in " + strings.Join(e.Looked, ", "))
	for _, r := range e.Rejected {
		b.WriteString("; it didn't take " + r.Path + ", " + r.Reason)
	}
	return b.String()
}

func (e *NotFoundError) Is(target error) bool { return target == fs.ErrNotExist }

// UnreadableError says a file that may be the current transcript is there and
// can't be read. It is never fs.ErrNotExist.
type UnreadableError struct {
	Path string
	// AtRoot reports that the file is in the instance root's own folder and
	// only its content couldn't be read. Where a wake starts is known then.
	AtRoot bool
	Err    error
}

func (e *UnreadableError) Error() string { return e.Path + " can't be read: " + e.Err.Error() }

// Unwrap keeps the cause; it isn't fs.ErrNotExist, which Find reads as a
// missing file.
func (e *UnreadableError) Unwrap() error { return e.Err }

// candidate is one file being judged.
type candidate struct {
	path string
	dir  string
	// last is when the session last wrote a turn to it; mod is the file's
	// modification time.
	last, mod time.Time
	hinted    bool
	err       error // the file is there and can't be read
}

// Find returns the session's current transcript.
//
// When more than one folder holds an acceptable file, the current one is the
// one whose last turn is the latest. A transcript is only appended to, so the
// file with the latest turn is the one the session last wrote, and waking it
// from another would drop the turns since. A file's modification time decides
// only when either has no dated turn, since a copy or a restore changes it.
// On a tie the one the job state points at wins, then the instance root's.
//
// A file that can't be read wins over a readable one only when it was
// modified later; then Find returns an *UnreadableError rather than an older
// conversation. With nothing acceptable it returns a *NotFoundError.
func Find(q Query) (Found, error) {
	if q.ClaudeDir == "" || !filepath.IsAbs(q.Instance) {
		return Found{}, errors.New("the session's transcript can't be looked for without Claude Code's directory and the instance's path")
	}
	if q.SessionID == "" || q.SessionID != filepath.Base(q.SessionID) || q.SessionID == "." || q.SessionID == ".." {
		return Found{}, errors.New("not a usable session id")
	}
	f := finder{q: q, instance: filepath.Clean(q.Instance), projects: filepath.Join(q.ClaudeDir, "projects")}
	f.real = filelock.CanonicalPath(f.instance)
	f.readJob()

	missing := &NotFoundError{}
	var best *candidate
	for _, folder := range f.folders() {
		missing.Looked = append(missing.Looked, filepath.Join(f.projects, folder))
		c, reason := f.judge(folder)
		switch {
		case reason != "":
			missing.Rejected = append(missing.Rejected, Rejected{Path: filepath.Join(f.projects, folder, q.SessionID+".jsonl"), Reason: reason})
		case c != nil && (best == nil || newer(c, best)):
			best = c
		}
	}
	if best == nil && f.listErr != nil {
		return Found{}, &UnreadableError{Path: f.projects, Err: f.listErr}
	}
	if best == nil {
		return Found{}, missing
	}
	if best.err != nil {
		return Found{}, &UnreadableError{Path: best.path, AtRoot: best.dir == f.instance, Err: best.err}
	}
	found := Found{Path: best.path, Dir: best.dir}
	if best.dir != f.instance {
		found.DirGone = !isDir(best.dir)
	}
	return found, nil
}

// newer reports whether a is the current transcript rather than b, which was
// looked at first.
func newer(a, b *candidate) bool {
	// A file that can't even be looked up has no time to compare. It counts
	// as the current one only where the job state says the transcript is.
	if a.mod.IsZero() != b.mod.IsZero() {
		if a.mod.IsZero() {
			return a.hinted
		}
		return !b.hinted
	}
	at, bt := a.last, b.last
	if at.IsZero() || bt.IsZero() {
		at, bt = a.mod, b.mod
	}
	if !at.Equal(bt) {
		return at.After(bt)
	}
	return a.hinted && !b.hinted
}

type finder struct {
	q              Query
	instance, real string
	projects       string
	jobDirs        []string // directories the job state names
	jobFolder      string   // the project folder it says the transcript is in
	current        string   // the project folder of its cwd
	listErr        error    // the projects directory is there and can't be listed
}

// readJob reads the directories Claude Code's job state names for the
// session. They are hints: a state that is missing, stale or fails the checked
// read leaves the other places to look.
func (f *finder) readJob() {
	id := f.q.JobID
	if id == "" {
		id = f.q.SessionID
	}
	entry, err := jobstate.ReadChecked(filepath.Join(f.q.ClaudeDir, "jobs"), id, os.Getuid())
	if err != nil {
		return
	}
	// Each field is decoded on its own, so one of an unexpected type costs
	// only itself.
	var doc map[string]json.RawMessage
	if json.Unmarshal(entry.Data, &doc) != nil {
		return
	}
	field := func(name string) string {
		var s string
		_ = json.Unmarshal(doc[name], &s)
		return s
	}
	if cwd := field("cwd"); cwd != "" {
		f.jobDirs = append(f.jobDirs, cwd)
		f.current = claudeconfig.EncodeProjectDir(cwd)
	}
	if wt := field("worktreePath"); wt != "" {
		f.jobDirs = append(f.jobDirs, wt)
	}
	if p := field("linkScanPath"); p != "" && filepath.Base(p) == f.q.SessionID+".jsonl" {
		folder := filepath.Dir(filepath.Clean(p))
		if filepath.Dir(folder) == f.projects {
			f.jobFolder = filepath.Base(folder)
			f.current = f.jobFolder
		}
	}
}

// folders are the project folders to look in, the instance root's first.
func (f *finder) folders() []string {
	var out []string
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	add(claudeconfig.EncodeProjectDir(f.instance))
	add(claudeconfig.EncodeProjectDir(f.real))
	for _, d := range f.jobDirs {
		if f.inside(d) {
			add(claudeconfig.EncodeProjectDir(d))
		}
	}
	add(f.jobFolder)
	if !f.q.Deep {
		return out
	}
	// The name is only a filter here: judge still asks for a record of the
	// directory. With a projects directory that can't be listed, a transcript
	// in the folders above is still used, and finding none there doesn't show
	// it is missing.
	entries, err := os.ReadDir(f.projects)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.listErr = err
	}
	for _, e := range entries {
		for _, root := range []string{f.instance, f.real} {
			if !strings.HasPrefix(e.Name(), claudeconfig.EncodeProjectDir(root)+"-") {
				continue
			}
			// Only a folder with the session's file is worth naming to a
			// reader as one niwa looked in.
			if _, err := os.Lstat(filepath.Join(f.projects, e.Name(), f.q.SessionID+".jsonl")); err == nil || !errors.Is(err, fs.ErrNotExist) {
				add(e.Name())
			}
		}
	}
	return out
}

// judge looks at the session's file in folder. It returns nil and "" when
// there is none, and a reason when the file isn't this worker's.
func (f *finder) judge(folder string) (*candidate, string) {
	path := filepath.Join(f.projects, folder, f.q.SessionID+".jsonl")
	c := &candidate{path: path, hinted: folder == f.current}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	if err != nil {
		c.err = err
		return c, ""
	}
	c.mod = info.ModTime()
	root := folder == claudeconfig.EncodeProjectDir(f.instance) || folder == claudeconfig.EncodeProjectDir(f.real)
	if root {
		c.dir = f.instance
	}
	file, err := open(path)
	if err != nil {
		c.err = err
		return c, ""
	}
	defer file.Close()

	dirs, err := f.recordedDirs(file, info.Size(), folder, c)
	if err != nil {
		c.err = err
		return c, ""
	}
	// The transcript's own lines come first: the job state is asked only
	// when none of them names the folder's directory.
	outside := len(dirs) > 0
	if !outside {
		for _, d := range f.jobDirs {
			if claudeconfig.EncodeProjectDir(d) == folder {
				dirs = append(dirs, d)
			}
		}
	}
	confirmed := false
	for _, d := range dirs {
		if !f.inside(d) {
			continue
		}
		confirmed = true
		// The root's folder keeps the instance as the caller names it, so
		// nothing that compares the two sees another spelling. Elsewhere the
		// encoding can fit two directories of one instance, and the one that
		// still exists is the one a wake can start in.
		if !root && (c.dir == "" || !isDir(c.dir) && isDir(d)) {
			c.dir = d
		}
	}
	switch {
	case confirmed:
		return c, ""
	case outside:
		return nil, "whose own lines name a directory outside the instance"
	case root:
		// niwa started the session at the instance root, so that folder
		// needs no further record as long as nothing contradicts it.
		return c, ""
	}
	return nil, "since nothing records that its directory is inside the instance"
}

// inside reports whether dir is a clean absolute path at or inside the
// instance, symlinks resolved.
func (f *finder) inside(dir string) bool {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.ContainsFunc(dir, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	real := filelock.CanonicalPath(dir)
	return real == f.real || strings.HasPrefix(real, f.real+string(filepath.Separator))
}

// recordedDirs are the distinct working directories the transcript's lines
// name that folder stands for, and sets c.last. It reads the file's start and
// end, and with Deep the rest when those name none.
func (f *finder) recordedDirs(file *os.File, size int64, folder string, c *candidate) ([]string, error) {
	s := scanner{folder: folder}
	if err := s.read(io.NewSectionReader(file, 0, windowBytes), false); err != nil {
		return nil, err
	}
	if size > windowBytes {
		if err := s.read(io.NewSectionReader(file, size-windowBytes, windowBytes), true); err != nil {
			return nil, err
		}
	}
	c.last = s.last
	if len(s.dirs) == 0 && f.q.Deep && size > 2*windowBytes {
		if err := s.read(io.NewSectionReader(file, 0, size), false); err != nil {
			return nil, err
		}
	}
	return s.dirs, nil
}

type scanner struct {
	folder string
	dirs   []string
	last   time.Time
}

// line is what is decoded of a transcript line: never message text.
type line struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Cwd         string `json:"cwd"`
	Timestamp   string `json:"timestamp"`
}

// read takes the lines of r. cut says r starts inside a line, which is
// dropped. A line that doesn't decode, such as one the window's end cuts, is
// passed over.
func (s *scanner) read(r io.Reader, cut bool) error {
	br := bufio.NewReaderSize(r, windowBytes)
	for {
		raw, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if cut {
			cut = false
		} else {
			s.take(bytes.TrimSpace(raw))
		}
		if err == io.EOF {
			return nil
		}
	}
}

func (s *scanner) take(raw []byte) {
	var l line
	if len(raw) == 0 || json.Unmarshal(raw, &l) != nil || l.IsSidechain {
		return
	}
	if l.Type == "user" || l.Type == "assistant" {
		if at, err := time.Parse(time.RFC3339, l.Timestamp); err == nil && at.After(s.last) {
			s.last = at
		}
	}
	if l.Cwd == "" || claudeconfig.EncodeProjectDir(l.Cwd) != s.folder {
		return
	}
	for _, d := range s.dirs {
		if d == l.Cwd {
			return
		}
	}
	s.dirs = append(s.dirs, l.Cwd)
}

// open opens a transcript as the session watcher's readers do: a regular file
// the user owns, never through a symlink and without blocking.
func open(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		if errors.Is(err, syscall.ELOOP) {
			return nil, errors.New("it is a symlink")
		}
		return nil, err
	}
	info, err := file.Stat()
	switch {
	case err != nil:
	case !info.Mode().IsRegular():
		err = fmt.Errorf("it is not a regular file")
	case !hostdir.OwnedByUser(info):
		err = errors.New("it is not owned by the current user")
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// isDir reports whether path is a directory, not a symlink to one: Claude
// Code names the folder after the resolved path, so a link put where the
// directory was doesn't lead a wake to it.
func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}
