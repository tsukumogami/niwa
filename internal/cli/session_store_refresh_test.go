package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests start a refresh of the workspace's .niwa and hold it between its
// two renames while a command reads the session records. The read waits for a
// refresh that ends, and is an error after one that stopped part way.

const (
	freeUnitSession = "00000002-7777-4777-8777-777777777777"
	storeSession    = "33333333-7777-4777-8777-777777777777"
)

// heldRefresh is a refresh of root's .niwa that begin starts and holds between
// its two renames. One that ends goes on as soon as something waits for the
// snapshot lock. One that doesn't stops there and leaves the lock free.
type heldRefresh struct {
	begin func()
	began func() bool
}

func newHeldRefresh(t *testing.T, root string, ends bool) heldRefresh {
	t.Helper()
	dir := filepath.Join(root, config.ConfigDir)
	marks := t.TempDir()
	mid, wait := filepath.Join(marks, "mid"), filepath.Join(marks, "wait")
	fault := "error:stopped@snapshot-swap-mid"
	if ends {
		fault = "hold:" + mid + "@snapshot-swap-mid,hold:" + wait + "@snapshot-lock-wait"
	}
	t.Setenv("NIWA_TEST_FAULT", fault)

	started, over, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	begin := func() {
		staging := dir + ".next"
		if err := os.CopyFS(staging, os.DirFS(dir)); err != nil {
			t.Error(err)
		}
		release, err := config.AcquireSnapshotLock(dir)
		if err != nil {
			t.Error(err)
			return
		}
		if !ends {
			err := workspace.SwapSnapshotAtomic(dir, staging, nil)
			release()
			if err == nil || fileExists(dir) || !fileExists(dir+config.PrevSuffix) {
				t.Errorf("the refresh didn't stop between its renames: %v", err)
			}
			close(started)
			close(finished)
			return
		}
		swapped := make(chan error, 1)
		go func() { swapped <- workspace.SwapSnapshotAtomic(dir, staging, nil) }()
		for !fileExists(mid + ".held") {
			select {
			case err := <-swapped:
				release()
				t.Errorf("the refresh wasn't held: %v", err)
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		close(started)
		go func() {
			defer close(finished)
			for held := true; held; {
				select {
				case <-over:
					held = false
				case <-time.After(5 * time.Millisecond):
					held = !fileExists(wait + ".held")
				}
			}
			_ = os.WriteFile(mid, nil, 0o600)
			if err := <-swapped; err != nil {
				t.Errorf("the refresh: %v", err)
			}
			release()
			_ = os.WriteFile(wait, nil, 0o600)
		}()
	}
	began := func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	}
	t.Cleanup(func() {
		close(over)
		if began() {
			<-finished
		}
	})
	return heldRefresh{begin: begin, began: began}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// refreshCases are the two ways a held refresh ends for a reader.
var refreshCases = map[string]bool{"the refresh ends": true, "the refresh stops part way": false}

// TestDestroy_RefreshDuringTheSessionRead: destroy reads the instance's
// running session while a refresh is under way.
func TestDestroy_RefreshDuringTheSessionRead(t *testing.T) {
	for name, ends := range refreshCases {
		t.Run(name, func(t *testing.T) {
			f, _ := goneConfigFixture(t)
			inst := filepath.Join(f.root, freeUnit)
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID: freeUnitSession, InstanceName: freeUnit, InstancePath: inst, Ephemeral: true, Agent: "claude",
			}); err != nil {
				t.Fatal(err)
			}
			installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{
				{ID: freeUnitSession[:8], SessionID: freeUnitSession, PID: 4242, Status: "busy"},
			}})
			refresh := newHeldRefresh(t, f.root, ends)
			prev := destroyPlace
			destroyPlace = func(string) attribution.Attribution {
				refresh.begin()
				return testPerson
			}
			t.Cleanup(func() { destroyPlace = prev })
			chdirTo(t, f.root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, false, false, "")

			err := runDestroy(destroyCmd, []string{freeUnit})
			if !refresh.began() {
				t.Fatalf("the refresh never began: %v", err)
			}
			if !unitOnDisk(f.root, freeUnit) || err == nil {
				t.Fatalf("destroy = %v; want the instance kept\n%s", err, stderr.String())
			}
			want := "could not read the session store"
			if ends {
				want = "is still running"
			}
			if out := stderr.String() + err.Error(); !strings.Contains(out, want) {
				t.Errorf("the reason doesn't say %q:\n%s", want, out)
			}
		})
	}
}

