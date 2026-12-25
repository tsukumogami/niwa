package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A workspace's configuration file can go missing while a removal runs: a
// refresh moves .niwa aside for a moment, one that stopped leaves it aside,
// and a person can delete the file. Every removal found its workspace by that
// file, so a missing one says nothing about what the workspace declares.
//
// Each test uses a command that refuses, so a removal that goes ahead is one
// that never asked it.

// allowedUnasked is the failure these tests are for, in one wording.
const allowedUnasked = "the missing configuration allows the removal without asking the declared command"

// askedUnit is an instance only the workspace's command keeps; freeUnit is
// one nothing keeps.
const (
	askedUnit = "test-ws-asked"
	freeUnit  = "test-ws-free"
)

// askedCommand is a before_remove command that logs each path it is asked
// about and refuses askedUnit alone.
func askedCommand(log string) string {
	return fmt.Sprintf(`echo "$NIWA_REMOVE_PATH" >> '%s'; case "$NIWA_REMOVE_PATH" in *-asked) echo 'a question is open'; exit 1;; esac; exit 0`, log)
}

// goneConfigFixture is a pass fixture holding askedUnit and freeUnit, each a
// clean clone mapped to a session that is gone, in a workspace that declares
// askedCommand. It returns the command's log beside it.
func goneConfigFixture(t *testing.T) (passFixture, string) {
	t.Helper()
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.root, ".niwa", "sessions", passSessionID+".json")); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(filepath.Dir(f.root), "remote", "app.git")
	// Without it the clones have no default branch to compare theirs with, and
	// destroy keeps every one of them for that alone.
	passGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	for i, name := range []string{askedUnit, freeUnit} {
		inst := makeReapInstance(t, f.root, name)
		passGit(t, f.root, "clone", "-q", "-b", "main", "file://"+remote, filepath.Join(inst, "tools", "app"))
		mapEphemeral(t, f.root, fmt.Sprintf("%08d-7777-4777-8777-777777777777", i+1), inst, true)
	}
	log := filepath.Join(t.TempDir(), "asked.log")
	f.appendConfig(t, fmt.Sprintf("\n[session.before_remove]\ncommand = %q\n", askedCommand(log)))
	realRemoval(t)
	return f, log
}

// configGoesAtListing runs gone at the first process or session listing, which
// every removal takes after it found the workspace and before its removal
// check loads the configuration. It returns whether gone ran.
func configGoesAtListing(t *testing.T, gone func()) *bool {
	t.Helper()
	fired := new(bool)
	fire := func() {
		if !*fired {
			*fired = true
			gone()
		}
	}
	procs, list := removalpass.ListProcessesFunc, removalpass.ListClaudeSessionsFunc
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		fire()
		return &removal.Listing{}
	}
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		fire()
		return list(ctx)
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc, removalpass.ListClaudeSessionsFunc = procs, list })
	return fired
}

// configAside returns a function that moves root's configuration file aside
// and one that puts it back if it is aside.
func configAside(t *testing.T, root string) (away, putBack func()) {
	t.Helper()
	cfg := sessionlist.WorkspaceConfigPath(root)
	aside := false
	away = func() {
		if err := os.Rename(cfg, cfg+".aside"); err != nil {
			t.Error(err)
		}
		aside = true
	}
	putBack = func() {
		if !aside {
			return
		}
		aside = false
		if err := os.Rename(cfg+".aside", cfg); err != nil {
			t.Error(err)
		}
	}
	return away, putBack
}

func unitOnDisk(root, name string) bool {
	_, err := os.Lstat(filepath.Join(root, name, config.ConfigDir, "instance.json"))
	return err == nil
}

// wantMissingReason checks that text names root's configuration file as
// missing and says what to do about it.
func wantMissingReason(t *testing.T, text, root string) {
	t.Helper()
	for _, want := range []string{
		"could not read [session.before_remove]",
		sessionlist.WorkspaceConfigPath(root) + " is missing",
		"run the command again",
		"restore the file",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the reason doesn't say %q:\n%s", want, text)
		}
	}
}

// interruptRefresh refreshes root's .niwa and stops between the two renames,
// so only .niwa.prev holds the configuration. A refresh holds the snapshot
// lock, so its lock file is there and free afterwards.
func interruptRefresh(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, config.ConfigDir)
	staging := filepath.Join(root, config.ConfigDir+".next")
	if err := os.Mkdir(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	release, err := config.AcquireSnapshotLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIWA_TEST_FAULT", "error:killed@snapshot-swap-mid")
	err = workspace.SwapSnapshotAtomic(dir, staging)
	t.Setenv("NIWA_TEST_FAULT", "")
	release()
	if err == nil {
		t.Fatal("the refresh wasn't interrupted")
	}
	if _, err := os.Stat(filepath.Join(dir+config.PrevSuffix, config.ConfigFile)); err != nil {
		t.Fatalf("the configuration isn't in .niwa.prev: %v", err)
	}
}

