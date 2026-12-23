package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A whole-workspace destroy (--workspace, and destroy at an empty root) judges
// every directory the root holds that niwa doesn't list, each under a holding
// name, and refuses with every directory back under its own name when one holds
// work or can't be read. Every repository, remote and directory here is under
// t.TempDir().

// unlistedClone makes the directory <root>/<dir> (no instance record) hold a
// clone of a pushed repository at <dir>/app, whose URL the workspace
// configuration declares, and returns the clone. The remote lives beside the
// root, never in it.
func unlistedClone(t *testing.T, root, dir string) string {
	t.Helper()
	return cloneAt(t, root, root, dir)
}

// cloneAt is unlistedClone for a directory under base, with the configuration
// of the workspace at root declaring the repository.
func cloneAt(t *testing.T, root, base, dir string) string {
	t.Helper()
	remote := filepath.Join(canonicalTempDir(t), "app.git")
	passGit(t, root, "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(canonicalTempDir(t), "seed")
	passGit(t, root, "init", "-q", "-b", "main", seed)
	writeTestFile(t, filepath.Join(seed, "README"), "hi\n")
	passGit(t, seed, "add", "README")
	passGit(t, seed, "commit", "-q", "-m", "init")
	passGit(t, seed, "push", "-q", remote, "main")
	clone := filepath.Join(base, dir, "app")
	passGit(t, root, "clone", "-q", "file://"+remote, clone)
	declareRepoURL(t, root, "app", "file://"+remote)
	fileRemoteRemovalEnv(t)
	return clone
}

// commitUnpushed makes one commit in clone that no remote has.
func commitUnpushed(t *testing.T, clone string) string {
	t.Helper()
	writeTestFile(t, filepath.Join(clone, "work.txt"), "mine\n")
	passGit(t, clone, "add", "work.txt")
	passGit(t, clone, "commit", "-q", "-m", "unpushed work")
	return strings.TrimSpace(passGitOut(t, clone, "rev-parse", "--short", "HEAD"))
}

// provisioningOutput writes beside a clone what provisioning writes at an
// instance's top level.
func provisioningOutput(t *testing.T, dir string) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "CLAUDE.md"), "# context\n")
	writeTestFile(t, filepath.Join(dir, "workspace-context.md"), "context\n")
	writeTestFile(t, filepath.Join(dir, ".claude", "settings.json"), "{}\n")
}

// runWorkspaceDestroy runs destroy --workspace --confirm testws from root and
// returns its error and standard error.
func runWorkspaceDestroy(t *testing.T, root string) (error, string) {
	t.Helper()
	chdirTo(t, root)
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
	setDestroyFlags(t, false, true, "testws")
	stderr := quietDestroyCmd()
	err := runDestroy(destroyCmd, nil)
	return err, stderr.String()
}

// assertNoHolding fails when an entry with a holding name is under root.
func assertNoHolding(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), workspace.HoldingPrefix) {
			t.Errorf("an entry with a holding name is left under the root: %s", e.Name())
		}
	}
}

// assertRefusedIntact checks the state every refusal leaves: the root, the
// listed instances and the directory under its own name, and no holding name.
func assertRefusedIntact(t *testing.T, root, dir string, instances ...string) {
	t.Helper()
	assertInstancesExist(t, root, instances...)
	if _, err := os.Stat(filepath.Join(root, ".niwa", "workspace.toml")); err != nil {
		t.Errorf("the workspace root was touched: %v", err)
	}
	if fi, err := os.Lstat(filepath.Join(root, dir)); err != nil || !fi.IsDir() {
		t.Errorf("directory %s is not back under its own name: %v", dir, err)
	}
	assertNoHolding(t, root)
}

func TestDestroyRoot_AnUnpushedCommitInAnUnlistedDirectoryRefuses(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	clone := unlistedClone(t, root, "loose")
	// The refusal names the commit as destroy names unpushed work: by its
	// branch and count, checked below.
	commitUnpushed(t, clone)

	err, stderr := runWorkspaceDestroy(t, root)
	if err == nil {
		t.Fatalf("destroy --workspace removed a directory holding an unpushed commit\n%s", stderr)
	}
	for _, want := range []string{"directory loose", "no instance record", "main", "1 commit"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't name %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), workspace.HoldingPrefix) {
		t.Errorf("the refusal names a holding name:\n%v", err)
	}
	assertRefusedIntact(t, root, "loose", "alpha")
	if _, err := os.Stat(filepath.Join(clone, "work.txt")); err != nil {
		t.Errorf("the directory's files changed: %v", err)
	}
}

