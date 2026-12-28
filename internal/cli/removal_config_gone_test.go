package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A workspace's configuration file can go missing while a removal runs: a
// refresh moves .niwa aside for a moment, one that stopped leaves it aside,
// and a person can delete the file. Every removal needs that file, so a
// missing one says nothing about what the workspace declares.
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

// wantMissingReason checks that text names the configuration file as
// missing and says what to do about it. A printed path has a long unusual
// component redacted, as a test's temp folder is, so the path is matched as
// it prints.
func wantMissingReason(t *testing.T, root, text string) {
	t.Helper()
	for _, want := range []string{
		"could not read [session.before_remove]",
		removalpass.ScrubGateText(sessionlist.WorkspaceConfigPath(root), 400) + " is missing",
		"run niwa list from inside the workspace",
		"then run the command again, or restore the file",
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
	err = workspace.SwapSnapshotAtomic(dir, staging, nil)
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
			wantMissingReason(t, root, reason)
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
	wantMissingReason(t, f.root, f.stderr.String())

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
	removalpass.NewRemovalEnv = func(r, home, pathEnv string, opts ...removal.EnvOption) *removal.Env {
		putBack()
		return prev(r, home, pathEnv, opts...)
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
	wantMissingReason(t, f.root, stderr.String()+err.Error())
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
	wantMissingReason(t, f.root, stderr+err.Error())
}

// TestRemovalGate_WaitsForARunningRefresh: a gate that loads while a refresh
// holds the snapshot lock waits for it and then asks the command. The test
// sees the wait through the P.held file the snapshot-lock-wait mark writes;
// the waiter can't go on until the test creates P, so no time is guessed.
func TestRemovalGate_WaitsForARunningRefresh(t *testing.T) {
	root := setupHookWorkspace(t, true)
	appendBeforeRemoveConfig(t, root, `command = "echo 'a question is open'; exit 1"`)
	dir := filepath.Join(root, config.ConfigDir)
	release, err := config.AcquireSnapshotLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+config.PrevSuffix); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "lock-wait")
	t.Setenv("NIWA_TEST_FAULT", "hold:"+p+"@snapshot-lock-wait")

	type answer struct {
		allowed bool
		reason  string
	}
	done := make(chan answer, 1)
	go func() {
		gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &strings.Builder{})
		allowed, reason := gate.Check(filepath.Join(root, "any"), nil)
		done <- answer{allowed, reason}
	}()
	letGo := func() { _ = os.WriteFile(p, nil, 0o600) }
	guard := time.After(60 * time.Second)
	for {
		if _, err := os.Stat(p + ".held"); err == nil {
			break
		}
		select {
		case a := <-done:
			release()
			t.Fatalf("the gate answered %v, %q without waiting for the refresh", a.allowed, a.reason)
		case <-guard:
			release()
			letGo()
			t.Fatal("the gate never came to the snapshot lock")
		case <-time.After(20 * time.Millisecond):
		}
	}

	// The refresh ends: the configuration is in place, then the lock is free.
	err = os.Rename(dir+config.PrevSuffix, dir)
	release()
	letGo()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case a := <-done:
		if a.allowed || !strings.Contains(a.reason, "a question is open") {
			t.Errorf("the gate answered %v, %q; want the command's own refusal", a.allowed, a.reason)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the gate never answered after the refresh ended")
	}
}

