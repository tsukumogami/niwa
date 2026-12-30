package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What the workspace's commands hear in NIWA_SESSION_IDS, and when they aren't
// asked, while the session records change under a removal.

// idLog is a command fragment that appends "ids:<NIWA_SESSION_IDS>" to a file, and
// the file.
func idLog(t *testing.T) (command, log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "ids.log")
	return fmt.Sprintf(`echo "ids:$NIWA_SESSION_IDS" >> '%s'`, log), log
}

// bothIDs is the line idLog's command writes for the fixture's instance with
// besideID as its second session: every id, in the order of the ids.
const bothIDs = "ids:" + passSessionID + " " + besideID

// damageBeside gives the instance at inst a second session, gone like the first,
// whose record is damaged, and returns what repairs it.
func damageBeside(t *testing.T, root, inst string) (repair func()) {
	t.Helper()
	writeTestFile(t, filepath.Join(workspace.SessionsDir(root), besideID+".json"), damagedRecordAt(besideID, inst, time.Now()))
	return func() { mapEphemeral(t, root, besideID, inst, true) }
}

// atLock runs hook when the instance's lock is taken for the nth time.
func atLock(t *testing.T, inst string, nth int, hook func()) {
	t.Helper()
	prev, n := instancelock.TryFunc, 0
	instancelock.TryFunc = func(path, holder string) (func(), error) {
		release, err := prev(path, holder)
		if path == inst && err == nil {
			if n++; n == nth {
				hook()
			}
		}
		return release, err
	}
	t.Cleanup(func() { instancelock.TryFunc = prev })
}

// loseStore makes the session store at root unreadable, and returns what puts it
// back.
func loseStore(t *testing.T, root string) (back func()) {
	t.Helper()
	dir := workspace.SessionsDir(root)
	if err := os.Rename(dir, dir+"-aside"); err != nil {
		t.Error(err)
	}
	writeTestFile(t, dir, "")
	return func() {
		if err := os.Remove(dir); err != nil {
			t.Error(err)
		}
		if err := os.Rename(dir+"-aside", dir); err != nil {
			t.Error(err)
		}
	}
}

// atTheRule runs hook with the first unit the rule judges, right after it has,
// which is after every earlier read of the unit's records.
func atTheRule(t *testing.T, hook func(inst string)) {
	t.Helper()
	prev, done := removalpass.EvaluateFunc, false
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		v := prev(ctx, u, p)
		if !done {
			done = true
			hook(u.InstancePath)
		}
		return v
	}
	t.Cleanup(func() { removalpass.EvaluateFunc = prev })
}

// afterTheFacts runs hook once a unit's sessions' facts were first read, which is
// the last read before the over command is asked.
func afterTheFacts(t *testing.T, hook func()) {
	t.Helper()
	prev, done := removalpass.UnitSessionFactsFunc, false
	removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobs string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
		facts, read := prev(ctx, root, inst, jobs, now, warn)
		if !done {
			done = true
			hook()
		}
		return facts, read
	}
	t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })
}

// goneUnit is a pass over one instance whose sessions are gone, with a
// before_remove command that logs the ids it is told.
func goneUnit(t *testing.T) (passFixture, string) {
	t.Helper()
	f := newPassFixture(t)
	lockTestHome(t)
	command, log := idLog(t)
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", command))
	return f, log
}