// TestDestroy_LinkedSessionRecord: a session record that is a link out of
// .niwa makes destroy refuse. The reason names the record and what to do, and
// --force prints it too.
func TestDestroy_LinkedSessionRecord(t *testing.T) {
	for name, force := range map[string]bool{"plain": false, "with --force": true} {
		t.Run(name, func(t *testing.T) {
			f, _ := goneConfigFixture(t)
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID: freeUnitSession, InstanceName: freeUnit, InstancePath: filepath.Join(f.root, freeUnit), Ephemeral: true, Agent: "claude",
			}); err != nil {
				t.Fatal(err)
			}
			record := filepath.Join(workspace.SessionsDir(f.root), freeUnitSession+".json")
			linkedRecord(t, f.root, freeUnitSession)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			prev := destroyPlace
			destroyPlace = func(string) attribution.Attribution { return testPerson }
			t.Cleanup(func() { destroyPlace = prev })
			chdirTo(t, f.root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, force, false, "")

			err := runDestroy(destroyCmd, []string{freeUnit})
			out := stderr.String()
			wants := []string{"could not read the session store", filepath.Base(record), "replace the link with a copy of what it points to, then run the command again"}
			if force {
				wants = append(wants, "--force overrides what still needs "+freeUnit, "whether a session of "+freeUnit+" left a job directory behind is unknown")
			} else if err == nil || !unitOnDisk(f.root, freeUnit) {
				t.Fatalf("destroy = %v; want a refusal\n%s", err, out)
			}
			if force && (err != nil || unitOnDisk(f.root, freeUnit)) {
				t.Errorf("destroy --force = %v, and %s on disk = %v; want it done", err, freeUnit, unitOnDisk(f.root, freeUnit))
			}
			for _, want := range wants {
				if !strings.Contains(out, want) {
					t.Errorf("the reason doesn't say %q:\n%s", want, out)
				}
			}
		})
	}
}

// linkedRecord replaces sessionID's record under root by a link to a copy
// outside .niwa.
func linkedRecord(t *testing.T, root, sessionID string) {
	t.Helper()
	record := filepath.Join(workspace.SessionsDir(root), sessionID+".json")
	moved := filepath.Join(t.TempDir(), "record.json")
	if err := os.Rename(record, moved); err != nil {
		t.Fatal(err)
	}
	linkAt(t, moved, record)
}

// TestDestroy_StoreUnreadAtTheLeftJobDirectories: the session records can be
// read by the preflight and not when destroy looks for the job directories
// Claude Code left. It can't tell there is none, so it refuses and names the
// record. --force goes on and says so, and a directory it finds once the
// records can be read again still keeps the work in it, which nothing judged.
func TestDestroy_StoreUnreadAtTheLeftJobDirectories(t *testing.T) {
	for name, force := range map[string]bool{"plain": false, "with --force": true} {
		t.Run(name, func(t *testing.T) {
			root, jobDir := leftDestroySetup(t, force, false, false)
			clone := jobDirUnpushed(t, root, jobDir)
			record := filepath.Join(workspace.SessionsDir(root), ownerSID+".json")
			moved := filepath.Join(t.TempDir(), "record.json")
			prev := removalpass.ListClaudeSessionsFunc
			removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
				// The preflight's listing comes right after its read of the records.
				if _, err := os.Lstat(moved); err != nil {
					if err := os.Rename(record, moved); err != nil {
						t.Error(err)
					}
					linkAt(t, moved, record)
				}
				return prev(ctx)
			}
			t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
			const unknown = "left a job directory behind is unknown"
			said := false
			destroyCmd.SetErr(writerFunc(func(p []byte) (int, error) {
				if !said && strings.Contains(string(p), unknown) {
					said = strings.Contains(string(p), filepath.Base(record))
					data, err := os.ReadFile(moved)
					if err == nil {
						err = os.Remove(record)
					}
					if err == nil {
						err = os.WriteFile(record, data, 0o600)
					}
					if err != nil {
						t.Error(err)
					}
				}
				return len(p), nil
			}))

			err := runDestroy(destroyCmd, []string{"alpha"})
			if err == nil {
				t.Fatal("destroy went on")
			}
			if force {
				if !said || !names(err.Error(), jobDir) {
					t.Errorf("err = %v, said = %v; want what couldn't be checked said with the record named, and then %s kept", err, said, jobDir)
				}
			} else if removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck ||
				!strings.Contains(err.Error(), "nothing was destroyed: could not read the session store") || !strings.Contains(err.Error(), filepath.Base(record)) {
				t.Errorf("err = %v; want could-not-check naming the record", err)
			}
			assertJobDirWorkKept(t, clone, err)
			assertInstancesExist(t, root, "alpha")
		})
	}
}

