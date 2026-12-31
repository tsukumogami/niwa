package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What a removal does with the session records when they change while it runs, and
// with a finished review's instance.

// idLog is a command fragment that appends "ids:<NIWA_SESSION_IDS>" to a file, and
// the file.
func idLog(t *testing.T) (command, log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "ids.log")
	return fmt.Sprintf(`echo "ids:$NIWA_SESSION_IDS" >> '%s'`, log), log
}

// loseStore makes the session store at root unreadable.
func loseStore(t *testing.T, root string) {
	t.Helper()
	dir := workspace.SessionsDir(root)
	if err := os.Rename(dir, dir+"-aside"); err != nil {
		t.Error(err)
	}
	writeTestFile(t, dir, "")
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

// The workspace's command decides by the sessions it is told of, so it hears one
// whose record was written while destroy looked at Claude Code's sessions, and one
// whose record is gone by the time the pass comes to the instance.
func TestCommandSessionIDs_RecordsThatChange(t *testing.T) {
	command, log := idLog(t)
	keepsOther := fmt.Sprintf("command = %q", command+`; case "$NIWA_SESSION_IDS" in *`+besideID+`*) echo 'its run is unfinished'; exit 1;; esac`)
	heard := func(t *testing.T, root, inst string) {
		t.Helper()
		assertInstancesExist(t, root, filepath.Base(inst))
		if got := gateRuns(t, log); len(got) == 0 || !strings.Contains(got[len(got)-1], besideID) {
			t.Errorf("the command heard %q, want %s among them", got, besideID)
		}
	}
	t.Run("destroy", func(t *testing.T) {
		root := destroyTestSetup(t, []string{"alpha", "beta"})
		inst := filepath.Join(root, "alpha")
		mapNamedSession(t, root, ownerSID, inst, "one")
		appendBeforeRemoveConfig(t, root, keepsOther)
		installListingFake(t, &listingFake{})
		list, listed := removalpass.ListClaudeSessionsFunc, false
		removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
			if !listed {
				listed = true
				mapNamedSession(t, root, besideID, inst, "two")
			}
			return list(ctx)
		}
		t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = list })
		chdirTo(t, root)
		stderr := quietDestroyCmd()
		if err := runDestroy(destroyCmd, []string{"alpha"}); err == nil {
			t.Errorf("destroy went on:\n%s", stderr)
		}
		heard(t, root, inst)
	})
	t.Run("a pass", func(t *testing.T) {
		f := newPassFixture(t)
		lockTestHome(t)
		appendBeforeRemoveConfig(t, f.root, keepsOther)
		mapEphemeral(t, f.root, besideID, f.inst, true)
		atTheRule(t, func(string) {
			if err := os.Remove(filepath.Join(workspace.SessionsDir(f.root), besideID+".json")); err != nil {
				t.Error(err)
			}
		})
		if n, err := reapWorkspace(f.root, f.jobsDir, time.Now()); n != 0 || err != nil {
			t.Errorf("reaped %d (%v), want the instance kept\n%s", n, err, f.stderr)
		}
		heard(t, f.root, f.inst)
	})
}

// Without the session records retire can't tell whose the instance is: it ends with
// an error. Losing them on the way keeps the instance, like any other check that
// couldn't run.
func TestRetire_WhenTheRecordsCannotBeRead(t *testing.T) {
	for name, c := range map[string]struct {
		lose  func(t *testing.T, root string)
		fails bool
	}{
		"from the start": {func(t *testing.T, root string) { loseStore(t, root) }, true},
		"on the way":     {func(t *testing.T, root string) { atTheRule(t, func(string) { loseStore(t, root) }) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			c.lose(t, f.root)
			out, errOut, err := f.run(t, "test-ws-pass")
			if (err != nil) != c.fails {
				t.Errorf("retire ended with %v:\n%s%s", err, out, errOut)
			}
			assertInstancesExist(t, f.root, "test-ws-pass")
			if said := fmt.Sprint(out, errOut, f.stderr, err); !strings.Contains(said, filepath.Join(".niwa", "sessions")) {
				t.Errorf("retire doesn't name the records it couldn't read:\n%s", said)
			}
		})
	}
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