func TestCommandSessionIDs_BeforeRemoveInAPass(t *testing.T) {
	pass := func(t *testing.T, f passFixture) int {
		t.Helper()
		n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	t.Run("no damaged record", func(t *testing.T) {
		f, log := goneUnit(t)
		mapEphemeral(t, f.root, besideID, f.inst, true)
		if n := pass(t, f); n != 1 {
			t.Errorf("reaped %d, want the instance removed\n%s", n, f.stderr.String())
		}
		if got := gateRuns(t, log); !slices.Equal(got, []string{bothIDs}) {
			t.Errorf("the command heard %q, want %q once", got, bothIDs)
		}
	})
	t.Run("repaired while the pass runs", func(t *testing.T) {
		f, log := goneUnit(t)
		atLock(t, f.inst, 1, damageBeside(t, f.root, f.inst))
		if n := pass(t, f); n != 1 {
			t.Errorf("reaped %d, want the instance removed\n%s", n, f.stderr.String())
		}
		if got := gateRuns(t, log); !slices.Equal(got, []string{bothIDs}) {
			t.Errorf("the command heard %q, want %q once", got, bothIDs)
		}
	})
	t.Run("the records can't be read any more", func(t *testing.T) {
		f, log := goneUnit(t)
		atTheRule(t, func(string) { loseStore(t, f.root) })
		// The pass's own later look at the records fails too, which ends it.
		if n, err := reapWorkspace(f.root, f.jobsDir, time.Now()); n != 0 {
			t.Errorf("reaped %d (%v), want the instance kept", n, err)
		}
		if got := gateRuns(t, log); len(got) != 0 {
			t.Errorf("the command was asked: %q", got)
		}
		assertInstancesExist(t, f.root, "test-ws-pass")
		if out := f.stderr.String(); !strings.Contains(out, "the instance's sessions couldn't be read") {
			t.Errorf("the pass doesn't say why it kept the instance:\n%s", out)
		}
	})
	t.Run("damaged while the pass runs", func(t *testing.T) {
		f, log := goneUnit(t)
		atTheRule(t, func(string) { damageBeside(t, f.root, f.inst) })
		if n := pass(t, f); n != 0 {
			t.Errorf("reaped %d, want the instance kept", n)
		}
		if got := gateRuns(t, log); len(got) != 0 {
			t.Errorf("the command was asked: %q", got)
		}
		if out := f.stderr.String(); !strings.Contains(out, "session record "+besideID+".json is damaged and may name this instance") {
			t.Errorf("the pass doesn't name the damaged record:\n%s", out)
		}
	})
}

func TestCommandSessionIDs_BeforeRemoveInRetire(t *testing.T) {
	setup := func(t *testing.T) (retireFixture, string) {
		f := newRetireFixture(t, true)
		command, log := idLog(t)
		appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", command))
		return f, log
	}
	t.Run("no damaged record", func(t *testing.T) {
		f, log := setup(t)
		mapEphemeral(t, f.root, besideID, f.inst, true)
		if out, errOut, err := f.run(t, passSessionID); err != nil {
			t.Errorf("retire: %v\n%s%s", err, out, errOut)
		}
		if got := gateRuns(t, log); !slices.Equal(got, []string{bothIDs}) {
			t.Errorf("the command heard %q, want %q once", got, bothIDs)
		}
	})
	t.Run("the records can't be read any more", func(t *testing.T) {
		f, log := setup(t)
		atTheRule(t, func(string) { loseStore(t, f.root) })
		out, errOut, err := f.run(t, "test-ws-pass")
		if got := gateRuns(t, log); len(got) != 0 {
			t.Errorf("the command was asked: %q", got)
		}
		if err == nil {
			t.Errorf("retire ended without an error:\n%s%s", out, errOut)
		}
		assertInstancesExist(t, f.root, "test-ws-pass")
		if said := fmt.Sprint(out, errOut, f.stderr, err); !strings.Contains(said, "the instance's sessions couldn't be read") {
			t.Errorf("retire doesn't say why it kept the instance:\n%s", said)
		}
	})
}

// The over command's yes marks the instance, so it hears every session too.
func TestCommandSessionIDs_Over(t *testing.T) {
	setup := func(t *testing.T) (markedPass, string) {
		f := newMarkedPass(t, 1, true)
		command, log := idLog(t)
		f.setOverCommand(t, command+"; exit 1", "")
		return f, log
	}
	t.Run("no damaged record", func(t *testing.T) {
		f, log := setup(t)
		f.addSession(t, besideID)
		f.run(t)
		if got := gateRuns(t, log); !slices.Equal(got, []string{bothIDs}) {
			t.Errorf("the command heard %q, want %q once", got, bothIDs)
		}
	})
	t.Run("repaired while the pass runs", func(t *testing.T) {
		f, log := setup(t)
		atLock(t, f.inst, 1, damageBeside(t, f.root, f.inst))
		f.run(t)
		if got := gateRuns(t, log); !slices.Equal(got, []string{bothIDs}) {
			t.Errorf("the command heard %q, want %q once", got, bothIDs)
		}
	})
	t.Run("records not in the order of their ids", func(t *testing.T) {
		f, log := setup(t)
		unsortRecords(t, f)
		f.run(t)
		if got := gateRuns(t, log); !slices.Equal(got, []string{bothIDs}) {
			t.Errorf("the command heard %q, want %q once", got, bothIDs)
		}
	})
	t.Run("the records can't be read any more", func(t *testing.T) {
		f := newMarkedPass(t, 0, true)
		command, log := idLog(t)
		f.setOverCommand(t, command, "")
		afterTheFacts(t, func() { loseStore(t, f.root) })
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if got := gateRuns(t, log); len(got) != 0 {
			t.Errorf("the command was asked: %q", got)
		}
		if m := f.mark(); m.Kind != removal.MarkNone {
			t.Errorf("a mark was written: %+v", m)
		}
		assertInstancesExist(t, f.root, "test-ws-pass")
		if !res.StoreUnread[f.inst] {
			t.Errorf("the pass doesn't count the instance (%v): %+v", err, res)
		}
	})
}

// unsortRecords gives the instance a second session whose record is read before
// the first one's, though its id comes after.
func unsortRecords(t *testing.T, f markedPass) {
	t.Helper()
	f.addSession(t, besideID)
	dir := workspace.SessionsDir(f.root)
	if err := os.Rename(filepath.Join(dir, besideID+".json"), filepath.Join(dir, "00000000.json")); err != nil {
		t.Fatal(err)
	}
}

// The question without the act asks the over command the same way.
func TestCommandSessionIDs_OverInAVerdict(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(t *testing.T, f markedPass)
		want   []string
		says   string
	}{
		{"no damaged record", func(t *testing.T, f markedPass) { f.addSession(t, besideID) }, []string{bothIDs}, ""},
		{"records not in the order of their ids", unsortRecords, []string{bothIDs}, ""},
		{"repaired while it runs", func(t *testing.T, f markedPass) {
			atLock(t, f.inst, 1, damageBeside(t, f.root, f.inst))
		}, []string{bothIDs}, ""},
		{"damaged while it runs", func(t *testing.T, f markedPass) {
			afterTheFacts(t, func() { damageBeside(t, f.root, f.inst) })
		}, nil, "State:" + clidoc.OverStateNotAsked},
		{"the records can't be read any more", func(t *testing.T, f markedPass) {
			afterTheFacts(t, func() { loseStore(t, f.root) })
		}, nil, "could not read the session store"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			command, log := idLog(t)
			f.setOverCommand(t, command, "")
			c.change(t, f)
			res := f.preview(t, "")
			if got := gateRuns(t, log); !slices.Equal(got, c.want) {
				t.Errorf("the command heard %q, want %q\n%+v", got, c.want, res.Verdicts)
			}
			v := verdictByName(t, res.Verdicts, "test-ws-pass")
			if said := fmt.Sprintf("%+v %+v", v.Over, v.Verdict); c.want == nil && (v.Verdict.Kind == removal.Reap || !strings.Contains(said, c.says)) {
				t.Errorf("the verdict doesn't keep the instance and say %q: %s", c.says, said)
			}
		})
	}
}

