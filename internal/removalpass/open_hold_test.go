package removalpass

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	runningSession = "33333333-3333-4333-8333-333333333333"
	thirdSession   = "44444444-4444-4444-8444-444444444444"
	thirdDispatch  = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
)

// openPair is a workspace with two instances of finished sessions that differ
// only in who has the session open. The one in kept is open in a process that
// works outside the workspace, or can't be told to be free. The one in free is
// neither. Each pass's test takes it, so the free one shows that the pass
// would have removed the other as well.
type openPair struct {
	*heldFixture
	kept, free string
	// holder is the process that keeps kept.
	holder *holderstub.Process
}

// The two ways kept is kept, and the reason word of each.
var openStates = map[string]string{
	"held":       sessionhold.ReasonOpenElsewhere,
	"can't tell": sessionhold.ReasonOpenElsewhereUnknown,
}

// newOpenPair makes the pair for one of openStates.
func newOpenPair(t *testing.T, state string) *openPair {
	t.Helper()
	f := newHeldFixture(t)
	p := &openPair{heldFixture: f, kept: f.instance, free: f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch)}
	must(t, os.MkdirAll(f.sessionsDir(), 0o700))
	f.mapSession(t, p.kept, heldSession, heldDispatch)
	f.mapSession(t, p.free, otherSession, otherDispatch)
	f.jobEntry(t, heldSession, p.kept, "")
	f.jobEntry(t, otherSession, p.free, "")
	p.holder = f.open(t, state, heldSession)
	return p
}

func (f *heldFixture) sessionsDir() string { return filepath.Join(f.claude, "sessions") }
func (f *heldFixture) jobsDir() string     { return filepath.Join(f.claude, "jobs") }

// open starts a process that has the session open, working outside the
// workspace. Its record says no kind when niwa isn't to be able to tell.
func (f *heldFixture) open(t *testing.T, state, session string) *holderstub.Process {
	t.Helper()
	h := holderstub.Holder{SessionsDir: f.sessionsDir(), Session: session, Kind: "interactive", Entrypoint: "sdk-ts", Dir: t.TempDir()}
	if state == "can't tell" {
		h.Kind = ""
	}
	p, err := holderstub.Start(h)
	must(t, err)
	t.Cleanup(p.End)
	return p
}

// jobEntry writes a finished session's job entry. running is the id it runs
// under now, if that is another.
func (f *heldFixture) jobEntry(t *testing.T, session, cwd, running string) {
	t.Helper()
	entry := map[string]any{"sessionId": session, "state": "done", "cwd": cwd}
	if running != "" {
		entry["resumeSessionId"] = running
	}
	data, err := json.Marshal(entry)
	must(t, err)
	dir := filepath.Join(f.jobsDir(), session[:8])
	must(t, os.MkdirAll(dir, 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600))
}

func (f *heldFixture) ask(instance string) OpenQuestion {
	return OpenQuestion{Root: f.root, Instance: instance, JobsDir: f.jobsDir(), Now: f.made}
}

func wantHeld(t *testing.T, why KeepWhy, parts ...string) {
	t.Helper()
	wantWhy(t, why, clidoc.AnswerHeld, parts...)
}

func wantUntold(t *testing.T, why KeepWhy, parts ...string) {
	t.Helper()
	wantWhy(t, why, clidoc.AnswerCouldNotCheck, parts...)
}

func wantWhy(t *testing.T, why KeepWhy, answer string, parts ...string) {
	t.Helper()
	if why.Answer != answer {
		t.Errorf("the answer is %q (%s), want %q", why.Answer, why.Reason, answer)
	}
	for _, part := range parts {
		if !strings.Contains(why.Reason, part) {
			t.Errorf("the reason %q doesn't say %q", why.Reason, part)
		}
	}
}

func wantFree(t *testing.T, why KeepWhy) {
	t.Helper()
	if why != (KeepWhy{}) {
		t.Errorf("kept, %s: %s", why.Answer, why.Reason)
	}
}

