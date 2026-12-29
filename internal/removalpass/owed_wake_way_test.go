package removalpass

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The way out a reason names, the directories without instance state, and two
// sessions in one instance. Every home and instance is the test's own.

const forceInside = "`niwa destroy --force` inside the instance's folder removes it anyway"

// unreadable leaves the session's instance with nothing that says whether the
// wake is over, and nothing a person can repair: no transcript, and Claude Code's
// records in a folder of their own, so that niwa can't rule out the default one.
func (f *heldFixture) unreadable(t *testing.T, dir string) {
	t.Helper()
	f.mapSession(t, dir, heldSession, heldDispatch)
	f.owe(t, dir)
	must(t, os.Remove(sessionlist.TranscriptPath(f.home(), dir, heldSession, heldSession)))
	t.Setenv(claudeconfig.EnvVar, filepath.Join(f.home(), "claude"))
}

func (f *heldFixture) reason(t *testing.T, dir string) string {
	t.Helper()
	items := OwedWakeItems(f.root, dir)
	if len(items) != 1 {
		t.Fatalf("%s is kept for %+v; want one item", filepath.Base(dir), items)
	}
	return items[0].Reason
}

// A reason that nothing can repair names the way past the keep. It names no
// instance, so it fits whatever the name is and never means another one.
func TestOwedWake_TheWayPastInAReason(t *testing.T) {
	for what, name := range map[string]string{
		"plain":            "ws+b-bbbbbbbb",
		"shell characters": "a $(b); c",
		"long":             strings.Repeat("n", 120),
	} {
		t.Run(what, func(t *testing.T) {
			f := newHeldFixture(t)
			dir := f.addInstance(t, name, otherDispatch)
			f.unreadable(t, dir)
			got := f.reason(t, dir)
			if !strings.Contains(got, forceInside) || utf8.RuneCountInString(got) > VerdictEvidenceMax {
				t.Errorf("the reason is %q; want it whole, with %q", got, forceInside)
			}
		})
	}
}

// --force doesn't go past a program's hold, so no reason names it while there is
// one.
func TestOwedWake_TheWayPastBesideAProgramsHold(t *testing.T) {
	f := newHeldFixture(t)
	f.unreadable(t, f.instance)
	f.write(t, f.hold())
	if got := f.reason(t, f.instance); strings.Contains(got, "--force") {
		t.Errorf("the reason names --force while a program holds the instance: %s", got)
	}
	f.write(t, ended(f.hold()))
	if got := f.reason(t, f.instance); !strings.Contains(got, forceInside) {
		t.Errorf("the reason doesn't name the way past once the hold ended: %s", got)
	}
}

// No command removes an instance whose state can't be read.
func TestOwedWake_TheWayPastAnUnreadableState(t *testing.T) {
	f := newHeldFixture(t)
	f.unreadable(t, f.instance)
	must(t, os.WriteFile(filepath.Join(f.instance, workspace.StateDir, workspace.StateFile), []byte("{"), 0o644))
	got := f.reason(t, f.instance)
	if strings.Contains(got, "--force") || strings.Contains(got, "by hand") || !strings.Contains(got, "a person can move the directory out of the workspace root") || utf8.RuneCountInString(got) > VerdictEvidenceMax {
		t.Errorf("the reason is %q; want it whole, with the move and neither --force nor a removal by hand", got)
	}
	for _, want := range []string{"gives up the wake", "its git clones as niwa's guide reference-clones.md says"} {
		if !strings.Contains(got, want) {
			t.Errorf("the reason is %q; want it to say %q", got, want)
		}
	}
}

// While a program holds the instance nobody moves it out either.
func TestOwedWake_TheWayPastAnUnreadableStateBesideAHold(t *testing.T) {
	f := newHeldFixture(t)
	f.unreadable(t, f.instance)
	must(t, os.WriteFile(filepath.Join(f.instance, workspace.StateDir, workspace.StateFile), []byte("{"), 0o644))
	f.write(t, f.hold())
	if got := f.reason(t, f.instance); strings.Contains(got, "a person can") || strings.Contains(got, "--force") {
		t.Errorf("the reason names a way past while a program holds the instance: %s", got)
	}
}

