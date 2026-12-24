package cli

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// With the session store unread, niwa can't tell which other sessions claude
// rm would be run for, so it keeps the unit and says why.
func TestPlaceJobDirs_AnUnreadableSessionStoreKeepsTheUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	store := workspace.SessionsDir(f.root)
	if err := os.RemoveAll(store); err != nil {
		t.Fatal(err)
	}
	// A file where the directory was: reading it fails, and not as missing.
	writeTestFile(t, store, "")

	a := &removalpass.PassActor{Root: f.root, JobsDir: f.jobsDir}
	unit := removal.Unit{InstancePath: f.inst, Marked: true}
	dirs := a.PlaceJobDirs(removalpass.PassUnit{ReapTarget: removalpass.ReapTarget{SessionID: passSessionID, InstancePath: f.inst}}, &unit)
	if len(dirs.Keeps) != 1 || !strings.Contains(dirs.Keeps[0].Evidence, "the session store can't be read") {
		t.Fatalf("keeps %+v; want the unread session store", dirs.Keeps)
	}
	if v := a.WithJobDirs(removal.Verdict{Kind: removal.Reap}, unit, dirs); v.Kind != removal.Keep {
		t.Fatalf("verdict %+v; want the unit kept", v)
	}
}

// A release lets go of work in the instance only. One that names a job
// directory's branch at its commit still leaves that work kept, judged with
// the instance or alone.
func TestJobDirs_AReleaseDoesntLetGoOfWorkInAJobDirectory(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := f.addSecondSession(t)
	clone := f.jobDirClone(t, dir)
	commit := strings.TrimSpace(passGitOut(t, clone, "rev-parse", "HEAD"))
	var rels []release.Release
	for _, repo := range []string{"app", "job:app"} {
		rels = append(rels, release.Release{
			Item:   release.Item{Repo: repo, Kind: release.KindBranch, Name: "never-pushed"},
			Commit: commit,
		})
	}

	policy := handPolicy(f.root, removal.NewEnv(f.root, t.TempDir(), os.Getenv("PATH"), removal.WithFileRemotes()))
	unit := removal.Unit{Name: "u", InstancePath: f.inst, Marked: true, Releases: release.NewSet(rels...)}
	with := unit
	with.JobDir = dir
	for name, v := range map[string]removal.Verdict{
		"alone":             removalpass.JudgeJobDir(context.Background(), unit, policy, removalpass.DoomedJobDir{Session: removalpass.MappedSessionRow(secondSessionID), Dir: dir}),
		"with the instance": removal.EvaluateHand(context.Background(), with, policy),
	} {
		kept := slices.ContainsFunc(v.Checks, func(c removal.Check) bool { return strings.Contains(c.Evidence, "never-pushed") })
		if !kept || len(v.Released) != 0 {
			t.Errorf("%s: checks %+v, released %+v; want the work kept and nothing released", name, v.Checks, v.Released)
		}
	}
}