func TestOpenHold_KeepsTheOneThatIsOpen(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			why := OpenHold(p.ask(p.kept))
			answer := clidoc.AnswerHeld
			if state != "held" {
				answer = clidoc.AnswerCouldNotCheck
			}
			wantWhy(t, why, answer, fmt.Sprintf("pid %d", p.holder.PID), heldSession)
			if !strings.HasPrefix(why.Reason, word+": ") {
				t.Errorf("the reason %q doesn't start with %q", why.Reason, word)
			}
			if strings.Contains(why.Reason, "sh -c") || strings.Contains(why.Reason, "printf") {
				t.Errorf("the reason shows the holder's command line: %s", why.Reason)
			}
			wantFree(t, OpenHold(p.ask(p.free)))

			// Without the job entry the answer is the same.
			must(t, os.RemoveAll(filepath.Join(p.jobsDir(), heldSession[:8])))
			wantWhy(t, OpenHold(p.ask(p.kept)), answer, word)

			// The record of a process that ended keeps nothing.
			p.holder.End()
			wantFree(t, OpenHold(p.ask(p.kept)))
		})
	}
}

// The number of a process that ended is given to another in time, and the old
// record then says a start the new process doesn't have.
func TestOpenHold_AReusedProcessNumberKeepsNothing(t *testing.T) {
	p := newOpenPair(t, "held")
	data, err := os.ReadFile(p.holder.Record)
	must(t, err)
	var record map[string]any
	must(t, json.Unmarshal(data, &record))
	record["procStart"] = "Mon Jan  6 10:00:00 2020"
	data, err = json.Marshal(record)
	must(t, err)
	must(t, os.WriteFile(p.holder.Record, data, 0o600))
	before := time.Date(2020, 1, 6, 10, 0, 5, 0, time.UTC)
	must(t, os.Chtimes(p.holder.Record, before, before))
	wantFree(t, OpenHold(p.ask(p.kept)))
}

func TestOpenHold_ThroughALink(t *testing.T) {
	p := newOpenPair(t, "held")
	link := filepath.Join(t.TempDir(), "elsewhere")
	must(t, os.Symlink(p.root, link))
	q := p.ask(filepath.Join(link, filepath.Base(p.kept)))
	wantHeld(t, OpenHold(q), sessionhold.ReasonOpenElsewhere)
	q.Root = link
	wantHeld(t, OpenHold(q), sessionhold.ReasonOpenElsewhere)
	wantFree(t, OpenHold(OpenQuestion{Root: link, Instance: filepath.Join(link, filepath.Base(p.free)), JobsDir: p.jobsDir(), Now: p.made}))
}

// A record that names no session is about any session, unless its process works
// in another instance.
func TestOpenHold_ARecordThatNamesNoSession(t *testing.T) {
	p := newOpenPair(t, "held")
	p.holder.End()
	h, err := holderstub.Start(holderstub.Holder{SessionsDir: p.sessionsDir(), Dir: p.free})
	must(t, err)
	t.Cleanup(h.End)
	wantFree(t, OpenHold(p.ask(p.kept)))
	wantUntold(t, OpenHold(p.ask(p.free)), fmt.Sprintf("check what pid %d is", h.PID))
}

func TestOpenHold_NamesWhatToClear(t *testing.T) {
	for name, tc := range map[string]struct {
		break_ func(t *testing.T, p *openPair)
		want   func(p *openPair) string
	}{
		"a file not named for a process": {
			func(t *testing.T, p *openPair) {
				must(t, os.WriteFile(filepath.Join(p.sessionsDir(), "notes.json"), []byte("{}"), 0o600))
			},
			func(p *openPair) string {
				return "move " + filepath.Join(p.sessionsDir(), "notes.json") + " out of its folder"
			},
		},
		"a job entry without a session": {
			func(t *testing.T, p *openPair) {
				must(t, os.MkdirAll(filepath.Join(p.jobsDir(), "odd"), 0o700))
				must(t, os.WriteFile(filepath.Join(p.jobsDir(), "odd", "state.json"), []byte("{}"), 0o600))
			},
			func(p *openPair) string { return "clear the job entry " + filepath.Join(p.jobsDir(), "odd") },
		},
		"no folder of process records": {
			func(t *testing.T, p *openPair) { must(t, os.RemoveAll(p.sessionsDir())) },
			func(p *openPair) string { return p.sessionsDir() + " is missing" },
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newOpenPair(t, "held")
			p.holder.End()
			wantFree(t, OpenHold(p.ask(p.free)))
			tc.break_(t, p)
			why := OpenHold(p.ask(p.free))
			wantUntold(t, why, sessionhold.ReasonOpenElsewhereUnknown+": ", tc.want(p))
		})
	}
}

