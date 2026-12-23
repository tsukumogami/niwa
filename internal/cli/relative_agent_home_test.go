package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests cover niwa#983 from the callers' side: an agent's home override
// set to a path that isn't absolute leaves niwa unable to find that agent's
// session records, and no caller that decides a removal, a stop mark or a
// gone reading may read that as "no session here".

// relHomeFixture points enginebase.HomeDir and HOME at a fresh home and sets
// CLAUDE_CONFIG_DIR to claudeConfigDir ("" for unset). It returns the home and
// the jobs directory production derives from it.
func relHomeFixture(t *testing.T, claudeConfigDir string) (home, jobsDir string) {
	t.Helper()
	home = t.TempDir()
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeConfigDir)
	t.Setenv("CODEX_HOME", "")
	jobsDir = filepath.Join(home, ".claude", "jobs")
	if claudeConfigDir != "" && filepath.IsAbs(claudeConfigDir) {
		jobsDir = filepath.Join(claudeConfigDir, "jobs")
	}
	// The jobs directory exists, as it does once Claude Code has run: a
	// missing one says nothing about any session (#1409).
	if err := os.MkdirAll(jobsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return home, jobsDir
}

// claudeConfigCases is CLAUDE_CONFIG_DIR unset and set to an absolute path.
func claudeConfigCases(t *testing.T) map[string]string {
	return map[string]string{"CLAUDE_CONFIG_DIR unset": "", "CLAUDE_CONFIG_DIR absolute": t.TempDir()}
}

// plantRelativeActivityWorker writes a fresh record for a running worker of
// the activity agent inside the instance -- a relative home override resolves
// against the worker's own working directory -- where niwa never looks.
func plantRelativeActivityWorker(t *testing.T, r agentplan.SessionRecords, inst string, now time.Time) {
	t.Helper()
	writeActivityRecordFor(t, r, filepath.Join(inst, "worker-home"), inst, activitySessionID, now)
}

// TestBackstop_RelativeAgentHome_SparesUnmappedWorkerAndReports is the
// backstop case: an unmapped dispatch instance past the TTL, a detached
// worker of the activity agent running in it, and that agent's home override
// relative, so its record store root is "". The instance must not be made a
// delete target, nothing is destroyed, and the reason is printed naming the
// variable. With the override unset the same instance is a target, which is
// what shows the sparing comes from the refused root.
func TestBackstop_RelativeAgentHome_SparesUnmappedWorkerAndReports(t *testing.T) {
	_, records := activityAgent(t)
	for name, cfg := range claudeConfigCases(t) {
		t.Run(name, func(t *testing.T) {
			_, jobsDir := relHomeFixture(t, cfg)
			root := setupHookWorkspace(t, true)
			now := time.Now()
			inst := makeReapInstance(t, root, dispInstOld)
			writeDispatchMarkerAt(t, inst, now.Add(-2*removalpass.DispatchBackstopTTL))
			plantRelativeActivityWorker(t, records, inst, now)

			// Control: unset, the instance is a target.
			targets, _, err := removalpass.SelectBackstopTargets(root, jobsDir, now, idleGraceWarning)
			if err != nil {
				t.Fatal(err)
			}
			if len(targets) != 1 {
				t.Fatalf("with %s unset: %d target(s), want 1 (the fixture must be one the backstop would otherwise take)", records.HomeEnv, len(targets))
			}

			t.Setenv(records.HomeEnv, "rel-agent-home")
			targets, spared, err := removalpass.SelectBackstopTargets(root, jobsDir, now, idleGraceWarning)
			if err != nil {
				t.Fatal(err)
			}
			if len(targets) != 0 {
				t.Fatalf("%s relative: %d target(s), want 0", records.HomeEnv, len(targets))
			}
			if len(spared) != 1 || spared[0].Name != filepath.Base(inst) || !strings.Contains(spared[0].Reason, records.HomeEnv) {
				t.Fatalf("spared = %+v, want the instance with a reason naming %s", spared, records.HomeEnv)
			}

			destroyed := stubDestroyAll(t)
			var n int
			out := captureOSStderr(t, func() {
				n, err = reapBackstop(root, jobsDir, now)
			})
			if err != nil || n != 0 {
				t.Fatalf("reapBackstop = %d, %v; want 0 and no error", n, err)
			}
			if len(*destroyed) != 0 {
				t.Fatalf("destroyed = %v, want none", *destroyed)
			}
			if !strings.Contains(out, "niwa: kept 1 instance(s)") || !strings.Contains(out, filepath.Base(inst)) || !strings.Contains(out, records.HomeEnv) {
				t.Fatalf("stderr = %q, want the kept line naming the instance and %s", out, records.HomeEnv)
			}
			if _, err := os.Stat(inst); err != nil {
				t.Fatalf("instance gone: %v", err)
			}
		})
	}
}

