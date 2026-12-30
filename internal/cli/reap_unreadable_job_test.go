package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// homeWithEmptyJobs returns a fresh home directory holding Claude Code's
// default jobs root with no entry in it: every session a test maps reads as
// deleted. Without the root, a session reads as unreadable and its instance
// is kept (#1409).
func homeWithEmptyJobs(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude", "jobs"), 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

// emptyJobsRoot returns a fresh, empty jobs root with mode 0700, one niwa
// trusts whatever the runner's umask: every session reads as deleted under it.
func emptyJobsRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	makeSessionsDir(t, dir)
	return dir
}

// configDirWithEmptyJobs points CLAUDE_CONFIG_DIR, which Claude Code's jobs
// root honors ahead of HOME, at a fresh directory holding an empty jobs root.
func configDirWithEmptyJobs(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "jobs"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
}

// writeDamagedJobEntry writes a job state for sessionID under jobsDir that
// exists and doesn't decode, as a half-written state.json would.
func writeDamagedJobEntry(t *testing.T, jobsDir, sessionID string) {
	t.Helper()
	dir := filepath.Join(jobsDir, sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"sessionId":`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A job record that exists and can't be decoded says nothing about whether
// the session was deleted, and neither does a jobs root that is missing. Reap
// keeps the instance, reports it as could-not-check and says why; a deleted
// session, with no entry under a root niwa trusts, is still reclaimed
// (#1409).
func TestReapKeepsAnInstanceWhoseJobRecordCantBeRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		jobs   func(t *testing.T) string
		reason []string
	}{
		{"a record that doesn't decode", func(t *testing.T) string {
			jobs := emptyJobsRoot(t)
			writeDamagedJobEntry(t, jobs, reapDeadSessionID)
			return jobs
		}, []string{"job record", "state.json"}},
		{"a jobs root that doesn't exist", func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "jobs")
		}, []string{"Claude Code's jobs directory", "doesn't exist", "CLAUDE_CONFIG_DIR", "niwa destroy <name>"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			jobs := tc.jobs(t)
			inst := makeReapInstance(t, root, "test-ws-damaged")
			mapEphemeral(t, root, reapDeadSessionID, inst, true)

			_, spared, err := removalpass.SelectReapTargets(root, jobs, time.Now(), idleGraceWarning)
			if err != nil {
				t.Fatalf("selectReapTargets: %v", err)
			}
			if len(spared) != 1 {
				t.Fatalf("spared %d instance(s), want 1", len(spared))
			}
			if spared[0].Answer != clidoc.AnswerCouldNotCheck {
				t.Errorf("answer = %q, want %q", spared[0].Answer, clidoc.AnswerCouldNotCheck)
			}
			for _, want := range tc.reason {
				if !strings.Contains(spared[0].Reason, want) {
					t.Errorf("reason %q doesn't name %q", spared[0].Reason, want)
				}
			}

			destroyed := stubDestroyAll(t)
			n, err := reapWorkspace(root, jobs, time.Now())
			if err != nil {
				t.Fatalf("reapWorkspace: %v", err)
			}
			if n != 0 || len(*destroyed) != 0 {
				t.Fatalf("reaped %d, destroyed %v; want the instance kept", n, *destroyed)
			}
			if _, err := workspace.ReadSessionMapping(root, reapDeadSessionID); err != nil {
				t.Errorf("the session record went: %v", err)
			}
		})
	}
}

// A session record whose instance is already gone is settled only once its
// session is proven gone. A job record that can't be read, or a jobs root
// that is missing, leaves the record alone, so the on-reap command isn't run
// for a session that may still exist.
func TestReapLeavesAStoredRecordWhoseJobRecordCantBeRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		jobs func(t *testing.T) string
	}{
		{"a record that doesn't decode", func(t *testing.T) string {
			jobs := emptyJobsRoot(t)
			writeDamagedJobEntry(t, jobs, reapDeadSessionID)
			return jobs
		}},
		{"a jobs root that doesn't exist", func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "jobs")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			jobs := tc.jobs(t)
			mapEphemeral(t, root, reapDeadSessionID, filepath.Join(root, "test-ws-gone"), true)

			targets, err := removalpass.SelectStoredMappingTargets(root, jobs, time.Now(), idleGraceWarning)
			if err != nil {
				t.Fatalf("selectStoredMappingTargets: %v", err)
			}
			if len(targets) != 0 {
				t.Fatalf("selected %d record(s) to settle, want none", len(targets))
			}
			stubDestroyAll(t)
			if _, err := reapWorkspace(root, jobs, time.Now()); err != nil {
				t.Fatalf("reapWorkspace: %v", err)
			}
			if _, err := workspace.ReadSessionMapping(root, reapDeadSessionID); err != nil {
				t.Errorf("the session record went: %v", err)
			}
		})
	}

	// The same record with no job entry under a root niwa trusts is settled.
	root := setupHookWorkspace(t, true)
	mapEphemeral(t, root, reapDeadSessionID, filepath.Join(root, "test-ws-gone"), true)
	targets, err := removalpass.SelectStoredMappingTargets(root, emptyJobsRoot(t), time.Now(), idleGraceWarning)
	if err != nil {
		t.Fatalf("selectStoredMappingTargets: %v", err)
	}
	if len(targets) != 1 {
		t.Errorf("selected %d record(s) for a deleted session, want 1", len(targets))
	}
}

// The way out a kept instance names works: with the jobs directory gone,
// reap keeps the instance, and `niwa destroy <name>` from the workspace root
// still removes it.
func TestDestroyByNameRemovesAnInstanceReapKeepsForAMissingJobsRoot(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	instance := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, instance, "")

	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	savedHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = savedHome })
	jobs := filepath.Join(home, ".claude", "jobs")
	if _, err := os.Lstat(jobs); !os.IsNotExist(err) {
		t.Fatalf("the jobs directory should be missing: %v", err)
	}

	_, spared, err := removalpass.SelectReapTargets(root, jobs, time.Now(), idleGraceWarning)
	if err != nil {
		t.Fatalf("selectReapTargets: %v", err)
	}
	if len(spared) != 1 || spared[0].Name != "alpha" {
		t.Fatalf("spared %+v, want alpha kept", spared)
	}

	fake := fakeClaudeSessions{}
	installFakeClaudeSessions(t, &fake)
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, true, false, "")
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy alpha: %v", err)
	}
	if _, err := os.Stat(instance); !os.IsNotExist(err) {
		t.Errorf("alpha should be gone: %v", err)
	}
	assertInstancesExist(t, root, "beta")
}

// Cleanup refuses state-unknown when another session recorded for the
// instance has a job record that exists and can't be decoded, or a jobs
// directory niwa won't trust, and the refusal says which.
func TestCleanupRefusesAnotherSessionWithADamagedJobRecord(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, f *cleanupFixture)
		want  []string
	}{
		{"a job record that won't decode", func(*testing.T, *cleanupFixture) {}, []string{"job record exists and can't be read"}},
		{"a jobs directory everyone can write", func(t *testing.T, f *cleanupFixture) {
			// The directory above is opened too: under one closed to other
			// accounts, the root's write bits would be moot and trusted.
			if err := os.Chmod(filepath.Dir(f.jobs), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(f.jobs, 0o777); err != nil {
				t.Fatal(err)
			}
		}, []string{"writable by everyone (mode 0777)", "chmod go-w"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			beta := tgtBeta
			beta.instanceName = tgtAlpha.instanceName
			tgtSeed(t, f.root, beta)
			f.job(t, beta.sessionID, `{"sessionId":`)
			tc.spoil(t, f)

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
			for _, want := range tc.want {
				if !strings.Contains(wr.Detail, want) || !strings.Contains(doc.Detail, want) {
					t.Errorf("detail %q (document %q), want it to name %q", wr.Detail, doc.Detail, want)
				}
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// Cleanup refuses instance-shared when Claude Code lists another session
// recorded for the instance, whatever directory the listing shows for it: the
// record says the session uses the instance, and the listing says it exists.
func TestCleanupRefusesAListedSessionRecordedForTheInstance(t *testing.T) {
	for _, cwd := range []string{"/elsewhere/entirely", ""} {
		t.Run("cwd "+cwd, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			beta := tgtBeta
			beta.instanceName = tgtAlpha.instanceName
			tgtSeed(t, f.root, beta)
			f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: beta.handle, SessionID: beta.sessionID, Cwd: cwd})

			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupInstanceShared)
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}
