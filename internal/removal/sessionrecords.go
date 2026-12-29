package removal

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/jobstate"
)

// This file reads the record an agent writes when a session starts: the one
// that says which session it is and which directory it was started in. The
// liveness reading (liveness.go) asks whether a mapped session still exists
// before an instance it lives in is reclaimed, and package cli's dispatch
// capture correlates a just-launched worker to the unique instance directory
// it was given through the same reader.
//
// It is one reader, not one per agent. What differs between agents is where the
// records sit, how deeply they are nested, whether a record is a whole file or
// the first line of one, and which field names carry the two values -- and all
// of that is declared in the agent's agentplan.SessionRecords rather than
// written here. What does not differ is the part that is easy to get subtly
// wrong: normalizing both sides of a path comparison, refusing to guess when
// two records claim the same directory, and treating a record whose id has not
// appeared yet as absent rather than as a match.
//
// Nothing in this file names an agent, and it must stay that way.

// SessionRecord is one decoded record from an agent's store.
type SessionRecord struct {
	// Handle is the user-facing string for this session: what a developer
	// types after the agent's own management verbs, and what niwa's resume
	// passes. It is the session id for some agents and the name of the
	// directory the record sits in for others; which one is the agent's
	// declaration, not this reader's choice.
	Handle string

	// ID is the session id as recorded. It may be empty on a record the agent
	// has created but not yet filled in, which is a state the caller must
	// treat as "not ready" rather than as "no session".
	ID string

	// Cwd is the working directory the session was started in, exactly as
	// recorded. Callers normalize before comparing.
	Cwd string

	// Touched is when the record file was last written. For a store whose
	// records are the session's own transcript it moves every time the session
	// is worked in, including on a resume, and stops for good when the session
	// ends -- which is what lets a caller tell a session nobody came back to
	// from one that is merely between turns.
	//
	// It is meaningless for a store that rewrites its records for reasons of
	// its own, so only an agent declaring LivenessRecordActivity has said this
	// is safe to read.
	Touched time.Time
}

// RecordStoreRoot resolves the directory an agent keeps its session records
// under. An agent that lets the developer relocate its own state directory is
// honored first; otherwise the records sit at the declared path under home.
//
// home and lookupEnv are parameters rather than direct reads so the whole path
// is offline-testable. An empty home with no environment override yields an
// empty root, which every caller treats as "no records" rather than as an
// error -- without a home directory there is no evidence either way, and a
// reader with no evidence must not answer.
//
// An override that is set but not an absolute path also yields an empty root,
// never the default under home: see HomeOverrideRefused.
//
// The agent's own directory comes from agentplan's AgentDir, the one rule
// every reader of an agent's files resolves through.
func RecordStoreRoot(r agentplan.SessionRecords, home string, lookupEnv func(string) string) string {
	dir := r.AgentDir(home, lookupEnv)
	if dir == "" {
		return ""
	}
	// The override replaces the agent's own directory under home -- the
	// first component -- and everything below it is unchanged.
	return filepath.Join(append([]string{dir}, r.HomePath[1:]...)...)
}

// WriterLockDir resolves the directory an agent keeps its per-session advisory
// locks in. It is a sibling of the record store rather than a child, so it
// replaces everything below the agent's own directory under home instead of
// hanging off the record path.
//
// An agent that declares no lock directory yields an empty string, which the
// caller reads as "this agent takes no such lock" rather than as a path to try.
// An override that is set but not an absolute path yields an empty string too,
// as it does for RecordStoreRoot, and the activity rule reads that as unknown.
func WriterLockDir(r agentplan.SessionRecords, home string, lookupEnv func(string) string) string {
	if len(r.WriterLockPath) == 0 {
		return ""
	}
	dir := r.AgentDir(home, lookupEnv)
	if dir == "" {
		return ""
	}
	return filepath.Join(append([]string{dir}, r.WriterLockPath...)...)
}