func TestDestroyRoot_ACleanPushedCloneWithProvisioningOutputGoesWithTheRoot(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	unlistedClone(t, root, "loose")
	provisioningOutput(t, filepath.Join(root, "loose"))

	if err, stderr := runWorkspaceDestroy(t, root); err != nil {
		t.Fatalf("destroy --workspace: %v\n%s", err, stderr)
	}
	if exists(root) {
		t.Error("the root survived")
	}
}

func TestDestroyRoot_AFileOutsideProvisioningKeepsTheRoot(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	unlistedClone(t, root, "loose")
	provisioningOutput(t, filepath.Join(root, "loose"))
	writeTestFile(t, filepath.Join(root, "loose", "notes.txt"), "mine\n")

	err, _ := runWorkspaceDestroy(t, root)
	if err == nil || !strings.Contains(err.Error(), "notes.txt") || !strings.Contains(err.Error(), "outside check") {
		t.Fatalf("destroy --workspace = %v; want a refusal naming notes.txt with the outside check", err)
	}
	if strings.Contains(err.Error(), "CLAUDE.md") || strings.Contains(err.Error(), "workspace-context.md") {
		t.Errorf("the refusal names provisioning output:\n%v", err)
	}
	assertRefusedIntact(t, root, "loose", "alpha")
}

// A link with a provisioning name, or a directory where provisioning writes a
// file, is refused and named with the outside check.
func TestDestroyRoot_AProvisioningNameThatIsNotAFileKeepsTheRoot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, dir string)
	}{
		{"a link", func(t *testing.T, dir string) {
			target := filepath.Join(canonicalTempDir(t), "elsewhere.md")
			writeTestFile(t, target, "mine\n")
			if err := os.Symlink(target, filepath.Join(dir, "CLAUDE.md")); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory", func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, "workspace-context.md", "mine.txt"), "mine\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha"})
			unlistedClone(t, root, "loose")
			tc.plant(t, filepath.Join(root, "loose"))

			err, _ := runWorkspaceDestroy(t, root)
			if err == nil || !strings.Contains(err.Error(), "outside check") {
				t.Fatalf("destroy --workspace = %v; want a refusal with the outside check", err)
			}
			assertRefusedIntact(t, root, "loose", "alpha")
		})
	}
}

func TestDestroyRoot_AnUnreadableDirectoryRefusesNamingIt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 000 directory")
	}
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	dir := filepath.Join(root, "locked")
	writeTestFile(t, filepath.Join(dir, "work.txt"), "mine\n")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	err, _ := runWorkspaceDestroy(t, root)
	if err == nil || !strings.Contains(err.Error(), "directory locked") || !strings.Contains(err.Error(), "can't be read") {
		t.Fatalf("destroy --workspace = %v; want a refusal naming the directory it can't read", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	assertRefusedIntact(t, root, "locked", "alpha")
	if _, err := os.Stat(filepath.Join(dir, "work.txt")); err != nil {
		t.Errorf("the directory's file changed: %v", err)
	}
}

func TestDestroyRoot_AnEmptyRootWithAnUnpushedUnlistedDirectoryRefuses(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, nil)
	clone := unlistedClone(t, root, "loose")
	commitUnpushed(t, clone)
	chdirTo(t, root)
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
	setDestroyFlags(t, false, false, "")
	quietDestroyCmd()

	err := runDestroy(destroyCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "directory loose") || !strings.Contains(err.Error(), "1 commit") {
		t.Fatalf("destroy at the empty root = %v; want a refusal naming the directory and the commit", err)
	}
	assertRefusedIntact(t, root, "loose")
}

func TestDestroyRoot_AnEmptyRootWithACleanUnlistedDirectoryIsRemoved(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, nil)
	unlistedClone(t, root, "loose")
	provisioningOutput(t, filepath.Join(root, "loose"))
	chdirTo(t, root)
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
	setDestroyFlags(t, false, false, "")
	quietDestroyCmd()

	if err := runDestroy(destroyCmd, nil); err != nil {
		t.Fatalf("destroy at the empty root: %v", err)
	}
	if exists(root) {
		t.Error("the root survived")
	}
}

