package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// secondStartWorkspace is an ephemeral-mode workspace whose hook provisions
// for real, with a job entry for testSessionID. Its one declared key has no
// value, so a create succeeds until setStrict makes it fail.
func secondStartWorkspace(t *testing.T) (root, jobsDir string) {
	t.Helper()
	isolateProvisioning(t)
	t.Setenv("CLAUDE_ENV_FILE", "")
	root = fallbackWorkspace(t, true)
	if err := workspace.SaveState(root, &workspace.InstanceState{
		SchemaVersion:        workspace.SchemaVersion,
		InstanceName:         "fb-cli",
		Root:                 root,
		EphemeralSessionMode: true,
		Repos:                map[string]workspace.RepoState{},
	}); err != nil {
		t.Fatal(err)
	}
	jobsDir = t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	return root, jobsDir
}

func startAtRoot(t *testing.T, root, jobsDir string) (stdout, stderr string, err error) {
	t.Helper()
	return runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
}

// A session the hook gave an instance starts again at the workspace root
// while a create would fail. The instance and the uncommitted file in it stay
// as they were, and the session is told where the instance is (issue #1715).
func TestSessionStart_SecondStartKeepsTheInstance(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	if _, stderr, err := startAtRoot(t, root, jobsDir); err != nil {
		t.Fatalf("first start: %v\n%s", err, stderr)
	}
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatalf("the first start wrote no mapping: %v", err)
	}
	work := filepath.Join(m.InstancePath, "uncommitted.txt")
	if err := os.WriteFile(work, []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(m.InstancePath, workspace.StateDir, workspace.StateFile)
	before, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}

	setStrict(t, root)
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("second start: %v\n%s", err, stderr)
	}
	if got, err := os.ReadFile(work); err != nil || string(got) != "work" {
		t.Fatalf("the uncommitted file after the second start = %q, %v", got, err)
	}
	if after, err := os.ReadFile(marker); err != nil || string(after) != string(before) {
		t.Errorf("the second start changed the instance's marker (%v)", err)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, "cd "+m.InstancePath) {
		t.Errorf("the session isn't told where its instance is:\n%s", ctx)
	}
}

// The same second start while a create would succeed: the instance is still
// left alone, and the context names it again.
func TestSessionStart_SecondStartMakesNothing(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	envFile := filepath.Join(t.TempDir(), "env")
	t.Setenv("CLAUDE_ENV_FILE", envFile)
	first, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("first start: %v\n%s", err, stderr)
	}
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.InstancePath, "CLAUDE.md"), []byte("# the instance's guidance\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(envFile); err != nil {
		t.Fatalf("the first start wrote no reap key: %v", err)
	}

	orig := provisionInstanceFunc
	t.Cleanup(func() { provisionInstanceFunc = orig })
	provisionInstanceFunc = func(context.Context, string, string, string, string, int) (provisionResult, error) {
		t.Error("the second start provisioned")
		return provisionResult{}, errors.New("provisioned")
	}
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("second start: %v\n%s", err, stderr)
	}
	ctx := decodeContext(t, out)
	lead, _, _ := strings.Cut(decodeContext(t, first), "\n\nBefore")
	for _, want := range []string{lead, "cd " + m.InstancePath, "# the instance's guidance"} {
		if !strings.Contains(ctx, want) {
			t.Errorf("the context lacks %q:\n%s", want, ctx)
		}
	}
	if key, err := os.ReadFile(envFile); err != nil || !strings.Contains(string(key), "NIWA_REAP_KEY='"+testSessionID+"'") {
		t.Errorf("env file = %q, %v; want the session's reap key", key, err)
	}
	if after, err := workspace.ReadSessionMapping(root, testSessionID); err != nil || after != m {
		t.Errorf("the mapping changed: %+v, %v; want %+v", after, err, m)
	}
}

