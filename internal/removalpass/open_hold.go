package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Whatever niwa removes by itself asks OpenHold first, and once more right
// before the delete: a program somebody opened a session in takes no lock of
// niwa's, so the first answer can be out of date by then. A program that
// registered its session is asked about first, then the processes of Claude
// Code. Not knowing keeps the folder, as a held session does. A step that asks
// right before it removes, with nothing slow in between, asks once.

// OpenSession is a Claude Code session a caller's own record names. ShortID is
// the short id of its job, empty when the caller doesn't know it. One with an
// empty ID is left out, so a caller whose record can lack it has to decide what
// that means before it asks.
type OpenSession struct {
	ID, ShortID string
}

// OpenQuestion is what OpenHold is asked about.
type OpenQuestion struct {
	Root string
	// Instance is the folder about to be removed or changed. Nothing has to be
	// there any more, and it is empty for a question about Sessions alone.
	Instance string
	JobsDir  string
	// Sessions are the ones the caller knows of, beside those the workspace's
	// records name for Instance.
	Sessions []OpenSession
	// NamedOnly leaves out the sessions recorded for Instance. The removal of
	// one session's worktree sets it: another session of the same instance may
	// well be open, and that keeps the instance, not the worktree.
	NamedOnly bool
	// Unnamed is the handle of a staged review whose record the caller knows to
	// hold no session id. That record alone is then no reason not to be able to
	// tell. One that holds an id niwa can't use, or can't be read, still is.
	Unnamed string
	// RegisteredOnly asks about registered holds and not about processes, nor
	// about records of niwa's that can't be read. Job entries are still read, for
	// the ids a session runs under, and two that disagree can't be told.
	RegisteredOnly bool
	Now            time.Time
	// Records is the read of Claude Code's records several questions share. nil
	// takes a new one, which is what the question right before a delete does.
	Records *OpenRecords
	// recordsGone is GoneReviewHold's: a missing folder of process records is no
	// reason, and any record that may name another session of Instance is one.
	recordsGone bool
	// storeFailed, when set, is called when the session records can't be read.
	storeFailed func()
}

// OpenRecords is one read of Claude Code's process records and job entries,
// taken when the first question needs it. Goroutines may share it.
type OpenRecords struct {
	root, jobsDir string
	once          sync.Once
	snap          *sessionhold.Snapshot
}

// NewOpenRecords is a read of the records beside jobsDir for the workspace at
// root. It reads nothing yet.
func NewOpenRecords(root, jobsDir string) *OpenRecords {
	return &OpenRecords{root: root, jobsDir: jobsDir}
}

// ReadOpenRecordsFunc is sessionhold.Read. Tests replace it to count the reads,
// or to open a session between two of them.
var ReadOpenRecordsFunc = sessionhold.Read

func (r *OpenRecords) read() *sessionhold.Snapshot {
	r.once.Do(func() {
		env := removal.NewProcessEnv(os.Getenv("PATH"), r.root)
		root := workspace.CanonicalPath(r.root)
		r.snap = ReadOpenRecordsFunc(sessionhold.Config{
			SessionsDir: sessionsDirOf(r.jobsDir),
			JobsDir:     r.jobsDir,
			WorkingDir: func(pid int) (string, error) {
				p, err := env.ReadProcess(context.Background(), pid)
				return p.Cwd, err
			},
			InstanceOf: func(dir string) string { return instanceAround(root, dir) },
			Attached:   removal.AttachedTo,
		})
	})
	return r.snap
}

// KnownAs is s under every id it is known by, its own included: a session Claude Code
// resumed runs under a second one, which its job entry gives. claude rm deletes
// that entry, so a caller that asks again afterwards has to look before.
func (r *OpenRecords) KnownAs(s OpenSession) []OpenSession {
	var all []OpenSession
	ids, _ := r.read().IDs([]string{s.ID})
	for _, id := range ids {
		all = append(all, OpenSession{ID: id, ShortID: s.ShortID})
	}
	return all
}