// HomeOverrideRefused reports whether the variable an agent relocates its own
// state directory with is set, read through lookupEnv, to a value that isn't
// an absolute path. A value starting with "~" counts: nothing expands it.
//
// Such a value is refused rather than resolved. Taken as given it would
// resolve against niwa's own working directory, which names nothing the agent
// wrote, and falling back to the default directory under home would be worse:
// a liveness reader would find no record there for a session living elsewhere
// and take it for gone. RecordStoreRoot and WriterLockDir return "" for it,
// and every reader of those reads "" as "can't tell". The rule itself is
// agentplan's SessionRecords.HomeOverrideRefused.
func HomeOverrideRefused(r agentplan.SessionRecords, lookupEnv func(string) string) bool {
	return r.HomeOverrideRefused(lookupEnv)
}

// StoreRootUnresolved says why RecordStoreRoot can't name an agent's record
// store, or returns "" when it can or when the agent declares no store. A
// caller whose answer decides whether something is removed, stopped or marked
// gone uses this to refuse or spare instead of reading an empty root as an
// empty store.
func StoreRootUnresolved(r agentplan.SessionRecords, home string, lookupEnv func(string) string) string {
	if len(r.HomePath) == 0 || RecordStoreRoot(r, home, lookupEnv) != "" {
		return ""
	}
	if HomeOverrideRefused(r, lookupEnv) {
		return fmt.Sprintf("%s is set to a path that isn't absolute, so niwa can't find the agent's session records", r.HomeEnv)
	}
	return "the home directory can't be resolved, so niwa can't find the agent's session records"
}

// RecordActivityLive answers, for an agent whose records are never removed,
// whether one of them still belongs to a session somebody is using.
//
// Two questions in a deliberate order. First, has the record been written to
// within the grace period -- a plain stat, no side effects. Only if it has not
// is the writer lock probed, and that order is what keeps the probe both rare
// and safe: acquiring the lock even for the instant this takes could, in
// principle, collide with the agent's own attempt and make a concurrent resume
// fail with a store conflict. Confining it to sessions nobody has touched in
// hours makes that collision vanishingly unlikely, where probing on every sweep
// would keep rolling the dice against live sessions.
//
// known is false when neither question could be answered. A caller that cannot
// tell must spare, for the same reason it always has: sparing an instance
// nobody is using costs a directory, and the other mistake costs the work in
// it.
func RecordActivityLive(r agentplan.SessionRecords, rec SessionRecord, home string, lookupEnv func(string) string, now time.Time, grace time.Duration) (live bool, known bool) {
	if rec.Touched.IsZero() {
		// The record decoded but would not stat. That is strange enough that
		// guessing either way is worse than declining.
		return false, false
	}
	if now.Sub(rec.Touched) < grace {
		return true, true
	}

	dir := WriterLockDir(r, home, lookupEnv)
	if dir == "" {
		return false, false
	}
	// The id is a path component here, and it came out of a JSON file niwa did
	// not write -- the agent's own record store, which anything on the host can
	// leave a file in. Validating it before joining is what keeps a record
	// carrying "../.." from turning this probe into an open on a file outside
	// the lock directory. It is the same check the capture path applies before
	// trusting an id, so a record that fails it was never one this build would
	// have acted on anyway.
	if !jobstate.ValidSessionID(rec.ID) {
		return false, false
	}
	held, ok := WriterLockHeld(filepath.Join(dir, rec.ID+r.WriterLockSuffix))
	if !ok {
		return false, false
	}
	// A held lock is a writer attached right now, whatever the record's age
	// says: a single turn can run far longer than the grace period without
	// appending anything, and reclaiming an instance out from under it is
	// exactly the failure this whole rule exists to prevent.
	return held, true
}