// A build tree goes on the before_remove command's word too.
func TestCommandSessionIDs_Trim(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(t *testing.T, f passFixture)
		kept   string
	}{
		{"no damaged record", func(t *testing.T, f passFixture) { mapEphemeral(t, f.root, besideID, f.inst, true) }, ""},
		{"repaired while the pass runs", func(t *testing.T, f passFixture) {
			atLock(t, f.inst, 1, damageBeside(t, f.root, f.inst))
		}, ""},
		{"damaged while the pass runs", func(t *testing.T, f passFixture) {
			atTheRule(t, func(string) { damageBeside(t, f.root, f.inst) })
		}, besideID + ".json is damaged and may name this instance"},
		{"the records can't be read any more", func(t *testing.T, f passFixture) {
			atTheRule(t, func(string) { loseStore(t, f.root) })
		}, "couldn't be read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, target := newTrimFixture(t)
			command, log := idLog(t)
			appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", command))
			c.change(t, f)
			// A store that stays unreadable ends the pass with an error later.
			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			got := gateRuns(t, log)
			if c.kept != "" {
				wantTreeKept(t, f, res, target, c.kept)
				if len(got) != 0 {
					t.Errorf("the command was asked: %q", got)
				}
				return
			}
			if err != nil || res.Trimmed != 1 || !slices.Equal(got, []string{bothIDs}) {
				t.Errorf("trimmed %d (%v), the command heard %q, want %q once\n%s", res.Trimmed, err, got, bothIDs, f.stderr.String())
			}
		})
	}
}

