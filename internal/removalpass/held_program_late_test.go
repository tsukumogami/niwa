package removalpass

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests write a hold while a removal is on its way, after the first time
// it asked for one.

func (f *heldFixture) configure(t *testing.T, tables string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(f.root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n\n"+tables), 0o644))
}

func (f *heldFixture) launchRecord(dispatchID string) string {
	return filepath.Join(workspace.LaunchDir(f.root), dispatchID+".json")
}

// swap puts value in a package's variable until the test ends.
func swap[T any](t *testing.T, at *T, value T) {
	t.Helper()
	prev := *at
	*at = value
	t.Cleanup(func() { *at = prev })
}

// onProcesses runs do at each listing of processes.
func onProcesses(t *testing.T, do func()) {
	t.Helper()
	swap(t, &ListProcessesFunc, func(context.Context, *removal.Env) *removal.Listing {
		do()
		return &removal.Listing{}
	})
}

// A hold written after the unit was judged keeps its build trees: of a stopped
// session's unit, and of one the pass took up and kept, mapped or not.
func TestHold_WrittenBeforeATrim(t *testing.T) {
	for _, unit := range []string{"stopped", "gone", "unmapped"} {
		for _, when := range []string{"never", "during the process listing", "during the gate"} {
			t.Run(unit+", "+when, func(t *testing.T) {
				f := newHeldFixture(t)
				if unit != "unmapped" {
					f.mapSession(t, f.instance, heldSession, heldDispatch)
				}
				if unit == "stopped" {
					f.job(t, "stopped")
				}
				judged := false
				switch when {
				case "during the process listing":
					onProcesses(t, func() {
						if judged {
							f.write(t, f.hold())
						}
					})
				case "during the gate":
					data, err := json.Marshal(f.hold())
					must(t, err)
					to := f.writeText(t, heldSession, string(data))
					from := filepath.Join(t.TempDir(), "record.json")
					must(t, os.Rename(to, from))
					f.configure(t, fmt.Sprintf("[session.before_remove]\ncommand = %q\n", "mv '"+from+"' '"+to+"'"))
				}
				swap(t, &EvaluateFunc, func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
					judged = true
					return removal.Verdict{Kind: removal.KeepAndTrim, Trim: []string{"repo/target/"},
						Checks: []removal.Check{{Name: removal.CheckHold, Class: removal.KeepHeld, Evidence: "a test"}}}
				})
				trimmed := 0
				swap(t, &TrimTreeFunc, func(string, string) error { trimmed++; return nil })

				_, out := f.pass(t, PassActAll, f.pastTheWait())
				want := 0
				if when == "never" {
					want = 1
				}
				if named := strings.Count(out, "niwa: trimmed repo/target/ in "); !judged || trimmed != want || named != want {
					t.Errorf("judged %v, %d build trees went and the pass named %d, want %d\n%s", judged, trimmed, named, want, out)
				}
				if said := strings.Contains(out, "niwa: kept build tree repo/target/ in ") && strings.Contains(out, "holds session "+heldSession); said != (want == 0) {
					t.Errorf("the pass said %q", out)
				}
			})
		}
	}
}

// The other callers of the rule hear of a hold that is there from the start,
// and of one written while the instance is judged.
func TestHold_InJudgeByRuleMappedAndLate(t *testing.T) {
	for _, mapped := range []bool{false, true} {
		for _, when := range []string{"never", "before", "meanwhile"} {
			t.Run(fmt.Sprintf("mapped %v, %s", mapped, when), func(t *testing.T) {
				f := newHeldFixture(t)
				if mapped {
					f.mapSession(t, f.instance, heldSession, heldDispatch)
				}
				listed := false
				onProcesses(t, func() {
					listed = true
					if when == "meanwhile" {
						f.write(t, f.hold())
					}
				})
				if when == "before" {
					f.write(t, f.hold())
				}
				v, unasked := JudgeByRule(t.Context(), f.root, RollbackUnit{InstancePath: f.instance, Liveness: removal.LivenessGone},
					func() (string, error) { return filepath.Join(f.claude, "jobs"), nil }, io.Discard)
				if unasked != "" || listed != (when != "before") {
					t.Fatalf("unasked %q, processes listed %v", unasked, listed)
				}
				if when == "never" {
					if v.Kind != removal.Reap {
						t.Errorf("with no hold: %+v", v)
					}
					return
				}
				if v.Kind != removal.Keep || len(v.Checks) != 1 || v.Checks[0].Name != removal.CheckHold || !strings.Contains(v.Checks[0].Evidence, heldSession) {
					t.Errorf("the verdict is %+v; want the hold's keep", v)
				}
			})
		}
	}
}

