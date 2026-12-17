package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// forbidFromCouldNotCheck fails when a could-not-check keep's text says
// something a keep that found nothing must not say.
func forbidFromCouldNotCheck(t *testing.T, c Check) {
	t.Helper()
	for _, bad := range []string{"isn't pushed", "unpushed", "--force", "held by"} {
		if strings.Contains(c.Evidence, bad) {
			t.Errorf("could-not-check keep %q says %q", c.Evidence, bad)
		}
	}
}

func TestSessionUnreadableFactsAreCouldNotCheckAndNotHeldBy(t *testing.T) {
	for name, s := range map[string]SessionFacts{
		"unattributed turn": {ID: "s", UnattributedUnreadable: true},
		"mode record":       {ID: "s", Mode: SessionMode{Unreadable: true}},
		"wait record":       {ID: "s", Wait: SessionWait{Unreadable: true}},
	} {
		t.Run(name, func(t *testing.T) {
			keeps := SessionKeeps([]SessionFacts{s}, keepNow)
			if len(keeps) != 1 || keeps[0].Class != KeepCouldNotCheck {
				t.Fatalf("keeps %+v; want one could-not-check keep", keeps)
			}
			forbidFromCouldNotCheck(t, keeps[0])
			if !strings.HasPrefix(keeps[0].Evidence, "session s: ") {
				t.Errorf("evidence %q; want it to name the session", keeps[0].Evidence)
			}
		})
	}
}

func TestRecordsBehindALinkedNiwaOrPidsAreHeld(t *testing.T) {
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		symlink(t, t.TempDir(), filepath.Join(u.InstancePath, niwaDirName))
	})
	rec := checksNamed(v, CheckRecords)
	if held, failed := ChecksHeldFailed(rec); !held || failed {
		t.Fatalf("records %+v; a linked .niwa is found: want held only", rec)
	}
	v = evaluateBare(t, func(u *Unit, _ *Policy) {
		if err := os.MkdirAll(filepath.Join(u.InstancePath, niwaDirName), 0o755); err != nil {
			t.Fatal(err)
		}
		symlink(t, t.TempDir(), filepath.Join(u.InstancePath, niwaDirName, "pids"))
	})
	rec = checksNamed(v, CheckRecords)
	if held, failed := ChecksHeldFailed(rec); !held || failed {
		t.Fatalf("records %+v; a linked .niwa/pids is found: want held only", rec)
	}
}

func TestHoldAndRecordsThatFailToReadAreCouldNotCheck(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory with no permissions")
	}
	v := evaluateBare(t, func(u *Unit, _ *Policy) {
		niwa := filepath.Join(u.InstancePath, niwaDirName)
		if err := os.MkdirAll(niwa, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(niwa, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(niwa, 0o755) })
	})
	for _, name := range []CheckName{CheckHold, CheckRecords} {
		cs := checksNamed(v, name)
		if len(cs) == 0 {
			t.Fatalf("%s: no keep in %+v", name, v.Checks)
		}
		if held, failed := ChecksHeldFailed(cs); held || !failed {
			t.Errorf("%s %+v; a failed read is could-not-check only", name, cs)
		}
		for _, c := range cs {
			forbidFromCouldNotCheck(t, c)
		}
	}
}

func TestGitFileReadFailureIsCouldNotCheckAndALinkIsHeld(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file with no permissions")
	}
	f := newFixture(t)
	unreadable := filepath.Join(f.instance, "a", ".git")
	writeFile(t, unreadable, "gitdir: elsewhere\n")
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(unreadable, 0o644) })
	linked := filepath.Join(f.instance, "b", ".git")
	if err := os.MkdirAll(filepath.Dir(linked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.clone, ".git"), linked); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	if c := keepWith(t, v, "unreadable git file: a/.git"); c.Held() {
		t.Errorf("a .git file whose read failed: %+v; want could-not-check", c)
	}
	if c := keepWith(t, v, "unreadable git file: b/.git", "symlink"); !c.Held() {
		t.Errorf("a linked .git file: %+v; want held", c)
	}
}

func TestWalkerUnreadableDirIsCouldNotCheck(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root stats under a directory with no permissions")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	w := &walker{f: &found{}, instance: dir}
	if w.realDir(filepath.Join(locked, "x")) {
		t.Fatal("realDir reported a directory it couldn't stat")
	}
	if len(w.f.keeps) != 1 || w.f.keeps[0].Class != KeepCouldNotCheck {
		t.Fatalf("keeps %+v; want one could-not-check keep", w.f.keeps)
	}
}

