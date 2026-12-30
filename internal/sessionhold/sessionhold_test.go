package sessionhold

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
)

const (
	sid    = "aaaaaaaa-1111-4111-8111-111111111111"
	second = "bbbbbbbb-2222-4222-8222-222222222222"
	other  = "cccccccc-3333-4333-8333-333333333333"
	third  = "dddddddd-4444-4444-8444-444444444444"
)

// fixture is one Claude Code folder with a job entry for sid in it, and two
// instances.
type fixture struct {
	t        *testing.T
	c        Config
	one, two string
	// works is where WorkingDir says a process works.
	works map[int]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	f := &fixture{t: t, one: filepath.Join(home, "one"), two: filepath.Join(home, "two"), works: map[int]string{}}
	f.c = Config{
		SessionsDir: filepath.Join(home, "sessions"),
		JobsDir:     filepath.Join(home, "jobs"),
		WorkingDir: func(pid int) (string, error) {
			if dir, ok := f.works[pid]; ok {
				return dir, nil
			}
			return "", errors.New("can't be told")
		},
		InstanceOf: func(dir string) string {
			for _, in := range []string{f.one, f.two} {
				if dir == in || strings.HasPrefix(dir, in+"/") {
					return in
				}
			}
			return ""
		},
	}
	for _, dir := range []string{f.c.SessionsDir, f.c.JobsDir, f.one, f.two} {
		f.mkdir(dir)
	}
	f.job(sid[:8], map[string]any{"sessionId": sid})
	return f
}

func (f *fixture) mkdir(dir string) {
	f.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(path string, v any) {
	f.t.Helper()
	data, isText := v.(string)
	if !isText {
		b, err := json.Marshal(v)
		if err != nil {
			f.t.Fatal(err)
		}
		data = string(b)
	}
	f.mkdir(filepath.Dir(path))
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) job(name string, v any) {
	f.t.Helper()
	f.write(filepath.Join(f.c.JobsDir, name, "state.json"), v)
}

// record writes a process record under the name <pid>.json and returns its path.
func (f *fixture) record(pid int, v any) string {
	f.t.Helper()
	path := filepath.Join(f.c.SessionsDir, fmt.Sprintf("%d.json", pid))
	f.write(path, v)
	return path
}

// start starts a real process with a record of its own.
func (f *fixture) start(session, kind, entrypoint, dir string) *holderstub.Process {
	f.t.Helper()
	p, err := holderstub.Start(holderstub.Holder{
		SessionsDir: f.c.SessionsDir, Session: session, Kind: kind, Entrypoint: entrypoint, Dir: dir,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(p.End)
	return p
}

func (f *fixture) read() *Snapshot { return Read(f.c) }

// mine is a good record's fields for this test's own process.
func mine(t *testing.T, session, kind string) map[string]any {
	t.Helper()
	info, err := callerplace.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"sessionId": session, "kind": kind, "entrypoint": "cli", "procStart": wallText(t, info.Start)}
}

func wallText(t *testing.T, start uint64) string {
	t.Helper()
	at, ok := callerplace.ProcStartWall(start)
	if !ok {
		t.Fatal("no wall time for a process's start")
	}
	return at.Format("Mon Jan _2 15:04:05 2006")
}

func with(m map[string]any, key string, v any) map[string]any {
	if v == nil {
		delete(m, key)
	} else {
		m[key] = v
	}
	return m
}

var (
	notHeld  = Answer{State: NotHeld}
	unusable = func(pid int) Answer { return Answer{Cause: CauseRecordUnusable, RecordPID: pid} }
	cant     = func(cause string) Answer { return Answer{Cause: cause} }
	badJob   = func(name string) Answer { return Answer{Cause: CauseJobEntryUnreadable, JobEntry: name} }
)

// both checks that Of, with no short id, and ForRemoval give want.
func both(t *testing.T, s *Snapshot, ids []string, instance string, want Answer) {
	t.Helper()
	if got := s.Of(ids, "", instance); !reflect.DeepEqual(got, want) {
		t.Errorf("Of(%v) = %+v, want %+v", ids, got, want)
	}
	if got := s.ForRemoval(ids, "", instance); !reflect.DeepEqual(got, want) {
		t.Errorf("ForRemoval(%v) = %+v, want %+v", ids, got, want)
	}
}

func TestZeroAnswerIsCantTell(t *testing.T) {
	var a Answer
	if a.State != Unknown || a.State.String() != "unknown" || a.Reason() != "open-elsewhere-unknown" {
		t.Errorf("the zero Answer reads as %v, %q", a.State, a.Reason())
	}
	var s *Snapshot
	both(t, s, []string{sid}, "", Answer{})
	both(t, &Snapshot{}, []string{sid}, "", Answer{})
	if !s.NotOurs(1, nil) || !(&Snapshot{}).NotOurs(1, nil) {
		t.Error("with no read, a process is taken for niwa's own")
	}
}

func TestPublishedWords(t *testing.T) {
	for _, tc := range []struct {
		state        State
		word, reason string
	}{{Held, "yes", "open-elsewhere"}, {NotHeld, "no", ""}, {Unknown, "unknown", "open-elsewhere-unknown"}} {
		if got := tc.state.String(); got != tc.word {
			t.Errorf("state %d is published as %q, want %q", tc.state, got, tc.word)
		}
		if got := (Answer{State: tc.state}).Reason(); got != tc.reason {
			t.Errorf("the reason for %s is %q, want %q", tc.word, got, tc.reason)
		}
	}
}

func TestHeldSession(t *testing.T) {
	f := newFixture(t)
	p := f.start(sid, "interactive", "sdk-ts", f.two)
	info, err := callerplace.ReadProc(p.PID)
	if err != nil {
		t.Fatal(err)
	}
	since, _ := callerplace.ProcStartWall(info.Start)
	self, err := callerplace.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	s := f.read()
	both(t, s, []string{sid}, f.one, Answer{State: Held, Holder: &Holder{
		PID: p.PID, Kind: "program", Entrypoint: "sdk-ts", Since: since, Program: self.Comm,
	}})
	both(t, s, []string{other}, f.two, notHeld)
	if !s.NotOurs(p.PID, []string{sid}) {
		t.Error("the holder is taken for niwa's own process")
	}
	p.End()
	both(t, f.read(), []string{sid}, f.one, notHeld)
}

func TestHolderKinds(t *testing.T) {
	for _, tc := range []struct{ entrypoint, kind, shown string }{
		{"cli", "terminal", "cli"},
		{"claude-desktop", "program", "claude-desktop"},
		{"", "", ""},
		{"odd entry\x1b[31m", "program", ""},
		{strings.Repeat("a", 65), "program", ""},
	} {
		f := newFixture(t)
		f.record(os.Getpid(), with(mine(t, sid, "interactive"), "entrypoint", tc.entrypoint))
		a := f.read().Of([]string{sid}, "", f.one)
		if a.State != Held || a.Holder.Kind != tc.kind || a.Holder.Entrypoint != tc.shown {
			t.Errorf("entry point %q gives %+v, %+v", tc.entrypoint, a, a.Holder)
		}
	}
}

func TestFreeSession(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.c.SessionsDir, "notes.txt"), "not a record")
	f.write(filepath.Join(f.c.SessionsDir, "123.json.tmp"), "not a record")
	s := f.read()
	both(t, s, []string{sid}, f.one, notHeld)
	if s.NotOurs(os.Getpid(), []string{sid}) {
		t.Error("a process with no record is said to have one")
	}
}