// sessionsDirOf is Claude Code's folder of process records, which is beside the
// one of its job entries.
func sessionsDirOf(jobsDir string) string {
	if jobsDir == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(jobsDir), "sessions")
}

// instanceAround is the folder directly under root that dir is in, or "" when
// that can't be told or dir isn't under root. root is canonical.
func instanceAround(root, dir string) string {
	dir, err := workspace.ResolvePath(dir)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	return filepath.Join(root, first)
}

// OpenHold is why the instance, or a session of it, is in use by a program niwa
// didn't start, or an empty reason when none has it open. In order, it asks
//
//   - for a registered hold on the instance, whether it is there or gone,
//   - for a registered hold on each of its sessions, in whatever instance, under
//     the recorded id and the ones it is known to run under now,
//   - for a process of Claude Code that has one of the sessions open, wherever it
//     works. Codex sessions have none.
//
// A hold that is found wins over what can't be told, and either keeps. An
// instance no record names a session for is asked about by the registered hold
// alone, so a leftover folder doesn't stay for ever. The answer about registered
// holds is good while the caller has the instance's lock. The answer about
// processes is only as new as Records.
func OpenHold(q OpenQuestion) KeepWhy {
	var untold KeepWhy
	// held keeps the first answer that can't be told, and reports one that can.
	held := func(why KeepWhy) bool {
		if why.Reason == "" {
			return false
		}
		if why.Answer == HeldWhy("held").Answer {
			return true
		}
		if untold.Reason == "" {
			untold = why
		}
		return false
	}

	sessions, unsure := openSessions(q)
	if q.Instance != "" {
		for _, why := range instanceHolds(q, sessions) {
			if held(why) {
				return why
			}
		}
	}
	if len(sessions) == 0 {
		if untold.Reason == "" && unsure != "" && !q.RegisteredOnly {
			untold = openUntold(unsure)
		}
		return untold
	}

	records := q.Records
	if records == nil {
		records = NewOpenRecords(q.Root, q.JobsDir)
	}
	for _, s := range sessions {
		if !s.claude {
			if why := ProgramHold(q.Root, "", s.ID, q.Now); held(why) {
				return why
			}
			continue
		}
		ids, disputed := records.read().IDs([]string{s.ID})
		for _, id := range ids {
			if why := ProgramHold(q.Root, "", id, q.Now); held(why) {
				return why
			}
		}
		if disputed != "" {
			held(openUntold(jobEntryStep(q.JobsDir, disputed) + ", so whether a program holds session " + s.ID + " under another id can't be told"))
		}
	}
	if q.RegisteredOnly {
		return untold
	}
	instance := ""
	if q.Instance != "" {
		instance = canonicalInstance(q.Instance)
	}
	for _, s := range sessions {
		if !s.claude {
			continue
		}
		a := records.read().ForRemoval([]string{s.ID}, s.ShortID, instance)
		if q.recordsGone && a.Cause == sessionhold.CauseRecordsMissing {
			continue
		}
		if why := processHold(q.JobsDir, s.ID, a); held(why) {
			return why
		}
	}
	if untold.Reason == "" && unsure != "" {
		untold = openUntold(unsure)
	}
	return untold
}

// canonicalInstance is path as instanceAround spells an instance. One that is
// gone is spelled from the folder it was in.
func canonicalInstance(path string) string {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return filepath.Join(workspace.CanonicalPath(filepath.Dir(path)), filepath.Base(path))
	}
	return workspace.CanonicalPath(path)
}

// recordedSession is a session a record names. claude is unset for another
// agent's. dispatchID is the one of the launch record it comes from, if any.
type recordedSession struct {
	OpenSession
	claude     bool
	dispatchID string
}

// instanceHolds is the registered hold on q's instance. One that is gone has no
// record of its own to give its dispatch id, so it is asked about under each id
// its launch records give, and by its path.
func instanceHolds(q OpenQuestion, sessions []recordedSession) []KeepWhy {
	if _, err := os.Lstat(q.Instance); !errors.Is(err, fs.ErrNotExist) {
		return []KeepWhy{HeldByProgram(q.Root, q.Instance, q.Now)}
	}
	whys := []KeepWhy{GoneInstanceHold(q.Root, q.Instance, "", q.Now)}
	for _, s := range sessions {
		if s.dispatchID != "" {
			whys = append(whys, GoneInstanceHold(q.Root, q.Instance, s.dispatchID, q.Now))
		}
	}
	return whys
}

