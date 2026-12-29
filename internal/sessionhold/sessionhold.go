// Package sessionhold tells whether a program niwa didn't start has a Claude
// Code session open: a terminal, or a desktop app, that opened a session niwa
// stopped.
//
// It reads the process records Claude Code keeps, one <pid>.json for each
// process, and asks the system about each process. Its answer has three
// values, because a read that failed isn't a "no". Every failure gives
// Unknown with its cause.
//
// The records are another program's files, so they are trusted for one thing:
// whether to hold back. The package only reads.
package sessionhold

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// State is whether another program has a session open.
type State int

const (
	// Unknown is can't tell. It is the zero value, so an Answer nobody
	// filled in never reads as not held.
	Unknown State = iota
	// Held: a program niwa didn't start has the session open.
	Held
	// NotHeld: none has.
	NotHeld
)

// String is the state's published word.
func (s State) String() string {
	switch s {
	case Held:
		return "yes"
	case NotHeld:
		return "no"
	}
	return "unknown"
}

// The reason words.
const (
	ReasonOpenElsewhere        = "open-elsewhere"
	ReasonOpenElsewhereUnknown = "open-elsewhere-unknown"
)

// Source is where every answer of this package comes from.
const Source = "process"

// The causes of an Unknown.
const (
	// CauseRecordsMissing: Claude Code's folder of records isn't there, and
	// nothing shows that no session runs.
	CauseRecordsMissing = "records-missing"
	// CauseRecordsUnreadable: a folder can't be listed or worked out.
	CauseRecordsUnreadable = "records-unreadable"
	// CauseRecordUnusable: a record that could be this session's can't be
	// used.
	CauseRecordUnusable = "record-unusable"
	// CauseJobEntryUnreadable: a job entry that is or could be the session's,
	// and so could name the second id it runs under, can't be read, or two of
	// the session's disagree.
	CauseJobEntryUnreadable = "job-entry-unreadable"
	// CauseNiwaRecordUnusable: niwa's own record gives no usable session id.
	CauseNiwaRecordUnusable = "niwa-record-unusable"
	// CauseSystemUnsupported: niwa can't read this system's processes.
	CauseSystemUnsupported = "system-unsupported"
)

// Answer is whether another program has one session open. The zero Answer is
// can't tell.
type Answer struct {
	State State
	// Cause says why the read failed, for Unknown.
	Cause string
	// Holder is the program, for Held. When several have the session open it
	// is the one that started first.
	Holder *Holder
	// RecordPID is, for Unknown, the process whose record can't be used; 0
	// when there is no such process.
	RecordPID int
	// RecordFile is, for the cause CauseRecordUnusable with no RecordPID, the
	// file in SessionsDir that can't be used, so a person can clear it. It is
	// cleaned as JobEntry is.
	RecordFile string
	// JobEntry is, for the cause CauseJobEntryUnreadable, the folder in JobsDir
	// of the entry at fault, so a person can clear it. Control characters and
	// secrets are taken out of the name, so it is for showing, not for opening, and empty
	// when nothing is left of it.
	JobEntry string
	// WorkerPID is a live process whose record says it runs the session in
	// the background, as niwa's worker does; 0 when none was seen. It is set
	// whatever State is and wherever that process works.
	WorkerPID int
}

// Reason is the answer's reason word, or "" when the session isn't held.
func (a Answer) Reason() string {
	switch a.State {
	case Held:
		return ReasonOpenElsewhere
	case NotHeld:
		return ""
	}
	return ReasonOpenElsewhereUnknown
}

// The kinds of Holder.
const (
	KindTerminal = "terminal"
	KindProgram  = "program"
)

// Holder is a process that has a session open. Any field but PID can be empty.
type Holder struct {
	PID int
	// Kind is KindTerminal for a plain terminal and KindProgram for any other
	// program.
	Kind string
	// Entrypoint is the entry point Claude Code recorded.
	Entrypoint string
	// Since is when the process started, in UTC.
	Since time.Time
	// Program is the name of the program that started it.
	Program string
}