// writerFunc is a function as an io.Writer.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// TestDestroySessionsUnchanged_StoreUnread: the last read of the sessions
// before a destroy begins needs the session store. Without it destroy refuses
// with could-not-check. --force goes on only when no session was chosen.
func TestDestroySessionsUnchanged_StoreUnread(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	instance := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, instance, "")
	row := removalpass.ClaudeSessionRow{ID: ownerSID[:8], SessionID: ownerSID}
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{row}})
	list := removalpass.ListClaudeSessionsFunc
	chosen := destroySessions(context.Background(), root, []string{instance}, list)
	if len(chosen) != 1 {
		t.Fatalf("chose %v, want the one session", chosen)
	}
	if err := destroySessionsUnchanged(context.Background(), root, []string{instance}, list, chosen, false); err != nil {
		t.Fatalf("with the store readable: %v", err)
	}
	linkedRecord(t, root, ownerSID)
	for name, c := range map[string]struct {
		chosen []removalpass.ClaudeSessionRow
		force  bool
		refuse bool
	}{
		"none chosen":               {nil, false, true},
		"one chosen":                {chosen, false, true},
		"one chosen, with --force":  {chosen, true, true},
		"none chosen, with --force": {nil, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := destroySessionsUnchanged(context.Background(), root, []string{instance}, list, c.chosen, c.force)
			if !c.refuse {
				if err != nil {
					t.Fatalf("got %v, want no refusal", err)
				}
				return
			}
			if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck || !strings.Contains(err.Error(), "could not read the session store") {
				t.Errorf("got %v, want could-not-check naming the session store", err)
			}
		})
	}
}

// TestRemoveOwningSessions_StoreUnread: with the workspace root to go too, a
// session store that can't be read is an error. Without, it is a warning.
func TestRemoveOwningSessions_StoreUnread(t *testing.T) {
	for name, rootGoes := range map[string]bool{"the root goes": true, "the root stays": false} {
		t.Run(name, func(t *testing.T) {
			root := destroyTestSetup(t, []string{"alpha"})
			instance := filepath.Join(root, "alpha")
			writeTestMapping(t, root, ownerSID, instance, "")
			linkedRecord(t, root, ownerSID)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			var out strings.Builder
			cc := newClaudeCalls(root)
			defer cc.Close()
			finisher, closeFinisher := newHandFinisher(cc, root, false)
			defer closeFinisher()
			_, _, err := removeOwningSessionsListed(context.Background(), workspace.NewReporterWithTTY(&out, false), root, []string{instance}, removalpass.ListClaudeSessionsFunc, nil, finisher, rootGoes)
			const want = "could not read the session store"
			if rootGoes {
				if !errors.Is(err, errSessionStoreUnread) {
					t.Fatalf("got %v, want %q", err, want)
				}
				stop := jobDirStop("kept", "niwa destroy --workspace", err)
				if removalpass.RefusalAnswerOf(stop) != clidoc.AnswerCouldNotCheck {
					t.Errorf("answer = %s, want could-not-check", removalpass.RefusalAnswerOf(stop))
				}
				return
			}
			if err != nil || !strings.Contains(out.String(), want) {
				t.Errorf("got %v and %q, want a warning that says %q", err, out.String(), want)
			}
		})
	}
}

// TestRetire_LinkedReviewFolder: with the staged reviews' folder a link out of
// .niwa, retire refuses with state-unknown: whether the instance is a review's
// isn't known.
func TestRetire_LinkedReviewFolder(t *testing.T) {
	f := newRetireFixture(t, true)
	linkAt(t, t.TempDir(), filepath.Join(f.root, config.ConfigDir, "watch"))
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != retaskStateUnknown || !strings.Contains(doc.Detail, "the staged review records can't be read now") {
		t.Errorf("refusal %+v; want %s naming the staged review records", doc, retaskStateUnknown)
	}
	f.unmarked(t)
}

// TestInstanceDispatchID_LinkedSessionRecord: an instance without an authority
// record of its own needs the session records, and one that is a link out of
// .niwa is an error.
func TestInstanceDispatchID_LinkedSessionRecord(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	instance := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, instance, "")
	if id, err := instanceDispatchID(root, instance); id != "" || err != nil {
		t.Fatalf("got %q, %v; want none and no error", id, err)
	}
	linkedRecord(t, root, ownerSID)
	if _, err := instanceDispatchID(root, instance); !config.StoreUnread(err) {
		t.Errorf("got %v, want the link error", err)
	}
}