// TestBackstop_RelativeClaudeConfigDir_Spares: the same with Claude's own
// override relative. The pass would refuse to resolve a jobs root at all; the
// records guard spares on its own too.
func TestBackstop_RelativeClaudeConfigDir_Spares(t *testing.T) {
	home, _ := relHomeFixture(t, "rel-claude")
	root := setupHookWorkspace(t, true)
	now := time.Now()
	inst := makeReapInstance(t, root, dispInstOld)
	writeDispatchMarkerAt(t, inst, now.Add(-2*removalpass.DispatchBackstopTTL))
	targets, spared, err := removalpass.SelectBackstopTargets(root, filepath.Join(home, "empty-jobs"), now, idleGraceWarning)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 0 || len(spared) != 1 || !strings.Contains(spared[0].Reason, "CLAUDE_CONFIG_DIR") {
		t.Fatalf("targets = %v, spared = %+v; want none and one spared naming CLAUDE_CONFIG_DIR", targets, spared)
	}
}

// TestGuardLiveness_RelativeAgentHome_ReadsLive covers the pass's backstop
// unit liveness: gone with the override unset and nothing rooted, live with
// it relative.
func TestGuardLiveness_RelativeAgentHome_ReadsLive(t *testing.T) {
	_, records := activityAgent(t)
	for name, cfg := range claudeConfigCases(t) {
		t.Run(name, func(t *testing.T) {
			_, jobsDir := relHomeFixture(t, cfg)
			inst := t.TempDir()
			now := time.Now()
			if l, _ := removalpass.GuardLiveness(jobsDir, inst, now, idleGraceWarning); l != removal.LivenessGone {
				t.Fatalf("unset: liveness = %v, want gone", l)
			}
			t.Setenv(records.HomeEnv, "rel-agent-home")
			l, why := removalpass.GuardLiveness(jobsDir, inst, now, idleGraceWarning)
			if l != removal.LivenessLive {
				t.Fatalf("relative: liveness = %v, want live", l)
			}
			// The reason is the store's, not a worker nobody saw.
			if !strings.Contains(why, records.HomeEnv) || strings.Contains(why, "still rooted") {
				t.Fatalf("relative: reason = %q, want one naming %s", why, records.HomeEnv)
			}
		})
	}
}

// TestStoppedLiveness_RelativeAgentHome_ReadsLive covers a stopped unit's
// reread: a Claude session mapped to the instance is stopped (listed, not
// working). With the activity agent's override unset that reads stopped,
// which marks the instance; relative, it reads live and nothing is marked.
func TestStoppedLiveness_RelativeAgentHome_ReadsLive(t *testing.T) {
	_, records := activityAgent(t)
	for name, cfg := range claudeConfigCases(t) {
		t.Run(name, func(t *testing.T) {
			_, jobsDir := relHomeFixture(t, cfg)
			root := setupHookWorkspace(t, true)
			inst := makeReapInstance(t, root, dispInstOld)
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID:    dispatchTestSessionID,
				InstanceName: filepath.Base(inst),
				InstancePath: inst,
				Agent:        "claude",
				Ephemeral:    true,
				Origin:       workspace.MappingOriginDispatch,
			}); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(jobsDir, dispatchTestSessionID[:8])
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			body := `{"template":"` + bgJobTemplate + `","sessionId":"` + dispatchTestSessionID + `","cwd":"` + inst + `","state":"idle"}`
			if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			target := removalpass.ReapTarget{SessionID: dispatchTestSessionID, InstancePath: inst, Agent: "claude"}
			now := time.Now()

			if l, why := removalpass.StoppedLiveness(root, target, jobsDir, now, idleGraceWarning); l != removal.LivenessStopped {
				t.Fatalf("unset: liveness = %v (%s), want stopped (the fixture must be one that would be marked)", l, why)
			}
			t.Setenv(records.HomeEnv, "rel-agent-home")
			if l, why := removalpass.StoppedLiveness(root, target, jobsDir, now, idleGraceWarning); l != removal.LivenessLive || !strings.Contains(why, records.HomeEnv) {
				t.Fatalf("relative: liveness = %v (%s), want live with a reason naming %s", l, why, records.HomeEnv)
			}
		})
	}
}