// Config is what a read needs from its caller.
type Config struct {
	// SessionsDir and JobsDir are Claude Code's folders of process records
	// and job entries. An empty one is a folder niwa couldn't work out.
	SessionsDir, JobsDir string
	// WorkingDir is the folder a process works in. nil can't tell.
	WorkingDir func(pid int) (string, error)
	// InstanceOf is the instance a folder is in, or "". It returns the path
	// in the form callers pass to Of and ForRemoval.
	InstanceOf func(dir string) string
	// Attached reports whether pid is `claude attach <short>`, a terminal that
	// shows niwa's worker. nil says none is.
	Attached func(pid int, short string) bool
}

// Snapshot is one read of the machine's records. Only Read makes one: the zero
// Snapshot can't tell about any session. Whether a process is attached to a job,
// and which program started a holder, are looked up when an answer is given.
type Snapshot struct {
	// taken is set by Read.
	taken    bool
	attached func(pid int, short string) bool
	// cause is set when nothing can be said about any session.
	cause string
	// idle: Claude Code runs nothing at all.
	idle    bool
	records []record
	jobs    []jobEntry
}

// Replaced in tests.
var (
	readProc = callerplace.ReadProc
	getuid   = os.Getuid
)

// maxNameRunes is the longest a file name gets, so a job entry's is never cut.
const maxNameRunes = 255

// Read reads the process records and job entries once.
func Read(c Config) *Snapshot {
	s := &Snapshot{taken: true, attached: c.Attached}
	jobs, jobsErr := listDir(c.JobsDir)
	noJobs := jobsErr == nil && len(jobs) == 0

	if _, err := readProc(os.Getpid()); errors.Is(err, callerplace.ErrUnsupported) {
		if noJobs {
			s.idle = true
		} else {
			s.cause = CauseSystemUnsupported
		}
		return s
	}

	files, err := listDir(c.SessionsDir)
	jobsMissing := errors.Is(jobsErr, os.ErrNotExist)
	switch {
	case jobsErr != nil && !jobsMissing:
		s.cause = CauseRecordsUnreadable
	case errors.Is(err, os.ErrNotExist):
		if noJobs {
			s.idle = true
		} else {
			s.cause = CauseRecordsMissing
		}
	case err != nil:
		s.cause = CauseRecordsUnreadable
	}
	if s.idle || s.cause != "" {
		return s
	}

	s.jobs = readJobs(c.JobsDir, jobs)
	for _, f := range files {
		if r, ok := readRecord(c, f.Name()); ok {
			s.records = append(s.records, r)
		}
	}
	return s
}

// listDir lists dir. An empty dir is one nobody could work out, not one that
// is missing.
func listDir(dir string) ([]os.DirEntry, error) {
	if dir == "" {
		return nil, errors.New("no folder to list")
	}
	return os.ReadDir(dir)
}

// Of answers for one session. ids are the session's own id and, when it
// differs, the id it runs under now. An empty id is ignored, and with none left
// the answer is Unknown. instance is the instance the session belongs to. A
// record that can't be used and names no session could be about this one, and
// makes the answer Unknown where no holder is found, unless its process is
// known to work in another instance. With an empty instance none is. A job
// entry that gives no session id does the same whatever the instance: one such
// entry makes the answer Unknown for every session with no holder found.
//
// While niwa's worker runs the session the answer is NotHeld, since the
// session is running. short is the short id of the session's job: a terminal
// attached to that job isn't a holder. With an empty short no process is
// taken for such a terminal, and that is what a caller passes unless it has
// itself just stopped the session's worker: at any other time an attached
// terminal is a person using the session. Check D in
// docs/designs/DESIGN-niwa-held-sessions.md comes before the first such caller.
func (s *Snapshot) Of(ids []string, short, instance string) Answer {
	a := s.answer(ids, short, instance)
	if a.WorkerPID != 0 {
		return Answer{State: NotHeld, WorkerPID: a.WorkerPID}
	}
	return a
}

// ForRemoval answers for one session whose folder is about to be removed. It
// is Of, except that a running worker doesn't make the answer NotHeld: another
// program can have the same session open beside it. A caller passes the short id
// whenever it knows it, stopped worker or not.
func (s *Snapshot) ForRemoval(ids []string, short, instance string) Answer {
	return s.answer(ids, short, instance)
}