// A commit that couldn't be compared with the proof remote because a fetch
// failed is not shown to be unpushed: the keep is could-not-check and says
// the check couldn't run.
func TestHeldFailedFetchIsCouldNotCheckNotUnpushed(t *testing.T) {
	h := newHeldFixture(t)
	gitRun(t, h.clone, "checkout", "-q", "-b", "feature")
	commitFile(t, h.clone, "feature.txt", "f\n", "feature work")
	// Break the remote's object database so ls-remote lists its tip and
	// the fetch of it fails.
	tip := gitRun(t, h.remote, "rev-parse", "main")
	obj := filepath.Join(h.remote, "objects", tip[:2], tip[2:])
	if err := os.Chmod(obj, 0o644); err != nil {
		t.Skipf("tip object isn't loose: %v", err)
	}
	if err := os.Remove(obj); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	var repo []Check
	for _, c := range v.Checks {
		if c.Name == CheckRepository {
			repo = append(repo, c)
		}
	}
	if len(repo) == 0 {
		t.Fatalf("verdict %s %+v; want the repository check to keep", v.Kind, v.Checks)
	}
	if held, failed := ChecksHeldFailed(repo); held || !failed {
		t.Fatalf("repository keeps %+v; want could-not-check only", repo)
	}
	for _, c := range repo {
		forbidFromCouldNotCheck(t, c)
	}
	keepWith(t, v, "couldn't be checked against the clone URL", "branch feature")
}

func TestSweptWorktreeOutsideTheInstanceIsHeld(t *testing.T) {
	f := newSweptFixture(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e, _ := observedEnv(t, f.wtFixture)
	w, keep := e.sweepWorktree(context.Background(), f.instance, filepath.Join(outside, "wt"), Policy{})
	if !strings.Contains(keep, "outside the instance") || w.keepClass != KeepHeld {
		t.Fatalf("keep %q class %d; want the outside path held", keep, w.keepClass)
	}
}

func TestIdentityChangeIsHeldAndAStatFailureIsCouldNotCheck(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	w := walkUnit(context.Background(), f.unit(), p)
	if len(w.repos) != 1 {
		t.Fatalf("walk found %+v", w)
	}
	c := w.repos[0]
	target := repoTarget{
		Rel: c.Rel, Base: f.instance, Dirs: repoDirs{GitDir: c.GitDir, WorkTree: c.WorkTree},
		URL: c.URL, wtInfo: c.wtInfo, gitInfo: c.gitInfo,
	}
	rc, _, ok := p.Env.openRepo(context.Background(), target)
	if !ok {
		t.Fatal("the configuration read of a clean clone didn't pass")
	}
	other := filepath.Join(t.TempDir(), "app")
	gitRun(t, t.TempDir(), "clone", "-q", f.remoteURL, other)
	if err := os.Rename(f.clone, f.clone+".moved"); err != nil {
		t.Fatal(err)
	}
	got := p.Env.readRepo(context.Background(), target, repoPolicy{}, rc)
	if len(got.keeps) != 1 || got.keeps[0].Held() {
		t.Fatalf("a clone that vanished: %+v; want could-not-check", got.keeps)
	}
	if err := os.Symlink(other, f.clone); err != nil {
		t.Fatal(err)
	}
	got = p.Env.readRepo(context.Background(), target, repoPolicy{}, rc)
	if len(got.keeps) != 1 || !got.keeps[0].Held() {
		t.Fatalf("a link swapped in: %+v; want held", got.keeps)
	}
}

func TestVetInputsThatNameNothingAreCouldNotCheck(t *testing.T) {
	// A jobs root that isn't a clean absolute path and a session id that
	// can't name a job directory are could-not-check, and their way out
	// names the fault: running again can't change either answer.
	f := newVetFixture(t)
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"jobs root not clean": {VetJobDir(context.Background(), "relative/jobs", f.home, f.id, f.id), `"relative/jobs"`},
		"bad session id":      {VetJobDir(context.Background(), f.jobs, f.home, "../x", "../x"), `"../x"`},
	} {
		t.Run(name, func(t *testing.T) {
			ve := vetErr(t, c.err)
			if VetClass(ve) != KeepCouldNotCheck {
				t.Errorf("%s: class held for %q; nothing was found", name, ve.Reason)
			}
			if !strings.Contains(ve.Remedy, c.want) || strings.Contains(ve.Remedy, unreadableRemedy) {
				t.Errorf("%s: remedy %q doesn't name the fault", name, ve.Remedy)
			}
			for _, bad := range []string{"--force", "discard", "unpushed"} {
				if strings.Contains(ve.Remedy, bad) {
					t.Errorf("%s: remedy offers %q", name, bad)
				}
			}
		})
	}
	// A missing job directory passes: there's nothing on disk to protect,
	// and running again would never change a could-not-check answer.
	if err := VetJobDir(context.Background(), f.jobs, f.home, "ffffffff", "ffffffff"); err != nil {
		t.Errorf("a missing job directory refused: %v", err)
	}
}

func TestLivenessReasonClass(t *testing.T) {
	for name, c := range map[string]struct {
		l    Liveness
		want KeepClass
	}{
		"live with a reason":       {LivenessLive, KeepHeld},
		"unreadable with a reason": {LivenessUnreadable, KeepCouldNotCheck},
		"unknown with a reason":    {LivenessUnknown, KeepCouldNotCheck},
	} {
		t.Run(name, func(t *testing.T) {
			u := Unit{InstancePath: t.TempDir(), Liveness: c.l, LivenessReason: "the caller's reason"}
			v := Evaluate(context.Background(), u, Policy{Processes: &Listing{}, Now: time.Now()})
			cs := checksNamed(v, CheckLiveness)
			if len(cs) != 1 || cs[0].Class != c.want || cs[0].Evidence != "the caller's reason" {
				t.Fatalf("liveness keeps %+v; want one %d keep with the reason", cs, c.want)
			}
		})
	}
}