// TestCleanupSharedCheck_UnresolvedStoreRefuses: cleaning up an activity
// agent's session whose instance another, Claude, session also maps. With
// CLAUDE_CONFIG_DIR absolute and that session's job entry gone, the other
// session is gone and cleanup goes on. With it relative niwa can't read the
// job entries, and cleanup refuses with state-unknown rather than reading the
// other session as gone.
func TestCleanupSharedCheck_UnresolvedStoreRefuses(t *testing.T) {
	const other = "bbbbbbbb-2222-4222-8222-222222222222"
	setup := func(t *testing.T, cfg string) sessionlist.Candidate {
		relHomeFixture(t, cfg)
		root := setupHookWorkspace(t, true)
		inst := makeReapInstance(t, root, dispInstOld)
		if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
			SessionID: other, InstanceName: filepath.Base(inst), InstancePath: inst,
			Agent: "claude", Ephemeral: true, Origin: workspace.MappingOriginDispatch,
		}); err != nil {
			t.Fatal(err)
		}
		return sessionlist.Candidate{SessionID: activitySessionID, InstanceName: filepath.Base(inst), InstancePath: inst, WorkspaceRoot: root}
	}
	check := func(c sessionlist.Candidate) ([]string, error) {
		b := newCleanupBlockers("target", c.InstanceName)
		ids := cleanupSharedCheck(context.Background(), c, readCleanupSharing(c), &cleanupListing{}, b)
		return ids, b.refusal()
	}

	t.Run("CLAUDE_CONFIG_DIR absolute", func(t *testing.T) {
		c := setup(t, t.TempDir())
		ids, err := check(c)
		if err != nil {
			t.Fatalf("refused: %v", err)
		}
		if len(ids) != 2 || ids[1] != other {
			t.Fatalf("ids = %v, want the candidate's and the gone session's", ids)
		}
	})
	for _, v := range []string{"rel-claude", "~/claude"} {
		t.Run("CLAUDE_CONFIG_DIR="+v, func(t *testing.T) {
			c := setup(t, v)
			_, err := check(c)
			var ref *workerRefusal
			if !errors.As(err, &ref) {
				t.Fatalf("err = %v, want a refusal", err)
			}
			if ref.State != retaskStateUnknown || !strings.Contains(ref.Detail, "CLAUDE_CONFIG_DIR") {
				t.Fatalf("refusal = %+v, want state-unknown naming CLAUDE_CONFIG_DIR", ref)
			}
			if want := "set CLAUDE_CONFIG_DIR to the absolute path of the agent's directory, then run niwa cleanup again"; !strings.Contains(ref.Detail, want) {
				t.Errorf("detail %q names no way out, want %q", ref.Detail, want)
			}
		})
	}
	t.Run("no home", func(t *testing.T) {
		c := setup(t, "")
		enginebase.HomeDir = func() string { return "" }
		_, err := check(c)
		var ref *workerRefusal
		if !errors.As(err, &ref) || ref.State != retaskStateUnknown {
			t.Fatalf("err = %v, want a state-unknown refusal", err)
		}
		if want := "set HOME, then run niwa cleanup again"; !strings.Contains(ref.Detail, want) {
			t.Errorf("detail %q names no way out, want %q", ref.Detail, want)
		}
	})
}

// TestDispatch_UnresolvedRecordStore_RefusesBeforeLaunch: a dispatch whose
// worker would be found by reading a store niwa can't find refuses before
// anything is provisioned or launched, naming the variable. A foreground
// launch, which keeps its instance when capture fails, isn't refused.
func TestDispatch_UnresolvedRecordStore_RefusesBeforeLaunch(t *testing.T) {
	// absoluteValue stands for a fresh absolute directory, made per case.
	const absoluteValue = "<absolute>"
	cases := []struct {
		name, agent, envVar, value string
		detach, refused            bool
	}{
		{"claude relative", "claude", "CLAUDE_CONFIG_DIR", "rel-claude", false, true},
		{"claude tilde", "claude", "CLAUDE_CONFIG_DIR", "~/claude", true, true},
		{"claude absolute", "claude", "CLAUDE_CONFIG_DIR", absoluteValue, false, false},
		// Another agent's override is that agent's business: a Claude
		// dispatch reads only Claude's store.
		{"claude with CODEX_HOME relative", "claude", "CODEX_HOME", "rel-codex", false, false},
		{"codex detached relative", "codex", "CODEX_HOME", "rel-codex", true, true},
		{"codex detached unset", "codex", "CODEX_HOME", "", true, false},
		{"codex foreground relative", "codex", "CODEX_HOME", "rel-codex", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			f := installDispatchFakes(t, root)
			home := t.TempDir()
			prevHome := enginebase.HomeDir
			enginebase.HomeDir = func() string { return home }
			t.Cleanup(func() { enginebase.HomeDir = prevHome })
			t.Setenv("CODEX_HOME", "")
			switch tc.value {
			case "":
			case absoluteValue:
				t.Setenv(tc.envVar, canonicalTempDir(t))
			default:
				t.Setenv(tc.envVar, tc.value)
			}
			dispatchHarness = tc.agent
			dispatchDetach = tc.detach

			_, _, err := runDispatchCmd(t, "do a thing")
			if !tc.refused {
				if err != nil && strings.Contains(err.Error(), "can't find the agent's session records") {
					t.Fatalf("refused: %v", err)
				}
				if f.provisionCalled == 0 {
					t.Fatalf("not provisioned (err %v)", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.envVar) || !strings.Contains(err.Error(), "can't find the agent's session records") {
				t.Fatalf("err = %v, want a refusal naming %s", err, tc.envVar)
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 || f.captureCalled != 0 || f.destroyCalled != 0 {
				t.Fatalf("provision %d launch %d capture %d destroy %d; want nothing", f.provisionCalled, f.launchCalled, f.captureCalled, f.destroyCalled)
			}
		})
	}
}