func (s *Snapshot) answer(ids []string, short, instance string) Answer {
	switch {
	case s == nil || !s.taken:
		return Answer{}
	case s.idle:
		return Answer{State: NotHeld}
	case s.cause != "":
		return Answer{Cause: s.cause}
	}
	all, cause, badJob := s.sessionIDs(ids)

	var worker, unusable, holder *record
	for i := range s.records {
		r := &s.records[i]
		switch {
		case !r.usable:
			if unusable == nil && r.couldBe(all, instance) {
				unusable = r
			}
		case !all[r.session]:
		case r.background:
			if worker == nil {
				worker = r
			}
		case short != "" && s.attached != nil && s.attached(r.pid, short):
		case holder == nil || r.start < holder.start:
			holder = r
		}
	}

	a := Answer{State: NotHeld}
	switch {
	case holder != nil:
		a = Answer{State: Held, Holder: holder.asHolder()}
	case unusable != nil:
		a = Answer{Cause: CauseRecordUnusable, RecordPID: unusable.pid}
		if unusable.pid == 0 {
			a.RecordFile = scrub.ScrubEvidence(unusable.file, maxNameRunes)
		}
	case cause != "":
		a = Answer{Cause: cause, JobEntry: badJob}
	}
	if worker != nil {
		a.WorkerPID = worker.pid
	}
	return a
}

// IDs is every id a session with one of ids is known by: those of ids that are
// valid, and the ones the job entries lead to from there, sorted. disputed is
// the folder of an entry of one of them that leaves the list open: its second id
// can't be read, or another entry of the same session names a different one. It
// is cleaned as Answer.JobEntry is. An entry that names no session isn't told
// here; ForRemoval answers Unknown for it.
func (s *Snapshot) IDs(ids []string) (known []string, disputed string) {
	if s == nil {
		s = &Snapshot{}
	}
	all, _, _ := s.sessionIDs(ids)
	named := map[string]string{}
	for _, j := range s.jobs {
		first := named[j.session]
		switch {
		case j.session == "" || !all[j.session]:
		case j.unreadable || first != "" && j.second != "" && j.second != first:
			disputed = scrub.ScrubEvidence(j.name, maxNameRunes)
		case j.second != "":
			named[j.session] = j.second
		}
	}
	return slices.Sorted(maps.Keys(all)), disputed
}

// NotOurs reports whether the process pid has a live record that isn't one of
// niwa's workers for the sessions ids: one that can't be used, isn't in the
// background, or is for another session. ids are those of every session in
// the folder. It is false for a process with no record, so false alone doesn't
// make a process niwa's worker. When the records couldn't be read at all it is
// true, so nobody takes the process for niwa's own.
func (s *Snapshot) NotOurs(pid int, ids []string) bool {
	if s == nil || !s.taken || s.cause != "" {
		return true
	}
	all, _, _ := s.sessionIDs(ids)
	for _, r := range s.records {
		if r.pid == pid && pid != 0 {
			return !r.usable || !r.background || !all[r.session]
		}
	}
	return false
}

// sessionIDs is the set of ids to look for: those in ids, the second id each
// one's job entry names, and in turn the one that id's own entry names. The
// cause is set when the set may be short, and badJob with it when a job entry
// is why.
func (s *Snapshot) sessionIDs(ids []string) (all map[string]bool, cause, badJob string) {
	all = map[string]bool{}
	var todo []string
	for _, id := range ids {
		switch {
		case id == "":
		case jobstate.ValidSessionID(id):
			all[id] = true
			todo = append(todo, id)
		default:
			cause = CauseNiwaRecordUnusable
		}
	}
	if len(all) == 0 {
		return all, CauseNiwaRecordUnusable, ""
	}
	var bad *jobEntry
	for i := 0; i < len(todo); i++ {
		second, b := secondID(s.jobs, todo[i])
		if bad == nil {
			bad = b
		}
		if second != "" && !all[second] {
			all[second] = true
			todo = append(todo, second)
		}
	}
	if bad == nil {
		bad = misnamedJob(s.jobs, all)
	}
	if bad != nil && cause == "" {
		cause, badJob = CauseJobEntryUnreadable, scrub.ScrubEvidence(bad.name, maxNameRunes)
	}
	return all, cause, badJob
}

// couldBe reports whether a record that can't be used could be about a
// session with one of ids in instance. One that names a session is about that
// session. Otherwise it is placed by where its process works, and one that
// can't be placed could be about any session.
func (r *record) couldBe(ids map[string]bool, instance string) bool {
	if r.session != "" {
		return ids[r.session]
	}
	return r.instance == "" || instance == "" || filepath.Clean(r.instance) == filepath.Clean(instance)
}
