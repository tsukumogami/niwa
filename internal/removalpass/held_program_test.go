package removalpass

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/stagedremove"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	heldSession   = "11111111-1111-4111-8111-111111111111"
	otherSession  = "22222222-2222-4222-8222-222222222222"
	heldDispatch  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	otherDispatch = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// heldFixture is a workspace in the test's own folder with one instance a
// program had prepared, and Claude Code's empty folders. Every pass over it
// runs once the instance's wait is over.
type heldFixture struct {
	root, instance, claude string
	made                   time.Time
}

func newHeldFixture(t *testing.T) *heldFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	home := filepath.Join(base, "home")
	f := &heldFixture{root: filepath.Join(base, "root"), claude: filepath.Join(home, ".claude"), made: time.Now()}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	must(t, os.MkdirAll(filepath.Join(f.claude, "jobs"), 0o700))
	must(t, os.MkdirAll(filepath.Join(f.claude, "sessions"), 0o700))
	must(t, os.MkdirAll(filepath.Join(f.claude, "projects"), 0o700))
	must(t, os.MkdirAll(filepath.Join(f.root, ".niwa"), 0o755))
	must(t, os.WriteFile(filepath.Join(f.root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n"), 0o644))
	f.instance = f.addInstance(t, "ws+a-aaaaaaaa", heldDispatch)

	prevSessions, prevProcesses := ListClaudeSessionsFunc, ListProcessesFunc
	ListClaudeSessionsFunc = func(context.Context) ([]ClaudeSessionRow, error) { return nil, nil }
	ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
	t.Cleanup(func() { ListClaudeSessionsFunc, ListProcessesFunc = prevSessions, prevProcesses })
	return f
}

func (f *heldFixture) addInstance(t *testing.T, name, dispatchID string) string {
	t.Helper()
	dir := filepath.Join(f.root, name)
	must(t, workspace.MarkProvisioning(dir, f.made, false))
	must(t, workspace.RestoreLifecycle(dir, workspace.LifecycleReady))
	must(t, launchreg.WritePending(dir))
	rec := authority.RootRecord(authority.Policy{})
	rec.DispatchID = dispatchID
	must(t, workspace.WriteAuthorityRecord(dir, rec))
	return dir
}

// mapSession writes what niwa records of a session in instance.
func (f *heldFixture) mapSession(t *testing.T, instance, sessionID, dispatchID string) {
	t.Helper()
	must(t, workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID: sessionID, InstanceName: filepath.Base(instance), InstancePath: instance,
		Created: f.made, Ephemeral: true, Agent: "claude", Origin: workspace.MappingOriginDispatch, DispatchID: dispatchID,
	}))
	must(t, workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID: dispatchID, SessionID: sessionID, Agent: "claude", InstanceName: filepath.Base(instance), WrittenAt: f.made,
	}))
}

// job writes the job entry Claude Code keeps for the session.
func (f *heldFixture) job(t *testing.T, state string) {
	t.Helper()
	dir := filepath.Join(f.claude, "jobs", heldSession[:8])
	must(t, os.MkdirAll(dir, 0o700))
	data, err := json.Marshal(map[string]any{"sessionId": heldSession, "state": state, "cwd": f.instance})
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600))
}

// hold is a finished, unreleased record of the session in the instance.
func (f *heldFixture) hold() launchreg.HolderRecord {
	at := f.made
	return launchreg.HolderRecord{
		Schema: launchreg.HolderSchema, Program: "a.program", CopyID: "copy-1", SessionID: heldSession,
		DispatchID: heldDispatch, Instance: f.instance, PreparedAt: at, RegisteredAt: &at,
	}
}

func (f *heldFixture) write(t *testing.T, h launchreg.HolderRecord) {
	t.Helper()
	data, err := json.Marshal(h)
	must(t, err)
	f.writeText(t, h.SessionID, string(data))
}

func (f *heldFixture) writeText(t *testing.T, sessionID, text string) string {
	t.Helper()
	must(t, workspace.PrepareStoreDirs(f.root, launchreg.HolderDirName))
	path := filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName, sessionID+".json")
	must(t, workspace.WriteStoreFile(path, []byte(text)))
	return path
}

func (f *heldFixture) pass(t *testing.T, mode PassMode, now time.Time) (PassResult, string) {
	t.Helper()
	var out bytes.Buffer
	res, err := Run(t.Context(), f.root, mode, PassScope{
		JobsDir: filepath.Join(f.claude, "jobs"), Now: now, Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
	})
	if err != nil {
		t.Fatalf("the pass failed: %v\n%s", err, &out)
	}
	return res, out.String()
}

// pastTheWait is just after the backstop may take the instance.
func (f *heldFixture) pastTheWait() time.Time { return f.made.Add(DispatchBackstopTTL + time.Minute) }

func (f *heldFixture) there(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// contents is every entry under dir with what each file holds, but for the
// record a pass writes of each unit it takes up.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	held := map[string]string{}
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.Name() == removal.UnitName {
			return err
		}
		if err != nil || !d.Type().IsRegular() {
			held[p] = d.Type().String()
			return err
		}
		data, err := os.ReadFile(p)
		held[p] = string(data)
		return err
	}))
	return held
}

