package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// trimTestSignature is the Cache Directory Tagging signature a CACHEDIR.TAG
// must start with.
const trimTestSignature = "Signature: 8a477f597d28d172789f06886806bc55"

// trimFixture is the pass fixture with HOME at a fixture directory and the
// unit kept: its clone holds an unpushed commit that ignores target/, and
// target/ carries a CACHEDIR.TAG and an object file, every entry written two
// days ago. It returns the fixture and target/'s path.
func newTrimFixture(t *testing.T) (passFixture, string) {
	t.Helper()
	home := lockTestHome(t)
	// A reap that reads the jobs root under this home finds it empty, so the
	// unit's session reads as deleted; a missing root would keep the unit
	// untrimmed (#1409).
	if err := os.MkdirAll(filepath.Join(home, ".claude", "jobs"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := newPassFixture(t)
	target := addIdleTarget(t, f.clone, "unpushed-work")
	return f, target
}

// addIdleTarget commits a .gitignore naming target/ on a new branch of the
// clone, which the remote doesn't have, and adds an idle target/ build tree.
func addIdleTarget(t *testing.T, clone, branch string) string {
	t.Helper()
	passGit(t, clone, "checkout", "-q", "-b", branch)
	writeTestFile(t, filepath.Join(clone, ".gitignore"), "target/\n")
	passGit(t, clone, "add", ".gitignore")
	passGit(t, clone, "commit", "-q", "-m", "ignore the build output")
	target := filepath.Join(clone, "target")
	writeTestFile(t, filepath.Join(target, "CACHEDIR.TAG"), trimTestSignature+"\n# made by a build\n")
	writeTestFile(t, filepath.Join(target, "debug", "deps", "app.o"), "object")
	ageTrimTree(t, target, 48*time.Hour)
	return target
}

// ageTrimTree sets every entry under dir, dir included, to have been
// written age ago, deepest first.
func ageTrimTree(t *testing.T, dir string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	var paths []string
	if err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := len(paths) - 1; i >= 0; i-- {
		if err := os.Chtimes(paths[i], at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func runActingPass(t *testing.T, f passFixture) removalpass.PassResult {
	t.Helper()
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// wantTreeKept checks the pass kept the unit and every file of target, and
// trimmed nothing; the stderr line names why when reason is set.
func wantTreeKept(t *testing.T, f passFixture, res removalpass.PassResult, target, reason string) {
	t.Helper()
	if res.Trimmed != 0 {
		t.Errorf("trimmed %d; want 0\n%s", res.Trimmed, f.stderr.String())
	}
	if res.Reaped != 0 || len(*f.destroyed) != 0 {
		t.Errorf("reaped %d, destroyed %v; want the unit kept", res.Reaped, *f.destroyed)
	}
	for _, p := range []string{"CACHEDIR.TAG", filepath.Join("debug", "deps", "app.o")} {
		if _, err := os.Lstat(filepath.Join(target, p)); err != nil {
			t.Errorf("target/%s is gone: %v", p, err)
		}
	}
	if reason != "" && !strings.Contains(f.stderr.String(), reason) {
		t.Errorf("stderr %q doesn't say %q", f.stderr.String(), reason)
	}
}

func TestPassTrim_RemovesAnIdleBuildTreeFromAKeptUnit(t *testing.T) {
	f, target := newTrimFixture(t)
	writeTestFile(t, filepath.Join(f.clone, "notes.txt"), "kept beside the build tree\n")
	res := runActingPass(t, f)
	if res.Trimmed != 1 {
		t.Fatalf("trimmed %d; want 1\n%s", res.Trimmed, f.stderr.String())
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("target/ is still there: %v", err)
	}
	for _, p := range []string{f.inst, f.clone, filepath.Join(f.clone, "notes.txt"), filepath.Join(f.clone, ".gitignore"), filepath.Join(f.clone, ".git")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
	if res.Reaped != 0 || len(*f.destroyed) != 0 {
		t.Errorf("reaped %d, destroyed %v; the unit stays", res.Reaped, *f.destroyed)
	}
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err != nil {
		t.Errorf("the unit's mapping is gone: %v", err)
	}
	if !strings.Contains(f.stderr.String(), "niwa: trimmed tools/app/target/ in test-ws-pass") {
		t.Errorf("stderr %q lacks the trimmed line", f.stderr.String())
	}
	if line := countPass(f.root, res).reapLine(); !strings.Contains(line, "trimmed 1 build tree,") {
		t.Errorf("reap line %q doesn't count the trim", line)
	}
}

// TestPassTrim_UnresolvedAgentStoreTrimsNothing: with an agent's home
// override relative, niwa can't find that agent's session records, so it
// can't tell whether a worker is rooted in the instance. The unit then reads
// live, and a live unit's build trees are never trimmed: the pass removes
// nothing, and the reason names the variable.
func TestPassTrim_UnresolvedAgentStoreTrimsNothing(t *testing.T) {
	_, records := activityAgent(t)
	f, target := newTrimFixture(t)
	t.Setenv(records.HomeEnv, "rel-agent-home")
	var res removalpass.PassResult
	// The spared-instance report isn't a kept line, so wantTreeKept checks no
	// reason and the report is read here. Nothing goes past the pass's writer.
	if past := captureOSStderr(t, func() { res = runActingPass(t, f) }); past != "" {
		t.Errorf("the pass wrote %q to the process's own stderr", past)
	}
	spared := f.stderr.String()
	wantTreeKept(t, f, res, target, "")
	if !strings.Contains(spared, "test-ws-pass") || !strings.Contains(spared, records.HomeEnv) {
		t.Errorf("spared report %q doesn't name the unit and %s", spared, records.HomeEnv)
	}
	// The reason is the store's, not a worker nobody saw.
	if strings.Contains(spared, "still rooted") {
		t.Errorf("report claims a rooted worker: %q", spared)
	}
}

func TestPassTrim_TrimsNothingWithTrimOff(t *testing.T) {
	f, target := newTrimFixture(t)
	f.appendConfig(t, "\n[session.removal]\ntrim = false\n")
	res := runActingPass(t, f)
	wantTreeKept(t, f, res, target, "")
	if line := countPass(f.root, res).reapLine(); !strings.Contains(line, "trimmed 0 build trees,") {
		t.Errorf("reap line %q", line)
	}
}

func TestPassTrim_TrimsNothingWhileApplyHoldsItsLock(t *testing.T) {
	f, target := newTrimFixture(t)
	release, err := workspace.TryFileLock(workspace.ApplyLockPath(enginebase.HomeDir(), f.root), instancelock.Holder("apply"))
	if err != nil {
		t.Fatalf("holding the apply lock: %v", err)
	}
	defer release()
	start := time.Now()
	res := runActingPass(t, f)
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the pass took %s; the trim must not wait on the apply lock", took)
	}
	wantTreeKept(t, f, res, target, "a niwa apply holds the workspace's apply lock")
}

// The trim holds its unit's instance lock while it tries the apply lock
// (that try never waits: see the test above). A root apply waiting on that lock is the
// other half of the lock order, and neither side may block on the other.
func TestPassTrim_TriesTheApplyLockWhileHoldingTheInstanceLock(t *testing.T) {
	f, target := newTrimFixture(t)
	prev := removalpass.TryApplyLockFunc
	var tried, instanceHeld bool
	removalpass.TryApplyLockFunc = func(root string) (func(), error) {
		tried = true
		if rel, err := instancelock.Try(f.inst, "probe"); err == nil {
			rel()
		} else {
			instanceHeld = errors.Is(err, workspace.ErrLockHeld)
		}
		return nil, workspace.ErrLockHeld
	}
	t.Cleanup(func() { removalpass.TryApplyLockFunc = prev })
	res := runActingPass(t, f)
	if !tried {
		t.Fatal("the trim never tried the apply lock")
	}
	if !instanceHeld {
		t.Error("the trim tried the apply lock without holding the instance lock")
	}
	wantTreeKept(t, f, res, target, "a niwa apply holds the workspace's apply lock")
}

func TestPassTrim_KeepsATreeAProcessUses(t *testing.T) {
	f, target := newTrimFixture(t)
	prev := removalpass.ListProcessesFunc
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: filepath.Join(target, "debug")}}}
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
	res := runActingPass(t, f)
	wantTreeKept(t, f, res, target, "")
}

func TestPassTrim_KeepsATreeWithAFileOpen(t *testing.T) {
	f, target := newTrimFixture(t)
	prev := removalpass.ListProcessesFunc
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{{PID: 4243, Cwd: "/", Files: []string{filepath.Join(target, "debug", "deps", "app.o")}}}}
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
	res := runActingPass(t, f)
	wantTreeKept(t, f, res, target, "")
}

func TestPassTrim_TrimsNothingWhenTheListingFails(t *testing.T) {
	f, target := newTrimFixture(t)
	prev := removalpass.ListProcessesFunc
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		return &removal.Listing{Err: errors.New("no /proc")}
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
	res := runActingPass(t, f)
	wantTreeKept(t, f, res, target, "")
}

func TestPassTrim_KeepsATreeWrittenWithinTrimAfter(t *testing.T) {
	f, target := newTrimFixture(t)
	writeTestFile(t, filepath.Join(target, "debug", "fresh.o"), "new")
	res := runVerdictPass(t, f, "")
	v := verdictByName(t, res.Verdicts, "test-ws-pass")
	if v.Verdict.Kind != removal.Keep || len(v.Verdict.Trim) != 0 || len(v.Verdict.TrimKept) != 1 ||
		!strings.Contains(v.Verdict.TrimKept[0].Reason, "written within trim_after") {
		t.Fatalf("verdict %+v; want the tree kept for its recent write", v.Verdict)
	}
	res = runActingPass(t, f)
	wantTreeKept(t, f, res, target, "")
}

func TestPassTrim_KeepsATreeWithARepositoryInside(t *testing.T) {
	f, target := newTrimFixture(t)
	if err := os.MkdirAll(filepath.Join(target, "vendor", "lib", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	ageTrimTree(t, target, 48*time.Hour)
	res := runVerdictPass(t, f, "")
	v := verdictByName(t, res.Verdicts, "test-ws-pass")
	if v.Verdict.Kind == removal.Reap || len(v.Verdict.Trim) != 0 || len(v.Verdict.TrimKept) != 1 ||
		!strings.Contains(v.Verdict.TrimKept[0].Reason, "a repository at tools/app/target/vendor/lib/.git") {
		t.Fatalf("verdict %+v; want the unit kept with the repository named", v.Verdict)
	}
	res = runActingPass(t, f)
	wantTreeKept(t, f, res, target, "")
}

func TestPassTrim_GateRefusalRemovesNothing(t *testing.T) {
	f, target := newTrimFixture(t)
	log := filepath.Join(t.TempDir(), "gate.log")
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"echo \\\"$NIWA_REMOVE_STEP $NIWA_REMOVE_PATH\\\" >> "+log+"; echo not now; exit 1\"\n")
	res := runActingPass(t, f)
	wantTreeKept(t, f, res, target, "niwa: kept build tree tools/app/target/ in test-ws-pass")
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the gate wasn't asked: %v", err)
	}
	if want := "trim " + target + "\n"; string(got) != want {
		t.Errorf("gate saw %q, want %q", got, want)
	}
}

func TestPassTrim_GateAllowsTheTrim(t *testing.T) {
	f, target := newTrimFixture(t)
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"true\"\n")
	res := runActingPass(t, f)
	if res.Trimmed != 1 {
		t.Fatalf("trimmed %d; want 1\n%s", res.Trimmed, f.stderr.String())
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("target/ is still there: %v", err)
	}
}

func TestPassTrim_AStoppedRemovalKeepsTheUnitAndCarriesOn(t *testing.T) {
	f, target := newTrimFixture(t)
	second := f.addKeptUnit(t, "test-ws-second", "more-work")
	secondTarget := filepath.Join(second, "tools", "app", "target")
	writeTestFile(t, filepath.Join(second, "tools", "app", ".gitignore"), "target/\n")
	passGit(t, filepath.Join(second, "tools", "app"), "add", ".gitignore")
	passGit(t, filepath.Join(second, "tools", "app"), "commit", "-q", "-m", "ignore")
	writeTestFile(t, filepath.Join(secondTarget, "CACHEDIR.TAG"), trimTestSignature+"\n")
	writeTestFile(t, filepath.Join(secondTarget, "debug", "deps", "app.o"), "object")
	ageTrimTree(t, secondTarget, 48*time.Hour)

	calls := 0
	prev := removalpass.TrimTreeFunc
	removalpass.TrimTreeFunc = func(instance, rel string) error {
		calls++
		if calls == 1 {
			return &removal.WalkStop{Path: rel, Reason: "a repository at " + rel + "late/.git"}
		}
		return prev(instance, rel)
	}
	t.Cleanup(func() { removalpass.TrimTreeFunc = prev })

	res := runActingPass(t, f)
	if calls != 2 || res.Trimmed != 1 {
		t.Fatalf("removal calls %d, trimmed %d; want 2 and 1\n%s", calls, res.Trimmed, f.stderr.String())
	}
	if !strings.Contains(f.stderr.String(), "the removal stopped: a repository at tools/app/target/late/.git") {
		t.Errorf("stderr %q doesn't name where the removal stopped", f.stderr.String())
	}
	gone := 0
	for _, tr := range []string{target, secondTarget} {
		if _, err := os.Lstat(tr); errors.Is(err, fs.ErrNotExist) {
			gone++
		}
	}
	if gone != 1 {
		t.Errorf("%d targets removed; want exactly one", gone)
	}
	for _, inst := range []string{f.inst, second} {
		if _, err := os.Lstat(inst); err != nil {
			t.Errorf("instance %s is gone: %v", inst, err)
		}
	}
}

func TestPassTrim_VerdictOnlyShowsTheTreeAndLeavesIt(t *testing.T) {
	f, target := newTrimFixture(t)
	res := runVerdictPass(t, f, "")
	v := verdictByName(t, res.Verdicts, "test-ws-pass")
	if v.Verdict.Kind != removal.KeepAndTrim || len(v.Verdict.Trim) != 1 || v.Verdict.Trim[0] != "tools/app/target/" {
		t.Fatalf("verdict %+v; want KeepAndTrim naming tools/app/target/", v.Verdict)
	}
	if res.Trimmed != 0 {
		t.Errorf("a verdict-only pass trimmed %d", res.Trimmed)
	}
	wantTreeKept(t, f, res, target, "")
}

func TestPassTrim_DeclaredBuildTree(t *testing.T) {
	lockTestHome(t)
	f := newPassFixture(t)
	passGit(t, f.clone, "checkout", "-q", "-b", "unpushed-work")
	writeTestFile(t, filepath.Join(f.clone, ".gitignore"), "out/\ncache/\n")
	passGit(t, f.clone, "add", ".gitignore")
	passGit(t, f.clone, "commit", "-q", "-m", "ignore")
	out := filepath.Join(f.clone, "out")
	cache := filepath.Join(f.clone, "cache")
	writeTestFile(t, filepath.Join(out, "bundle.js"), "bundle")
	writeTestFile(t, filepath.Join(cache, "blob"), "blob")
	ageTrimTree(t, out, 48*time.Hour)
	ageTrimTree(t, cache, 48*time.Hour)
	cfgPath := filepath.Join(f.root, ".niwa", "workspace.toml")
	cfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, cfgPath, strings.Replace(string(cfg), "group = \"tools\"\n", "group = \"tools\"\nbuild_trees = [\"out/\"]\n", 1))

	res := runActingPass(t, f)
	if res.Trimmed != 1 {
		t.Fatalf("trimmed %d; want 1\n%s", res.Trimmed, f.stderr.String())
	}
	if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the declared out/ is still there: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(cache, "blob")); err != nil {
		t.Errorf("cache/, neither tagged nor declared, was touched: %v", err)
	}
}