func TestOwnWorker(t *testing.T) {
	f := newFixture(t)
	// A worker counts wherever it works.
	worker := f.start(sid, "bg", "cli", f.two)
	s := f.read()
	both(t, s, []string{sid}, f.one, Answer{State: NotHeld, WorkerPID: worker.PID})
	both(t, s, []string{other}, f.one, notHeld)
	if s.NotOurs(worker.PID, []string{other, sid}) {
		t.Error("the worker isn't taken for niwa's own process")
	}
	if !s.NotOurs(worker.PID, []string{other}) {
		t.Error("a worker for another session is taken for this instance's")
	}
}

func TestWorkerBesideAnotherProgram(t *testing.T) {
	f := newFixture(t)
	worker := f.start(sid, "bg", "cli", f.two)
	program := f.start(sid, "interactive", "sdk-ts", f.two)
	s := f.read()
	if got, want := s.Of([]string{sid}, "", f.one), (Answer{State: NotHeld, WorkerPID: worker.PID}); got != want {
		t.Errorf("Of = %+v, want %+v", got, want)
	}
	got := s.ForRemoval([]string{sid}, "", f.one)
	if got.State != Held || got.Holder.PID != program.PID || got.WorkerPID != worker.PID {
		t.Errorf("ForRemoval = %+v (%+v); want held by %d beside worker %d", got, got.Holder, program.PID, worker.PID)
	}
}

// The worker is named beside an answer that can't be given, too.
func TestWorkerBesideAnUnusableRecord(t *testing.T) {
	f := newFixture(t)
	worker := f.start(sid, "bg", "cli", f.two)
	f.record(os.Getpid(), "{")
	s := f.read()
	if got, want := s.Of([]string{sid}, "", f.one), (Answer{State: NotHeld, WorkerPID: worker.PID}); got != want {
		t.Errorf("Of = %+v, want %+v", got, want)
	}
	want := unusable(os.Getpid())
	want.WorkerPID = worker.PID
	if got := s.ForRemoval([]string{sid}, "", f.one); got != want {
		t.Errorf("ForRemoval = %+v, want %+v", got, want)
	}
}