// changed is every path that came, went or holds something else in after.
func changed(before, after map[string]string) []string {
	var paths []string
	for p, held := range before {
		if now, there := after[p]; !there || now != held {
			paths = append(paths, p)
		}
	}
	for p := range after {
		if _, there := before[p]; !there {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths
}

// A finished, unreleased hold keeps its instance as it is, whatever niwa and
// Claude Code know of the session. The same instance goes without the hold.
func TestHold_KeepsItsInstance(t *testing.T) {
	for name, set := range map[string]func(*testing.T, *heldFixture){
		"no session mapping": func(*testing.T, *heldFixture) {},
		"a mapped session with no conversation": func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
		},
		"a mapped session with a conversation": func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			path := sessionlist.TranscriptPath(filepath.Dir(f.claude), f.instance, heldSession, "")
			must(t, os.MkdirAll(filepath.Dir(path), 0o700))
			must(t, os.WriteFile(path, []byte("{}\n"), 0o600))
		},
		"a removal that began before it": func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			_, err := workspace.MarkRemoving(f.instance)
			must(t, err)
			// What a pass clears away before it judges.
			staged := filepath.Join(f.instance, filepath.FromSlash(stagedremove.StagingRel))
			must(t, os.Mkdir(staged, 0o700))
			must(t, os.WriteFile(filepath.Join(staged, "notes.txt"), []byte("work\n"), 0o600))
			must(t, os.WriteFile(filepath.Join(f.instance, workspace.StateDir, workspace.StateTempPrefix+"1"), nil, 0o600))
		},
		"a folder with nothing but its .niwa": func(t *testing.T, f *heldFixture) {
			must(t, os.RemoveAll(filepath.Join(f.instance, ".niwa")))
			must(t, os.Mkdir(filepath.Join(f.instance, ".niwa"), 0o755))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			set(t, f)
			if res, out := f.pass(t, PassActAll, f.pastTheWait()); f.there(t, f.instance) {
				t.Fatalf("without a hold the instance stayed, so this shows nothing: %+v\n%s", res, out)
			}

			f = newHeldFixture(t)
			set(t, f)
			f.write(t, f.hold())
			before := contents(t, f.root)
			res, out := f.pass(t, PassActAll, f.pastTheWait())
			if c := changed(before, contents(t, f.root)); len(c) != 0 {
				t.Errorf("the pass changed %v\n%s", c, out)
			}
			if res.Reaped != 0 || len(res.Kept) != 1 || res.Kept[0].Answer() != clidoc.AnswerHeld || !strings.Contains(out, "a program that hosts Claude Code holds session "+heldSession) {
				t.Errorf("the pass answered %+v and said %q; want one kept line naming the hold", res, out)
			}
		})
	}
}

// A process in the instance isn't what keeps it: a hold is said first.
func TestHold_ComesBeforeAProcess(t *testing.T) {
	f := newHeldFixture(t)
	f.write(t, f.hold())
	ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: f.instance}}}
	}
	res, out := f.pass(t, PassActAll, f.pastTheWait())
	if !f.there(t, f.instance) || len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Reason, "holds session") {
		t.Errorf("the pass answered %+v\n%s", res, out)
	}
}

// A held instance whose session stopped loses no build tree, and nobody is
// asked whether its work is over.
func TestHold_StoppedSessionIsNeitherTrimmedNorAsked(t *testing.T) {
	for _, held := range []bool{false, true} {
		f := newHeldFixture(t)
		f.mapSession(t, f.instance, heldSession, heldDispatch)
		f.job(t, "stopped")
		if held {
			f.write(t, f.hold())
		}
		prevRule, prevTrim := EvaluateFunc, TrimTreeFunc
		judged, trimmed := 0, 0
		EvaluateFunc = func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
			judged++
			return removal.Verdict{Kind: removal.KeepAndTrim, Trim: []string{"repo/target/"}}
		}
		TrimTreeFunc = func(string, string) error { trimmed++; return nil }
		t.Cleanup(func() { EvaluateFunc, TrimTreeFunc = prevRule, prevTrim })

		res, out := f.pass(t, PassActAll, f.pastTheWait())
		if want := map[bool]int{false: 1, true: 0}[held]; trimmed != want || res.Trimmed != want {
			t.Errorf("held %v: %d build trees went, the pass counted %d, want %d\n%s", held, trimmed, res.Trimmed, want, out)
		}
		// The trim asks again before each tree and names what it keeps. A unit
		// that is held from the start isn't even judged.
		if (judged == 0) != held || strings.Contains(out, "kept build tree") {
			t.Errorf("held %v: judged %d times\n%s", held, judged, out)
		}
		if len(res.Over) != 1 || strings.Contains(res.Over[0].Skipped, "holds session") != held {
			t.Errorf("held %v: the over question: %+v", held, res.Over)
		}
	}
}