// ScanSessionRecords walks root to the depth the records declare and decodes
// every record it finds there.
//
// A root that does not exist yields no records and no error: the agent may not
// have written anything yet, which is the ordinary state during the poll right
// after a launch. Any other read failure is an error, because a store that
// exists and cannot be read is not the same as a store with nothing in it. An
// individual record that will not open or will not decode is skipped, so one
// half-written file cannot hide every other session on the host.
func ScanSessionRecords(root string, r agentplan.SessionRecords) ([]SessionRecord, error) {
	var out []SessionRecord
	err := WalkRecordFiles(root, r, func(f RecordFile) {
		if f.Decoded {
			out = append(out, f.Record)
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RecordFile is one file found where an agent keeps its session records,
// whether or not a record could be made of it.
type RecordFile struct {
	Path string
	// Data is what the record is decoded from, and Read is false when it
	// couldn't be read.
	Data []byte
	Read bool
	// Record is set when Decoded is.
	Record  SessionRecord
	Decoded bool
}

// WalkRecordFiles is ScanSessionRecords for a caller that also has to know of
// the files no record can be made of: visit gets every record file that is
// there, the ones that won't open or won't decode included. A file that isn't
// there, in a session's directory without a record yet, isn't visited.
func WalkRecordFiles(root string, r agentplan.SessionRecords, visit func(RecordFile)) error {
	if root == "" {
		return nil
	}
	dirs, err := Descend(root, r.Depth)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		paths := []string{filepath.Join(dir, r.FileName)}
		if r.FileName == "" {
			paths, err = filepath.Glob(filepath.Join(dir, r.FileGlob))
			if err != nil {
				// A malformed glob is a defect in the declaration, not a
				// condition of the store, so it is worth surfacing rather than
				// skipping.
				return fmt.Errorf("matching session records under %s: %w", dir, err)
			}
		}
		for _, path := range paths {
			f := RecordFile{Path: path}
			f.Data, err = readRecordBytes(path, r.FirstLineOnly)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if f.Read = err == nil; f.Read {
				f.Record, f.Decoded = decodeSessionRecord(path, f.Data, r)
			}
			if f.Decoded {
				f.Record = WithHandle(f.Record, dir, r)
			}
			visit(f)
		}
	}
	return nil
}

// WithHandle fills in a record's user-facing handle from what the agent
// declares its handle to be. A record-directory handle is the actual name on
// disk and never a slice of the id, which keeps it right if an agent ever stops
// deriving one from the other.
func WithHandle(rec SessionRecord, dir string, r agentplan.SessionRecords) SessionRecord {
	switch r.Handle {
	case agentplan.HandleRecordDir:
		rec.Handle = filepath.Base(dir)
	case agentplan.HandleSessionID:
		rec.Handle = rec.ID
	}
	return rec
}

// Descend returns every directory exactly depth levels below root, or root
// itself at depth zero. A missing directory anywhere in the walk contributes
// nothing rather than failing: the record stores are grown by the agent as it
// goes, so a level that does not exist yet is an ordinary state.
func Descend(root string, depth int) ([]string, error) {
	if depth <= 0 {
		if _, err := os.Stat(root); err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("reading session record store %s: %w", root, err)
		}
		return []string{root}, nil
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading session record store %s: %w", root, err)
	}

	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		below, err := Descend(filepath.Join(root, e.Name()), depth-1)
		if err != nil {
			return nil, err
		}
		out = append(out, below...)
	}
	return out, nil
}

// decodeSessionRecord pulls the two declared fields out of data, read from the
// record file at path. ok is false on any parse failure, and on a record that
// carries no working directory at all -- a record that cannot say where its
// session started is one no caller here can use.
func decodeSessionRecord(path string, data []byte, r agentplan.SessionRecords) (SessionRecord, bool) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return SessionRecord{}, false
	}
	cwd := StringAt(doc, r.CwdPath)
	if cwd == "" {
		return SessionRecord{}, false
	}
	// A record that will not stat still decodes: the fields above are what
	// every caller needs, and only the activity rule reads the timestamp. That
	// rule reads the zero value as no evidence and declines to answer, rather
	// than as a very old record it would then be free to reclaim.
	var touched time.Time
	if info, err := os.Stat(path); err == nil {
		touched = info.ModTime()
	}
	return SessionRecord{ID: StringAt(doc, r.IDPath), Cwd: cwd, Touched: touched}, true
}