func TestAttachedTerminal(t *testing.T) {
	f := newFixture(t)
	p := f.start(sid, "interactive", "cli", f.two)
	f.c.Attached = func(pid int, short string) bool {
		if short == "" {
			t.Error("Attached was asked about no short id")
		}
		return pid == p.PID && short == sid[:8]
	}
	s := f.read()
	for _, tc := range []struct {
		short string
		want  State
	}{{sid[:8], NotHeld}, {other[:8], Held}, {"", Held}} {
		if got := s.Of([]string{sid}, tc.short, f.one); got.State != tc.want {
			t.Errorf("Of with short id %q = %v, want %v", tc.short, got.State, tc.want)
		}
		if got := s.ForRemoval([]string{sid}, tc.short, f.one); got.State != tc.want {
			t.Errorf("ForRemoval with short id %q = %v, want %v", tc.short, got.State, tc.want)
		}
	}
	// A real holder beside the terminal still counts.
	q := f.start(sid, "interactive", "sdk-ts", f.two)
	if got := f.read().ForRemoval([]string{sid}, sid[:8], f.one); got.State != Held || got.Holder.PID != q.PID {
		t.Errorf("beside a terminal, ForRemoval = %+v", got)
	}
}

func TestFirstHolderIsNamed(t *testing.T) {
	f := newFixture(t)
	started := map[int]uint64{41: 300, 42: 100, 43: 200}
	stubProcs(t, func(pid int) (callerplace.ProcInfo, error) {
		if start, ok := started[pid]; ok {
			return callerplace.ProcInfo{Start: start}, nil
		}
		return callerplace.ReadProc(pid)
	})
	for pid, start := range started {
		f.record(pid, map[string]any{"sessionId": sid, "kind": "interactive", "procStart": wallText(t, start)})
	}
	if got := f.read().Of([]string{sid}, "", f.one); got.State != Held || got.Holder.PID != 42 {
		t.Errorf("Of = %+v; want the holder that started first, 42", got)
	}
}

func stubProcs(t *testing.T, f func(int) (callerplace.ProcInfo, error)) {
	t.Helper()
	was := readProc
	readProc = f
	t.Cleanup(func() { readProc = was })
}

// A program's name is left out when the parent's number is a later process's.
func TestProgramOfAReusedParent(t *testing.T) {
	for _, tc := range []struct {
		parentStart uint64
		want        string
	}{{50, "Claude"}, {100, "Claude"}, {101, ""}} {
		f := newFixture(t)
		stubProcs(t, func(pid int) (callerplace.ProcInfo, error) {
			switch pid {
			case 41:
				return callerplace.ProcInfo{Start: 100, PPid: 40}, nil
			case 40:
				return callerplace.ProcInfo{Start: tc.parentStart, Comm: "Cla\x1b[31mude"}, nil
			}
			return callerplace.ReadProc(pid)
		})
		f.record(41, map[string]any{"sessionId": sid, "kind": "interactive", "procStart": wallText(t, 100)})
		if got := f.read().Of([]string{sid}, "", f.one); got.State != Held || got.Holder.Program != tc.want {
			t.Errorf("parent started at %d: Of = %+v, %+v; want program %q", tc.parentStart, got, got.Holder, tc.want)
		}
	}
}

func TestBothIDs(t *testing.T) {
	f := newFixture(t)
	f.job(sid[:8], map[string]any{"sessionId": sid, "resumeSessionId": second})
	p := f.start(second, "interactive", "cli", f.two)
	s := f.read()
	// The second id comes from the job entry, or from the caller.
	for _, ids := range [][]string{{sid}, {sid, second}, {second}, {sid, ""}} {
		if got := s.Of(ids, "", f.one); got.State != Held || got.Holder.PID != p.PID {
			t.Errorf("Of(%v) = %+v; want held by %d", ids, got, p.PID)
		}
	}
	p.End()
	worker := f.start(second, "bg", "cli", f.two)
	s = f.read()
	both(t, s, []string{sid}, f.one, Answer{State: NotHeld, WorkerPID: worker.PID})
	if s.NotOurs(worker.PID, []string{sid}) {
		t.Error("a worker under the second id isn't taken for niwa's own")
	}
}

// A session resumed twice, each time as a new job, is looked for under all of
// its ids.
func TestSecondIDOfTheSecondID(t *testing.T) {
	f := newFixture(t)
	f.job(sid[:8], map[string]any{"sessionId": sid, "resumeSessionId": second})
	f.job(second[:8], map[string]any{"sessionId": second, "resumeSessionId": third})
	p := f.start(third, "interactive", "cli", f.two)
	if got := f.read().Of([]string{sid}, "", f.one); got.State != Held || got.Holder.PID != p.PID {
		t.Errorf("Of = %+v; want held by %d", got, p.PID)
	}
}