// A pass that only judges says the same, as one item.
func TestHold_InAVerdict(t *testing.T) {
	f := newHeldFixture(t)
	f.write(t, f.hold())
	res, _ := f.pass(t, PassVerdictOnly, f.pastTheWait())
	if len(res.Verdicts) != 1 || !res.Verdicts[0].Reached || res.Verdicts[0].Verdict.Kind != removal.Keep {
		t.Fatalf("the verdicts are %+v", res.Verdicts)
	}
	if c, _ := res.Verdicts[0].Verdict.First(); c.Name != removal.CheckHold || !c.Held() || !strings.Contains(c.Evidence, heldSession) {
		t.Errorf("the check is %+v", c)
	}
}

// Any record niwa can't make sense of keeps the instance, as something it
// couldn't check.
func TestHold_UnreadRecordKeeps(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, f *heldFixture, path string){
		"another version": func(t *testing.T, f *heldFixture, path string) {
			f.writeText(t, heldSession, `{"schema":"niwa.holder/v2"}`)
		},
		"malformed": func(t *testing.T, f *heldFixture, path string) { f.writeText(t, heldSession, "{") },
		"no right to read it": func(t *testing.T, f *heldFixture, path string) {
			must(t, os.Chmod(path, 0))
		},
		"a link": func(t *testing.T, f *heldFixture, path string) {
			away := filepath.Join(t.TempDir(), "record.json")
			must(t, os.Rename(path, away))
			must(t, os.Symlink(away, path))
		},
		"a link that leads nowhere": func(t *testing.T, f *heldFixture, path string) {
			must(t, os.Remove(path))
			must(t, os.Symlink(filepath.Join(t.TempDir(), "gone"), path))
		},
		"its folder is a link": func(t *testing.T, f *heldFixture, path string) {
			must(t, os.RemoveAll(filepath.Dir(path)))
			must(t, os.Symlink(t.TempDir(), filepath.Dir(path)))
		},
		"a name that isn't a session's": func(t *testing.T, f *heldFixture, path string) {
			must(t, os.Rename(path, filepath.Join(filepath.Dir(path), "copy.json")))
		},
	} {
		for _, mapped := range []bool{false, true} {
			if mapped && strings.HasPrefix(name, "a name") {
				continue // it may only be on an instance no session is mapped to
			}
			if name == "no right to read it" && os.Geteuid() == 0 {
				continue // root reads every file
			}
			t.Run(name+map[bool]string{false: ", unmapped", true: ", mapped"}[mapped], func(t *testing.T) {
				f := newHeldFixture(t)
				if mapped {
					f.mapSession(t, f.instance, heldSession, heldDispatch)
				}
				f.write(t, f.hold())
				path := filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName, heldSession+".json")
				set(t, f, path)
				switch name {
				case "its folder is a link":
					path = filepath.Dir(path)
				case "a name that isn't a session's":
					path = filepath.Join(filepath.Dir(path), "copy.json")
				}
				res, out := f.pass(t, PassActAll, f.pastTheWait())
				if !f.there(t, f.instance) {
					t.Fatalf("the pass took the instance\n%s", out)
				}
				if len(res.Kept) != 1 || res.Kept[0].Answer() != clidoc.AnswerCouldNotCheck {
					t.Errorf("the pass answered %+v; want one kept as could-not-check", res.Kept)
				}
				if line := "niwa: kept " + filepath.Base(f.instance); !strings.Contains(out, line) || !strings.Contains(out[strings.Index(out, line):], path) {
					t.Errorf("the kept line doesn't name %s: %q", path, out)
				}
				if mapped && !f.there(t, filepath.Join(workspace.LaunchDir(f.root), heldDispatch+".json")) {
					t.Error("the session's launch record went")
				}
			})
		}
	}
}

// One damaged record doesn't stop every removal: the session's mapping says
// where it is, and an instance known to be another session's isn't its own.
// With a damaged session record beside it, nothing of the kind is known.
func TestHold_UnreadRecordIsPlacedByTheMappings(t *testing.T) {
	for _, c := range []struct {
		name                      string
		mapHeld, mapOther, damage bool
		stays                     bool
	}{
		{"its session is mapped elsewhere", true, false, false, false},
		{"the instance is another session's", false, true, false, false},
		{"nothing says where it is", false, false, false, true},
		{"a session record can't be read either", false, true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			other := f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch)
			if c.mapHeld {
				f.mapSession(t, f.instance, heldSession, heldDispatch)
			}
			if c.mapOther {
				f.mapSession(t, other, otherSession, otherDispatch)
			}
			if c.damage {
				must(t, os.MkdirAll(workspace.SessionsDir(f.root), 0o700))
				must(t, os.WriteFile(filepath.Join(workspace.SessionsDir(f.root), heldSession+".json"), []byte("{"), 0o600))
			}
			f.writeText(t, heldSession, "{")
			_, out := f.pass(t, PassActAll, f.pastTheWait())
			if !f.there(t, f.instance) {
				t.Errorf("the pass took the instance the hold is on\n%s", out)
			}
			if got := f.there(t, other); got != c.stays {
				t.Errorf("the other instance stayed: %v, want %v\n%s", got, c.stays, out)
			}
		})
	}
}