// A caller can set the liveness check of a verdict that keeps aside, so a hold
// written while the instance is judged is in that verdict too, beside the check.
func TestHold_InJudgeByRuleBesideAnotherKeep(t *testing.T) {
	f := newHeldFixture(t)
	onProcesses(t, func() { f.write(t, f.hold()) })
	v, unasked := JudgeByRule(t.Context(), f.root, RollbackUnit{InstancePath: f.instance, Liveness: removal.LivenessLive},
		func() (string, error) { return filepath.Join(f.claude, "jobs"), nil }, io.Discard)
	if unasked != "" || v.Kind != removal.Keep || len(v.Checks) < 2 {
		t.Fatalf("the verdict is %+v (unasked %q); want a keep on liveness and on the hold", v, unasked)
	}
	if last := v.Checks[len(v.Checks)-1]; last.Name != removal.CheckHold || !strings.Contains(last.Evidence, heldSession) {
		t.Errorf("the last check is %+v; want the hold's", last)
	}
}

// A hold joins the checks of a verdict that keeps, with or without build trees
// to trim, and takes the place of one that lets the instance go. The rule lists
// trees only in a keep-and-trim verdict. Every row has some here on purpose: a
// held instance loses none, whatever kind of verdict names them.
func TestKeptByHold(t *testing.T) {
	why := HeldWhy("a program holds it")
	live := removal.Check{Name: removal.CheckLiveness}
	for _, c := range []struct {
		name   string
		kind   removal.Kind
		checks []removal.Check
		want   []removal.CheckName
	}{
		{"reap", removal.Reap, nil, []removal.CheckName{removal.CheckHold}},
		{"keep", removal.Keep, []removal.Check{live}, []removal.CheckName{removal.CheckLiveness, removal.CheckHold}},
		{"keep and trim", removal.KeepAndTrim, []removal.Check{live}, []removal.CheckName{removal.CheckLiveness, removal.CheckHold}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := keptByHold(removal.Verdict{Kind: c.kind, Checks: c.checks, Trim: []string{"repo/target/"}}, why)
			var names []removal.CheckName
			for _, check := range got.Checks {
				names = append(names, check.Name)
			}
			if got.Kind != removal.Keep || len(got.Trim) != 0 || !slices.Equal(names, c.want) {
				t.Errorf("keeps without a trim: %v; checks %q, trim %q; want a keep on %q with no trim", got.Kind == removal.Keep, names, got.Trim, c.want)
			}
		})
	}
}