// A link directly under the root is never followed: the destroy removes the
// link, and the clone it points at is untouched.
func TestDestroyRoot_ALinkUnderTheRootIsNotFollowed(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	outside := canonicalTempDir(t)
	clone := cloneAt(t, root, outside, "target")
	sha := commitUnpushed(t, clone)
	if err := os.Symlink(filepath.Join(outside, "target"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	if err, stderr := runWorkspaceDestroy(t, root); err != nil {
		t.Fatalf("destroy --workspace: %v\n%s", err, stderr)
	}
	if exists(root) {
		t.Error("the root survived")
	}
	if got := strings.TrimSpace(passGitOut(t, clone, "rev-parse", "--short", "HEAD")); got != sha {
		t.Errorf("the target's commit is %s, want %s", got, sha)
	}
}

// The refusal never names a waiver, at a terminal or without one, and its next
// steps are the unlisted directory's and a kept instance's.
func TestDestroyRoot_TheRefusalNamesNoWaiverAtAnyTerminal(t *testing.T) {
	for _, tty := range []bool{false, true} {
		t.Run(fmt.Sprintf("tty=%v", tty), func(t *testing.T) {
			lockTestHome(t)
			root := destroyScanInstanceWithLoose(t)
			prev := IsStdinTTY
			IsStdinTTY = func() bool { return tty }
			t.Cleanup(func() { IsStdinTTY = prev })

			err, stderr := runWorkspaceDestroy(t, root)
			if err == nil {
				t.Fatal("destroy --workspace went ahead")
			}
			out := err.Error() + stderr
			for _, banned := range []string{"--force", "--discard-unpushed"} {
				if strings.Contains(out, banned) {
					t.Errorf("the refusal names %s:\n%s", banned, out)
				}
			}
			for _, want := range []string{
				"instance alpha holds work", "directory loose has no instance record",
				"read or copy out what the directory holds, then remove it by hand",
				handNextSteps["loss:"+string(workspace.LossUnpushedCommits)],
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal doesn't hold %q:\n%v", want, err)
				}
			}
		})
	}
}

// destroyScanInstanceWithLoose is a root with a kept instance (alpha, an
// unpushed commit) and a kept unlisted directory (loose, an unpushed commit).
func destroyScanInstanceWithLoose(t *testing.T) string {
	t.Helper()
	root, clone := destroyScanInstance(t, nil)
	commitUnpushed(t, clone)
	remote := filepath.Join(canonicalTempDir(t), "loose.git")
	passGit(t, root, "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(canonicalTempDir(t), "seed2")
	passGit(t, root, "init", "-q", "-b", "main", seed)
	writeTestFile(t, filepath.Join(seed, "README"), "hi\n")
	passGit(t, seed, "add", "README")
	passGit(t, seed, "commit", "-q", "-m", "init")
	passGit(t, seed, "push", "-q", remote, "main")
	lc := filepath.Join(root, "loose", "app")
	passGit(t, root, "clone", "-q", "file://"+remote, lc)
	commitUnpushed(t, lc)
	return root
}

// A directory that appears under the root after the judgment and before the
// removal refuses the destroy and is named; every held directory is back.
func TestDestroyRoot_ADirectoryThatAppearsAfterTheJudgmentRefuses(t *testing.T) {
	for _, tc := range []struct {
		name      string
		instances []string
	}{
		{"workspace", []string{"alpha"}},
		{"empty root", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, tc.instances)
			unlistedClone(t, root, "loose")
			provisioningOutput(t, filepath.Join(root, "loose"))
			prev := afterDestroyJudgment
			afterDestroyJudgment = func(r string) {
				writeTestFile(t, filepath.Join(r, "late", "work.txt"), "arrived\n")
			}
			t.Cleanup(func() { afterDestroyJudgment = prev })

			var err error
			if tc.instances == nil {
				chdirTo(t, root)
				t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
				setDestroyFlags(t, false, false, "")
				quietDestroyCmd()
				err = runDestroy(destroyCmd, nil)
			} else {
				err, _ = runWorkspaceDestroy(t, root)
			}
			if err == nil || !strings.Contains(err.Error(), "directory late appeared") {
				t.Fatalf("destroy = %v; want a refusal naming the directory that appeared", err)
			}
			assertRefusedIntact(t, root, "loose", tc.instances...)
			if _, err := os.Stat(filepath.Join(root, "late", "work.txt")); err != nil {
				t.Errorf("the directory that appeared was touched: %v", err)
			}
		})
	}
}