// A directory without instance state may be an instance somebody renamed. It
// stays while a wake is owed for work in a folder of the workspace that is gone,
// whichever record names that folder.
func TestOwedWake_OfADirectoryWithoutState(t *testing.T) {
	records := map[string]func(t *testing.T, f *heldFixture){
		"a marker": func(t *testing.T, f *heldFixture) { f.launchedOnly(t); f.dropLaunch(t); f.mark(t, f.instance) },
		// The transcript and the launch record would name the folder as well.
		"a mapping": func(t *testing.T, f *heldFixture) {
			f.launchedOnly(t)
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			f.dropLaunch(t)
		},
		"the transcript":  func(*testing.T, *heldFixture) {},
		"a launch record": func(t *testing.T, f *heldFixture) { f.launchedOnly(t) },
		"a job entry":     func(t *testing.T, f *heldFixture) { f.launchedOnly(t); f.dropLaunch(t); f.job(t, "done") },
		// The session went on under another id since, and only the one before names
		// the folder.
		"a launch record of the id before": func(t *testing.T, f *heldFixture) {
			f.launchedOnly(t)
			f.dropLaunch(t)
			must(t, workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
				DispatchID: heldDispatch, SessionID: otherSession, Agent: "claude", InstanceName: filepath.Base(f.instance), WrittenAt: f.made}))
			f.wentOn(t)
		},
		"the transcript under the id before": func(t *testing.T, f *heldFixture) {
			from := sessionlist.TranscriptPath(f.home(), f.instance, heldSession, heldSession)
			data, err := os.ReadFile(from)
			must(t, err)
			f.launchedOnly(t)
			f.dropLaunch(t)
			must(t, os.WriteFile(filepath.Join(filepath.Dir(from), otherSession+".jsonl"), data, 0o600))
			f.wentOn(t)
		},
	}
	for _, n := range []int{30, 62, 110} {
		for name, record := range records {
			t.Run(fmt.Sprintf("%s, %d", name, n), func(t *testing.T) {
				fixturews.TempOfLength(t, n)
				f := newHeldFixture(t)
				other := f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch)
				loose := filepath.Join(f.root, "loose")
				must(t, os.Mkdir(loose, 0o755))
				f.owe(t, f.instance)
				record(t, f)
				f.assertFree(t, loose)

				moved := filepath.Join(f.root, "renamed")
				must(t, os.Rename(f.instance, moved))
				must(t, os.Remove(filepath.Join(moved, workspace.StateDir, workspace.StateFile)))
				// The scrubber takes the test's own folder name for a credential.
				gone := filepath.Join("/", filepath.Base(f.root), filepath.Base(f.instance)) + ";"
				short := "its path is too long to show and ends in " + filepath.Base(f.instance) + ";"
				for _, dir := range []string{moved, loose} {
					if got := f.reason(t, dir); !strings.Contains(got, heldSession) || !strings.Contains(got, gone) && (n == 30 || !strings.Contains(got, short)) {
						t.Errorf("the reason for %s is %q; want session %s and folder %s", filepath.Base(dir), got, heldSession, gone)
					}
				}
				f.assertFree(t, other)

				must(t, observe.RemoveUnstickState(f.home(), heldSession))
				f.assertFree(t, moved)
			})
		}
	}
}

// wentOn has a job entry, which names no folder of the workspace, say that the
// session went on from otherSession.
func (f *heldFixture) wentOn(t *testing.T) {
	t.Helper()
	dir := filepath.Join(f.claude, "jobs", otherSession[:8])
	must(t, os.MkdirAll(dir, 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "state.json"),
		[]byte(`{"sessionId":"`+otherSession+`","resumeSessionId":"`+heldSession+`","cwd":"`+filepath.Join(f.home(), "elsewhere")+`"}`), 0o600))
}

// When the state file can't be read either, repairing it can tell more, so the
// reason for a directory without instance state names that.
func TestOwedWake_OfADirectoryWithoutStateAndAnUnreadableStateFile(t *testing.T) {
	f := newHeldFixture(t)
	f.owe(t, f.instance)
	moved := filepath.Join(f.root, "renamed")
	must(t, os.Rename(f.instance, moved))
	must(t, os.Remove(filepath.Join(moved, workspace.StateDir, workspace.StateFile)))
	must(t, os.WriteFile(filepath.Join(observe.UnstickDir(f.home()), heldSession+".json"), []byte("{"), 0o600))
	items := OwedWakeItems(f.root, moved)
	if len(items) != 1 || !items[0].Repair || !strings.Contains(items[0].Reason, "the watcher's state file can't be read") || !strings.Contains(items[0].Reason, heldSession) {
		t.Errorf("the items are %+v, want one to repair that says the state file of %s can't be read", items, heldSession)
	}
}