// TestSettleStoredMappings_StopsWithoutTheConfigFolder: with .niwa left aside
// by a refresh that stopped part way, the step ends at the first of two stored
// mappings, with one line.
func TestSettleStoredMappings_StopsWithoutTheConfigFolder(t *testing.T) {
	f := newPassFixture(t)
	for _, id := range []string{freeUnitSession, storeSession} {
		mapEphemeral(t, f.root, id, filepath.Join(f.root, "test-ws-gone-"+id[:8]), true)
	}
	stored, err := removalpass.SelectStoredMappingTargets(f.root, f.jobsDir, time.Now(), idleGraceWarning)
	if err != nil || len(stored) != 2 {
		t.Fatalf("selected %d stored mappings, %v; want 2", len(stored), err)
	}
	newHeldRefresh(t, f.root, false).begin()
	removalpass.SettleStoredMappings(context.Background(), f.root, f.jobsDir, stored, nil, reapStderr, idleGraceWarning)
	if n := strings.Count(f.stderr.String(), "were left as they are; the next reap asks again"); n != 1 {
		t.Errorf("%d lines, want one:\n%s", n, f.stderr.String())
	}
}

// TestCleanup_RefreshDuringTheSharingRead: two sessions are recorded for one
// instance, and the second works in a folder outside it. Cleanup of the first
// reads the records while a refresh is under way.
func TestCleanup_RefreshDuringTheSharingRead(t *testing.T) {
	for name, ends := range refreshCases {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			other := tgtBeta
			other.instanceName = tgtAlpha.instanceName
			other.withMapping = true
			tgtSeed(t, f.root, other)
			f.job(t, other.sessionID, stopJob(other.sessionID, stopJobIdle))
			f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: other.handle, SessionID: other.sessionID, PID: 4242, Status: "idle", Cwd: t.TempDir()})
			refresh := newHeldRefresh(t, f.root, ends)
			cleanupPlace = func(string) attribution.Attribution {
				refresh.begin()
				return testPerson
			}

			_, stderr, err := f.run(t, tgtAlpha.sessionID)
			if !refresh.began() {
				t.Fatalf("the refresh never began: %v", err)
			}
			if _, serr := os.Lstat(f.inst); serr != nil || err == nil || len(f.rms) != 0 {
				t.Fatalf("cleanup = %v, instance: %v, claude rm %v; want everything kept\n%s", err, serr, f.rms, stderr)
			}
			want := "the workspace's session records can't be read"
			if ends {
				want = other.sessionID
			}
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal doesn't say %q:\n%v", want, err)
			}
		})
	}
}

// passDuringRefresh runs pass over freeUnit in a workspace whose before_remove
// command answers yes for it. While the command runs, a second session with a
// job entry is recorded for the unit and a refresh begins.
func passDuringRefresh(t *testing.T, ends bool, pass func(f passFixture) (int, error)) {
	t.Helper()
	f, _ := goneConfigFixture(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}})
	marks := t.TempDir()
	asked, answer := filepath.Join(marks, "asked"), filepath.Join(marks, "answer")
	cfgPath := filepath.Join(f.root, config.ConfigDir, config.ConfigFile)
	cfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	rest, _, _ := strings.Cut(string(cfg), "\n[session.before_remove]")
	writeTestFile(t, cfgPath, rest+fmt.Sprintf(
		"\n[session.before_remove]\ncommand = %q\n",
		fmt.Sprintf(`case "$NIWA_REMOVE_PATH" in *-asked) echo 'a question is open'; exit 1;; esac; : > '%s'; while [ ! -e '%s' ]; do sleep 0.02; done`, asked, answer)))
	refresh := newHeldRefresh(t, f.root, ends)
	passOver := make(chan struct{})
	begun := make(chan struct{})
	go func() {
		defer close(begun)
		for !fileExists(asked) {
			select {
			case <-passOver:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
			SessionID: storeSession, InstanceName: freeUnit, InstancePath: filepath.Join(f.root, freeUnit), Ephemeral: true, Agent: "claude",
		}); err != nil {
			t.Error(err)
		}
		writeJobStateBody(t, f.jobsDir, storeSession)
		writeJobStateBody(t, filepath.Join(filepath.Dir(f.jobsDir), ".claude", "jobs"), storeSession)
		refresh.begin()
		if err := os.WriteFile(answer, nil, 0o600); err != nil {
			t.Error(err)
		}
	}()

	n, err := pass(f)
	close(passOver)
	<-begun
	if !refresh.began() {
		t.Fatalf("the refresh never began: %v\n%s", err, f.stderr.String())
	}
	if n != 0 || !unitOnDisk(f.root, freeUnit) {
		t.Fatalf("the pass = %d, %v, and %s on disk = %v; want 0 and true\n%s", n, err, freeUnit, unitOnDisk(f.root, freeUnit), f.stderr.String())
	}
	want := "the session store can't be read again"
	if ends {
		want = "another session mapped to the instance is still there"
	}
	if out := f.stderr.String(); !strings.Contains(out, "niwa: kept "+freeUnit+": ") || !strings.Contains(out, want) {
		t.Errorf("the kept line doesn't say %q:\n%s", want, out)
	}
}