// Every listed instance's lock is held until the root is gone: a lock taken
// on one between the judgment and the removal is refused.
func TestDestroyRoot_EveryListedInstanceLockIsHeldUntilTheRootIsGone(t *testing.T) {
	home := lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	unlistedClone(t, root, "loose")
	var between []error
	prev := afterDestroyJudgment
	afterDestroyJudgment = func(r string) {
		for _, n := range []string{"alpha", "beta"} {
			between = append(between, probeInstanceLock(home, filepath.Join(r, n)))
		}
	}
	t.Cleanup(func() { afterDestroyJudgment = prev })

	if err, stderr := runWorkspaceDestroy(t, root); err != nil {
		t.Fatalf("destroy --workspace: %v\n%s", err, stderr)
	}
	if len(between) != 2 {
		t.Fatalf("the hook recorded %d probes, want 2", len(between))
	}
	for i, err := range between {
		if !errors.Is(err, workspace.ErrLockHeld) {
			t.Errorf("a lock taken on listed instance %d between the judgment and the removal: %v; want it refused", i, err)
		}
	}
	if exists(root) {
		t.Error("the root survived")
	}
}

// A rename back that fails is reported with both names, the root stays, and
// the error is the refusal's. The failure is made by an entry that takes the
// directory's own name while it is held.
func TestDestroyRoot_AFailedRenameBackIsReportedWithBothNames(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	clone := unlistedClone(t, root, "loose")
	commitUnpushed(t, clone)
	// A git on PATH that plants a file at the directory's own name the first
	// time it runs in the held directory.
	real := realGit(t)
	dir := canonicalTempDir(t)
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n*%s*) [ -e '%s' ] || echo taken > '%s' ;;\nesac\nexec '%s' \"$@\"\n",
		workspace.HoldingPrefix+"loose", filepath.Join(root, "loose"), filepath.Join(root, "loose"), real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	err, stderr := runWorkspaceDestroy(t, root)
	var refusal *rootRefusalError
	if !errors.As(err, &refusal) || refusal.restoreErr == nil {
		t.Fatalf("destroy --workspace = %v; want a refusal that carries the failed rename back", err)
	}
	held := ""
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), workspace.HoldingPrefix) {
			held = e.Name()
		}
	}
	if held == "" {
		t.Fatal("no directory is left under a holding name")
	}
	if !strings.Contains(err.Error(), held) || !strings.Contains(err.Error(), "back to loose") {
		t.Errorf("the error doesn't name both %s and loose:\n%v", held, err)
	}
	if !strings.Contains(stderr, held) {
		t.Errorf("the failure isn't reported on standard error:\n%s", stderr)
	}
	assertInstancesExist(t, root, "alpha")
	if b, _ := os.ReadFile(filepath.Join(root, "loose")); string(b) != "taken\n" {
		t.Errorf("the entry at the directory's own name was replaced: %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, held, "app", "work.txt")); err != nil {
		t.Errorf("the held directory's files changed: %v", err)
	}
}