// A registration that never finished and a hold that was ended keep nothing for
// ever. An instance no mapping names goes once its wait from the pending marker
// is over, and no sooner; a mapped one goes with its session. An unfinished
// registration's own wait is TestHold_UnfinishedKeepsForItsWait's: here it is
// over, or its time gives none.
func TestHold_UnfinishedOrEndedGoesByTheOrdinaryRules(t *testing.T) {
	for name, change := range map[string]func(*launchreg.HolderRecord){
		"never finished, long ago": func(h *launchreg.HolderRecord) {
			h.RegisteredAt, h.PreparedAt = nil, h.PreparedAt.Add(-DispatchBackstopTTL)
		},
		"never finished, no time": func(h *launchreg.HolderRecord) { h.RegisteredAt, h.PreparedAt = nil, time.Time{} },
		"never finished, a time to come": func(h *launchreg.HolderRecord) {
			h.RegisteredAt, h.PreparedAt = nil, h.PreparedAt.Add(24*time.Hour)
		},
		"ended": func(h *launchreg.HolderRecord) { h.ReleasedAt = &h.PreparedAt },
		"ended before it finished": func(h *launchreg.HolderRecord) {
			h.RegisteredAt, h.ReleasedAt = nil, &h.PreparedAt
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			h := f.hold()
			change(&h)
			f.write(t, h)
			if _, out := f.pass(t, PassActAll, f.made.Add(DispatchBackstopTTL-time.Minute)); !f.there(t, f.instance) {
				t.Fatalf("the instance went before its wait was over\n%s", out)
			}
			if _, out := f.pass(t, PassActAll, f.pastTheWait()); f.there(t, f.instance) {
				t.Errorf("the instance stayed after its wait\n%s", out)
			}

			f = newHeldFixture(t)
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			h = f.hold()
			change(&h)
			f.write(t, h)
			if _, out := f.pass(t, PassActAll, f.made); f.there(t, f.instance) {
				t.Errorf("the mapped instance stayed after its session was gone\n%s", out)
			}
		})
	}
}

// A registration that hasn't finished keeps its instance for the ordinary wait
// from its own time, whatever the instance's pending marker says and with or
// without a mapping, and not longer.
func TestHold_UnfinishedKeepsForItsWait(t *testing.T) {
	for _, mapped := range []bool{false, true} {
		f := newHeldFixture(t)
		if mapped {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
		}
		long := f.made.Add(-2 * DispatchBackstopTTL)
		must(t, os.WriteFile(filepath.Join(f.instance, removal.DispatchPendingMarker), []byte(long.UTC().Format(time.RFC3339)+"\n"), 0o600))
		h := f.hold()
		h.RegisteredAt = nil
		f.write(t, h)
		for _, now := range []time.Time{f.made, f.made.Add(DispatchBackstopTTL - time.Minute)} {
			res, out := f.pass(t, PassActAll, now)
			if !f.there(t, f.instance) {
				t.Fatalf("mapped %v: the instance went %v after registering began\n%s", mapped, now.Sub(f.made), out)
			}
			if len(res.Kept) != 1 || res.Kept[0].Answer() != clidoc.AnswerHeld || !strings.Contains(out, "began to register session "+heldSession) {
				t.Errorf("mapped %v: the pass answered %+v and said %q", mapped, res.Kept, out)
			}
		}
		if _, out := f.pass(t, PassActAll, f.pastTheWait()); f.there(t, f.instance) {
			t.Errorf("mapped %v: the instance stayed after the wait\n%s", mapped, out)
		}
	}
}

// A registration that begins while a pass runs is later than the pass's own
// time, and gets its wait all the same.
func TestHold_UnfinishedSinceThePassBegan(t *testing.T) {
	f := newHeldFixture(t)
	h := f.hold()
	h.RegisteredAt, h.PreparedAt = nil, time.Now()
	f.write(t, h)
	if why := HeldByProgram(f.root, f.instance, h.PreparedAt.Add(-time.Minute)); why.Reason == "" {
		t.Error("the record gave no wait")
	}
}