func TestJobEntries(t *testing.T) {
	resumed := func(id string) map[string]any { return map[string]any{"sessionId": sid, "resumeSessionId": id} }
	for name, tc := range map[string]struct {
		set  func(f *fixture)
		want Answer
	}{
		"gone": {func(f *fixture) { os.RemoveAll(filepath.Join(f.c.JobsDir, sid[:8])) }, notHeld},
		"a plain file": {func(f *fixture) {
			dir := filepath.Join(f.c.JobsDir, sid[:8])
			os.RemoveAll(dir)
			f.write(dir, "x")
		}, notHeld},
		"a folder with no state": {func(f *fixture) { os.Remove(filepath.Join(f.c.JobsDir, sid[:8], "state.json")) }, notHeld},
		"no jobs folder":         {func(f *fixture) { os.RemoveAll(f.c.JobsDir) }, notHeld},
		"same second id":         {func(f *fixture) { f.job(sid[:8], resumed(sid)) }, notHeld},
		"two that agree":         {func(f *fixture) { f.job(sid[:8], resumed(second)); f.job(sid, resumed(second)) }, notHeld},
		"two that disagree":      {func(f *fixture) { f.job(sid[:8], resumed(second)); f.job(sid, resumed(third)) }, badJob(sid)},
		"not JSON":               {func(f *fixture) { f.job(sid[:8], "{") }, badJob(sid[:8])},
		"no session id":          {func(f *fixture) { f.job(sid[:8], "{}") }, badJob(sid[:8])},
		"a bad second id":        {func(f *fixture) { f.job(sid[:8], resumed("../x")) }, badJob(sid[:8])},
		"a second id that isn't text": {func(f *fixture) {
			f.job(sid[:8], map[string]any{"sessionId": sid, "resumeSessionId": 7})
		}, badJob(sid[:8])},
		"a symlink to a folder": {func(f *fixture) {
			dir := filepath.Join(f.c.JobsDir, sid[:8])
			os.Rename(dir, filepath.Join(f.one, "moved"))
			os.Symlink(filepath.Join(f.one, "moved"), dir)
		}, badJob(sid[:8])},
		"a symlink to a state": {func(f *fixture) {
			state := filepath.Join(f.c.JobsDir, sid[:8], "state.json")
			os.Rename(state, filepath.Join(f.one, "moved"))
			os.Symlink(filepath.Join(f.one, "moved"), state)
		}, badJob(sid[:8])},
		"over the size limit": {func(f *fixture) {
			f.job(sid[:8], map[string]any{"sessionId": sid, "pad": strings.Repeat("x", 1<<20)})
		}, badJob(sid[:8])},
		"names another session": {func(f *fixture) {
			f.job(sid[:8], map[string]any{"sessionId": other, "resumeSessionId": second})
		}, badJob(sid[:8])},
		// Nothing but its folder's name says that it is another session's.
		"another session's, unreadable":     {func(f *fixture) { f.job(other[:8], "{") }, badJob(other[:8])},
		"another session's, no session id":  {func(f *fixture) { f.job(other[:8], "{}") }, badJob(other[:8])},
		"another session's, a bad first id": {func(f *fixture) { f.job(other[:8], map[string]any{"sessionId": 7}) }, badJob(other[:8])},
		"another session's, a symlink": {func(f *fixture) {
			os.Symlink(f.one, filepath.Join(f.c.JobsDir, other[:8]))
		}, badJob(other[:8])},
		"another session's": {func(f *fixture) {
			f.job(other[:8], map[string]any{"sessionId": other, "resumeSessionId": third})
		}, notHeld},
		"another session's, a bad second id": {func(f *fixture) {
			f.job(other[:8], map[string]any{"sessionId": other, "resumeSessionId": "../x"})
		}, notHeld},
		"another session's, a second id that isn't text": {func(f *fixture) {
			f.job(other[:8], map[string]any{"sessionId": other, "resumeSessionId": 7})
		}, notHeld},
		// The second id is the session's too, and so are the entries that name it.
		"the second id's own": {func(f *fixture) {
			f.job(sid[:8], resumed(second))
			f.job(second[:8], map[string]any{"sessionId": second, "resumeSessionId": second})
		}, notHeld},
		"the second id's own, a bad second id": {func(f *fixture) {
			f.job(sid[:8], resumed(second))
			f.job(second[:8], map[string]any{"sessionId": second, "resumeSessionId": 7})
		}, badJob(second[:8])},
		// Whichever of a session's ids a folder is named for, its entry is the
		// session's.
		"in a folder named for the second id": {func(f *fixture) {
			f.job(second[:8], resumed(second))
		}, notHeld},
		"in folders named for each other's ids": {func(f *fixture) {
			f.job(second[:8], resumed(second))
			f.job(sid[:8], map[string]any{"sessionId": second, "resumeSessionId": second})
		}, notHeld},
		"another session's, in a folder named for the second id": {func(f *fixture) {
			f.job(sid[:8], resumed(second))
			f.job(second[:8], map[string]any{"sessionId": other, "resumeSessionId": other})
		}, badJob(second[:8])},
		"ids that name each other": {func(f *fixture) {
			f.job(sid[:8], resumed(second))
			f.job(second[:8], map[string]any{"sessionId": second, "resumeSessionId": sid})
		}, notHeld},
		"another folder with no state": {func(f *fixture) { f.mkdir(filepath.Join(f.c.JobsDir, other[:8])) }, notHeld},
		"a name with control characters": {func(f *fixture) {
			f.job("odd\x1b[31m\nname\u202e", "{")
		}, badJob("odd name")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tc.set(f)
			both(t, f.read(), []string{sid}, f.one, tc.want)
		})
	}
}