// A reap that couldn't read the session records isn't a clean one: its error,
// which niwa prints last, says so and how many instances stayed for it.
func TestReap_SaysThatTheRecordsCouldNotBeRead(t *testing.T) {
	setup := func(t *testing.T) passFixture {
		f, _ := goneUnit(t)
		t.Setenv("HOME", filepath.Dir(f.jobsDir))
		addFreeInstance(t, f.root, "test-ws-free")
		return f
	}
	t.Run("one reading fails", func(t *testing.T) {
		f := setup(t)
		var first string
		back := func() {}
		atTheRule(t, func(inst string) { first, back = inst, loseStore(t, f.root) })
		prev := instancelock.TryFunc
		t.Cleanup(func() { instancelock.TryFunc = prev })
		instancelock.TryFunc = func(path, holder string) (func(), error) {
			if first != "" && path != first {
				back()
				back = func() {}
			}
			return prev(path, holder)
		}
		out, errOut, err := runReapCommand(t, f.root)
		said := out + errOut + f.stderr.String()
		if err == nil || !strings.HasPrefix(err.Error(), "the workspace's session records couldn't be read, so 1 instance stayed ") {
			t.Errorf("reap ended with %v, want it to say that one instance stayed\n%s", err, said)
		}
		assertInstancesExist(t, f.root, filepath.Base(first))
		if !strings.Contains(said, "niwa: kept "+filepath.Base(first)+": ") || !strings.Contains(said, "Reaped 1 ") {
			t.Errorf("the reap doesn't keep the one and go on to the other:\n%s", said)
		}
	})
	t.Run("every later reading fails", func(t *testing.T) {
		f := setup(t)
		atTheRule(t, func(string) { loseStore(t, f.root) })
		out, errOut, err := runReapCommand(t, f.root)
		if err == nil || !strings.HasPrefix(err.Error(), "the workspace's session records couldn't be read, so 2 instances stayed ") {
			t.Errorf("reap ended with %v, want it to say that two instances stayed\n%s%s%s", err, out, errOut, f.stderr)
		}
		assertInstancesExist(t, f.root, "test-ws-pass", "test-ws-free")
	})
	t.Run("no reading succeeds", func(t *testing.T) {
		f := setup(t)
		loseStore(t, f.root)
		out, errOut, err := runReapCommand(t, f.root)
		if err == nil || !strings.Contains(err.Error(), filepath.Join(".niwa", "sessions")) {
			t.Errorf("reap ended with %v, want an error that names the records\n%s%s", err, out, errOut)
		}
		assertInstancesExist(t, f.root, "test-ws-pass", "test-ws-free")
	})
	t.Run("a dispatch's line", func(t *testing.T) {
		lines := strings.Split(passCounts{StoreUnread: 2}.dispatchLine(), "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[1], "niwa: warning: the workspace's session records couldn't be read, so 2 instances stayed ") {
			t.Errorf("dispatch line = %q", lines)
		}
	})
}