// A folder of the records that can't be used keeps every instance, and the kept
// line names what to repair.
func TestHold_FolderThatCannotBeUsedIsNamed(t *testing.T) {
	for _, sub := range []string{"", launchreg.HolderDirName} {
		for name, spoil := range map[string]func(*testing.T, string){
			"a link": func(t *testing.T, dir string) {
				must(t, os.RemoveAll(dir))
				must(t, os.Symlink(t.TempDir(), dir))
			},
			"no right to read it": func(t *testing.T, dir string) {
				must(t, os.Chmod(dir, 0))
				t.Cleanup(func() { must(t, os.Chmod(dir, 0o700)) })
			},
		} {
			if name == "no right to read it" && os.Geteuid() == 0 {
				continue // root reads every folder
			}
			t.Run(name+", "+filepath.Join(".niwa-launch", sub), func(t *testing.T) {
				f := newHeldFixture(t)
				must(t, workspace.PrepareStoreDirs(f.root, launchreg.HolderDirName))
				dir := filepath.Join(workspace.LaunchDir(f.root), sub)
				spoil(t, dir)
				res, out := f.pass(t, PassActAll, f.pastTheWait())
				if !f.there(t, f.instance) || len(res.Kept) != 1 || res.Kept[0].Answer() != clidoc.AnswerCouldNotCheck {
					t.Fatalf("the pass answered %+v\n%s", res.Kept, out)
				}
				if kept := strings.Join(strings.Fields(res.Kept[0].Reason), " "); !strings.Contains(kept, dir) {
					t.Errorf("the kept line doesn't name %s: %q", dir, kept)
				}
				printed := 0
				for line := range strings.Lines(out) {
					if !strings.HasPrefix(line, "niwa: kept "+filepath.Base(f.instance)) {
						continue
					}
					if printed++; !strings.Contains(line, dir) {
						t.Errorf("the printed line doesn't name %s: %q", dir, line)
					}
				}
				if printed == 0 {
					t.Errorf("no kept line was printed\n%s", out)
				}
			})
		}
	}
}

// A holder record goes once it keeps nothing, its instance is gone and no
// mapping names its session. Whatever can't be told leaves it.
func TestHold_OldRecordsAreSweptUp(t *testing.T) {
	ended := func(h *launchreg.HolderRecord) { h.ReleasedAt = &h.PreparedAt }
	unfinished := func(h *launchreg.HolderRecord) { h.RegisteredAt = nil }
	gone := func(t *testing.T, f *heldFixture) { must(t, os.RemoveAll(f.instance)) }
	for _, c := range []struct {
		name   string
		change func(*launchreg.HolderRecord)
		set    func(*testing.T, *heldFixture)
		early  bool
		stays  bool
	}{
		{name: "ended", change: ended, set: gone},
		{name: "unfinished past its wait", change: unfinished, set: gone},
		{name: "unfinished in its wait", change: unfinished, set: gone, early: true, stays: true},
		{name: "still held", change: func(*launchreg.HolderRecord) {}, set: gone, stays: true},
		{name: "its instance is there", change: ended, set: func(*testing.T, *heldFixture) {}, stays: true},
		{name: "a link that leads nowhere is there", change: ended, set: func(t *testing.T, f *heldFixture) {
			gone(t, f)
			must(t, os.Symlink(filepath.Join(t.TempDir(), "gone"), f.instance))
		}, stays: true},
		{name: "a mapping names its session", change: ended, set: func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			gone(t, f)
		}, stays: true},
		{name: "a mapping of another session", change: ended, set: func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, otherSession, otherDispatch)
			gone(t, f)
		}},
		{name: "a session record can't be read", change: ended, set: func(t *testing.T, f *heldFixture) {
			gone(t, f)
			must(t, os.MkdirAll(workspace.SessionsDir(f.root), 0o700))
			must(t, os.WriteFile(filepath.Join(workspace.SessionsDir(f.root), otherSession+".json"), []byte("{"), 0o600))
		}, stays: true},
		{name: "a path outside the workspace", change: func(h *launchreg.HolderRecord) {
			ended(h)
			h.Instance = filepath.Join(filepath.Dir(filepath.Dir(h.Instance)), "elsewhere", "ws+a")
		}, set: gone, stays: true},
		{name: "another command has the instance", change: ended, set: func(t *testing.T, f *heldFixture) {
			gone(t, f)
			release, err := instancelock.Take(f.instance, "register")
			must(t, err)
			t.Cleanup(release)
		}, stays: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			c.set(t, f)
			h := f.hold()
			c.change(&h)
			f.write(t, h)
			damaged := f.writeText(t, otherSession, "{")
			now := f.pastTheWait()
			if c.early {
				now = f.made
			}
			var out bytes.Buffer
			if n := SweepLaunchRecords(f.root, filepath.Dir(f.claude), &out, now); n != 0 {
				t.Errorf("the sweep counted %d launch records", n)
			}
			if got := f.there(t, filepath.Join(filepath.Dir(damaged), heldSession+".json")); got != c.stays {
				t.Errorf("the record stayed: %v, want %v\n%s", got, c.stays, &out)
			}
			if !f.there(t, damaged) {
				t.Error("a record niwa can't read went")
			}
		})
	}
}

// A record that changed after the sweep chose it is judged as it is under the
// lock: one that holds by then stays.
func TestHold_SweepReadsTheRecordAgain(t *testing.T) {
	f := newHeldFixture(t)
	must(t, os.RemoveAll(f.instance))
	h := f.hold()
	f.write(t, h)
	chosen := h
	chosen.ReleasedAt = &h.PreparedAt
	must(t, sweepHolder(f.root, chosen, f.pastTheWait()))
	if _, err := launchreg.ReadHolder(f.root, heldSession); err != nil {
		t.Errorf("a record that holds now went: %v", err)
	}
	f.write(t, chosen)
	must(t, sweepHolder(f.root, chosen, f.pastTheWait()))
	if _, err := launchreg.ReadHolder(f.root, heldSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a record that keeps nothing stayed: %v", err)
	}
}

