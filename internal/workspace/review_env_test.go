package workspace

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// reviewEnvMarkers are the values the review-env fixture declares, each only
// in workspace config: name -> value. Every name but the model credential is
// off config.ReviewInstanceEnvAllowlist, and none of them is credential-shaped
// but DEPLOY_SECRET, so a name rule alone would let the others through.
var reviewEnvMarkers = map[string]string{
	"ZEBRA_WIDGET":  "zw-marker-41c7",
	"DEPLOY_SECRET": "ds-marker-8e02",
	"ODD_THING":     "ot-marker-5b93",
	"SESSION_ODD":   "so-marker-27fa",
}

const reviewModelMarker = "model-marker-c3d1"

// reviewSessionModelMarker is a model credential's value declared under
// [session.env], which every agent's session gets.
const reviewSessionModelMarker = "session-model-marker-d4e2"

// agentConfigsHolding lists the files under dir holding marker that aren't a
// Claude settings document.
func agentConfigsHolding(t *testing.T, dir, marker string) []string {
	t.Helper()
	return slices.DeleteFunc(filesContaining(t, dir, marker), func(p string) bool {
		return strings.HasSuffix(p, ".claude/settings.json") || strings.HasSuffix(p, ".claude/settings.local.json")
	})
}

// reviewEnvFixture writes a workspace that declares env every way a value can
// reach an instance file: [env.vars], a [claude.env] promote and inline var,
// [session.env], and env-output targets in each format (the default dotenv,
// and custom dotenv, shell and json targets). GH_TOKEN is declared required
// with no source, so strict mode has a shortfall for a key the review
// allowlist drops. The single repository is a git repository so custom
// targets can be written in the control run.
func reviewEnvFixture(t *testing.T, name string) (cfg *config.WorkspaceConfig, niwaDir, workspaceRoot, instanceRoot string) {
	t.Helper()
	configTOML := "[workspace]\nname = \"" + name + "\"\n" + `env_output = [
  { path = ".local.env" },
  { path = "custom.env", format = "dotenv" },
  { path = "custom.sh", format = "shell" },
  { path = "config/custom.json", format = "json" },
]

[[sources]]
org = "testorg"

[groups.default]
repos = ["app"]

[env.vars]
ZEBRA_WIDGET = "` + reviewEnvMarkers["ZEBRA_WIDGET"] + `"
DEPLOY_SECRET = "` + reviewEnvMarkers["DEPLOY_SECRET"] + `"
ANTHROPIC_API_KEY = "` + reviewModelMarker + `"

[env.secrets.required]
GH_TOKEN = "a token no provider supplies"

[claude.env]
promote = ["ZEBRA_WIDGET", "DEPLOY_SECRET", "ANTHROPIC_API_KEY", "GH_TOKEN"]

[claude.env.vars]
ODD_THING = "` + reviewEnvMarkers["ODD_THING"] + `"

[session.env.vars]
SESSION_ODD = "` + reviewEnvMarkers["SESSION_ODD"] + `"
ANTHROPIC_AUTH_TOKEN = "` + reviewSessionModelMarker + `"
`
	workspaceRoot = t.TempDir()
	niwaDir = filepath.Join(workspaceRoot, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(niwaDir, "workspace.toml"), []byte(configTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	parsed, err := config.Load(filepath.Join(niwaDir, "workspace.toml"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	instanceRoot = filepath.Join(workspaceRoot, name)
	appDir := filepath.Join(instanceRoot, "default", "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, appDir)
	return parsed.Config, niwaDir, workspaceRoot, instanceRoot
}

// envOutputPaths are the fixture's env-output targets in the repository.
var envOutputPaths = []string{".local.env", "custom.env", "custom.sh", "config/custom.json"}

// filesContaining lists the files under dir, relative to it, whose bytes hold
// marker. .git is skipped: nothing niwa writes lives there.
func filesContaining(t *testing.T, dir, marker string) []string {
	t.Helper()
	var hits []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(marker)) {
			rel, _ := filepath.Rel(dir, p)
			hits = append(hits, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// TestReviewInstance_GetsOnlyAllowlistedEnv: an instance created for a niwa
// watch review, under strict mode, provisions without error although a key it
// drops has no value; no file in it holds any declared value off the review
// allowlist, whatever its name; no env-output file exists in any format; the
// model credential reaches the root settings env; and the state records the
// instance as a review instance, so a later apply keeps to the same rule.
func TestReviewInstance_GetsOnlyAllowlistedEnv(t *testing.T) {
	cfg, niwaDir, workspaceRoot, instanceRoot := reviewEnvFixture(t, "review-ws")
	applier, _ := strictApplier(t, true)
	applier.ReviewInstance = true

	if _, err := applier.Create(context.Background(), cfg, niwaDir, workspaceRoot, cfg.Workspace.Name); err != nil {
		t.Fatalf("strict mode refused a review instance over a key the allowlist drops: %v", err)
	}
	assertReviewInstanceEnv(t, instanceRoot)

	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !state.ReviewInstance {
		t.Error("the state doesn't record the review instance")
	}

	// A later apply of the instance, with no review flag on the applier,
	// reads the marker and keeps to the allowlist.
	again, _ := strictApplier(t, true)
	if err := again.Apply(context.Background(), cfg, niwaDir, instanceRoot); err != nil {
		t.Fatalf("re-apply of the review instance: %v", err)
	}
	assertReviewInstanceEnv(t, instanceRoot)
}

// reviewFixtureWorktree applies a worktree of the fixture's repository inside
// the instance, as niwa worktree create or the WorktreeCreate hook does, and
// returns its path. A failed apply is reported and the caller still checks
// what the apply wrote before it failed: a review instance has no env output
// for a worktree to inherit, so a worktree path that misses the review marker
// fails there, after its settings file is written.
func reviewFixtureWorktree(t *testing.T, cfg *config.WorkspaceConfig, niwaDir, instanceRoot string) string {
	t.Helper()
	worktreePath := filepath.Join(instanceRoot, "default", "app-wt")
	if err := os.MkdirAll(worktreePath, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, worktreePath)
	var stderr bytes.Buffer
	if _, err := ApplyToWorktree(cfg, niwaDir, instanceRoot, worktreePath, "default", "app", "p", "b",
		WorktreeApplyOptions{Stderr: &stderr}); err != nil {
		t.Errorf("ApplyToWorktree: %v\n%s", err, stderr.String())
	}
	return worktreePath
}

// TestReviewInstance_WorktreeGetsNoDeclaredEnv: a worktree made inside a review
// instance holds no declared value, the model credential included, and it has
// no env-output file. The worktree path reads the review marker from the
// instance state, so no caller has to pass it.
func TestReviewInstance_WorktreeGetsNoDeclaredEnv(t *testing.T) {
	cfg, niwaDir, workspaceRoot, instanceRoot := reviewEnvFixture(t, "review-wt")
	applier, _ := strictApplier(t, false)
	applier.ReviewInstance = true
	if _, err := applier.Create(context.Background(), cfg, niwaDir, workspaceRoot, cfg.Workspace.Name); err != nil {
		t.Fatalf("Create: %v", err)
	}

	worktreePath := reviewFixtureWorktree(t, cfg, niwaDir, instanceRoot)
	for name, marker := range reviewEnvMarkers {
		if hits := filesContaining(t, worktreePath, marker); len(hits) > 0 {
			t.Errorf("%s, off the review allowlist, reaches files in a worktree of the review instance: %s", name, strings.Join(hits, ", "))
		}
	}
	for _, rel := range envOutputPaths {
		if _, err := os.Lstat(filepath.Join(worktreePath, filepath.FromSlash(rel))); err == nil {
			t.Errorf("a worktree of the review instance has the env-output file %s", rel)
		}
	}
	for _, marker := range []string{reviewModelMarker, reviewSessionModelMarker} {
		if hits := filesContaining(t, worktreePath, marker); len(hits) > 0 {
			t.Errorf("the model credential %s reaches a worktree of the review instance: %v", marker, hits)
		}
	}
}

// TestOrdinaryInstance_WorktreeEnvUnchanged is the worktree control: in an
// ordinary instance the same worktree carries the declared session env, so
// the review worktree test is exercising a real writer.
func TestOrdinaryInstance_WorktreeEnvUnchanged(t *testing.T) {
	cfg, niwaDir, workspaceRoot, instanceRoot := reviewEnvFixture(t, "plain-wt")
	applier, _ := strictApplier(t, false)
	if _, err := applier.Create(context.Background(), cfg, niwaDir, workspaceRoot, cfg.Workspace.Name); err != nil {
		t.Fatalf("Create: %v", err)
	}

	worktreePath := reviewFixtureWorktree(t, cfg, niwaDir, instanceRoot)
	for _, name := range []string{"ODD_THING", "SESSION_ODD"} {
		if len(filesContaining(t, worktreePath, reviewEnvMarkers[name])) == 0 {
			t.Errorf("%s reaches no file in a worktree of an ordinary instance, so the review worktree test proves nothing for it", name)
		}
	}
	if hits := agentConfigsHolding(t, worktreePath, reviewSessionModelMarker); !containsPath(hits, ".codex/config.toml") {
		t.Errorf("the worktree's Codex configuration lost its [session.env] value; files holding it: %v", hits)
	}
}

func assertReviewInstanceEnv(t *testing.T, instanceRoot string) {
	t.Helper()
	for name, marker := range reviewEnvMarkers {
		if hits := filesContaining(t, instanceRoot, marker); len(hits) > 0 {
			t.Errorf("%s, off the review allowlist, reaches files in the review instance: %s", name, strings.Join(hits, ", "))
		}
	}
	for _, rel := range envOutputPaths {
		p := filepath.Join(instanceRoot, "default", "app", filepath.FromSlash(rel))
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("the review instance has the env-output file %s", rel)
		}
	}
	if hits := filesContaining(t, instanceRoot, reviewModelMarker); !containsPath(hits, ".claude/settings.json") {
		t.Errorf("the model credential didn't reach the root settings env; files holding it: %v", hits)
	}
	for _, marker := range []string{reviewModelMarker, reviewSessionModelMarker} {
		if hits := agentConfigsHolding(t, instanceRoot, marker); len(hits) > 0 {
			t.Errorf("%s is in a generated file that isn't a Claude settings document: %v", marker, hits)
		}
	}
}

func containsPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}

// TestOrdinaryInstance_EnvUnchanged is the control: the same workspace created
// as an ordinary instance, tolerant, writes every env-output target and the
// declared values, so the review test above is exercising real writers.
func TestOrdinaryInstance_EnvUnchanged(t *testing.T) {
	cfg, niwaDir, workspaceRoot, instanceRoot := reviewEnvFixture(t, "plain-ws")
	applier, _ := strictApplier(t, false)

	if _, err := applier.Create(context.Background(), cfg, niwaDir, workspaceRoot, cfg.Workspace.Name); err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, rel := range envOutputPaths {
		data, err := os.ReadFile(filepath.Join(instanceRoot, "default", "app", filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("the ordinary instance lacks the env-output file %s: %v", rel, err)
			continue
		}
		if !bytes.Contains(data, []byte(reviewEnvMarkers["ZEBRA_WIDGET"])) {
			t.Errorf("%s doesn't hold ZEBRA_WIDGET's value", rel)
		}
	}
	for name, marker := range reviewEnvMarkers {
		if len(filesContaining(t, instanceRoot, marker)) == 0 {
			t.Errorf("%s reaches no file in the ordinary instance, so the review test proves nothing for it", name)
		}
	}
	if hits := agentConfigsHolding(t, instanceRoot, reviewSessionModelMarker); !containsPath(hits, "default/app/.codex/config.toml") {
		t.Errorf("the repository's Codex configuration lost its [session.env] value; files holding it: %v", hits)
	}
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if state.ReviewInstance {
		t.Error("an ordinary instance is recorded as a review instance")
	}
}