// TestDestroy_InsideAnInstanceWithNoWorkspace: niwa destroy inside an instance
// whose workspace has no configuration file finds the instance and no
// workspace root. It keeps the instance and says that.
func TestDestroy_InsideAnInstanceWithNoWorkspace(t *testing.T) {
	f, log := goneConfigFixture(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	if err := os.Remove(sessionlist.WorkspaceConfigPath(f.root)); err != nil {
		t.Fatal(err)
	}
	chdirTo(t, filepath.Join(f.root, freeUnit))
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	err := runDestroy(destroyCmd, nil)
	if !unitOnDisk(f.root, freeUnit) {
		t.Fatal(allowedUnasked)
	}
	if err == nil {
		t.Fatal("destroy kept the instance and reported success")
	}
	if out := stderr.String() + err.Error(); !strings.Contains(out, "could not read [session.before_remove]: no workspace root was found; restore its .niwa/workspace.toml") {
		t.Errorf("the reason doesn't say that no workspace root was found:\n%s", out)
	}
	if _, serr := os.Stat(log); serr == nil {
		t.Error("the command ran with no configuration to declare it")
	}
}

// TestDestroyForce_IsTheWayOut: a person can still remove an instance by hand
// with niwa destroy --force when the file goes while the command runs, and,
// when it was gone before, with the smallest configuration put back.
func TestDestroyForce_IsTheWayOut(t *testing.T) {
	for _, midway := range []bool{true, false} {
		name := "a two-line file put back"
		if midway {
			name = "the file goes midway"
		}
		t.Run(name, func(t *testing.T) {
			f, _ := goneConfigFixture(t)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			if midway {
				away, _ := configAside(t, f.root)
				fired := configGoesAtListing(t, away)
				t.Cleanup(func() {
					if !*fired {
						t.Error("the configuration never went")
					}
				})
			} else {
				writeTestFile(t, sessionlist.WorkspaceConfigPath(f.root), "[workspace]\nname = \"ws\"\n")
			}
			chdirTo(t, f.root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, true, false, "")

			if err := runDestroy(destroyCmd, []string{askedUnit}); err != nil {
				t.Fatalf("destroy --force = %v\n%s", err, stderr.String())
			}
			if unitOnDisk(f.root, askedUnit) {
				t.Errorf("destroy --force left the instance:\n%s", stderr.String())
			}
			// Midway, on_reap couldn't be read either, so the session's
			// record waits for a reap that can.
			if got := mappingExists(t, f.root, "00000001-7777-4777-8777-777777777777"); got != midway {
				t.Errorf("session record exists = %v, want %v", got, midway)
			}
		})
	}
}

// TestReap_ConfigGoesBeforeTheSessionFacts: the file goes after the pass read
// what it declares and before it asks the workspace's waits or mode command
// about a unit's session. An answer that would have kept the unit was never
// asked for, so the unit stays. Either question alone keeps it: each case
// drops the other's answer from the facts.
func TestReap_ConfigGoesBeforeTheSessionFacts(t *testing.T) {
	for name, tc := range map[string]struct {
		configure func(*testing.T, markedPass) string
		dropOther func(*removal.SessionFacts)
		want      string
	}{
		"waits": {
			configure: func(t *testing.T, f markedPass) string {
				return setWaitsCommand(t, f, `{"id":"w-0123456789ab","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2999-01-01T00:00:00Z","met":false}],"ended_at":null}`)
			},
			dropOther: func(s *removal.SessionFacts) { s.Mode.Answer = nil },
			want:      "workspace.toml is missing; run niwa list from inside the workspace",
		},
		"mode": {
			configure: func(t *testing.T, f markedPass) string {
				return setModeCommand(t, f, modeAnswerBody(`"answer":"interactive","basis":"lease","holder":"dispatch"`))
			},
			dropOther: func(s *removal.SessionFacts) { s.KotoWait = removal.KotoWait{} },
			want:      "session " + passSessionID + ": can't tell its mode",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := modeAnswerPass(t, "auto")
			log := tc.configure(t, f)
			away, putBack := configAside(t, f.root)
			t.Cleanup(putBack)
			// The over question reads the facts first, before the pass has
			// read before_remove; the second read is the judgment's.
			prev, reads, asked := removalpass.UnitSessionFactsFunc, 0, 0
			removalpass.UnitSessionFactsFunc = func(ctx context.Context, root, inst, jobsDir string, now time.Time, warn io.Writer) ([]removal.SessionFacts, bool) {
				if reads++; reads == 2 {
					asked = runs(log)
					away()
				}
				facts, read := prev(ctx, root, inst, jobsDir, now, warn)
				for i := range facts {
					tc.dropOther(&facts[i])
				}
				return facts, read
			}
			t.Cleanup(func() { removalpass.UnitSessionFactsFunc = prev })

			f.kept(t, f.run(t), tc.want)
			if reads < 2 || runs(log) != asked {
				t.Errorf("%d facts reads, %d command runs after the file went; want two reads and no run", reads, runs(log)-asked)
			}
		})
	}
}