// The sweep leaves an ended record and a launch record when it doesn't get the
// instance's lock. It says why, unless another command has the lock.
func TestHold_SweepWithoutTheLock(t *testing.T) {
	f := newHeldFixture(t)
	h := f.hold()
	h.ReleasedAt = &h.PreparedAt
	f.write(t, h)
	must(t, workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID: heldDispatch, SessionID: heldSession, Agent: "claude", InstanceName: filepath.Base(f.instance), WrittenAt: f.made,
	}))
	must(t, os.RemoveAll(f.instance))
	home := filepath.Dir(f.claude)
	// sweep returns what was said and how many of the two records stayed.
	sweep := func() (string, int) {
		t.Helper()
		var out bytes.Buffer
		SweepLaunchRecords(f.root, home, &out, f.made.Add(LaunchRecordGrace+time.Minute))
		stayed := 0
		for _, path := range []string{
			filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName, heldSession+".json"), f.launchRecord(heldDispatch),
		} {
			if f.there(t, path) {
				stayed++
			}
		}
		return out.String(), stayed
	}

	release, err := instancelock.Take(f.instance, "register")
	must(t, err)
	out, stayed := sweep()
	release()
	if stayed != 2 || out != "" {
		t.Errorf("with the lock taken %d records stayed and the sweep said %q; want both and no word", stayed, out)
	}

	locks := filepath.Join(home, ".niwa", "locks")
	must(t, os.RemoveAll(locks))
	must(t, os.WriteFile(locks, nil, 0o600))
	if out, stayed = sweep(); stayed != 2 {
		t.Errorf("without the lock %d records stayed, want both", stayed)
	}
	for _, says := range []string{"could not remove the holder record of session " + heldSession + ": ", "could not remove launch record "} {
		if strings.Count(out, says) != 1 {
			t.Errorf("the sweep said %q; want one line with %q", out, says)
		}
	}
	if strings.Count(out, "could not take its instance lock") != 2 {
		t.Errorf("the sweep said %q; want the reason in both lines", out)
	}

	must(t, os.Remove(locks))
	if out, stayed = sweep(); stayed != 0 || out != "" {
		t.Errorf("with the lock free %d records stayed and the sweep said %q", stayed, out)
	}
}

// A draft a killed write left goes once the wait is over, in a workspace with no
// holder record too.
func TestHold_OldDraftsAreSweptUp(t *testing.T) {
	f := newHeldFixture(t)
	path := f.writeText(t, heldSession, "{")
	draft := path + "." + heldDispatch + ".tmp"
	must(t, os.Rename(path, draft))
	for _, c := range []struct {
		now    time.Time
		stayed bool
	}{{f.made.Add(DispatchBackstopTTL - time.Minute), true}, {f.pastTheWait(), false}} {
		SweepLaunchRecords(f.root, filepath.Dir(f.claude), io.Discard, c.now)
		if got := f.there(t, draft); got != c.stayed {
			t.Errorf("%v after it was written the draft stayed: %v", c.now.Sub(f.made), got)
		}
	}
}

// foldsCase reports whether the tests' filesystem takes a name in another letter
// case for the same one. Where it doesn't, such a name leads to nothing.
func foldsCase(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "name"), 0o700))
	_, err := os.Stat(filepath.Join(dir, "NAME"))
	return err == nil
}

// A hold is on one dispatch's instance: its dispatch id says so where the
// instance has one, and the folder itself where it has none, however the
// record spells the path.
func TestHold_BelongsToOneInstance(t *testing.T) {
	noID := func(t *testing.T, f *heldFixture) { must(t, os.Remove(workspace.AuthorityRecordPath(f.instance))) }
	for _, c := range []struct {
		name  string
		set   func(*testing.T, *heldFixture, *launchreg.HolderRecord)
		holds bool
	}{
		{"another dispatch, at the same path", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { h.DispatchID = otherDispatch }, false},
		{"this dispatch, moved since", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { h.Instance += "-before" }, true},
		{"no id, the same path", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { noID(t, f) }, true},
		{"no id, through a link", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
			noID(t, f)
			link := filepath.Join(t.TempDir(), "link")
			must(t, os.Symlink(f.root, link))
			h.Instance = filepath.Join(link, filepath.Base(f.instance))
		}, true},
		{"no id, in another letter case", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
			noID(t, f)
			h.Instance = filepath.Join(f.root, strings.ToUpper(filepath.Base(f.instance)))
		}, foldsCase(t)},
		{"no id, a folder that's gone", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
			noID(t, f)
			h.Instance += "-gone"
		}, false},
		{"no id, a path that can't be followed", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
			noID(t, f)
			loop := filepath.Join(t.TempDir(), "loop")
			must(t, os.Symlink(loop, loop))
			h.Instance = loop
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			h := f.hold()
			c.set(t, f, &h)
			f.write(t, h)
			_, out := f.pass(t, PassActAll, f.pastTheWait())
			if got := f.there(t, f.instance); got != c.holds {
				t.Errorf("the instance stayed: %v, want %v\n%s", got, c.holds, out)
			}
		})
	}
}