// A hold written while the instance is judged leaves nothing to trim in a
// verdict that would have trimmed. The case can't happen today: JudgeByRule
// never sets Policy.Trim, and without it the rule gives no such verdict. The
// test puts one in the rule's place, for the day a caller asks for a trim here.
func TestHold_InJudgeByRuleOverATrim(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("held %v", held), func(t *testing.T) {
			f := newHeldFixture(t)
			live := removal.Check{Name: removal.CheckLiveness}
			swap(t, &judgeByRuleFunc, func(_ context.Context, _ removal.Unit, p removal.Policy) removal.Verdict {
				if p.Trim {
					t.Error("JudgeByRule asks for a trim now; judge a real build tree here instead")
				}
				if held {
					f.write(t, f.hold())
				}
				return removal.Verdict{Kind: removal.KeepAndTrim, Checks: []removal.Check{live}, Trim: []string{"repo/target/"}}
			})
			v, unasked := JudgeByRule(t.Context(), f.root, RollbackUnit{InstancePath: f.instance, Liveness: removal.LivenessGone},
				func() (string, error) { return filepath.Join(f.claude, "jobs"), nil }, io.Discard)
			if unasked != "" {
				t.Fatalf("the rule wasn't asked: %s", unasked)
			}
			if !held {
				if v.Kind != removal.KeepAndTrim || len(v.Trim) != 1 || len(v.Checks) != 1 {
					t.Errorf("with no hold the verdict is %+v; want the rule's own", v)
				}
				return
			}
			if v.Kind != removal.Keep || len(v.Trim) != 0 || len(v.Checks) != 2 || v.Checks[1].Name != removal.CheckHold || !strings.Contains(v.Checks[1].Evidence, heldSession) {
				t.Errorf("the verdict is %+v; want a keep on liveness and on the hold, with nothing to trim", v)
			}
		})
	}
}

// The sweep asks for a hold again once it has looked for the transcript, under
// the instance's lock. A lock another command has keeps the record, silently,
// with its instance there or gone.
func TestHold_LaunchRecordIsAskedAboutAgain(t *testing.T) {
	ended := func(f *heldFixture) launchreg.HolderRecord {
		h := f.hold()
		h.ReleasedAt = &h.PreparedAt
		return h
	}
	for _, gone := range []bool{false, true} {
		for _, c := range []struct {
			name         string
			before       bool
			during, held bool
			stays        bool
		}{
			{name: "an ended hold", before: true},
			{name: "a hold written during the search", during: true, stays: true},
			{name: "a hold taken up again during the search", before: true, during: true, stays: true},
			{name: "another command has the instance", before: true, held: true, stays: true},
		} {
			t.Run(fmt.Sprintf("%s, instance gone %v", c.name, gone), func(t *testing.T) {
				f := newHeldFixture(t)
				f.mapSession(t, f.instance, heldSession, heldDispatch)
				if gone {
					must(t, os.RemoveAll(f.instance))
				}
				if c.before {
					f.write(t, ended(f))
				}
				searched := false
				swap(t, &findTranscriptFunc, func(q sessiontranscript.Query) (sessiontranscript.Found, error) {
					searched = true
					found, err := sessiontranscript.Find(q)
					if c.during {
						f.write(t, f.hold())
					}
					return found, err
				})
				if c.held {
					release, err := instancelock.Take(f.instance, "register")
					must(t, err)
					defer release()
				}
				var out bytes.Buffer
				n := SweepLaunchRecords(f.root, filepath.Dir(f.claude), &out, f.made.Add(LaunchRecordGrace+time.Minute))
				if got := f.there(t, f.launchRecord(heldDispatch)); !searched || got != c.stays || (n == 0) != c.stays || out.Len() != 0 {
					t.Errorf("searched %v; the launch record stayed: %v, want %v; the sweep counted %d and said %q", searched, got, c.stays, n, &out)
				}
			})
		}
	}
}