// The same for another record that can't be read: it may link the session to one that
// went on. The folder to put back is named after it.
func TestOwedWake_OfADirectoryWithoutStateAndAnotherUnreadableRecord(t *testing.T) {
	f := newHeldFixture(t)
	f.owe(t, f.instance)
	f.mark(t, f.instance)
	moved := filepath.Join(f.root, "renamed")
	must(t, os.Rename(f.instance, moved))
	must(t, os.Remove(filepath.Join(moved, workspace.StateDir, workspace.StateFile)))
	must(t, os.WriteFile(filepath.Join(hostdir.ObserverWatchedDir(f.home()), otherSession+".json"), []byte("{"), 0o600))
	items := OwedWakeItems(f.root, moved)
	if len(items) != 1 || !items[0].Repair {
		t.Fatalf("the items are %+v, want one to repair", items)
	}
	marker, folder, _ := strings.Cut(items[0].Reason, otherSession+".json")
	if !strings.Contains(marker, heldSession) || !strings.Contains(folder, "no readable instance state") {
		t.Errorf("the reason is %q; want session %s, the marker that can't be read, and then the folder that is gone", items[0].Reason, heldSession)
	}
}

// A state that can't be read, or that doesn't say where the instance was, is no
// better than none: the directory may have been renamed.
func TestOwedWake_OfARenamedInstanceWhoseStateDoesntSayWhereItWas(t *testing.T) {
	for name, doc := range map[string]string{"not JSON": "{", "of a newer niwa": `{"schema_version": 9999}`, "with no path": "{}"} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			f.owe(t, f.instance)
			moved := filepath.Join(f.root, "renamed")
			must(t, os.Rename(f.instance, moved))
			must(t, os.WriteFile(filepath.Join(moved, workspace.StateDir, workspace.StateFile), []byte(doc), 0o600))
			if got := f.reason(t, moved); !strings.Contains(got, heldSession) || !strings.Contains(got, "no readable instance state") {
				t.Errorf("the reason is %q; want session %s and that the state can't be read", got, heldSession)
			}
			must(t, observe.RemoveUnstickState(f.home(), heldSession))
			f.assertFree(t, moved)
		})
	}
}

// A half-removed instance holds nothing but an empty .niwa/, so a wake owed for
// work in a folder that is gone doesn't keep it. Anything more than that does, and
// so does a directory niwa can't look into.
func TestOwedWake_OfAHalfRemovedInstance(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		kept   bool
	}{
		"nothing but an empty .niwa/": {func(*testing.T, string) {}, false},
		"another file": {func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("notes"), 0o644))
		}, true},
		"another folder": {func(t *testing.T, dir string) { must(t, os.Mkdir(filepath.Join(dir, "app"), 0o755)) }, true},
		"a file in .niwa/": {func(t *testing.T, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, workspace.StateDir, "extra"), []byte("x"), 0o644))
		}, true},
		"no .niwa/": {func(t *testing.T, dir string) { must(t, os.Remove(filepath.Join(dir, workspace.StateDir))) }, true},
		".niwa is a symlink": {func(t *testing.T, dir string) {
			must(t, os.Remove(filepath.Join(dir, workspace.StateDir)))
			must(t, os.Symlink(t.TempDir(), filepath.Join(dir, workspace.StateDir)))
		}, true},
		"the directory is a symlink": {func(t *testing.T, dir string) {
			to := filepath.Join(t.TempDir(), "elsewhere")
			must(t, os.Rename(dir, to))
			must(t, os.Symlink(to, dir))
		}, true},
		"the directory can't be listed": {func(t *testing.T, dir string) { unlistable(t, dir) }, true},
		".niwa/ can't be listed":        {func(t *testing.T, dir string) { unlistable(t, filepath.Join(dir, workspace.StateDir)) }, true},
	} {
		if strings.HasSuffix(name, "can't be listed") && os.Geteuid() == 0 {
			continue // root lists every folder
		}
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			half := filepath.Join(f.root, "half")
			must(t, os.MkdirAll(filepath.Join(half, workspace.StateDir), 0o755))
			f.owe(t, f.instance)
			must(t, os.RemoveAll(f.instance))
			c.change(t, half)
			if !c.kept {
				f.assertFree(t, half)
				return
			}
			if got := f.reason(t, half); !strings.Contains(got, heldSession) || !strings.Contains(got, "which is gone") {
				t.Errorf("the reason is %q; want session %s and the folder that is gone", got, heldSession)
			}
		})
	}
}