// TestRemovalGate_MissingConfigKeeps: the gate loads while the configuration
// is away, after a refresh that stopped between its two renames and after the
// file alone was deleted.
func TestRemovalGate_MissingConfigKeeps(t *testing.T) {
	cases := []struct {
		name string
		away func(t *testing.T, root string)
	}{
		{"an interrupted refresh left only .niwa.prev", interruptRefresh},
		{"the file is gone", func(t *testing.T, root string) {
			if err := os.Remove(sessionlist.WorkspaceConfigPath(root)); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			appendBeforeRemoveConfig(t, root, `command = "echo 'a question is open'; exit 1"`)
			tc.away(t, root)

			gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &strings.Builder{})
			allowed, reason := gate.Check(filepath.Join(root, "any"), nil)
			if allowed {
				t.Fatal(allowedUnasked)
			}
			wantMissingReason(t, reason, root)
			if got := removalpass.GateAnswerOf(gate); got != clidoc.AnswerCouldNotCheck {
				t.Errorf("answer = %q, want %q", got, clidoc.AnswerCouldNotCheck)
			}
		})
	}
}

// TestReap_ConfigGoesMidPass: the file goes after the pass found its
// workspace. Both instances stay, and the next pass, with the file back, asks
// the command and removes the one it allows.
func TestReap_ConfigGoesMidPass(t *testing.T) {
	f, log := goneConfigFixture(t)
	away, putBack := configAside(t, f.root)
	fired := configGoesAtListing(t, away)
	if _, err := reapWorkspace(f.root, f.jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !*fired {
		t.Fatal("the configuration never went")
	}
	if !unitOnDisk(f.root, askedUnit) {
		t.Fatal(allowedUnasked)
	}
	if !unitOnDisk(f.root, freeUnit) {
		t.Errorf("%s went while the command couldn't be asked", freeUnit)
	}
	wantMissingReason(t, f.stderr.String(), f.root)

	putBack()
	if _, err := reapWorkspace(f.root, f.jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !unitOnDisk(f.root, askedUnit) || unitOnDisk(f.root, freeUnit) {
		t.Errorf("with the file back: %s on disk = %v, %s on disk = %v; want the command's answer for each",
			askedUnit, unitOnDisk(f.root, askedUnit), freeUnit, unitOnDisk(f.root, freeUnit))
	}
	asked := strings.Join(onReapRuns(t, log), "\n")
	for _, name := range []string{askedUnit, freeUnit} {
		if !strings.Contains(asked, name) {
			t.Errorf("the command was asked about %q, not about %s", asked, name)
		}
	}
}

// TestDestroy_ConfigGoesDuringTheCheck: the file is away while the removal
// check loads it and back right after, as in a refresh, so nothing later in
// the command sees it missing.
func TestDestroy_ConfigGoesDuringTheCheck(t *testing.T) {
	f, _ := goneConfigFixture(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	away, putBack := configAside(t, f.root)
	fired := configGoesAtListing(t, away)
	// The look at the instance's work makes its environment right after the
	// removal check was asked.
	prev := removalpass.NewRemovalEnv
	removalpass.NewRemovalEnv = func(r, home, pathEnv string) *removal.Env {
		putBack()
		return prev(r, home, pathEnv)
	}
	t.Cleanup(func() { removalpass.NewRemovalEnv = prev })
	chdirTo(t, f.root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	err := runDestroy(destroyCmd, []string{askedUnit})
	if !*fired {
		t.Fatalf("the configuration never went: %v", err)
	}
	if !unitOnDisk(f.root, askedUnit) {
		t.Fatal(allowedUnasked)
	}
	if err == nil {
		t.Fatal("destroy kept the instance and reported success")
	}
	wantMissingReason(t, stderr.String()+err.Error(), f.root)
}

// TestCleanup_ConfigGoesDuringTheCheck is the same for niwa cleanup.
func TestCleanup_ConfigGoesDuringTheCheck(t *testing.T) {
	f := newCleanupFixture(t)
	s := tgtAlpha
	s.instanceName = askedUnit
	f.seed(t, s)
	cleanupCloneInto(t, filepath.Join(f.root, askedUnit))
	log := filepath.Join(t.TempDir(), "asked.log")
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", askedCommand(log)))
	away, putBack := configAside(t, f.root)
	fired := configGoesAtListing(t, away)
	// The job directory's vet comes right after the removal check was asked.
	vet := cleanupVetFunc
	cleanupVetFunc = func(ctx context.Context, cc *removalpass.ClaudeCalls, rows []removalpass.ClaudeSessionRow) error {
		putBack()
		return vet(ctx, cc, rows)
	}
	t.Cleanup(func() { cleanupVetFunc = vet })

	_, stderr, err := f.run(t, s.sessionID)
	if !*fired {
		t.Fatalf("the configuration never went: %v", err)
	}
	if !unitOnDisk(f.root, askedUnit) {
		t.Fatal(allowedUnasked)
	}
	if err == nil {
		t.Fatal("cleanup kept the instance and reported success")
	}
	wantMissingReason(t, stderr+err.Error(), f.root)
}