// The entry that would name the second id is damaged, and its folder is named
// for that id: a program that has the session open under it can't be seen.
func TestDamagedEntryNamedForTheSecondID(t *testing.T) {
	for name, set := range map[string]func(f *fixture){
		"beside a good entry": func(*fixture) {},
		"alone":               func(f *fixture) { os.RemoveAll(filepath.Join(f.c.JobsDir, sid[:8])) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			set(f)
			f.job(second[:8], "{")
			f.start(second, "interactive", "cli", f.two)
			s := f.read()
			for _, got := range []Answer{s.Of([]string{sid}, "", f.one), s.ForRemoval([]string{sid}, "", f.one)} {
				if got.State != Unknown || got.Cause != CauseJobEntryUnreadable {
					t.Errorf("the answer is %q (%+v), want can't tell", map[State]string{NotHeld: "not held", Held: "held", Unknown: "can't tell"}[got.State], got)
				}
			}
		})
	}
}

// A damaged entry leaves undecided only what nothing else decides, and it isn't
// named beside another cause.
func TestDamagedEntryBesideOtherAnswers(t *testing.T) {
	f := newFixture(t)
	f.job(other[:8], "{")
	path := f.record(os.Getpid(), with(mine(t, sid, "interactive"), "kind", nil))
	both(t, f.read(), []string{sid}, f.one, unusable(os.Getpid()))
	os.Remove(path)

	worker := f.start(sid, "bg", "cli", f.two)
	s := f.read()
	if got, want := s.Of([]string{sid}, "", f.one), (Answer{State: NotHeld, WorkerPID: worker.PID}); got != want {
		t.Errorf("Of = %+v, want %+v", got, want)
	}
	want := badJob(other[:8])
	want.WorkerPID = worker.PID
	if got := s.ForRemoval([]string{sid}, "", f.one); got != want {
		t.Errorf("ForRemoval = %+v, want %+v", got, want)
	}

	p := f.start(sid, "interactive", "cli", f.two)
	if got := f.read().ForRemoval([]string{sid}, "", f.one); got.State != Held || got.Holder.PID != p.PID || got.JobEntry != "" {
		t.Errorf("ForRemoval = %+v; want held by %d", got, p.PID)
	}
}

// An entry can go between the listing and the read, because its session is being
// removed. That one isn't damaged.
func TestJobEntryThatGoesAway(t *testing.T) {
	f := newFixture(t)
	f.job(other[:8], "{")
	f.job(third[:8], "{")
	dirs, err := os.ReadDir(f.c.JobsDir)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(f.c.JobsDir, other[:8], "state.json"))
	os.RemoveAll(filepath.Join(f.c.JobsDir, third[:8]))
	jobs := readJobs(f.c.JobsDir, dirs)
	if len(jobs) != 1 || jobs[0].session != sid {
		t.Errorf("the entries read are %+v, want only %s's", jobs, sid)
	}
}

// A file another user owns is never used, whatever it says.
func TestFilesOfAnotherUser(t *testing.T) {
	was := getuid
	t.Cleanup(func() { getuid = was })
	getuid = func() int { return was() + 1 }

	f := newFixture(t)
	both(t, f.read(), []string{sid}, f.one, badJob(sid[:8]))

	os.RemoveAll(filepath.Join(f.c.JobsDir, sid[:8]))
	both(t, f.read(), []string{sid}, f.one, notHeld)
	f.record(os.Getpid(), mine(t, sid, "interactive"))
	both(t, f.read(), []string{sid}, f.one, unusable(os.Getpid()))
}

