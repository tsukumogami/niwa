package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// olderSessionID is a session an earlier resume left behind in the instance:
// stopped, still listed, and in none of niwa's records.
const olderSessionID = "99999999-aaaa-4bbb-8ccc-dddddddddddd"

// olderRecordFixture is a resume with its real capture, into a store of
// session records the test writes itself. at runs in place of the launch.
type olderRecordFixture struct {
	*resumeFixture
	at func()
}

func newOlderRecordFixture(t *testing.T) *olderRecordFixture {
	t.Helper()
	f := &olderRecordFixture{resumeFixture: newLifecycleResumeFixture(t), at: func() {}}
	f.writeTranscript(t, lifecycleNewID)
	seedSessionState(t, f.root, resumeTestSessionID)
	noProcessBehindPIDs(t)
	if err := os.MkdirAll(testJobsRoot(), 0o700); err != nil {
		t.Fatal(err)
	}
	// The tie from a session's record to the id it runs under is read below
	// the user's own home, whatever CLAUDE_CONFIG_DIR says.
	home := t.TempDir()
	if err := os.Symlink(filepath.Dir(testJobsRoot()), filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	prevHome := removalpass.CallerRecordsHome
	removalpass.CallerRecordsHome = func() string { return home }
	t.Cleanup(func() { removalpass.CallerRecordsHome = prevHome })
	prevLaunch, prevTimeout := resumeLaunchFunc, resumeCaptureTimeout
	resumeLaunchFunc = func(context.Context, string, []string, string, []string) error {
		f.at()
		return nil
	}
	resumeCaptureTimeout = time.Second
	t.Cleanup(func() { resumeLaunchFunc, resumeCaptureTimeout = prevLaunch, prevTimeout })
	return f
}

// putRecord writes the record in the job directory named short, whole at
// once, as id's in the instance. extra tells two versions of it apart.
func (f *olderRecordFixture) putRecord(t *testing.T, short, id, extra string) {
	t.Helper()
	doc, err := json.Marshal(map[string]string{"cwd": f.instancePath(), "sessionId": id, "extra": extra})
	if err != nil {
		t.Error(err)
		return
	}
	f.putRaw(t, short, string(doc))
}

// putNaming writes id's record in the instance, naming running as the id its
// session runs under now.
func (f *olderRecordFixture) putNaming(t *testing.T, short, id, running string) {
	t.Helper()
	doc, err := json.Marshal(map[string]string{"cwd": f.instancePath(), "sessionId": id, "resumeSessionId": running})
	if err != nil {
		t.Error(err)
		return
	}
	f.putRaw(t, short, string(doc))
}

func (f *olderRecordFixture) putRaw(t *testing.T, short, body string) {
	t.Helper()
	path := filepath.Join(testJobsRoot(), short, "state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Error(err)
		return
	}
	next := path + ".next"
	if err := os.WriteFile(next, []byte(body), 0o600); err != nil {
		t.Error(err)
		return
	}
	if err := os.Rename(next, path); err != nil {
		t.Error(err)
	}
}

// later runs do a moment after the launch, while resume waits, and the test
// doesn't end before it has.
func later(t *testing.T, do func()) {
	t.Helper()
	done := make(chan struct{})
	time.AfterFunc(200*time.Millisecond, func() { defer close(done); do() })
	t.Cleanup(func() { <-done })
}

func (f *olderRecordFixture) row(short, id string, running bool) removalpass.ClaudeSessionRow {
	r := removalpass.ClaudeSessionRow{ID: short, SessionID: id, Cwd: f.instancePath()}
	if running {
		r.PID, r.Status = 4242, "busy"
	}
	return r
}

func (f *olderRecordFixture) resume(t *testing.T) (stderr string) {
	t.Helper()
	_, stderr, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	return stderr
}

// recordsUnder fails the test unless the state file, the session record and
// the launch record are all under want, and under no other id.
func (f *olderRecordFixture) recordsUnder(t *testing.T, want string) {
	t.Helper()
	rec, err := workspace.ReadLaunchRecord(f.root, resumeTestDispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.SessionID == olderSessionID && want != olderSessionID {
		t.Errorf("resume moved the launch record to that older session's id (%s), want %s", rec.SessionID, want)
	} else if rec.SessionID != want {
		t.Errorf("the launch record names %s, want %s", rec.SessionID, want)
	}
	for _, id := range []string{resumeTestSessionID, lifecycleNewID, olderSessionID} {
		_, mapErr := workspace.ReadSessionMapping(f.root, id)
		if mapped := mapErr == nil; mapped != (id == want) {
			t.Errorf("session record under %s: %v, want records under %s alone", id, mapped, want)
		}
		if id != want {
			nothingUnder(t, f.root, id)
		} else if _, err := workspace.ReadSessionState(f.root, id); err != nil {
			t.Errorf("the state file isn't under %s: %v", id, err)
		}
	}
}

// movedToNew fails the test unless resume confirmed the new worker's id.
func (f *olderRecordFixture) movedToNew(t *testing.T, stderr string) {
	t.Helper()
	f.recordsUnder(t, lifecycleNewID)
	if strings.Contains(stderr, "could not confirm") {
		t.Errorf("resume says it couldn't confirm the id: %s", stderr)
	}
}

// unconfirmed fails the test unless resume said it couldn't confirm the id
// and left every record under the recorded one.
func (f *olderRecordFixture) unconfirmed(t *testing.T, stderr string) {
	t.Helper()
	f.recordsUnder(t, resumeTestSessionID)
	if !strings.Contains(stderr, "could not confirm the resumed session's id, so it stays mapped as "+resumeTestSessionID) {
		t.Errorf("resume doesn't say that it couldn't confirm the id: %s", stderr)
	}
}

// With an older stopped session's record in the instance, a resume whose own
// record appears late ends up under the new worker's id.
func TestResumeOlderRecordNewOneLate(t *testing.T) {
	f := newOlderRecordFixture(t)
	f.sessions = []removalpass.ClaudeSessionRow{f.row("99999999", olderSessionID, false)}
	f.putRecord(t, "99999999", olderSessionID, "")
	f.at = func() {
		later(t, func() { f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "") })
	}
	f.movedToNew(t, f.resume(t))
}

// The same with both records there at the first look after the launch.
func TestResumeOlderRecordNewOneAtOnce(t *testing.T) {
	f := newOlderRecordFixture(t)
	f.sessions = []removalpass.ClaudeSessionRow{f.row("99999999", olderSessionID, false)}
	f.putRecord(t, "99999999", olderSessionID, "")
	f.at = func() { f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "") }
	f.movedToNew(t, f.resume(t))
}