// writeJobStateBody is writeJobEntry for a goroutine: it reports with Error.
func writeJobStateBody(t *testing.T, jobsDir, sessionID string) {
	dir := filepath.Join(jobsDir, sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Error(err)
	}
	body := []byte(`{"sessionId":"` + sessionID + `","template":"` + bgJobTemplate + `"}`)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), body, 0o600); err != nil {
		t.Error(err)
	}
}

// TestReap_RefreshBeforeTheLastSessionRead: a refresh begins after the
// command answered for a unit and before the pass reads its sessions again.
func TestReap_RefreshBeforeTheLastSessionRead(t *testing.T) {
	for name, ends := range refreshCases {
		t.Run(name, func(t *testing.T) {
			passDuringRefresh(t, ends, func(f passFixture) (int, error) { return reapWorkspace(f.root, f.jobsDir, time.Now()) })
		})
	}
}

// TestAutomaticPass_RefreshBeforeTheLastSessionRead is the same for the pass
// other commands run, which finds the jobs root itself.
func TestAutomaticPass_RefreshBeforeTheLastSessionRead(t *testing.T) {
	for name, ends := range refreshCases {
		t.Run(name, func(t *testing.T) {
			passDuringRefresh(t, ends, func(f passFixture) (int, error) { return reapWorkspaceResolved(f.root, time.Now()) })
		})
	}
}

func selectStopped(root, jobsDir string) (int, error) {
	units, err := removalpass.SelectStoppedUnits(root, jobsDir)
	return len(units), err
}

func selectReapTargets(jobs string) func(root, _ string) (int, error) {
	return func(root, _ string) (int, error) {
		targets, _, err := removalpass.SelectReapTargets(root, jobs, time.Now(), idleGraceWarning)
		return len(targets), err
	}
}

// TestSelection_NoConfigFolder: with no .niwa, and none beside it, everything
// that reads the session store for a pass or a destroy gives an error. With it,
// each reads without one.
func TestSelection_NoConfigFolder(t *testing.T) {
	jobs := emptyJobsRoot(t)
	for what, read := range map[string]func(root, jobsDir string) error{
		"stopped units": func(root, jobsDir string) error { _, err := selectStopped(root, jobsDir); return err },
		"reap targets":  func(root, _ string) error { _, err := selectReapTargets(jobs)(root, ""); return err },
		"stored mappings": func(root, _ string) error {
			_, err := removalpass.SelectStoredMappingTargets(root, jobs, time.Now(), idleGraceWarning)
			return err
		},
		"instances without a record": func(root, _ string) error {
			_, _, err := removalpass.SelectBackstopTargets(root, jobs, time.Now(), idleGraceWarning)
			return err
		},
		"sessions by instance": func(root, _ string) error { _, err := removalpass.SessionIDsByInstance(root); return err },
		"an instance's owners": func(root, _ string) error {
			_, err := owningClaudeMappings(root, []string{filepath.Join(root, freeUnit)})
			return err
		},
		"an instance's session facts": func(root, jobsDir string) error {
			if _, read := removalpass.UnitSessionFacts(context.Background(), root, filepath.Join(root, freeUnit), jobsDir, time.Now(), io.Discard); !read {
				return errors.New("not read")
			}
			return nil
		},
	} {
		t.Run(what, func(t *testing.T) {
			f := newOverPass(t, "done", "idle")
			if err := read(f.root, f.jobsDir); err != nil {
				t.Fatalf("with .niwa in place: %v", err)
			}
			if err := os.RemoveAll(filepath.Join(f.root, config.ConfigDir)); err != nil {
				t.Fatal(err)
			}
			if err := read(f.root, f.jobsDir); err == nil {
				t.Error("no error without .niwa")
			}
		})
	}
}