// unlistable takes the right to list dir away until the test ends.
func unlistable(t *testing.T, dir string) {
	t.Helper()
	must(t, os.Chmod(dir, 0o311))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

// A session that is gone for good keeps no directory, and neither does a folder
// outside the workspace.
func TestOwedWake_OfADirectoryWithoutStateThatStaysFree(t *testing.T) {
	t.Run("the session is gone for good", func(t *testing.T) {
		f := newHeldFixture(t)
		loose := filepath.Join(f.root, "loose")
		must(t, os.Mkdir(loose, 0o755))
		f.owe(t, f.instance)
		f.mark(t, f.instance)
		must(t, os.MkdirAll(filepath.Join(f.claude, "sessions"), 0o700))
		must(t, os.Remove(sessionlist.TranscriptPath(f.home(), f.instance, heldSession, heldSession)))
		must(t, os.RemoveAll(f.instance))
		f.assertFree(t, loose)
	})
	t.Run("the folder was elsewhere", func(t *testing.T) {
		f := newHeldFixture(t)
		loose := filepath.Join(f.root, "loose")
		must(t, os.Mkdir(loose, 0o755))
		f.owe(t, filepath.Join(f.home(), "elsewhere"))
		f.assertFree(t, loose)
	})
}

// dropLaunch removes the launch record launchedOnly wrote.
func (f *heldFixture) dropLaunch(t *testing.T) {
	t.Helper()
	must(t, workspace.RemoveLaunchRecord(f.root, heldDispatch))
}

// Of two sessions in one instance only one is owed a wake. The reason names that
// one, and once it is gone for good the other one's records keep nothing.
func TestOwedWake_OneOfTwoSessions(t *testing.T) {
	f := newHeldFixture(t)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	f.mapSession(t, f.instance, otherSession, otherDispatch)
	must(t, os.MkdirAll(filepath.Join(f.claude, "sessions"), 0o700))
	f.owe(t, f.instance)
	f.job(t, "done")
	at := f.made.Add(-80 * time.Hour).UTC().Format(time.RFC3339)
	must(t, os.WriteFile(sessionlist.TranscriptPath(f.home(), f.instance, otherSession, otherSession),
		[]byte(`{"type":"user","uuid":"other-1","cwd":"`+f.instance+`","timestamp":"`+at+`","promptSource":"typed","origin":{"kind":"human"},"message":{"role":"user","content":"go on"}}`+"\n"+
			`{"type":"assistant","uuid":"other-2","timestamp":"`+at+`","message":{"id":"m","role":"assistant","model":"a-model","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`+"\n"), 0o600))
	f.assertOwed(t, f.instance)
	if got := f.reason(t, f.instance); strings.Contains(got, otherSession) {
		t.Errorf("the reason names the session that is owed nothing: %s", got)
	}

	must(t, os.Remove(sessionlist.TranscriptPath(f.home(), f.instance, heldSession, heldSession)))
	must(t, os.RemoveAll(filepath.Join(f.claude, "jobs", heldSession[:8])))
	f.assertFree(t, f.instance)
}

// Up to a length of the path, a reason announces what it leaves out. With a longer
// path there is no room for that, and the path is still whole.
func TestWorded_ALongPathLeavesNoRoomForTheAnnouncement(t *testing.T) {
	const id = "99999999-0000-4000-8000-000000000009"
	line := obstacle{step: "a line of its transcript doesn't parse, and may name the folder it worked in", path: "/p/" + id + ".jsonl", unread: true}
	for _, k := range []struct {
		home            int
		named, announce bool
	}{{80, true, false}, {92, false, true}, {110, false, false}, {180, false, false}} {
		state := filepath.Join("/"+strings.Repeat("h", k.home-1), ".niwa", "observer", "unstick", id+".json")
		w := worded(id, removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeStateUnread + "the unstick state " + state + " doesn't parse", Repair: true}, []obstacle{line})
		if named := strings.Contains(w.Reason, "a line of its transcript"); named != k.named {
			t.Errorf("a home of %d: the second reason is there: %v, want %v:\n%s", k.home, named, k.named, w.Reason)
		}
		if announced := strings.HasSuffix(w.Reason, wakeMoreLater); announced != k.announce {
			t.Errorf("a home of %d: the announcement is there: %v, want %v:\n%s", k.home, announced, k.announce, w.Reason)
		}
		if !w.Repair || !strings.Contains(w.Reason, state) {
			t.Errorf("a home of %d: the reason doesn't name the state file to repair:\n%s", k.home, w.Reason)
		}
	}
}