// A new worker whose record doesn't come in time leaves the records alone.
func TestResumeOlderRecordNewOneNever(t *testing.T) {
	f := newOlderRecordFixture(t)
	f.sessions = []removalpass.ClaudeSessionRow{f.row("99999999", olderSessionID, false)}
	f.putRecord(t, "99999999", olderSessionID, "")
	f.unconfirmed(t, f.resume(t))
}

// An older record niwa couldn't decode before the launch, and can a moment
// later, was there before and isn't the new worker's.
func TestResumeOlderRecordReadableLater(t *testing.T) {
	for _, c := range []struct {
		name string
		// breakIt leaves the older record unusable before the launch.
		breakIt func(t *testing.T, f *olderRecordFixture)
		// mend makes it usable after it.
		mend func(t *testing.T, f *olderRecordFixture)
	}{
		{
			name:    "cut short",
			breakIt: func(t *testing.T, f *olderRecordFixture) { f.putRaw(t, "99999999", `{"cwd":`) },
			mend:    func(t *testing.T, f *olderRecordFixture) { f.putRecord(t, "99999999", olderSessionID, "") },
		},
		{
			name: "no directory in it",
			breakIt: func(t *testing.T, f *olderRecordFixture) {
				f.putRaw(t, "99999999", `{"sessionId":"`+olderSessionID+`"}`)
			},
			mend: func(t *testing.T, f *olderRecordFixture) { f.putRecord(t, "99999999", olderSessionID, "") },
		},
		{
			name: "can't be opened",
			breakIt: func(t *testing.T, f *olderRecordFixture) {
				skipAsRoot(t)
				f.putRecord(t, "99999999", olderSessionID, "")
				chmodRecord(t, "99999999", 0)
			},
			mend: func(t *testing.T, f *olderRecordFixture) { chmodRecord(t, "99999999", 0o600) },
		},
	} {
		for _, newOne := range []bool{false, true} {
			name := c.name + ", no new record"
			if newOne {
				name = c.name + ", new record late"
			}
			t.Run(name, func(t *testing.T) {
				f := newOlderRecordFixture(t)
				f.sessions = []removalpass.ClaudeSessionRow{f.row("99999999", olderSessionID, false)}
				c.breakIt(t, f)
				f.at = func() {
					c.mend(t, f)
					if newOne {
						later(t, func() { f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "") })
					}
				}
				stderr := f.resume(t)
				if newOne {
					f.movedToNew(t, stderr)
				} else {
					f.unconfirmed(t, stderr)
				}
			})
		}
	}
}