// TestSelection_DuringARefresh: the units a pass looks at are read from the
// store too. A selection waits for a refresh that ends and gives every unit,
// and is an error after one that stopped part way, never a shorter list.
func TestSelection_DuringARefresh(t *testing.T) {
	selections := map[string]func(root, jobsDir string) (int, error){
		"stopped units": selectStopped,
		"reap targets":  selectReapTargets(emptyJobsRoot(t)),
	}
	for what, sel := range selections {
		for name, ends := range refreshCases {
			t.Run(what+"/"+name, func(t *testing.T) {
				f := newOverPass(t, "done", "idle")
				refresh := newHeldRefresh(t, f.root, ends)
				refresh.begin()
				n, err := sel(f.root, f.jobsDir)
				if ends && (n != 1 || err != nil) {
					t.Errorf("selected %d units, %v; want the one there is", n, err)
				}
				if !ends && err == nil {
					t.Errorf("selected %d units and no error", n)
				}
			})
		}
	}
}

// TestReap_RefreshDuringTheStagedReviewRead: a review is staged in an instance
// with no session record and no job entry, older than the age from which a pass
// looks at one. The pass reads the staged records twice, for the instances with
// a session and for the ones without. A refresh begins during the second read,
// once the session records are read and before the staged ones are.
func TestReap_RefreshDuringTheStagedReviewRead(t *testing.T) {
	for name, ends := range refreshCases {
		t.Run(name, func(t *testing.T) {
			f := newPassFixture(t)
			lockTestHome(t)
			inst, _ := backstopUnit(t, f, "test-ws+watch_acme_widget_7-0a1b2c3d")
			if err := watch.SaveStagedRecord(f.root, watch.StagedRecord{
				Handle: "watch-acme-widget-7", Owner: "acme", Repo: "widget", Number: 7, InstancePath: inst,
			}); err != nil {
				t.Fatal(err)
			}
			realRemoval(t)
			refresh := newHeldRefresh(t, f.root, ends)
			read := filepath.Join(t.TempDir(), "read")
			t.Setenv("NIWA_TEST_FAULT", os.Getenv("NIWA_TEST_FAULT")+",hold:"+read+"@reap-staged-reviews")
			// The first read goes straight on. The pass lists the processes
			// between the two, and from then on the read is held.
			writeTestFile(t, read, "")
			second, passOver, begun := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var arm sync.Once
			list := removalpass.ListProcessesFunc
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				arm.Do(func() {
					if err := errors.Join(os.Remove(read), os.Remove(read+".held")); err != nil {
						t.Error(err)
					}
					close(second)
				})
				return &removal.Listing{}
			}
			t.Cleanup(func() { removalpass.ListProcessesFunc = list })
			go func() {
				defer close(begun)
				select {
				case <-passOver:
					return
				case <-second:
				}
				for !fileExists(read + ".held") {
					select {
					case <-passOver:
						return
					case <-time.After(5 * time.Millisecond):
					}
				}
				refresh.begin()
				if err := os.WriteFile(read, nil, 0o600); err != nil {
					t.Error(err)
				}
			}()

			_, err := reapWorkspace(f.root, f.jobsDir, time.Now())
			close(passOver)
			<-begun
			if !refresh.began() {
				t.Fatalf("the refresh never began: %v\n%s", err, f.stderr.String())
			}
			if !fileExists(inst) {
				t.Fatalf("%s isn't there (%v)\n%s", inst, err, f.stderr.String())
			}
			if ends {
				if err != nil {
					t.Errorf("the pass: %v", err)
				}
				// Once the staged record is deleted, as niwa watch discard does,
				// the next pass reclaims the instance.
				if err := watch.DeleteStagedRecord(f.root, "watch-acme-widget-7"); err != nil {
					t.Fatal(err)
				}
				if _, err := reapWorkspace(f.root, f.jobsDir, time.Now()); err != nil || fileExists(inst) {
					t.Errorf("the pass without the staged record: %v, and %s on disk = %v; want it done\n%s", err, inst, fileExists(inst), f.stderr.String())
				}
			}
			if !ends && (!errors.Is(err, config.ErrConfigDirBusy) || !strings.Contains(err.Error(), "staged review records")) {
				t.Errorf("the pass = %v; want the error of the staged records' read", err)
			}
		})
	}
}