// readRecordBytes returns the JSON document at path: the whole file, or its
// first line for a store whose records are one session's transcript with its
// metadata on line one. Reading the whole of such a file would read an entire
// conversation to learn two fields.
func readRecordBytes(path string, firstLineOnly bool) ([]byte, error) {
	if !firstLineOnly {
		return os.ReadFile(path)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	// A metadata line can carry a whole system prompt, which is far past the
	// default 64 KiB scanner limit is comfortable with but nowhere near this
	// bound. A line longer than this is not a record niwa wrote against.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !scanner.Scan() {
		return nil, fmt.Errorf("reading the first line of %s: %w", path, cmp.Or(scanner.Err(), io.EOF))
	}
	return scanner.Bytes(), nil
}

// StringAt walks a decoded document down a field path and returns the string
// at the end of it, or "" for a path that is absent or does not end in a
// string. An absent field is not an error here: records are undocumented files
// written by somebody else's tool, so every reader fails safe on a miss.
func StringAt(doc map[string]any, path []string) string {
	var cur any = doc
	for _, key := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = obj[key]
		if !ok {
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}

// RecordForInstance finds the record belonging to sessionID, confirming it was
// started in the instance directory.
//
// Both halves are load-bearing, and the id half is the one that is easy to
// leave out. The dispatch capture identifies a session by working directory
// alone, which is sound there because it has just created a directory nothing
// else was using and is asking which session appeared in it. The reaper asks
// the opposite question -- is *this* session, the one the mapping names, still
// being worked in -- and a directory can hold more than one session's record by
// the time it is asked. Somebody opening a reclaimed-looking instance to see
// what is in it starts a second one. Matching on the directory alone would
// answer about whichever record turned up and report it as the mapped
// session's fate.
//
// A record for the mapped session that is not rooted in its own instance is no
// match either. That is a mapping and a store disagreeing about where the
// session ran, and the caller reads no match as a question it cannot answer
// rather than as a session it may reclaim.
func RecordForInstance(r agentplan.SessionRecords, home string, lookupEnv func(string) string, instancePath, sessionID string) (SessionRecord, bool) {
	if instancePath == "" || !jobstate.ValidSessionID(sessionID) {
		return SessionRecord{}, false
	}
	records, err := ScanSessionRecords(RecordStoreRoot(r, home, lookupEnv), r)
	if err != nil {
		return SessionRecord{}, false
	}
	instance := NormalizePath(instancePath)
	for _, rec := range records {
		if rec.ID != sessionID {
			continue
		}
		if NormalizePath(rec.Cwd) != instance {
			continue
		}
		return rec, true
	}
	return SessionRecord{}, false
}

// InstanceHasRecordedSession reports whether any agent niwa can launch has a
// session record whose working directory is at or under instancePath.
//
// It is the agent-neutral half of the reaper's mapping-independent guard. The
// other half reads one agent's harness job state directly, which was the whole
// story while niwa launched one agent; it is not any more. A worker started
// detached survives a niwa that dies before writing the mapping, and the
// instance it is working in is then unmapped -- which is precisely the case the
// name-and-age backstop acts on. A guard that reads one agent's store would
// find nothing, and the backstop would destroy the directory a live worker is
// working in.
//
// What "still there" means is the launching agent's own declaration rather
// than a rule written here, which is what keeps this one guard rather than one
// per agent.
//
// An agent whose store niwa can't find -- its home override set to a path
// that isn't absolute, or no home directory -- is spared with a reason to
// print: that is a store niwa can't read, not one with nothing in it.
//
// An agent that removes a session's record when the session is deleted is
// answered by presence: the sparing tracks the session and ends when it does.
// An agent that never removes one cannot be answered that way -- presence would
// mean yes from the first worker that ran in the instance until somebody
// removed it by hand -- so it is answered by activity instead: a record nobody
// has appended to for longer than the grace period, with no writer holding its
// lock, belongs to a session nobody came back to, and the instance stops being
// spared. An agent that declares neither is spared with a reason to print,
// because a sweep that silently stops reclaiming a whole class of instance is
// indistinguishable from one that is working.
//
// The activity rule is what the background-dispatch design deferred, and it is
// deliberately not the shape that design predicted. It expected a process-level
// check -- whether any live process has a working directory inside the instance
// -- and named portability beyond Linux as the open question. The lock the
// agent already takes answers a narrower question better: it is one path rather
// than a scan of every process, it says whether a writer is attached to this
// session rather than whether anything at all is running here, and flock is
// available wherever niwa runs. The removal rule's process check (procs.go)
// came later and runs beside this one; it still catches one thing this does
// not: a worker whose harness state went missing, which no agent's own
// bookkeeping can report.
//
// reason is empty when the sparing ends on its own, because there is nothing
// worth telling a developer about an instance that will be reclaimed without
// them; it carries the permanent case's explanation otherwise.
func InstanceHasRecordedSession(home string, lookupEnv func(string) string, grace time.Duration, instancePath string, now time.Time) (reason string, found bool) {
	return InstanceHasRecordedSessionBesides(home, lookupEnv, grace, instancePath, now, nil)
}

// InstanceHasRecordedSessionBesides is InstanceHasRecordedSession with the
// records of the sessions in own left out: a stopped unit's own sessions
// still have their records, and only another session's record spares it. A
// record is one of own when its recorded id is, or, with no id recorded,
// when its handle is the start of one.
func InstanceHasRecordedSessionBesides(home string, lookupEnv func(string) string, grace time.Duration, instancePath string, now time.Time, own []string) (reason string, found bool) {
	if instancePath == "" {
		return "", false
	}
	instance := NormalizePath(instancePath)

	for _, ag := range agentplan.LaunchableAgents() {
		spec, ok := agentplan.For(ag).LaunchSpec()
		if !ok {
			continue
		}
		if why := StoreRootUnresolved(spec.Records, home, lookupEnv); why != "" {
			// A store niwa can't find is not an empty one. Reading it as
			// empty would let every caller of this guard -- the backstop, the
			// pass's rooted-worker check, a stopped unit's reread -- go on to
			// remove or mark an instance a worker of this agent may be in.
			return fmt.Sprintf("a %s worker may have been started in it, and %s", ag, why), true
		}
		records, err := ScanSessionRecords(RecordStoreRoot(spec.Records, home, lookupEnv), spec.Records)
		if err != nil {
			// An unreadable store is no evidence either way, and this guard
			// only ever spares, so no evidence means it does not spare here --
			// the caller's other gates still apply.
			continue
		}
		for _, rec := range records {
			if !PathWithin(NormalizePath(rec.Cwd), instance) {
				continue
			}
			if len(own) > 0 && jobOfAny(rec.Handle, rec.ID, own) {
				continue
			}
			switch spec.Records.Liveness {
			case agentplan.LivenessRecordPresence:
				return "", true
			case agentplan.LivenessRecordActivity:
				live, known := RecordActivityLive(spec.Records, rec, home, lookupEnv, now, grace)
				if !known {
					return fmt.Sprintf("a %s session was started in it, and niwa could not read whether that session is still being worked in", ag), true
				}
				if live {
					// Temporary, and it ends without anybody doing anything,
					// so there is nothing here a developer needs told.
					return "", true
				}
				// Worked in once, not since, and nothing is writing to it now.
				// Another record may still speak for this instance, so keep
				// looking rather than answering for the whole store.
				continue
			default:
				return fmt.Sprintf("a %s session was started in it, and %s never removes a session's record, so niwa cannot tell whether that worker is still running", ag, ag), true
			}
		}
	}
	return "", false
}

// NormalizePath is path's canonical form (filelock.CanonicalPath), so two
// spellings of the same directory compare equal. A path that doesn't exist, a
// stale record's working directory, say, is resolved as far as it does, which
// still places a deleted directory inside the instance it was in. A relative
// or empty path names no directory niwa can place and is only cleaned, so it
// never reads as niwa's own working directory.
func NormalizePath(path string) string {
	if !filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filelock.CanonicalPath(path)
}

// PathWithin reports whether path is at or below base. Both are expected to be
// cleaned absolute paths. It matches an exact equality and a true descendant
// (base + separator prefix), so "/a/binstance" is NOT treated as within "/a/b".
func PathWithin(path, base string) bool {
	if path == base {
		return true
	}
	return strings.HasPrefix(path, base+string(os.PathSeparator))
}
