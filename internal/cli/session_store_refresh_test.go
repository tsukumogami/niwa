package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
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
			err := workspace.SwapSnapshotAtomic(dir, staging)
			release()
			if err == nil || fileExists(dir) || !fileExists(dir+config.PrevSuffix) {
				t.Errorf("the refresh didn't stop between its renames: %v", err)
			}
			close(started)
			close(finished)
			return
		}
		swapped := make(chan error, 1)
		go func() { swapped <- workspace.SwapSnapshotAtomic(dir, staging) }()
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
// command allows its removal. While the command runs, a second session with a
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
		t.Fatalf("the pass removed %d, %s on disk = %v (%v); want it kept\n%s", n, freeUnit, unitOnDisk(f.root, freeUnit), err, f.stderr.String())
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
// command allowed a unit and before the pass reads its sessions again.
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

// TestSelection_DuringARefresh: the units a pass looks at are read from the
// store too. A selection waits for a refresh that ends and gives every unit,
// and is an error after one that stopped part way, never a shorter list.
func TestSelection_DuringARefresh(t *testing.T) {
	selections := map[string]func(root, jobsDir string) (int, error){
		"stopped units": func(root, jobsDir string) (int, error) {
			units, err := removalpass.SelectStoppedUnits(root, jobsDir)
			return len(units), err
		},
		"reap targets": func(root, _ string) (int, error) {
			targets, _, err := removalpass.SelectReapTargets(root, emptyJobsRoot(t), time.Now(), idleGraceWarning)
			return len(targets), err
		},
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
			if ends && err != nil {
				t.Errorf("the pass: %v", err)
			}
			if !ends && (!errors.Is(err, config.ErrConfigDirBusy) || !strings.Contains(err.Error(), "staged review records")) {
				t.Errorf("the pass = %v; want the error of the staged records' read", err)
			}
		})
	}
}