// The sweep of launch records takes a lock only where there may be a holder
// record. A workspace without one is swept as before there were any, even while
// another command has the instance.
func TestHold_LaunchRecordSweepLocksOnlyBesideHolderRecords(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(*testing.T, *heldFixture)
		locks bool
	}{
		{"no folder", func(*testing.T, *heldFixture) {}, false},
		{"an empty folder", func(t *testing.T, f *heldFixture) {
			must(t, workspace.PrepareStoreDirs(f.root, launchreg.HolderDirName))
		}, false},
		{"a write's temporary file", func(t *testing.T, f *heldFixture) {
			must(t, workspace.PrepareStoreDirs(f.root, launchreg.HolderDirName))
			must(t, os.WriteFile(filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName, heldSession+".json.tmp"), nil, 0o600))
		}, false},
		{"a record of another session", func(t *testing.T, f *heldFixture) { f.writeText(t, otherSession, "{") }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			c.set(t, f)
			var taken []string
			try := instancelock.TryFunc
			swap(t, &instancelock.TryFunc, func(instancePath, holder string) (func(), error) {
				taken = append(taken, instancePath)
				return try(instancePath, holder)
			})
			if n := SweepLaunchRecords(f.root, filepath.Dir(f.claude), io.Discard, f.made.Add(LaunchRecordGrace+time.Minute)); n != 1 || f.there(t, f.launchRecord(heldDispatch)) {
				t.Errorf("the launch record stayed: the sweep counted %d", n)
			}
			if c.locks && (len(taken) != 1 || taken[0] != f.instance) || !c.locks && len(taken) != 0 {
				t.Errorf("the sweep took the locks of %q, want one: %v", taken, c.locks)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(filepath.Dir(f.claude)), "home", ".niwa", "locks")); (err == nil) != c.locks {
				t.Errorf("the lock folder: %v, want one: %v", err, c.locks)
			}
		})
	}
}

// A damaged holder record keeps its instance when somebody renamed it, though the
// session's mapping still names the old path, and keeps no more than that.
func TestHold_UnreadRecordOfARenamedInstance(t *testing.T) {
	noID := func(t *testing.T, dir string) { must(t, os.Remove(workspace.AuthorityRecordPath(dir))) }
	for _, c := range []struct {
		name string
		// set changes the held instance, now at moved, before the pass.
		set func(t *testing.T, f *heldFixture, moved string)
		// held and unmapped say whether the renamed instance and one no mapping
		// names stay.
		held, unmapped bool
	}{
		{"renamed, with its dispatch id", func(*testing.T, *heldFixture, string) {}, true, false},
		{"renamed, without one", func(t *testing.T, f *heldFixture, moved string) { noID(t, moved) }, true, false},
		{"renamed, and the mapping has none", func(t *testing.T, f *heldFixture, moved string) {
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			m, err := workspace.ReadSessionMapping(f.root, heldSession)
			must(t, err)
			m.DispatchID = ""
			must(t, workspace.WriteSessionMapping(f.root, m))
		}, true, true},
		{"removed", func(t *testing.T, f *heldFixture, moved string) { must(t, os.RemoveAll(moved)) }, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHeldFixture(t)
			mapped := f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch)
			unmapped := f.addInstance(t, "ws+c-cccccccc", "cccccccc-cccc-4ccc-8ccc-cccccccccccc")
			f.mapSession(t, f.instance, heldSession, heldDispatch)
			f.mapSession(t, mapped, otherSession, otherDispatch)
			// The session still has a job entry, so its mapping stays.
			f.job(t, "stopped")
			f.writeText(t, heldSession, "{")
			moved := filepath.Join(f.root, "ws+d-dddddddd")
			must(t, os.Rename(f.instance, moved))
			c.set(t, f, moved)
			_, out := f.pass(t, PassActAll, f.pastTheWait())
			if got := f.there(t, moved); got != c.held {
				t.Errorf("the renamed instance stayed: %v, want %v\n%s", got, c.held, out)
			}
			if f.there(t, mapped) {
				t.Errorf("another session's instance stayed\n%s", out)
			}
			if got := f.there(t, unmapped); got != c.unmapped {
				t.Errorf("the unmapped instance stayed: %v, want %v\n%s", got, c.unmapped, out)
			}
		})
	}
}