// openSessions is every session q is about, each once. unsure is why there may be
// one more: a record that names the instance without its session, a damaged session
// record that is of it or that nobody can place, or, when no record names a session
// for it, another one that can't be read and may.
func openSessions(q OpenQuestion) (sessions []recordedSession, unsure string) {
	add := func(s recordedSession) {
		for i := range sessions {
			if have := &sessions[i]; have.ID == s.ID && (have.dispatchID == "" || s.dispatchID == "" || have.dispatchID == s.dispatchID) {
				if have.ShortID == "" {
					have.ShortID = s.ShortID
				}
				if have.dispatchID == "" {
					have.dispatchID = s.dispatchID
				}
				have.claude = have.claude || s.claude
				return
			}
		}
		sessions = append(sessions, s)
	}
	for _, s := range q.Sessions {
		if s.ID != "" {
			add(recordedSession{OpenSession: s, claude: true})
		}
	}
	if q.Instance == "" || q.NamedOnly {
		return sessions, ""
	}
	r := &recordReader{q: q, add: add}
	r.mappings()
	r.staged()
	r.launches()
	switch {
	case r.unnamed != "":
		return sessions, r.unnamed
	case r.unplaced != "":
		return sessions, r.unplaced
	case r.found == 0 || q.recordsGone:
		return sessions, r.damaged
	}
	return sessions, ""
}

// recordReader looks through the workspace's records for the sessions of q's
// instance.
type recordReader struct {
	q   OpenQuestion
	add func(recordedSession)
	// found counts the sessions the records name for the instance.
	found int
	// unnamed is a record of the instance that doesn't give its session.
	unnamed string
	// damaged is a record that can't be read and may be of the instance. It
	// counts only while no other names a session of it.
	damaged string
	// unplaced is a damaged session record that is of the instance or that
	// nobody can place. It counts whatever other records say.
	unplaced string
}

func (r *recordReader) name(s recordedSession) {
	r.found++
	r.add(s)
}

func (r *recordReader) mayName(why string) {
	if r.damaged == "" {
		r.damaged = why
	}
}

// gone reports whether q's instance isn't there any more.
func (r *recordReader) gone() bool {
	_, err := os.Lstat(r.q.Instance)
	return errors.Is(err, fs.ErrNotExist)
}

// ForceDestroyStep is the command that removes the instance of a document
// session whose id niwa doesn't know: discard refuses one, and a pass keeps it.
func ForceDestroyStep(instance string) string {
	return "niwa destroy --force " + removal.ScrubEvidence(filepath.Base(instance), 200) + " from the workspace root, which deletes unpushed work in it too"
}

// at reports whether a record's path is the instance's, through links and in
// any letter case the disk takes for the same. A path that can't be compared
// may be.
func (r *recordReader) at(recorded string) (bool, error) {
	if !filepath.IsAbs(recorded) {
		return false, errors.New("it gives no full instance path")
	}
	if r.gone() {
		return sameGoneFolder(recorded, r.q.Instance)
	}
	return sameFolder(recorded, r.q.Instance)
}

// mayNameOf is mayName for a staged or a launch record, which name only the
// instances a dispatch or a watch pass makes.
func (r *recordReader) mayNameOf(record string, err error) {
	if IsDispatchInstanceName(filepath.Base(r.q.Instance)) {
		r.mayName(unusableRecord(record, err))
	}
}

func unusableRecord(record string, err error) string {
	return "repair or remove " + removal.ScrubEvidence(record, 400) + ", which may name a session of it and can't be used: " +
		removal.ScrubEvidence(err.Error(), 400)
}