// A folder no record names a session for is a leftover, and nothing about
// processes keeps it.
func TestOpenHold_ALeftoverHasNoSession(t *testing.T) {
	f := newHeldFixture(t)
	wantFree(t, OpenHold(f.ask(f.instance)))
	f.write(t, f.hold())
	wantHeld(t, OpenHold(f.ask(f.instance)), "a program that hosts Claude Code holds session")
}

func TestOpenHold_ACodexSessionHasNoProcessRecord(t *testing.T) {
	f := newHeldFixture(t)
	must(t, workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID: heldSession, InstanceName: filepath.Base(f.instance), InstancePath: f.instance,
		Created: f.made, Ephemeral: true, Agent: "codex", Origin: workspace.MappingOriginDispatch, DispatchID: heldDispatch,
	}))
	wantFree(t, OpenHold(f.ask(f.instance)))
}

// A launch record outlives its instance. One of an earlier instance of the same
// name doesn't keep a later one, whose own dispatch id tells the two apart.
func TestOpenHold_AnOldLaunchRecordUnderTheSameName(t *testing.T) {
	p := newOpenPair(t, "held")
	old := workspace.LaunchRecord{DispatchID: thirdDispatch, SessionID: heldSession, Agent: "claude",
		InstanceName: filepath.Base(p.free), WrittenAt: p.made}
	must(t, workspace.WriteLaunchRecord(p.root, old))
	wantFree(t, OpenHold(p.ask(p.free)))
}