func TestSessionIDsNiwaCantUse(t *testing.T) {
	f := newFixture(t)
	s := f.read()
	for _, ids := range [][]string{nil, {""}, {"nonsense"}, {sid, "nonsense"}} {
		both(t, s, ids, f.one, cant(CauseNiwaRecordUnusable))
	}
	f.start(sid, "interactive", "cli", f.two)
	if got := f.read().Of([]string{sid, "nonsense"}, "", f.one); got.State != Held {
		t.Errorf("a hold under the good id reads as %v", got.State)
	}
}

func TestFolders(t *testing.T) {
	gone := func(dir string) {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	isFile := func(f *fixture, dir string) { gone(dir); f.write(dir, "a file") }
	for name, tc := range map[string]struct {
		set  func(f *fixture)
		want Answer
	}{
		"no records, jobs empty":       {func(f *fixture) { gone(f.c.SessionsDir); gone(f.c.JobsDir); f.mkdir(f.c.JobsDir) }, notHeld},
		"no records, jobs with one":    {func(f *fixture) { gone(f.c.SessionsDir) }, cant(CauseRecordsMissing)},
		"no records, no jobs":          {func(f *fixture) { gone(f.c.SessionsDir); gone(f.c.JobsDir) }, cant(CauseRecordsMissing)},
		"no records, jobs unreadable":  {func(f *fixture) { gone(f.c.SessionsDir); isFile(f, f.c.JobsDir) }, cant(CauseRecordsUnreadable)},
		"records unreadable":           {func(f *fixture) { isFile(f, f.c.SessionsDir) }, cant(CauseRecordsUnreadable)},
		"jobs unreadable":              {func(f *fixture) { isFile(f, f.c.JobsDir) }, cant(CauseRecordsUnreadable)},
		"records folder not known":     {func(f *fixture) { f.c.SessionsDir = "" }, cant(CauseRecordsUnreadable)},
		"jobs folder not known":        {func(f *fixture) { f.c.JobsDir = "" }, cant(CauseRecordsUnreadable)},
		"records empty and jobs empty": {func(f *fixture) { gone(f.c.JobsDir); f.mkdir(f.c.JobsDir) }, notHeld},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tc.set(f)
			s := f.read()
			both(t, s, []string{sid}, f.one, tc.want)
			if got, want := s.NotOurs(os.Getpid(), []string{sid}), tc.want.State == Unknown; got != want {
				t.Errorf("NotOurs = %v, want %v", got, want)
			}
		})
	}
}

// On a system whose processes niwa can't read, only an empty jobs folder says
// that nothing runs.
func TestUnsupportedSystem(t *testing.T) {
	f := newFixture(t)
	stubProcs(t, func(int) (callerplace.ProcInfo, error) { return callerplace.ProcInfo{}, callerplace.ErrUnsupported })
	both(t, f.read(), []string{sid}, f.one, cant(CauseSystemUnsupported))
	if err := os.RemoveAll(f.c.JobsDir); err != nil {
		t.Fatal(err)
	}
	both(t, f.read(), []string{sid}, f.one, cant(CauseSystemUnsupported))
	f.mkdir(f.c.JobsDir)
	both(t, f.read(), []string{sid}, f.one, notHeld)
}

// Each of these is a live process's record that can't be used and names the
// session: only that session is undecided.
func TestUnusableRecordNamingASession(t *testing.T) {
	pid := os.Getpid()
	for name, rec := range map[string]map[string]any{
		"no start":            with(mine(t, sid, "bg"), "procStart", nil),
		"start of odd form":   with(mine(t, sid, "bg"), "procStart", "yesterday"),
		"start isn't text":    with(mine(t, sid, "bg"), "procStart", 12),
		"no kind":             with(mine(t, sid, "bg"), "kind", nil),
		"kind empty":          with(mine(t, sid, "bg"), "kind", ""),
		"kind isn't text":     with(mine(t, sid, "bg"), "kind", 1),
		"written after start": with(mine(t, sid, "bg"), "procStart", "Wed Dec 16 16:11:11 2020"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.record(pid, rec)
			f.works[pid] = f.two
			s := f.read()
			both(t, s, []string{sid}, f.one, unusable(pid))
			both(t, s, []string{other}, f.two, notHeld)
			if !s.NotOurs(pid, []string{sid}) {
				t.Error("its process is taken for niwa's own")
			}
		})
	}
}