// A watch pass keeps a finished review's instance that a damaged record names or
// may name, though its staged record names it.
func TestDamagedRecord_KeepsAFinishedReview(t *testing.T) {
	for name, record := range map[string]func(inst string) string{
		"none":               nil,
		"names the instance": func(inst string) string { return damagedRecordAt(besideID, inst, time.Now()) },
		"can't be placed":    func(string) string { return `{"session_id":` },
	} {
		t.Run(name, func(t *testing.T) {
			root := setupDispatchWorkspace(t)
			lockTestHome(t)
			makeJobsDir(t)
			if err := os.MkdirAll(filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "sessions"), 0o700); err != nil {
				t.Fatal(err)
			}
			inst := makeReapInstance(t, root, "review")
			writeTestMapping(t, root, passSessionID, inst, "claude")
			if record != nil {
				writeTestFile(t, filepath.Join(workspace.SessionsDir(root), besideID+".json"), record(inst))
			}
			if err := watch.SaveStagedRecord(root, watch.StagedRecord{Handle: "gone0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: inst, SessionID: passSessionID}); err != nil {
				t.Fatal(err)
			}
			live := stagedInstanceLiveFunc
			stagedInstanceLiveFunc = func(_, _ string) bool { return false }
			t.Cleanup(func() { stagedInstanceLiveFunc = live })
			destroyed := stubDestroyAll(t)
			var out bytes.Buffer
			pruneStagedRecords(t.Context(), &out, root, &fakeFreshnessClient{}, map[string]bool{}, nil)
			if gone := len(*destroyed) > 0; gone != (record == nil) {
				t.Errorf("the review's instance was removed: %v\n%s", gone, out.String())
			}
		})
	}
}

// The first look finds the damaged record's launch record naming one instance, and
// by the time that instance's sessions are read it names another. The workspace's
// command was never asked, so nothing said that the instance may go.
func TestDestroyWorkspace_AnUnaskedCommandKeepsTheInstance(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	first := addFreeInstance(t, f.root, "test-ws-first")
	command, log := idLog(t)
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", command))
	names := func(inst string) {
		rec := workspace.LaunchRecord{DispatchID: "cccccccc-0000-4000-8000-0000000000cc", SessionID: besideID, Agent: "claude", InstanceName: filepath.Base(inst)}
		if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
			t.Error(err)
		}
	}
	writeTestFile(t, filepath.Join(workspace.SessionsDir(f.root), besideID+".json"),
		fmt.Sprintf(`{"session_id":%q,"created":%q,"instance_path":7}`, besideID, time.Now().UTC().Format(time.RFC3339Nano)))
	names(f.inst)
	list, listed := removalpass.ListClaudeSessionsFunc, false
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if !listed {
			listed = true
			names(first)
		}
		return list(ctx)
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = list })

	chdirTo(t, f.root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, true, "")
	err := runDestroy(destroyCmd, nil)
	said := fmt.Sprint(stderr, err)
	if !listed {
		t.Fatalf("Claude Code's sessions were never listed, so nothing changed between the looks:\n%s", said)
	}
	assertInstancesExist(t, f.root, "test-ws-pass")
	for _, id := range gateRuns(t, log) {
		if strings.Contains(id, passSessionID) {
			t.Errorf("the command was asked about the instance: %q", id)
		}
	}
	want := "session record " + besideID + ".json is damaged and may name this instance; repair it in .niwa/sessions"
	if err == nil || !strings.Contains(said, want) {
		t.Errorf("destroy doesn't refuse with %q:\n%s", want, said)
	}
}