// Only a real directory directly under the workspace root counts as the
// session's instance. Any other mapping provisions, as before.
func TestSessionStart_MappingElsewhereStillProvisions(t *testing.T) {
	for name, path := range map[string]func(t *testing.T, root string) string{
		"outside the root": func(t *testing.T, _ string) string { return t.TempDir() },
		"below an instance": func(t *testing.T, root string) string {
			return mkdir(t, filepath.Join(root, "ws", "repo"))
		},
		"a symlink": func(t *testing.T, root string) string {
			link := filepath.Join(root, "ws-link")
			if err := os.Symlink(t.TempDir(), link); err != nil {
				t.Fatal(err)
			}
			return link
		},
		"a relative path": func(t *testing.T, root string) string {
			mkdir(t, filepath.Join(root, "ws-rel"))
			return "ws-rel"
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			jobsDir := t.TempDir()
			writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
			rec := stubProvision(t, "# instance guidance\n")
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID: testSessionID, InstanceName: "ws-old", InstancePath: path(t, root), Ephemeral: true,
			}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := startAtRoot(t, root, jobsDir); err != nil {
				t.Fatalf("runInstanceHookStart: %v", err)
			}
			if !rec.called {
				t.Error("the mapping stopped provisioning")
			}
		})
	}
}

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A start with no mapping whose instance name is already a folder makes
// nothing, whether or not a create would fail, and the session is told. A
// start with no such folder whose create is refused leaves nothing behind.
func TestSessionStart_RefusedCreateKeepsAFoundFolder(t *testing.T) {
	for _, found := range []bool{true, false} {
		t.Run(fmt.Sprintf("found=%v", found), func(t *testing.T) {
			root, jobsDir := secondStartWorkspace(t)
			setStrict(t, root)
			dir := filepath.Join(root, "fb-cli-"+testSessionID[:sessionNamePrefixLen])
			work := filepath.Join(dir, "work.txt")
			if found {
				mkdir(t, dir)
				if err := os.WriteFile(work, []byte("work"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out, stderr, err := startAtRoot(t, root, jobsDir)
			if err != nil {
				t.Fatalf("start: %v\n%s", err, stderr)
			}
			ctx := decodeContext(t, out)
			if said := strings.Contains(ctx, dir+" is already there"); said != found {
				t.Errorf("the context says the folder is there = %v, want %v:\n%s", said, found, ctx)
			}
			if !found {
				if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the refused create left its folder behind (%v)", err)
				}
				return
			}
			if got, err := os.ReadFile(work); err != nil || string(got) != "work" {
				t.Errorf("the file = %q, %v; want it kept", got, err)
			}
		})
	}
}

// A numbered name is claimed by making its folder, so the create it is for
// still removes that folder when it fails.
func TestProvision_FailedCreateRemovesItsClaim(t *testing.T) {
	root, _ := secondStartWorkspace(t)
	setStrict(t, root)
	if _, err := realProvisionInstance(context.Background(), root, root, "", "-", 0); !errors.Is(err, workspace.ErrStrictSecrets) {
		t.Fatalf("realProvisionInstance err = %v, want the strict refusal", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "fb-cli")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the failed create left its claimed folder behind (%v)", err)
	}
}

// failIfProvisioned makes any provision a test failure.
func failIfProvisioned(t *testing.T) {
	t.Helper()
	orig := provisionInstanceFunc
	t.Cleanup(func() { provisionInstanceFunc = orig })
	provisionInstanceFunc = func(context.Context, string, string, string, string, int) (provisionResult, error) {
		t.Error("the start provisioned")
		return provisionResult{}, errors.New("provisioned")
	}
}

// startedOnce is secondStartWorkspace after its first start, with that start's
// mapping.
func startedOnce(t *testing.T) (root, jobsDir string, m workspace.SessionMapping) {
	t.Helper()
	root, jobsDir = secondStartWorkspace(t)
	if _, stderr, err := startAtRoot(t, root, jobsDir); err != nil {
		t.Fatalf("first start: %v\n%s", err, stderr)
	}
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatal(err)
	}
	return root, jobsDir, m
}

// A record of the session that can't be read may name an instance with work in
// it, so the start makes nothing, leaves the record alone and names it.
func TestSessionStart_UnreadableMappingMakesNothing(t *testing.T) {
	recordBytes := func(record string) string {
		data, err := os.ReadFile(record)
		if err != nil {
			return "unreadable"
		}
		return string(data)
	}
	for name, damage := range map[string]func(t *testing.T, record string){
		"a path that can't be resolved": func(t *testing.T, record string) {
			loop := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(record))), "loop")
			if err := os.Symlink(loop, loop); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(record, []byte(fmt.Sprintf(`{"session_id":%q,"instance_path":%q}`, testSessionID, loop)), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"cut short": func(t *testing.T, record string) {
			if err := os.WriteFile(record, []byte(`{"session_id":`), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"not a file": func(t *testing.T, record string) {
			if err := os.Remove(record); err != nil {
				t.Fatal(err)
			}
			mkdir(t, record)
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, jobsDir, m := startedOnce(t)
			guidance := filepath.Join(m.InstancePath, "CLAUDE.md")
			if err := os.WriteFile(guidance, []byte("edited by hand"), 0o644); err != nil {
				t.Fatal(err)
			}
			record := filepath.Join(workspace.SessionsDir(root), testSessionID+".json")
			damage(t, record)
			before, err := os.Lstat(record)
			if err != nil {
				t.Fatal(err)
			}
			held := recordBytes(record)

			failIfProvisioned(t)
			out, stderr, err := startAtRoot(t, root, jobsDir)
			if err != nil {
				t.Fatalf("second start: %v\n%s", err, stderr)
			}
			if ctx := decodeContext(t, out); !strings.Contains(ctx, record) || strings.Contains(ctx, "cd ") {
				t.Errorf("the context should name the record and no instance:\n%s", ctx)
			}
			if got, err := os.ReadFile(guidance); err != nil || string(got) != "edited by hand" {
				t.Errorf("CLAUDE.md = %q, %v; want it unchanged", got, err)
			}
			if after, err := os.Lstat(record); err != nil || !os.SameFile(before, after) {
				t.Errorf("the record was replaced (%v)", err)
			}
			if got := recordBytes(record); got != held {
				t.Errorf("the record holds %q, want %q", got, held)
			}
		})
	}
}

// A session whose instance isn't ready is told so, and not sent to work there.
func TestSessionStart_SecondStartReportsAnInstanceThatIsNotReady(t *testing.T) {
	for state, want := range map[string]string{
		workspace.LifecycleProvisioning: "half-made",
		workspace.LifecycleRemoving:     "half-removed",
		"no marker":                     "has no instance marker",
		"damaged marker":                "has a marker niwa can't read",
		"from-a-newer-niwa":             "a state this niwa doesn't know",
	} {
		t.Run(state, func(t *testing.T) {
			root, jobsDir, m := startedOnce(t)
			marker := filepath.Join(m.InstancePath, workspace.StateDir, workspace.StateFile)
			switch state {
			case "no marker":
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
			case "damaged marker":
				if err := os.WriteFile(marker, []byte("{"), 0o644); err != nil {
					t.Fatal(err)
				}
			default:
				st, err := workspace.LoadState(m.InstancePath)
				if err != nil {
					t.Fatal(err)
				}
				st.Lifecycle = state
				if err := workspace.SaveState(m.InstancePath, st); err != nil {
					t.Fatal(err)
				}
			}
			failIfProvisioned(t)
			out, stderr, err := startAtRoot(t, root, jobsDir)
			if err != nil {
				t.Fatalf("second start: %v\n%s", err, stderr)
			}
			ctx := decodeContext(t, out)
			if !strings.Contains(ctx, want) || !strings.Contains(ctx, "Don't work in it") || strings.Contains(ctx, "cd "+m.InstancePath) {
				t.Errorf("the context should say %q and not send the session there:\n%s", want, ctx)
			}
			finishes := state == workspace.LifecycleProvisioning || state == workspace.LifecycleRemoving
			if named := strings.Contains(ctx, "\nniwa destroy --keep-session "+m.InstanceName); named != finishes {
				t.Errorf("the context names niwa destroy = %v, want %v:\n%s", named, finishes, ctx)
			}
			if named := strings.Contains(ctx, byHandGuide); named != strings.HasSuffix(state, " marker") {
				t.Errorf("the context names the guide = %v:\n%s", named, ctx)
			}
		})
	}
}

// Two starts of one session overlap: the later one waits for the earlier, then
// is told of its instance instead of provisioning over it.
func TestSessionStart_OverlappingStartsProvisionOnce(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	refused := make(chan struct{}, 1)
	origTry, origWait := instancelock.TryFunc, provision.LockWait
	t.Cleanup(func() { instancelock.TryFunc, provision.LockWait = origTry, origWait })
	// The second start waits while the first provisions for real, which a slow
	// machine can take long over.
	provision.LockWait = time.Minute
	instancelock.TryFunc = func(path, holder string) (func(), error) {
		release, err := origTry(path, holder)
		if errors.Is(err, workspace.ErrLockHeld) {
			select {
			case refused <- struct{}{}:
			default:
			}
		}
		return release, err
	}

	type result struct {
		out, stderr string
		err         error
	}
	second := make(chan result, 1)
	var provisions atomic.Int32
	orig := provisionInstanceFunc
	t.Cleanup(func() { provisionInstanceFunc = orig })
	provisionInstanceFunc = func(ctx context.Context, workspaceRoot, cwd, prefix, sep string, workers int) (provisionResult, error) {
		if provisions.Add(1) == 1 {
			go func() {
				// Its own command: runStart's is shared, output and all.
				var out, stderr bytes.Buffer
				cmd := &cobra.Command{}
				cmd.SetOut(&out)
				cmd.SetErr(&stderr)
				err := runInstanceHookStart(cmd, instanceHookPayload{
					HookEventName: hookEventSessionStart,
					SessionID:     testSessionID,
					Cwd:           root,
				}, jobsDir)
				second <- result{out.String(), stderr.String(), err}
			}()
			select {
			case <-refused:
			case <-time.After(10 * time.Second):
				t.Error("the second start didn't wait for the first")
			}
		}
		return orig(ctx, workspaceRoot, cwd, prefix, sep, workers)
	}
	_, stderr, err := startAtRoot(t, root, jobsDir)
	if provisions.Load() == 0 {
		t.Fatalf("the first start didn't provision: %v\n%s", err, stderr)
	}
	// Received before anything else can end the test: the second start reads
	// the seams the cleanups put back.
	var got result
	select {
	case got = <-second:
	case <-time.After(2 * time.Minute):
		t.Fatalf("the second start never ended (first start: %v)\n%s", err, stderr)
	}
	if err != nil {
		t.Fatalf("first start: %v\n%s", err, stderr)
	}
	if got.err != nil {
		t.Fatalf("second start: %v\n%s", got.err, got.stderr)
	}
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if n := provisions.Load(); n != 1 {
		t.Errorf("the two starts provisioned %d times, want once", n)
	}
	if ctx := decodeContext(t, got.out); !strings.Contains(ctx, "cd "+m.InstancePath) {
		t.Errorf("the second start isn't told of the instance:\n%s", ctx)
	}
}

// A start that can't get the session's lock in time makes nothing and says so.
func TestSessionStart_BusySessionMakesNothing(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	origTry, origWait := instancelock.TryFunc, provision.LockWait
	t.Cleanup(func() { instancelock.TryFunc, provision.LockWait = origTry, origWait })
	instancelock.TryFunc = func(string, string) (func(), error) { return nil, workspace.ErrLockHeld }
	provision.LockWait = 0
	failIfProvisioned(t)
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, stderr)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, "Another start of this session") {
		t.Errorf("the session isn't told why it has no instance:\n%s", ctx)
	}
}