// Without a dispatch id of its own an instance may be any of those its name was
// recorded for.
func TestOpenHold_WithoutItsOwnDispatchIDEveryLaunchRecordCounts(t *testing.T) {
	for name, spoil := range map[string]func(path string) error{
		"missing":    os.Remove,
		"unreadable": func(path string) error { return os.WriteFile(path, []byte("{"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			p := newOpenPair(t, "held")
			old := workspace.LaunchRecord{DispatchID: thirdDispatch, SessionID: heldSession, Agent: "claude",
				InstanceName: filepath.Base(p.free), WrittenAt: p.made}
			must(t, workspace.WriteLaunchRecord(p.root, old))
			must(t, spoil(workspace.AuthorityRecordPath(p.free)))
			wantHeld(t, OpenHold(p.ask(p.free)), fmt.Sprintf("pid %d", p.holder.PID))
		})
	}
}

// A launch record alone names the session of an instance whose mapping is gone.
func TestOpenHold_ALaunchRecordNamesTheSession(t *testing.T) {
	p := newOpenPair(t, "held")
	must(t, workspace.DeleteSessionMapping(p.root, heldSession))
	wantHeld(t, OpenHold(p.ask(p.kept)), sessionhold.ReasonOpenElsewhere)
}

func TestOpenHold_StagedRecords(t *testing.T) {
	stage := func(t *testing.T, f *heldFixture, rec watch.StagedRecord) {
		t.Helper()
		rec.Handle, rec.InstancePath = "review_a-0a1b2c3d", f.instance
		must(t, watch.SaveStagedRecord(f.root, rec))
	}
	fixture := func(t *testing.T) *heldFixture {
		f := newHeldFixture(t)
		must(t, os.MkdirAll(f.sessionsDir(), 0o700))
		return f
	}
	t.Run("names the session", func(t *testing.T) {
		f := fixture(t)
		stage(t, f, watch.StagedRecord{SessionID: heldSession})
		wantFree(t, OpenHold(f.ask(f.instance)))
		f.open(t, "held", heldSession)
		wantHeld(t, OpenHold(f.ask(f.instance)), sessionhold.ReasonOpenElsewhere)
	})
	t.Run("a review without its session's id", func(t *testing.T) {
		f := fixture(t)
		stage(t, f, watch.StagedRecord{})
		wantUntold(t, OpenHold(f.ask(f.instance)), sessionhold.ReasonOpenElsewhereUnknown, "review_a-0a1b2c3d")
	})
	t.Run("a document whose session never started", func(t *testing.T) {
		f := fixture(t)
		stage(t, f, watch.StagedRecord{Kind: watch.RecordKindDocument})
		wantFree(t, OpenHold(f.ask(f.instance)))
		f.jobEntry(t, heldSession, f.instance, "")
		wantUntold(t, OpenHold(f.ask(f.instance)), sessionhold.ReasonOpenElsewhereUnknown)
	})
	t.Run("a damaged one may name any instance of a dispatch", func(t *testing.T) {
		p := newOpenPair(t, "held")
		leftover := p.addInstance(t, "ws+c-cccccccc", thirdDispatch)
		stage(t, p.heldFixture, watch.StagedRecord{SessionID: heldSession})
		dir := filepath.Dir(stagedPath(t, p.root))
		must(t, os.WriteFile(filepath.Join(dir, "review_b-0a1b2c3d.json"), []byte("{"), 0o600))
		wantUntold(t, OpenHold(p.ask(leftover)), "review_b-0a1b2c3d")
		// One a good record names a session for is judged by that session.
		wantFree(t, OpenHold(p.ask(p.free)))
	})
}

// stagedPath is the file of the one staged record in the workspace.
func stagedPath(t *testing.T, root string) string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(root, ".niwa", "*", "review_a-0a1b2c3d.json"))
	must(t, err)
	if len(found) != 1 {
		t.Fatalf("found %v", found)
	}
	return found[0]
}

// A held session's record is kept when its folder is missing.
func TestOpenHold_TheFolderIsMissing(t *testing.T) {
	gone := func(t *testing.T) *heldFixture {
		f := newHeldFixture(t)
		f.mapSession(t, f.instance, heldSession, heldDispatch)
		must(t, os.MkdirAll(f.sessionsDir(), 0o700))
		must(t, os.RemoveAll(f.instance))
		return f
	}
	for _, registeredOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("registered only %v", registeredOnly), func(t *testing.T) {
			ask := func(f *heldFixture) KeepWhy {
				q := f.ask(f.instance)
				q.RegisteredOnly = registeredOnly
				q.Sessions = []OpenSession{{ID: heldSession}}
				return OpenHold(q)
			}
			f := gone(t)
			wantFree(t, ask(f))

			byPath := f.hold()
			byPath.SessionID, byPath.DispatchID = thirdSession, thirdDispatch
			f.write(t, byPath)
			wantHeld(t, ask(f), thirdSession)

			f = gone(t)
			byDispatch := f.hold()
			byDispatch.SessionID, byDispatch.Instance = thirdSession, filepath.Join(f.root, "ws+moved-dddddddd")
			f.write(t, byDispatch)
			wantHeld(t, ask(f), thirdSession)

			f = gone(t)
			f.writeText(t, heldSession, "{")
			wantUntold(t, ask(f), heldSession)
		})
	}
}