// The kept line names the record that keeps the instance and the program it
// says, which is the record's own word and is made safe to print.
func TestHold_KeptLineNamesTheRecord(t *testing.T) {
	loop := filepath.Join(t.TempDir(), "loop")
	must(t, os.Symlink(loop, loop))
	for _, c := range []struct {
		name   string
		change func(*testing.T, *heldFixture, *launchreg.HolderRecord)
		answer string
	}{
		{"held", func(*testing.T, *heldFixture, *launchreg.HolderRecord) {}, clidoc.AnswerHeld},
		{"unfinished", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) { h.RegisteredAt = nil }, clidoc.AnswerHeld},
		{"a path that can't be followed", func(t *testing.T, f *heldFixture, h *launchreg.HolderRecord) {
			must(t, os.Remove(workspace.AuthorityRecordPath(f.instance)))
			h.Instance = loop
		}, clidoc.AnswerCouldNotCheck},
	} {
		for program, says := range map[string]string{
			"a.program":                       "(a.program, ",
			"":                                "(",
			" \n":                             "(",
			"a\x1b[2J.program\nniwa: removed": "(a.program niwa: removed, ",
			strings.Repeat("long ", 100):      "(" + strings.Repeat("long ", 11) + "lo..., ",
		} {
			t.Run(fmt.Sprintf("%s, %.20q", c.name, program), func(t *testing.T) {
				f := newHeldFixture(t)
				h := f.hold()
				h.Program = program
				c.change(t, f, &h)
				f.write(t, h)
				why := HeldByProgram(f.root, f.instance, f.made)
				want := says + filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName, heldSession+".json") + ")"
				if why.Answer != c.answer || !strings.Contains(why.Reason, want) {
					t.Errorf("the hold says %+v; want %q in it", why, want)
				}
			})
		}
	}
}

// A half-removed folder is finished by the pass unless a hold is on it by its
// turn, and a mapping of its session changes nothing of that.
func TestHold_OnALeftover(t *testing.T) {
	for _, mapped := range []bool{false, true} {
		for _, when := range []string{"never", "before", "meanwhile"} {
			t.Run(fmt.Sprintf("mapped %v, %s", mapped, when), func(t *testing.T) {
				f := newHeldFixture(t)
				if mapped {
					f.mapSession(t, f.instance, heldSession, heldDispatch)
				}
				empty := func(dir string) {
					must(t, os.RemoveAll(filepath.Join(dir, ".niwa")))
					must(t, os.Mkdir(filepath.Join(dir, ".niwa"), 0o755))
				}
				empty(f.instance)
				// One that comes before it, whose removal is when the record appears.
				first := f.addInstance(t, "ws+a-00000000", otherDispatch)
				empty(first)
				remove := RemoveInstanceFunc
				swap(t, &RemoveInstanceFunc, func(p *workspace.DestroyPlan, at string) error {
					if when == "meanwhile" && at == first {
						f.write(t, f.hold())
					}
					return remove(p, at)
				})
				if when == "before" {
					f.write(t, f.hold())
				}
				res, out := f.pass(t, PassActAll, f.pastTheWait())
				if f.there(t, first) {
					t.Fatalf("the other leftover stayed, so this shows nothing\n%s", out)
				}
				if got := f.there(t, f.instance); got != (when != "never") {
					t.Fatalf("the leftover stayed: %v\n%s", got, out)
				}
				if when != "never" && (len(res.Kept) != 1 || !strings.Contains(out, "holds session "+heldSession)) {
					t.Errorf("the pass answered %+v and said %q; want one kept line naming the hold", res.Kept, out)
				}
			})
		}
	}
}

// A held leftover whose name isn't a dispatch's is named here, since the
// backstop, which names the others, never looks at one.
func TestHold_OnALeftoverWithAnOrdinaryName(t *testing.T) {
	for _, held := range []bool{false, true} {
		f := newHeldFixture(t)
		dir := f.addInstance(t, "ws-2", otherDispatch)
		must(t, os.RemoveAll(filepath.Join(dir, ".niwa")))
		must(t, os.Mkdir(filepath.Join(dir, ".niwa"), 0o755))
		if held {
			h := f.hold()
			h.Instance, h.DispatchID = dir, otherDispatch
			f.write(t, h)
		}
		res, out := f.pass(t, PassActAll, f.pastTheWait())
		if got := f.there(t, dir); got != held {
			t.Fatalf("held %v: the leftover stayed: %v\n%s", held, got, out)
		}
		if held && (len(res.Kept) != 1 || !strings.Contains(out, "niwa: kept ws-2: ") || !strings.Contains(out, "holds session "+heldSession)) {
			t.Errorf("the pass answered %+v and said %q; want one kept line naming the hold", res.Kept, out)
		}
	}
}