// A record that names no session is placed by where its process works.
func TestUnusableRecordNamingNone(t *testing.T) {
	pid := os.Getpid()
	for name, set := range map[string]func(f *fixture){
		"not JSON":              func(f *fixture) { f.record(pid, `{"sessionId":"`+sid) },
		"no session id":         func(f *fixture) { f.record(pid, with(mine(t, sid, "interactive"), "sessionId", nil)) },
		"a bad session id":      func(f *fixture) { f.record(pid, mine(t, "../"+sid, "interactive")) },
		"background with no id": func(f *fixture) { f.record(pid, with(mine(t, sid, "bg"), "sessionId", nil)) },
		"a symlink": func(f *fixture) {
			f.write(filepath.Join(f.one, "real"), mine(t, sid, "interactive"))
			if err := os.Symlink(filepath.Join(f.one, "real"), filepath.Join(f.c.SessionsDir, fmt.Sprintf("%d.json", pid))); err != nil {
				t.Fatal(err)
			}
		},
		"over 64 KiB": func(f *fixture) {
			f.record(pid, with(mine(t, sid, "interactive"), "pad", strings.Repeat("x", 64<<10)))
		},
		"a pipe": func(f *fixture) {
			if err := syscall.Mkfifo(filepath.Join(f.c.SessionsDir, fmt.Sprintf("%d.json", pid)), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a folder": func(f *fixture) { f.mkdir(filepath.Join(f.c.SessionsDir, fmt.Sprintf("%d.json", pid))) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			set(f)

			f.works[pid] = filepath.Join(f.one, "repo")
			s := f.read()
			both(t, s, []string{sid}, f.one, unusable(pid))
			both(t, s, []string{sid}, f.one+"/", unusable(pid))
			both(t, s, []string{other}, f.two, notHeld)
			// With no instance to compare, it could be that session's.
			both(t, s, []string{other}, "", unusable(pid))

			f.works[pid] = t.TempDir()
			both(t, f.read(), []string{other}, f.two, unusable(pid))
			delete(f.works, pid)
			both(t, f.read(), []string{other}, f.two, unusable(pid))
			f.c.WorkingDir = nil
			both(t, f.read(), []string{other}, f.two, unusable(pid))
		})
	}
}

// A record of exactly 64 KiB is still read.
func TestLargestRecord(t *testing.T) {
	f := newFixture(t)
	rec := mine(t, sid, "interactive")
	base, err := json.Marshal(with(rec, "pad", ""))
	if err != nil {
		t.Fatal(err)
	}
	path := f.record(os.Getpid(), with(rec, "pad", strings.Repeat("x", 64<<10-len(base))))
	if info, err := os.Stat(path); err != nil || info.Size() != 64<<10 {
		t.Fatalf("the record is %v long (%v)", info.Size(), err)
	}
	if got := f.read().Of([]string{sid}, "", f.one); got.State != Held {
		t.Errorf("Of = %+v, want held", got)
	}
}

// A file read while it was being written is read once more.
func TestRecordBeingWritten(t *testing.T) {
	f := newFixture(t)
	pid := os.Getpid()
	good := mine(t, sid, "interactive")
	path := f.record(pid, "{")
	asked := 0
	stubProcs(t, func(p int) (callerplace.ProcInfo, error) {
		// Read asks about its own process first, then once for each look at
		// the record.
		if p == pid {
			if asked++; asked == 3 {
				f.write(path, good)
			}
		}
		return callerplace.ReadProc(p)
	})
	if got := f.read().Of([]string{sid}, "", f.one); got.State != Held {
		t.Errorf("Of = %+v, want held", got)
	}
}

// A record that goes away between the listing and the read is a process ending.
func TestRecordThatGoesAway(t *testing.T) {
	f := newFixture(t)
	pid := os.Getpid()
	path := f.record(pid, mine(t, sid, "interactive"))
	asked := 0
	stubProcs(t, func(p int) (callerplace.ProcInfo, error) {
		if p == pid {
			if asked++; asked == 2 {
				os.Remove(path)
			}
		}
		return callerplace.ReadProc(p)
	})
	both(t, f.read(), []string{sid}, f.one, notHeld)
}

// A process number in use again: the record is a leftover only when it was
// last written before the process that has the number now started.
func TestReusedProcessNumber(t *testing.T) {
	f := newFixture(t)
	pid := os.Getpid()
	info, err := callerplace.ReadProc(pid)
	if err != nil {
		t.Fatal(err)
	}
	started, _ := callerplace.ProcStartWall(info.Start)
	path := f.record(pid, with(mine(t, sid, "interactive"), "procStart", "Wed Dec 16 16:11:11 2020"))
	for _, tc := range []struct {
		written time.Time
		want    Answer
	}{
		{started.Add(-time.Hour), notHeld},
		{started.Add(-2 * time.Second), notHeld},
		{started, unusable(pid)},
		{started.Add(time.Second), unusable(pid)},
	} {
		if err := os.Chtimes(path, tc.written, tc.written); err != nil {
			t.Fatal(err)
		}
		both(t, f.read(), []string{sid}, f.one, tc.want)
	}
}