// A held session that hasn't started has no transcript, and its launch record
// stays, wherever its instance is, until its program ends the hold. It goes when
// the hold was ended, never finished in its wait, or is another dispatch's.
func TestHold_KeepsTheLaunchRecord(t *testing.T) {
	type set = func(*testing.T, *heldFixture, *launchreg.HolderRecord)
	now := func(f *heldFixture) time.Time { return f.made.Add(LaunchRecordGrace + time.Minute) }
	renamed := func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
		must(t, os.Rename(f.instance, f.instance+"-moved"))
	}
	ended := func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { h.ReleasedAt = &h.PreparedAt }
	gone := func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { must(t, os.RemoveAll(f.instance)) }
	nameless := func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { f.writeText(t, "copy", "{") }
	unmapped := func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
		must(t, workspace.DeleteSessionMapping(f.root, heldSession))
	}
	unfinished := func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { h.RegisteredAt = nil }
	for _, c := range []struct {
		name  string
		set   []set
		stays bool
	}{
		{"held", nil, true},
		{"held, its instance renamed", []set{renamed}, true},
		{"held, no instance left", []set{gone}, true},
		{"ended", []set{ended}, false},
		{"ended, its instance renamed", []set{ended, renamed}, false},
		{"unfinished in its wait", []set{unfinished, func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
			h.PreparedAt = now(f).Add(-time.Minute)
		}}, true},
		{"unfinished past its wait, its instance renamed", []set{unfinished, renamed}, false},
		{"another dispatch", []set{func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { h.DispatchID = otherDispatch }}, false},
		{"ended, beside a damaged record of another session", []set{ended, func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
			f.writeText(t, otherSession, "{")
		}}, false},
		{"ended, beside a record whose name isn't a session's", []set{ended, nameless}, false},
		{"ended and not mapped, beside a record whose name isn't a session's", []set{ended, nameless, unmapped}, true},
		{"ended, not mapped and no instance left, beside a record whose name isn't a session's", []set{ended, nameless, unmapped, gone}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			h := f.hold()
			for _, set := range c.set {
				set(t, f, &h)
			}
			f.write(t, h)
			var out bytes.Buffer
			SweepLaunchRecords(f.root, filepath.Dir(f.claude), &out, now(f))
			if got := f.there(t, filepath.Join(workspace.LaunchDir(f.root), heldDispatch+".json")); got != c.stays {
				t.Errorf("the launch record stayed: %v, want %v\n%s", got, c.stays, &out)
			}
		})
	}
}

// The other callers of the rule hear of a hold too, except about an instance
// they made themselves a moment before, which no program can hold.
func TestHold_InJudgeByRule(t *testing.T) {
	f := newHeldFixture(t)
	ask := func(justCreated bool) (removal.Verdict, string) {
		return JudgeByRule(t.Context(), f.root, RollbackUnit{InstancePath: f.instance, Liveness: removal.LivenessGone, JustCreated: justCreated},
			func() (string, error) { return filepath.Join(f.claude, "jobs"), nil }, io.Discard)
	}
	if v, unasked := ask(false); v.Kind != removal.Reap || unasked != "" {
		t.Fatalf("with no hold: %+v, %q", v, unasked)
	}
	f.writeText(t, heldSession, "{")
	if v, unasked := ask(true); v.Kind != removal.Reap || unasked != "" {
		t.Errorf("an instance just made, beside a damaged record: %+v, %q", v, unasked)
	}
	f.write(t, f.hold())
	if v, unasked := ask(false); v.Kind != removal.Keep || unasked != "" || len(v.Checks) != 1 || v.Checks[0].Name != removal.CheckHold {
		t.Errorf("held: %+v, %q", v, unasked)
	}
}