// The over question is asked of no unit that a hold came on after the pass
// chose it.
func TestHold_WrittenBeforeTheOverQuestion(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := newHeldFixture(t)
		f.mapSession(t, f.instance, heldSession, heldDispatch)
		f.job(t, "stopped")
		asked := filepath.Join(t.TempDir(), "asked")
		f.configure(t, fmt.Sprintf("[session.over]\ncommand = %q\n", ": > '"+asked+"'; exit 1"))
		listed := false
		onProcesses(t, func() {
			// The first listing is made once the stopped units are chosen.
			if listed = true; late {
				f.write(t, f.hold())
			}
		})
		res, out := f.pass(t, PassActAll, f.pastTheWait())
		if !listed || len(res.Over) != 1 {
			t.Fatalf("late %v: listed %v, the over question %+v\n%s", late, listed, res.Over, out)
		}
		if f.there(t, asked) == late || res.Over[0].Asked == late || strings.Contains(res.Over[0].Skipped, "holds session") != late {
			t.Errorf("late %v: the over question: %+v", late, res.Over[0])
		}
	}
}

// A plain dispatch writes its first pending marker after its create released the
// lock. One whose create took longer than the wait is chosen by its folder's
// age, and stays whole when the marker is there by the time the pass has the
// lock. The same old instance goes without it.
func TestBackstop_LeavesAnInstanceFirstMarkedAfterTheChoice(t *testing.T) {
	for _, late := range []bool{true, false} {
		f := newHeldFixture(t)
		marker := filepath.Join(f.instance, removal.DispatchPendingMarker)
		must(t, os.Remove(marker))
		now := time.Now()
		old := now.Add(-DispatchBackstopTTL - time.Minute)
		must(t, os.Chtimes(f.instance, old, old))
		targets, _, err := SelectBackstopTargets(f.root, filepath.Join(f.claude, "jobs"), now, nil)
		must(t, err)
		if len(targets) != 1 || targets[0].InstancePath != f.instance {
			t.Fatalf("the backstop chose %+v", targets)
		}
		before := contents(t, f.instance)
		listed := false
		onProcesses(t, func() {
			// The first listing is made once the backstop has chosen.
			if !listed && late {
				must(t, launchreg.WritePending(f.instance))
			}
			listed = true
		})
		res, out := f.pass(t, PassActAll, now)
		if !listed {
			t.Fatalf("late %v: the pass never chose the instance\n%s", late, out)
		}
		if got := f.there(t, f.instance); got != late || (res.Reaped == 0) != late {
			t.Fatalf("late %v: the instance stayed: %v, %d reaped\n%s", late, got, res.Reaped, out)
		}
		if !late {
			continue
		}
		after := contents(t, f.instance)
		for path, data := range before {
			if after[path] != data {
				t.Errorf("the pass changed %s", path)
			}
		}
		if !f.there(t, marker) || len(after) != len(before)+1 {
			t.Errorf("the instance isn't as it was: %d entries before, %d after", len(before), len(after))
		}
	}
}

// A person who repairs the folder of the holder records, by removing a link in
// its place as the refusal says, is told to keep the records.
func TestHold_FolderLineSaysToKeepTheRecords(t *testing.T) {
	f := newHeldFixture(t)
	must(t, workspace.PrepareStoreDirs(f.root))
	dir := filepath.Join(workspace.LaunchDir(f.root), launchreg.HolderDirName)
	must(t, os.Symlink(t.TempDir(), dir))
	why := HeldByProgram(f.root, f.instance, time.Now())
	if !strings.Contains(why.Reason, dir) || !strings.Contains(why.Reason, "keep the holder records") {
		t.Errorf("the reason is %q; want one that names %s and says to keep the records", why.Reason, dir)
	}
}