func chmodRecord(t *testing.T, short string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(filepath.Join(testJobsRoot(), short, "state.json"), mode); err != nil {
		t.Error(err)
	}
}

// With a store niwa can't read before the launch, no record is taken for a
// new one, the new worker's included: niwa can't tell it from an older one.
func TestResumeOlderRecordStoreUnreadableBefore(t *testing.T) {
	skipAsRoot(t)
	f := newOlderRecordFixture(t)
	f.sessions = []removalpass.ClaudeSessionRow{f.row("99999999", olderSessionID, false)}
	f.putRecord(t, "99999999", olderSessionID, "")
	jobs := testJobsRoot()
	if err := os.Chmod(jobs, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(jobs, 0o700) })
	launched := false
	f.at = func() {
		launched = true
		if err := os.Chmod(jobs, 0o700); err != nil {
			t.Error(err)
		}
		f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "")
	}
	f.unconfirmed(t, f.resume(t))
	if !launched {
		t.Error("resume didn't launch the worker")
	}
}

// Claude Code may go on in a record that was there before the launch.
func TestResumeGoesOnInARecordThatWasThere(t *testing.T) {
	const short = "11111111"
	for _, c := range []struct {
		name string
		wait time.Duration // resumeNamedWait, when the case is about it
		at   func(t *testing.T, f *olderRecordFixture)
		want string // "" leaves the records alone, with the warning
	}{
		{
			name: "same id, record unchanged",
			at: func(_ *testing.T, f *olderRecordFixture) {
				f.sessions = []removalpass.ClaudeSessionRow{f.row(short, resumeTestSessionID, true)}
			},
			want: resumeTestSessionID,
		},
		{
			name: "same id, not running",
			at:   func(t *testing.T, f *olderRecordFixture) { f.putRecord(t, short, resumeTestSessionID, "rewritten") },
		},
		{
			name: "same id's old record beside a new worker",
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = append(f.sessions, f.row(lifecycleNewID[:8], lifecycleNewID, true))
				f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "")
			},
			want: lifecycleNewID,
		},
		{
			name: "new id in the old record",
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = []removalpass.ClaudeSessionRow{f.row(short, lifecycleNewID, true)}
				f.putRecord(t, short, lifecycleNewID, "")
			},
			want: lifecycleNewID,
		},
		{
			name: "both the old record and a new one run",
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = []removalpass.ClaudeSessionRow{
					f.row(short, resumeTestSessionID, true), f.row(lifecycleNewID[:8], lifecycleNewID, true),
				}
				f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "")
			},
		},
		{
			name: "the old record names the new one's id",
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = append(f.sessions, f.row(lifecycleNewID[:8], lifecycleNewID, true))
				f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "")
				f.putNaming(t, short, resumeTestSessionID, lifecycleNewID)
			},
			want: lifecycleNewID,
		},
		{
			name: "the old record names the new one's id, new record late",
			wait: time.Hour,
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = append(f.sessions, f.row(lifecycleNewID[:8], lifecycleNewID, true))
				f.putNaming(t, short, resumeTestSessionID, lifecycleNewID)
				later(t, func() { f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "") })
			},
			want: lifecycleNewID,
		},
		{
			name: "the old record names a new id that gets no record",
			wait: time.Millisecond,
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = append(f.sessions, f.row(lifecycleNewID[:8], lifecycleNewID, true))
				f.putNaming(t, short, resumeTestSessionID, lifecycleNewID)
			},
			want: resumeTestSessionID,
		},
		{
			name: "the old record names a new id, and another session gets a record",
			wait: time.Hour,
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = append(f.sessions, f.row(lifecycleNewID[:8], lifecycleNewID, true))
				f.putNaming(t, short, resumeTestSessionID, lifecycleNewID)
				f.putRecord(t, "99999999", olderSessionID, "")
			},
		},
		{
			name: "the old record names a new id whose record has no id yet",
			wait: time.Hour,
			at: func(t *testing.T, f *olderRecordFixture) {
				f.sessions = append(f.sessions, f.row(lifecycleNewID[:8], lifecycleNewID, true))
				f.putNaming(t, short, resumeTestSessionID, lifecycleNewID)
				f.putRecord(t, lifecycleNewID[:8], "", "")
				later(t, func() { f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "") })
			},
			want: lifecycleNewID,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOlderRecordFixture(t)
			if c.wait > 0 {
				prev := resumeNamedWait
				resumeNamedWait = c.wait
				t.Cleanup(func() { resumeNamedWait = prev })
			}
			// The entry of a stopped session is resume's only with the
			// instance gone, so resume restores it.
			if err := os.RemoveAll(f.instancePath()); err != nil {
				t.Fatal(err)
			}
			f.sessions = []removalpass.ClaudeSessionRow{f.row(short, resumeTestSessionID, false)}
			f.putRecord(t, short, resumeTestSessionID, "")
			f.at = func() { c.at(t, f) }
			stderr := f.resume(t)
			if c.want == "" {
				f.unconfirmed(t, stderr)
				return
			}
			f.recordsUnder(t, c.want)
			if strings.Contains(stderr, "could not confirm") {
				t.Errorf("resume says it couldn't confirm the id: %s", stderr)
			}
		})
	}
}

// Another session's older record counts only when its file changed and its
// session runs now and didn't before.
func TestResumeOlderRecordOfAnotherSession(t *testing.T) {
	for _, c := range []struct {
		name             string
		rewrite, running bool
	}{
		{name: "rewritten, not running", rewrite: true},
		{name: "running, not rewritten", running: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOlderRecordFixture(t)
			f.sessions = []removalpass.ClaudeSessionRow{f.row("99999999", olderSessionID, false)}
			f.putRecord(t, "99999999", olderSessionID, "")
			f.at = func() {
				f.sessions = []removalpass.ClaudeSessionRow{f.row("99999999", olderSessionID, c.running)}
				if c.rewrite {
					f.putRecord(t, "99999999", olderSessionID, "rewritten")
				}
			}
			f.unconfirmed(t, f.resume(t))
		})
	}
}

// Two records that both came with the launch are still an ambiguity.
func TestResumeTwoNewRecordsAmbiguous(t *testing.T) {
	f := newOlderRecordFixture(t)
	f.at = func() {
		f.putRecord(t, "99999999", olderSessionID, "")
		f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "")
	}
	f.unconfirmed(t, f.resume(t))
}