// TestReset_TheAdviceForAMissingConfigWorks: niwa reset with no name finds
// its instance by the instance's own marker, so it reaches the removal check
// with the file missing from the start and never puts back what an
// interrupted refresh left aside. It keeps the instance, and what it prints
// works from the same folder: niwa list puts the file back, and the next
// reset asks the command and goes ahead.
func TestReset_TheAdviceForAMissingConfigWorks(t *testing.T) {
	root, inst, _ := resetCheckInstance(t, nil)
	log := filepath.Join(t.TempDir(), "asked.log")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q", "echo asked >> '"+log+"'"))
	interruptRefresh(t, root)
	chdirTo(t, inst)
	t.Cleanup(func() { _ = os.Chdir(root) })
	reset := func() (error, string) {
		var stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(io.Discard)
		cmd.SetErr(&stderr)
		cmd.SetContext(context.Background())
		err := runReset(cmd, nil)
		return err, stderr.String()
	}

	// A forced reset would refuse too while the session records can't be read,
	// so the refusal doesn't name --force.
	err, stderr := reset()
	if err == nil || errors.Is(err, errResetSeam) {
		t.Fatalf("the reset went ahead: %v\n%s", err, stderr)
	}
	said := stderr + err.Error()
	if strings.Contains(said, "--force") || strings.Contains(said, "nothing was destroyed") || !strings.Contains(err.Error(), "nothing was reset") {
		t.Errorf("refusal = %v; want nothing reset and no --force\n%s", err, stderr)
	}
	assertInstancesExist(t, root, "alpha")
	wantMissingReason(t, root, stderr+err.Error())
	if _, serr := os.Stat(log); serr == nil {
		t.Error("the command ran with no configuration to declare it")
	}

	runListHuman(t)
	if _, err := os.Stat(sessionlist.WorkspaceConfigPath(root)); err != nil {
		t.Fatalf("niwa list didn't put the configuration back: %v", err)
	}

	err, stderr = reset()
	assertResetChecked(t, root, err, stderr)
	if len(onReapRuns(t, log)) == 0 {
		t.Error("the second reset never asked the command")
	}
}

// TestDestroyWorkspace_ConfigGoesBeforeTheOnReapCommand: the file goes while
// niwa destroy --workspace removes the instances. The session's record goes
// with the root, so the warning promises no later run of the command.
func TestDestroyWorkspace_ConfigGoesBeforeTheOnReapCommand(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	writeTestMapping(t, root, ownerSID, filepath.Join(root, "alpha"), "")
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID}}})
	sessionJobDir(t, "11111111")
	appendOnReapConfig(t, root, `command = "true"`)
	away, _ := configAside(t, root)
	beforeInstanceGoes = func(string) { away() }
	t.Cleanup(func() { beforeInstanceGoes = nil })

	err, stderr := runWorkspaceDestroy(t, root)
	if _, statErr := os.Lstat(root); err != nil || !os.IsNotExist(statErr) {
		t.Fatalf("destroy --workspace = %v; want the workspace gone\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "could not read [session.on_reap]") || !strings.Contains(stderr, "nothing runs the command") {
		t.Errorf("the warning doesn't say that nothing runs the command:\n%s", stderr)
	}
	if strings.Contains(stderr, "once the file is back") {
		t.Errorf("the warning promises a later run:\n%s", stderr)
	}
}