func (r *recordReader) mappings() {
	mappings, unread, err := workspace.ReadSessionStore(r.q.Root)
	if err != nil {
		if r.q.storeFailed != nil {
			r.q.storeFailed()
		}
		r.mayName("the workspace's session records can't be read: " + removal.ScrubEvidence(err.Error(), 400))
		return
	}
	for _, m := range mappings {
		// One whose path couldn't be resolved is UnplacedMapping's.
		if m.PathUnread != "" || m.InstancePath == "" {
			continue
		}
		at, err := r.at(m.InstancePath)
		if err != nil {
			r.mayName(unusableRecord("session mapping "+m.SessionID, err))
		}
		if !at {
			continue
		}
		s := recordedSession{OpenSession: OpenSession{ID: m.SessionID}, claude: ObservedAgentMapping(m.Agent)}
		if s.claude {
			s.ShortID = m.Handle
		}
		r.name(s)
	}
	if why := UnplacedMapping(mappings, r.q.Instance); why != "" {
		r.mayName(why)
	}
	if why := anyDamagedWhy(mappings, unread); why != "" {
		r.mayName(why)
	}
	r.unplaced = damagedWhy(mappings, unread, r.q.Instance, anywhereInPass)
}

func (r *recordReader) staged() {
	handles, err := watch.ListStagedHandles(r.q.Root)
	if err != nil {
		r.mayNameOf("the workspace's staged records", err)
		return
	}
	for _, handle := range handles {
		rec, err := watch.LoadStagedRecord(r.q.Root, handle)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		record := "staged record " + handle
		if err != nil {
			r.mayNameOf(record, err)
			continue
		}
		at, err := r.at(rec.InstancePath)
		if err != nil {
			r.mayNameOf(record, err)
		}
		switch {
		case !at:
		case workspace.ValidSessionID(rec.SessionID):
			r.name(recordedSession{OpenSession: OpenSession{ID: rec.SessionID, ShortID: rec.ShortID}, claude: true})
		case rec.Kind == watch.RecordKindDocument && !rec.Launched && !r.jobMayBeThere():
			// Its staging was cut short before a session started.
		case r.gone() && !r.q.recordsGone:
			// Nothing of the review is left to remove but its records, and
			// nobody could ever tell about its session.
		case handle == r.q.Unnamed && rec.SessionID == "" && rec.Kind != watch.RecordKindDocument:
		default:
			way := "niwa watch discard " + removal.ScrubEvidence(handle, 400)
			if rec.Kind == watch.RecordKindDocument {
				way = ForceDestroyStep(r.q.Instance)
			}
			r.unnamed = removal.ScrubEvidence(record, 400) + " is of it and doesn't give its session's id; once nobody uses that session, a person can run " + way
		}
	}
}

// jobMayBeThere reports whether a job of Claude Code works in the instance, or
// that can't be told.
func (r *recordReader) jobMayBeThere() bool {
	if _, err := os.ReadDir(r.q.JobsDir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return InstanceHasLiveJob(r.q.JobsDir, r.q.Instance)
}

// launches adds the sessions of the instance's launch records. A launch record
// outlives its instance, so where the instance gives its own dispatch id only
// the record of that dispatch counts. Without one, every record that names an
// instance of this name does.
func (r *recordReader) launches() {
	named := func(rec workspace.LaunchRecord) {
		s := recordedSession{OpenSession: OpenSession{ID: rec.SessionID}, claude: ObservedAgentMapping(rec.Agent)}
		if authority.ValidDispatchID(rec.DispatchID) {
			s.dispatchID = rec.DispatchID
		}
		r.name(s)
	}
	if id := dispatchOf(r.q.Instance); id != "" {
		rec, err := workspace.ReadLaunchRecordChecked(r.q.Root, id)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			r.mayNameOf("launch record "+id, err)
		default:
			named(rec)
		}
		return
	}
	entries, err := workspace.ListLaunchRecords(r.q.Root)
	if err != nil {
		r.mayNameOf("the workspace's launch records", err)
		return
	}
	name := filepath.Base(canonicalInstance(r.q.Instance))
	for _, e := range entries {
		switch {
		case e.Err != nil:
			r.mayNameOf("launch record "+e.Name, e.Err)
		case strings.EqualFold(e.Record.InstanceName, name):
			named(e.Record)
		}
	}
}