// A removal also asks whether a program holds the instance's session in another
// instance.
func TestOpenHold_InAnotherInstance(t *testing.T) {
	elsewhere := func(t *testing.T, session string) (*openPair, launchreg.HolderRecord) {
		p := newOpenPair(t, "held")
		p.holder.End()
		h := p.hold()
		h.SessionID, h.DispatchID = session, thirdDispatch
		h.Instance = p.addInstance(t, "ws+c-cccccccc", thirdDispatch)
		return p, h
	}
	t.Run("under the recorded id", func(t *testing.T) {
		p, h := elsewhere(t, heldSession)
		wantFree(t, OpenHold(p.ask(p.kept)))
		p.write(t, h)
		wantHeld(t, OpenHold(p.ask(p.kept)), heldSession, filepath.Base(h.Instance))
		wantFree(t, OpenHold(p.ask(p.free)))
		over := p.made
		h.ReleasedAt = &over
		p.write(t, h)
		wantFree(t, OpenHold(p.ask(p.kept)))
	})
	t.Run("under the id it runs under now", func(t *testing.T) {
		p, h := elsewhere(t, runningSession)
		p.write(t, h)
		p.jobEntry(t, heldSession, p.kept, runningSession)
		wantHeld(t, OpenHold(p.ask(p.kept)), runningSession, filepath.Base(h.Instance))
		// Without the job entry niwa doesn't know that id.
		must(t, os.RemoveAll(filepath.Join(p.jobsDir(), heldSession[:8])))
		wantFree(t, OpenHold(p.ask(p.kept)))
	})
	t.Run("a holder record that can't be read", func(t *testing.T) {
		p, _ := elsewhere(t, runningSession)
		p.jobEntry(t, heldSession, p.kept, runningSession)
		p.writeText(t, runningSession, "{")
		wantUntold(t, OpenHold(p.ask(p.kept)), runningSession)
	})
	t.Run("job entries that disagree", func(t *testing.T) {
		p, _ := elsewhere(t, runningSession)
		p.jobEntry(t, heldSession, p.kept, runningSession)
		data := fmt.Sprintf(`{"sessionId":%q,"resumeSessionId":%q}`, heldSession, thirdSession)
		must(t, os.MkdirAll(filepath.Join(p.jobsDir(), heldSession), 0o700))
		must(t, os.WriteFile(filepath.Join(p.jobsDir(), heldSession, "state.json"), []byte(data), 0o600))
		q := p.ask(p.kept)
		wantUntold(t, OpenHold(q), sessionhold.ReasonOpenElsewhereUnknown, heldSession)
		q.RegisteredOnly = true
		wantUntold(t, OpenHold(q), sessionhold.ReasonOpenElsewhereUnknown, heldSession)
	})
}

// A question about registered holds alone says nothing of processes.
func TestOpenHold_RegisteredOnly(t *testing.T) {
	for state := range openStates {
		p := newOpenPair(t, state)
		q := p.ask(p.kept)
		q.RegisteredOnly = true
		wantFree(t, OpenHold(q))
	}
}

// Another session of the instance doesn't keep what belongs to one of them.
func TestOpenHold_NamedOnly(t *testing.T) {
	p := newOpenPair(t, "held")
	q := p.ask(p.kept)
	q.NamedOnly, q.Sessions = true, []OpenSession{{ID: thirdSession}}
	wantFree(t, OpenHold(q))
	q.Sessions = []OpenSession{{ID: heldSession}}
	wantHeld(t, OpenHold(q), sessionhold.ReasonOpenElsewhere)
}

// Questions that share a read take one, and one without takes its own.
func TestOpenHold_ReadsOnce(t *testing.T) {
	p := newOpenPair(t, "held")
	reads := countOpenReads(t)
	shared := NewOpenRecords(p.root, p.jobsDir())
	for _, instance := range []string{p.free, p.kept, p.free} {
		q := p.ask(instance)
		q.Records = shared
		OpenHold(q)
	}
	if *reads != 1 {
		t.Errorf("three questions that share a read took %d", *reads)
	}
	OpenHold(p.ask(p.free))
	if *reads != 2 {
		t.Errorf("a question of its own left the count at %d", *reads)
	}
}

// countOpenReads counts the reads of Claude Code's records from here on.
func countOpenReads(t *testing.T) *int {
	t.Helper()
	n := 0
	real := ReadOpenRecordsFunc
	ReadOpenRecordsFunc = func(c sessionhold.Config) *sessionhold.Snapshot { n++; return real(c) }
	t.Cleanup(func() { ReadOpenRecordsFunc = real })
	return &n
}