// A process the system won't describe isn't one that has ended.
func TestProcessThatCantBeRead(t *testing.T) {
	f := newFixture(t)
	stubProcs(t, func(pid int) (callerplace.ProcInfo, error) {
		if pid == 4242 {
			return callerplace.ProcInfo{}, errors.New("not allowed")
		}
		return callerplace.ReadProc(pid)
	})
	f.record(4242, mine(t, sid, "interactive"))
	s := f.read()
	both(t, s, []string{sid}, f.one, unusable(4242))
	both(t, s, []string{other}, f.one, notHeld)
}

// A .json file whose name isn't a process id has no process to ask about, so
// it counts against the session it names, or against all.
func TestNameThatIsntAProcessID(t *testing.T) {
	for _, name := range []string{"index.json", ".json", "0.json", "-5.json", "007.json", "+7.json", "99999999999.json", "1 .json"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			path := filepath.Join(f.c.SessionsDir, name)
			f.write(path, mine(t, sid, "bg"))
			s := f.read()
			want := Answer{Cause: CauseRecordUnusable, RecordFile: name}
			both(t, s, []string{sid}, f.one, want)
			both(t, s, []string{other}, f.one, notHeld)
			if s.NotOurs(0, nil) {
				t.Error("process 0 is said to have a record")
			}
			f.write(path, "{}")
			both(t, f.read(), []string{other}, f.two, want)
		})
	}
}

// The benchmark of the read the design's cost rests on: 50 live and 500 ended
// records. It reports the median, which has to stay under 50 ms.
func BenchmarkRead(b *testing.B) {
	home := b.TempDir()
	c := Config{SessionsDir: filepath.Join(home, "sessions"), JobsDir: filepath.Join(home, "jobs")}
	for _, dir := range []string{c.SessionsDir, c.JobsDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			b.Fatal(err)
		}
	}
	id := func(n int) string { return fmt.Sprintf("%08x-1111-4111-8111-111111111111", n) }
	for i := range 50 {
		p, err := holderstub.Start(holderstub.Holder{SessionsDir: c.SessionsDir, Session: id(i), Kind: "bg", Entrypoint: "cli"})
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(p.End)
		dir := filepath.Join(c.JobsDir, id(i)[:8])
		if err := os.Mkdir(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "state.json"), fmt.Appendf(nil, `{"sessionId":%q}`, id(i)), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	for i := range 500 {
		// No system gives out numbers this high.
		path := filepath.Join(c.SessionsDir, fmt.Sprintf("%d.json", 1<<30+i))
		if err := os.WriteFile(path, fmt.Appendf(nil, `{"sessionId":%q,"kind":"bg","procStart":"1"}`, id(1000+i)), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	var took []time.Duration
	for b.Loop() {
		at := time.Now()
		s := Read(c)
		took = append(took, time.Since(at))
		if len(s.records) != 50 {
			b.Fatalf("read %d live records, want 50", len(s.records))
		}
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	b.ReportMetric(float64(took[len(took)/2].Microseconds())/1000, "median-ms")
}

func TestIDs(t *testing.T) {
	entry := func(id, next string) map[string]any { return map[string]any{"sessionId": id, "resumeSessionId": next} }
	for name, tc := range map[string]struct {
		jobs     map[string]any
		want     []string
		disputed string
	}{
		"its own id alone":                {nil, []string{sid}, ""},
		"the chain of second ids":         {map[string]any{sid[:8]: entry(sid, second), second[:8]: entry(second, third)}, []string{sid, second, third}, ""},
		"two entries that agree":          {map[string]any{sid[:8]: entry(sid, second), sid: entry(sid, second)}, []string{sid, second}, ""},
		"two entries that disagree":       {map[string]any{sid[:8]: entry(sid, second), sid: entry(sid, third)}, []string{sid}, sid},
		"a second id that can't be used":  {map[string]any{sid[:8]: entry(sid, "../x")}, []string{sid}, sid[:8]},
		"another session's bad second id": {map[string]any{other[:8]: entry(other, "../x")}, []string{sid}, ""},
		"an entry of no session":          {map[string]any{"odd": map[string]any{}}, []string{sid}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			for folder, v := range tc.jobs {
				f.job(folder, v)
			}
			got, disputed := f.read().IDs([]string{sid, "not an id", ""})
			if !reflect.DeepEqual(got, tc.want) || disputed != tc.disputed {
				t.Errorf("IDs = %v, %q, want %v, %q", got, disputed, tc.want, tc.disputed)
			}
		})
	}
	var none *Snapshot
	if got, disputed := none.IDs([]string{sid}); !reflect.DeepEqual(got, []string{sid}) || disputed != "" {
		t.Errorf("with no read, IDs = %v, %q", got, disputed)
	}
}