// openUntold is the answer when why keeps niwa from telling whether a session is
// open. It starts with the reason word, as a held session's does, and callers
// tell such an answer from a registered hold by that word.
func openUntold(why string) KeepWhy {
	return FailedWhy(sessionhold.ReasonOpenElsewhereUnknown + ": " + why)
}

// processHold is a's reason to keep the session id, or an empty one. What a
// person does about it comes first, since some callers cut the reason at 200
// characters. It never shows a command line.
func processHold(jobsDir, id string, a sessionhold.Answer) KeepWhy {
	switch a.State {
	case sessionhold.NotHeld:
		return KeepWhy{}
	case sessionhold.Held:
		return HeldWhy(fmt.Sprintf("%s: quit pid %d (%s), which has session %s open",
			sessionhold.ReasonOpenElsewhere, a.Holder.PID, holderWords(*a.Holder), id))
	}
	return openUntold(untoldStep(jobsDir, a) + ", so whether another program has session " + id + " open can't be told")
}

// holderWords describes the holder's process. Its fields are cleaned by
// sessionhold.
func holderWords(h sessionhold.Holder) string {
	words := "a program"
	if h.Kind == sessionhold.KindTerminal {
		words = "a terminal"
	}
	if h.Entrypoint != "" && h.Kind != sessionhold.KindTerminal {
		words += ", " + h.Entrypoint
	}
	if h.Program != "" {
		words += ", started by " + h.Program
	}
	if !h.Since.IsZero() {
		words += ", since " + h.Since.Local().Format("2006-01-02 15:04")
	}
	return words
}

// untoldStep says what kept the read from telling, and what to do about it.
func untoldStep(jobsDir string, a sessionhold.Answer) string {
	sessions := sessionsDirOf(jobsDir)
	switch a.Cause {
	case sessionhold.CauseRecordUnusable:
		if a.RecordPID != 0 {
			return fmt.Sprintf("check what pid %d is, and quit it if it runs Claude Code: its record in %s can't be used", a.RecordPID, sessions)
		}
		if a.RecordFile == "" {
			return "a file in " + sessions + " is no record of a process and has a name that can't be shown; move it out"
		}
		return "move " + filepath.Join(sessions, a.RecordFile) + " out of its folder or delete it: it is no record of a process"
	case sessionhold.CauseJobEntryUnreadable:
		return jobEntryStep(jobsDir, a.JobEntry)
	case sessionhold.CauseRecordsMissing:
		return "Claude Code's folder " + sessions + " is missing; check that CLAUDE_CONFIG_DIR is the one Claude Code runs with"
	case sessionhold.CauseRecordsUnreadable:
		if jobsDir == "" {
			return "Claude Code's own folder can't be worked out"
		}
		return "make " + sessions + " and " + jobsDir + " readable"
	case sessionhold.CauseSystemUnsupported:
		return "niwa can't read the processes of this system"
	case sessionhold.CauseNiwaRecordUnusable:
		return "niwa's own record gives no session id that can be used"
	}
	return "Claude Code's records couldn't be read"
}

// jobEntryMayGo is when a job entry may go. The entry can be what tells niwa that a
// session it stopped is still owed a wake.
const jobEntryMayGo = "only once nobody uses its session, its work is over and niwa owes it no wake, and leave it when unsure (see niwa's guide held-sessions.md)"

// jobEntryStep says what to do about the job entry at fault. Some callers add what
// niwa can't tell because of it.
func jobEntryStep(jobsDir, entry string) string {
	if entry == "" {
		return "a job entry in " + jobsDir + " can't be used and has a name that can't be shown; clear it " + jobEntryMayGo
	}
	return "clear the job entry " + filepath.Join(jobsDir, entry) + " " + jobEntryMayGo + ": it can't be used, or disagrees with another"
}