// A listed instance holding one released branch is removed with the root; one
// holding a released and an unreleased branch refuses naming the unreleased.
func TestDestroyRoot_UnderWorkspaceReleasesLetAnInstanceGo(t *testing.T) {
	setup := func(t *testing.T, branches ...string) (root, clone string, tips map[string]string) {
		t.Helper()
		home := lockTestHome(t)
		prevHome := enginebase.HomeDir
		enginebase.HomeDir = func() string { return home }
		t.Cleanup(func() { enginebase.HomeDir = prevHome })
		root, clone = destroyScanInstance(t, nil)
		scanFileRemotes(t)
		tips = map[string]string{}
		for _, b := range branches {
			passGit(t, clone, "checkout", "-q", "-b", b, "main")
			writeTestFile(t, filepath.Join(clone, b+".txt"), b+"\n")
			passGit(t, clone, "add", b+".txt")
			passGit(t, clone, "commit", "-q", "-m", b)
			tips[b] = strings.TrimSpace(passGitOut(t, clone, "rev-parse", "HEAD"))
		}
		passGit(t, clone, "checkout", "-q", "main")
		return root, clone, tips
	}
	releaseBranch := func(t *testing.T, root, branch, tip string) {
		t.Helper()
		created, err := removal.InstanceCreated(filepath.Join(root, "alpha"))
		if err != nil {
			t.Fatal(err)
		}
		item := release.Item{Repo: "app", Kind: release.KindBranch, Name: branch}
		rel := release.Release{
			Item: item, Commit: tip, Proof: stubPriorProof, Checked: true,
			ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{}}, NiwaVersion: "dev", ReleasedAt: created,
		}
		if err := release.Put(enginebase.HomeDir(), root, "alpha", created, rel); err != nil {
			t.Fatalf("release add: %v", err)
		}
	}

	t.Run("the only held branch is released", func(t *testing.T) {
		root, _, tips := setup(t, "feature")
		releaseBranch(t, root, "feature", tips["feature"])
		if err, stderr := runWorkspaceDestroy(t, root); err != nil {
			t.Fatalf("destroy --workspace: %v\n%s", err, stderr)
		}
		if exists(root) {
			t.Error("the root survived")
		}
		recs, err := release.Removals(enginebase.HomeDir(), root, time.Now(), "")
		if err != nil || len(recs) != 1 || recs[0].Instance != "alpha" || len(recs[0].Released) != 1 || recs[0].Released[0].Item.Name != "feature" {
			t.Errorf("removal records %+v, %v; want one for alpha naming the feature release", recs, err)
		}
	})

	t.Run("a removal record that can't be written keeps the workspace", func(t *testing.T) {
		root, _, tips := setup(t, "feature")
		releaseBranch(t, root, "feature", tips["feature"])
		prev := removalpass.WriteRemovalRecordFunc
		removalpass.WriteRemovalRecordFunc = func(string, release.Removal) (string, error) { return "", os.ErrPermission }
		t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })
		err, _ := runWorkspaceDestroy(t, root)
		var rr refusalReasoner
		if !errors.As(err, &rr) || rr.RefusalReason() != removalpass.RemovalRecordUnwritten {
			t.Fatalf("destroy --workspace = %v; want %s", err, removalpass.RemovalRecordUnwritten)
		}
		assertInstancesExist(t, root, "alpha")
	})

	t.Run("one released and one unreleased branch", func(t *testing.T) {
		root, _, tips := setup(t, "feature", "scratch")
		releaseBranch(t, root, "feature", tips["feature"])
		err, _ := runWorkspaceDestroy(t, root)
		if err == nil || !strings.Contains(err.Error(), "scratch") {
			t.Fatalf("destroy --workspace = %v; want a refusal naming the unreleased branch scratch", err)
		}
		if strings.Contains(err.Error(), "feature") {
			t.Errorf("the refusal names the released branch:\n%v", err)
		}
		assertInstancesExist(t, root, "alpha")
	})
}

func TestDestroyRoot_AnUnpushedCommitInADotDirectoryRefuses(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	clone := unlistedClone(t, root, ".scratch")
	commitUnpushed(t, clone)

	err, stderr := runWorkspaceDestroy(t, root)
	if err == nil {
		t.Fatalf("destroy --workspace removed a dot directory holding an unpushed commit\n%s", stderr)
	}
	for _, want := range []string{"directory .scratch", "1 commit"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't name %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), workspace.HoldingPrefix) {
		t.Errorf("the refusal names a holding name:\n%v", err)
	}
	assertRefusedIntact(t, root, ".scratch", "alpha")
	if _, err := os.Stat(filepath.Join(clone, "work.txt")); err != nil {
		t.Errorf("the directory's files changed: %v", err)
	}
}

func TestDestroyRoot_ACleanPushedDotDirectoryGoesWithTheRoot(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	unlistedClone(t, root, ".scratch")
	provisioningOutput(t, filepath.Join(root, ".scratch"))

	if err, stderr := runWorkspaceDestroy(t, root); err != nil {
		t.Fatalf("destroy --workspace: %v\n%s", err, stderr)
	}
	if exists(root) {
		t.Error("the root survived")
	}
}

func TestDestroyRoot_AnEmptyRootWithAnUnpushedDotDirectoryRefuses(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, nil)
	clone := unlistedClone(t, root, ".scratch")
	commitUnpushed(t, clone)
	chdirTo(t, root)
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
	setDestroyFlags(t, false, false, "")
	quietDestroyCmd()

	err := runDestroy(destroyCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "directory .scratch") || !strings.Contains(err.Error(), "1 commit") {
		t.Fatalf("destroy at the empty root = %v; want a refusal naming the directory and the commit", err)
	}
	assertRefusedIntact(t, root, ".scratch")
}