// A hold written after the pass chose the instance is seen under the lock, and
// one written after the rule let it go is seen before the first removal.
func TestHold_WrittenDuringAPass(t *testing.T) {
	f := newHeldFixture(t)
	targets, _, err := SelectBackstopTargets(f.root, filepath.Join(f.claude, "jobs"), f.pastTheWait(), &sessionlist.GraceWarning{})
	must(t, err)
	if len(targets) != 1 {
		t.Fatalf("the backstop chose %+v", targets)
	}
	f.write(t, f.hold())
	a := &PassActor{Ctx: t.Context(), Root: f.root, JobsDir: filepath.Join(f.claude, "jobs"), Now: f.pastTheWait(), LockHolder: "test", Out: io.Discard, Grace: &sessionlist.GraceWarning{}}
	defer a.Close()
	a.Setup(t.Context(), []string{f.instance})
	take := a.TakeUnit(PassUnit{ReapTarget: ReapTarget{InstancePath: f.instance}, backstop: true}, UnitSteps{Gate: NewRemovalGate(f.root, RemoveStepReapBackstop, io.Discard)})
	if take.Reaped || !f.there(t, f.instance) || take.Outcome.Kind != OutcomeKept {
		t.Errorf("written after the choice: %+v", take.Outcome)
	}

	for _, mapped := range []bool{false, true} {
		f = newHeldFixture(t)
		if mapped {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
		}
		before := contents(t, f.instance)
		prev, flipped := AtFlipFunc, false
		AtFlipFunc = func(string) { flipped = true; f.write(t, f.hold()) }
		res, out := f.pass(t, PassActAll, f.pastTheWait())
		AtFlipFunc = prev
		if !flipped {
			t.Fatalf("the pass never got to the removal: %+v\n%s", res, out)
		}
		if !f.there(t, f.instance) || !strings.Contains(out, "holds session "+heldSession) {
			t.Fatalf("written before the removal, mapped %v: %+v\n%s", mapped, res, out)
		}
		if state, err := workspace.LoadState(f.instance); err != nil || !state.IsReady() {
			t.Errorf("the marker isn't restored: %+v, %v", state, err)
		}
		// The marker was written twice, and its state is read above.
		marker := filepath.Join(f.instance, workspace.StateDir, workspace.StateFile)
		if c := changed(before, contents(t, f.instance)); len(c) != 0 && !slices.Equal(c, []string{marker}) {
			t.Errorf("mapped %v: the pass changed %v", mapped, c)
		}
	}
}

// Another process has the instance's lock while it writes the hold: a pass
// meanwhile leaves the instance, and one after it finds the hold.
func TestHold_WrittenByAnotherProcess(t *testing.T) {
	if instance := os.Getenv("NIWA_TEST_HOLD_IN"); instance != "" {
		// TestMain clears HOME in this process too, and the lock is under it.
		t.Setenv("HOME", os.Getenv("NIWA_TEST_HOLD_HOME"))
		release, err := instancelock.Take(instance, "register")
		must(t, err)
		if _, err := os.Stdout.WriteString("locked\n"); err != nil {
			t.Fatal(err)
		}
		_, err = bufio.NewReader(os.Stdin).ReadString('\n')
		must(t, err)
		f := &heldFixture{root: filepath.Dir(instance), instance: instance, made: time.Now()}
		f.write(t, f.hold())
		release()
		return
	}
	f := newHeldFixture(t)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHold_WrittenByAnotherProcess$")
	cmd.Env = append(os.Environ(), "NIWA_TEST_HOLD_IN="+f.instance, "NIWA_TEST_HOLD_HOME="+os.Getenv("HOME"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	outPipe, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	lines := bufio.NewReader(outPipe)
	if line, err := lines.ReadString('\n'); err != nil || line != "locked\n" {
		_ = in.Close()
		rest, _ := io.ReadAll(lines)
		ended := cmd.Wait()
		t.Fatalf("the other process said %q, %v, and ended with %v:\n%s%s", line, err, ended, rest, &stderr)
	}
	if res, out := f.pass(t, PassActAll, f.pastTheWait()); !f.there(t, f.instance) || strings.Contains(out, "holds session") {
		t.Errorf("while the other process has the lock: %+v\n%s", res, out)
	}
	_, err = in.Write([]byte("go on\n"))
	must(t, err)
	rest, _ := io.ReadAll(lines)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the other process: %v\n%s%s", err, rest, &stderr)
	}
	if res, out := f.pass(t, PassActAll, f.pastTheWait()); !f.there(t, f.instance) || !strings.Contains(out, "holds session "+heldSession) {
		t.Errorf("after it wrote the hold: %+v\n%s", res, out)
	}
}

// A create that took longer than the wait writes the pending marker again when
// it ends, and a pass that chose the instance before that leaves it.
func TestBackstop_LeavesAnInstanceMarkedAgain(t *testing.T) {
	f := newHeldFixture(t)
	for _, c := range []struct {
		marked time.Time
		stays  bool
	}{{f.pastTheWait().Add(-time.Minute), true}, {f.made, false}} {
		must(t, os.WriteFile(filepath.Join(f.instance, removal.DispatchPendingMarker), []byte(c.marked.UTC().Format(time.RFC3339)+"\n"), 0o600))
		a := &PassActor{Ctx: t.Context(), Root: f.root, JobsDir: filepath.Join(f.claude, "jobs"), Now: f.pastTheWait(), LockHolder: "test", Out: io.Discard, Grace: &sessionlist.GraceWarning{}}
		a.Setup(t.Context(), []string{f.instance})
		take := a.TakeUnit(PassUnit{ReapTarget: ReapTarget{InstancePath: f.instance}, backstop: true}, UnitSteps{Gate: NewRemovalGate(f.root, RemoveStepReapBackstop, io.Discard)})
		a.Close()
		if got := f.there(t, f.instance); got != c.stays {
			t.Errorf("marked at %v, the instance stayed: %v, want %v: %+v", c.marked, got, c.stays, take.Outcome)
		}
	}
}
