package watch

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/workspace"
)

type oneRepoClient struct{}

func (oneRepoClient) ListRepos(context.Context, string) ([]github.Repo, error) {
	return []github.Repo{{Name: "app", SSHURL: "git@github.com:testorg/app.git"}}, nil
}

// TestStagedInstanceHoldsNoCredential provisions a whole instance with every
// agent on and a credential declared for the root and under [session.env],
// takes it through the stage and looks for the value in every file. None may
// hold it: the session gets it from a file outside the instance. The test
// names no file, so it also catches one niwa starts writing later.
func TestStagedInstanceHoldsNoCredential(t *testing.T) {
	const value = "made-up-credential-5c1e"
	root := resolvedTempDir(t)
	// A create writes under the home directory too, so it gets its own.
	home := t.TempDir()
	for name, dir := range map[string]string{
		"HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"), "CODEX_HOME": filepath.Join(home, ".codex"),
		"XDG_CONFIG_HOME": filepath.Join(home, "config"), "XDG_STATE_HOME": filepath.Join(home, "state"),
	} {
		t.Setenv(name, dir)
	}
	niwaDir := filepath.Join(root, ".niwa")
	putAt(t, filepath.Join(niwaDir, "workspace.toml"), `[workspace]
name = "staged"

[[sources]]
org = "testorg"

[groups.default]
repos = ["app"]

[claude]
enabled = true

[codex]
enabled = true

[env.vars]
ANTHROPIC_API_KEY = "`+value+`"

[claude.env]
promote = ["ANTHROPIC_API_KEY"]

[session.env.vars]
ANTHROPIC_AUTH_TOKEN = "`+value+`"
`)
	parsed, err := config.Load(filepath.Join(niwaDir, "workspace.toml"))
	if err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(root, "staged")
	repo := filepath.Join(inst, "default", "app")
	mkdirs(t, repo)
	gitIn(t, repo, false, "init", "-q")
	commitAll(t, repo, "readme.md", "x")

	applier := workspace.NewApplier(oneRepoClient{})
	applier.ReviewInstance = true
	if _, err := applier.Create(context.Background(), parsed.Config, niwaDir, root, "staged"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(filesHolding(t, inst, value), "default/app/.claude/settings.local.json") {
		t.Fatal("provisioning no longer writes the value into the repository's settings file, so this test shows nothing")
	}
	_, creds, err := WithholdReviewSecrets(inst)
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) == 0 {
		t.Error("the stage has no credential to launch the session with")
	}
	for name, v := range creds {
		if v != value {
			t.Errorf("the stage hands back another value for %s", name)
		}
	}
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatal(err)
	}
	if hits := filesHolding(t, inst, value); len(hits) > 0 {
		t.Errorf("after the stage the value is in %v, want no file of the instance", hits)
	}

	// The apply command leaves a staged instance alone. Were its settings
	// written again anyway, as an older niwa does, the wake and open refuse
	// them, and still no other agent's configuration holds the value.
	again := workspace.NewApplier(oneRepoClient{})
	if err := again.Apply(context.Background(), parsed.Config, niwaDir, inst); err != nil {
		t.Fatal(err)
	}
	for _, hit := range filesHolding(t, inst, value) {
		if hit != ".claude/settings.json" && hit != "default/app/.claude/settings.local.json" {
			t.Errorf("a later apply wrote the value into %s", hit)
		}
	}
	if err := VerifyReviewSettings(readSettings(t, inst), inst, true, testReadPlaces(inst)); err == nil {
		t.Error("open's settings check passes after a later apply")
	}
	if err := CheckReviewSecrets(inst); err == nil || !strings.Contains(err.Error(), "default/app/.claude/settings.local.json") {
		t.Errorf("CheckReviewSecrets after a later apply = %v, want a refusal naming the repository's file", err)
	}
}