// A lock that fails for another reason than being held is told to the session.
func TestSessionStart_LockFailureMakesNothing(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	origTry := instancelock.TryFunc
	t.Cleanup(func() { instancelock.TryFunc = origTry })
	instancelock.TryFunc = func(string, string) (func(), error) { return nil, errors.New("no lock directory") }
	failIfProvisioned(t)
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, stderr)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, "couldn't take a lock it needs (no lock directory)") {
		t.Errorf("the session isn't told why it has no instance:\n%s", ctx)
	}
}

// A config refresh takes the mapping store away for a moment under the store's
// lock. A start in that moment waits for it instead of reading no mapping.
func TestSessionStart_WaitsForAConfigRefresh(t *testing.T) {
	root, jobsDir, m := startedOnce(t)
	release, err := workspace.LockSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	store := workspace.SessionsDir(root)
	if err := os.Rename(store, store+".away"); err != nil {
		t.Fatal(err)
	}
	// Each try at the store's lock that is refused writes tried and, once
	// goOn exists, tries again. The store comes back after 26 of them: at a
	// try every 20 ms that is at least 500 ms, so a start that gives up early
	// is caught too.
	const refusals = 26
	goOn := filepath.Join(t.TempDir(), "wait")
	tried := goOn + ".held"
	t.Setenv("NIWA_TEST_FAULT", "hold:"+goOn+"@snapshot-lock-wait")
	ended := make(chan struct{})
	refresh := func() error {
		defer release()
		for n := range refusals {
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if err := os.Remove(tried); err == nil {
					break
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				}
				select {
				case <-ended:
					return fmt.Errorf("the start ended after %d refused tries at the store's lock: it didn't wait for the refresh", n)
				default:
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("no try %d at the store's lock", n+1)
				}
			}
			if err := os.WriteFile(goOn, nil, 0o600); err != nil {
				return err
			}
		}
		return os.Rename(store+".away", store)
	}
	back := make(chan error, 1)
	go func() { back <- refresh() }()
	failIfProvisioned(t)
	out, stderr, err := startAtRoot(t, root, jobsDir)
	close(ended)
	if backErr := <-back; backErr != nil {
		t.Fatal(backErr)
	}
	if err != nil {
		t.Fatalf("start: %v\n%s", err, stderr)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, "cd "+m.InstancePath) {
		t.Errorf("the session isn't told of its instance:\n%s", ctx)
	}
}

// With no usable mapping, a start leaves the session's folder as it is and
// says what it found. The provisioner is the real one.
func TestSessionStart_OccupiedFolderMakesNothing(t *testing.T) {
	removeRecord := func(t *testing.T, record string) {
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		arrange func(t *testing.T, record string, m workspace.SessionMapping)
		want    string
		destroy bool
	}{
		"first start killed": {func(t *testing.T, record string, m workspace.SessionMapping) {
			removeRecord(t, record)
			st, err := workspace.LoadState(m.InstancePath)
			if err != nil {
				t.Fatal(err)
			}
			st.Lifecycle = workspace.LifecycleProvisioning
			if err := workspace.SaveState(m.InstancePath, st); err != nil {
				t.Fatal(err)
			}
		}, "is half-made", true},
		"half-removed": {func(t *testing.T, record string, m workspace.SessionMapping) {
			removeRecord(t, record)
			st, err := workspace.LoadState(m.InstancePath)
			if err != nil {
				t.Fatal(err)
			}
			st.Lifecycle = workspace.LifecycleRemoving
			if err := workspace.SaveState(m.InstancePath, st); err != nil {
				t.Fatal(err)
			}
		}, "is half-removed", true},
		"record removed": {func(t *testing.T, record string, _ workspace.SessionMapping) {
			removeRecord(t, record)
		}, "looks like a whole instance", false},
		"record names no instance": {func(t *testing.T, record string, _ workspace.SessionMapping) {
			if err := os.WriteFile(record, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "looks like a whole instance", false},
		"half-made behind a link": {func(t *testing.T, record string, m workspace.SessionMapping) {
			removeRecord(t, record)
			st, err := workspace.LoadState(m.InstancePath)
			if err != nil {
				t.Fatal(err)
			}
			st.Lifecycle = workspace.LifecycleProvisioning
			if err := workspace.SaveState(m.InstancePath, st); err != nil {
				t.Fatal(err)
			}
			stateDir, away := filepath.Join(m.InstancePath, workspace.StateDir), filepath.Join(t.TempDir(), "state")
			if err := os.Rename(stateDir, away); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(away, stateDir); err != nil {
				t.Fatal(err)
			}
		}, "is half-made", false},
		"a file": {func(t *testing.T, record string, m workspace.SessionMapping) {
			removeRecord(t, record)
			if err := os.RemoveAll(m.InstancePath); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(m.InstancePath, []byte("edited by hand"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "it's a link or a file", false},
		"a link": {func(t *testing.T, record string, m workspace.SessionMapping) {
			removeRecord(t, record)
			away := filepath.Join(t.TempDir(), "moved")
			if err := os.Rename(m.InstancePath, away); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(away, m.InstancePath); err != nil {
				t.Fatal(err)
			}
		}, "it's a link or a file", false},
	} {
		t.Run(name, func(t *testing.T) {
			root, jobsDir, m := startedOnce(t)
			guidance := filepath.Join(m.InstancePath, "CLAUDE.md")
			if err := os.WriteFile(guidance, []byte("edited by hand"), 0o644); err != nil {
				t.Fatal(err)
			}
			tc.arrange(t, filepath.Join(workspace.SessionsDir(root), testSessionID+".json"), m)
			marker := filepath.Join(m.InstancePath, workspace.StateDir, workspace.StateFile)
			if name == "a file" {
				guidance, marker = m.InstancePath, m.InstancePath
			}
			before, err := os.ReadFile(marker)
			if err != nil {
				t.Fatal(err)
			}

			out, stderr, err := startAtRoot(t, root, jobsDir)
			if err != nil {
				t.Fatalf("start: %v\n%s", err, stderr)
			}
			if got, err := os.ReadFile(guidance); err != nil || string(got) != "edited by hand" {
				t.Errorf("CLAUDE.md = %q, %v; want it unchanged", got, err)
			}
			if after, err := os.ReadFile(marker); err != nil || string(after) != string(before) {
				t.Errorf("the marker changed (%v)", err)
			}
			ctx := decodeContext(t, out)
			for _, want := range []string{m.InstancePath + " is already there", tc.want, "Don't work in it"} {
				if !strings.Contains(ctx, want) {
					t.Errorf("the context lacks %q:\n%s", want, ctx)
				}
			}
			// The command ends the notice, so nothing after it reads as part of it.
			if tc.destroy && !strings.Contains(ctx+"\n", "then run: niwa destroy "+m.InstanceName+"\n") {
				t.Errorf("the destroy command doesn't end its line:\n%s", ctx)
			}
			if named := strings.Contains(ctx, "niwa destroy"); named != tc.destroy {
				t.Errorf("the context names niwa destroy = %v, want %v:\n%s", named, tc.destroy, ctx)
			}
		})
	}
}

// An empty folder holds nothing to lose, so the start still uses it.
func TestSessionStart_EmptyFolderStillProvisions(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	dir := mkdir(t, filepath.Join(root, "fb-cli-"+testSessionID[:sessionNamePrefixLen]))
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, stderr)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, "cd "+dir) {
		t.Errorf("the session isn't sent to its instance:\n%s", ctx)
	}
	if st, err := workspace.LoadState(dir); err != nil || !st.IsReady() {
		t.Errorf("the instance isn't ready (%v)", err)
	}
}

// A refused create over an empty folder keeps it, and the session is told so.
func TestSessionStart_RefusedCreateKeepsAnEmptyFolder(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	setStrict(t, root)
	dir := mkdir(t, filepath.Join(root, "fb-cli-"+testSessionID[:sessionNamePrefixLen]))
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, stderr)
	}
	ctx := decodeContext(t, out)
	for _, want := range []string{"The folder " + dir + " was there before this create", "may have been overwritten"} {
		if !strings.Contains(ctx, want) {
			t.Errorf("the context lacks %q:\n%s", want, ctx)
		}
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("the found folder is gone: %v", err)
	}
}

// A dispatch or watch mapping written while the start waited for the session's
// lock ends the start, as one found before the lock does.
func TestSessionStart_MappingWrittenDuringTheWait(t *testing.T) {
	for _, origin := range []string{workspace.MappingOriginDispatch, workspace.MappingOriginWatch} {
		t.Run(origin, func(t *testing.T) {
			root, jobsDir := secondStartWorkspace(t)
			m := workspace.SessionMapping{
				SessionID: testSessionID, InstanceName: "gone", InstancePath: filepath.Join(root, "gone"), Origin: origin, Ephemeral: true,
			}
			origTry := instancelock.TryFunc
			t.Cleanup(func() { instancelock.TryFunc = origTry })
			instancelock.TryFunc = func(path, holder string) (func(), error) {
				if err := workspace.WriteSessionMapping(root, m); err != nil {
					t.Error(err)
				}
				return origTry(path, holder)
			}
			failIfProvisioned(t)
			if _, stderr, err := startAtRoot(t, root, jobsDir); err != nil {
				t.Fatalf("start: %v\n%s", err, stderr)
			}
			if after, err := workspace.ReadSessionMapping(root, testSessionID); err != nil || after.Origin != origin {
				t.Errorf("the mapping = %+v, %v; want the %s one", after, err, origin)
			}
		})
	}
}

// The folder can be built while the start waits for the instance's lock, as a
// reset does. The start checks it again once it has the lock.
func TestSessionStart_FolderBuiltDuringTheLockWait(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	dir := filepath.Join(root, "fb-cli-"+testSessionID[:sessionNamePrefixLen])
	guidance := filepath.Join(dir, "CLAUDE.md")
	origTry := instancelock.TryFunc
	t.Cleanup(func() { instancelock.TryFunc = origTry })
	built := false
	instancelock.TryFunc = func(path, holder string) (func(), error) {
		if path == dir {
			built = true
			mkdir(t, dir)
			if err := os.WriteFile(guidance, []byte("edited by hand"), 0o644); err != nil {
				t.Error(err)
			}
			if err := workspace.SaveState(dir, &workspace.InstanceState{
				SchemaVersion: workspace.SchemaVersion, InstanceName: filepath.Base(dir), Root: root,
			}); err != nil {
				t.Error(err)
			}
		}
		return origTry(path, holder)
	}
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, stderr)
	}
	if !built {
		t.Fatal("the start never tried the instance's lock")
	}
	if got, err := os.ReadFile(guidance); err != nil || string(got) != "edited by hand" {
		t.Errorf("CLAUDE.md = %q, %v; want it unchanged", got, err)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, dir+" is already there") {
		t.Errorf("the session isn't told of the folder:\n%s", ctx)
	}
}
