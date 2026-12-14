package workspace

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// zetaServerCommand is the command zetaServerTOML declares. Every MCP
// configuration niwa generates for the server carries it, whichever agent's
// format it is in, so a file holding it is a generated MCP configuration.
const zetaServerCommand = "zeta-mcp"

// createMCPInstance creates the posture fixture's instance from a workspace
// declaring zetaServerTOML, as a review instance when review is set.
func createMCPInstance(t *testing.T, review bool) (*postureFixture, *config.WorkspaceConfig) {
	t.Helper()
	f := newMCPApprovalFixture(t)
	f.applier.ReviewInstance = review
	cfg := f.writeConfig(t, zetaServerTOML)
	f.create(t, cfg)
	return f, cfg
}

// applyMCPWorktree applies a worktree of the fixture's repository inside the
// instance and returns its path.
func applyMCPWorktree(t *testing.T, f *postureFixture, cfg *config.WorkspaceConfig) string {
	t.Helper()
	worktreePath := filepath.Join(f.instanceRoot, "default", "app-wt")
	if err := os.MkdirAll(worktreePath, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, worktreePath)
	var stderr bytes.Buffer
	if _, err := ApplyToWorktree(cfg, f.niwaDir, f.instanceRoot, worktreePath, "default", "app", "p", "b",
		WorktreeApplyOptions{Stderr: &stderr, DeveloperHome: f.applier.DeveloperHome}); err != nil {
		t.Fatalf("ApplyToWorktree: %v\n%s", err, stderr.String())
	}
	return worktreePath
}

// TestReviewInstance_GetsNoMCPConfiguration: an instance created for a niwa
// watch review from a workspace that declares [mcp.servers] holds no
// generated MCP configuration anywhere, at the instance root, in its
// repository or in a worktree made inside it, and its settings document
// approves no server. A re-apply of the instance keeps it so. A review
// session refuses every MCP call, and a continuation refuses any .mcp.json in
// the instance.
func TestReviewInstance_GetsNoMCPConfiguration(t *testing.T) {
	f, cfg := createMCPInstance(t, true)
	assertNoMCPConfiguration(t, f.instanceRoot, "after Create")

	if err := f.applier.Apply(context.Background(), cfg, f.niwaDir, f.instanceRoot); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	assertNoMCPConfiguration(t, f.instanceRoot, "after Apply")

	worktree := applyMCPWorktree(t, f, cfg)
	if hits := filesContaining(t, worktree, zetaServerCommand); len(hits) > 0 {
		t.Errorf("a worktree of the review instance holds MCP configuration: %s", strings.Join(hits, ", "))
	}
}

func assertNoMCPConfiguration(t *testing.T, instanceRoot, when string) {
	t.Helper()
	if hits := filesContaining(t, instanceRoot, zetaServerCommand); len(hits) > 0 {
		t.Errorf("%s: the review instance holds MCP configuration: %s", when, strings.Join(hits, ", "))
	}
	if _, err := os.Lstat(filepath.Join(instanceRoot, ".mcp.json")); !os.IsNotExist(err) {
		t.Errorf("%s: the review instance has a .mcp.json (lstat err = %v)", when, err)
	}
	if got, ok := rootSettingsApprovals(t, instanceRoot); ok {
		t.Errorf("%s: the review instance's settings.json approves %v, want no %s key", when, got, config.EnabledMcpjsonServersKey)
	}
	if got := recordedApprovals(t, instanceRoot); got != nil {
		t.Errorf("%s: the review instance records approvals %v, want none", when, got)
	}
}

// TestOrdinaryInstance_GetsMCPConfiguration is the control: the same
// workspace's ordinary instance gets the generated .mcp.json at its root and
// in a worktree, and its settings document approves the server, so the review
// test is exercising a real writer.
func TestOrdinaryInstance_GetsMCPConfiguration(t *testing.T) {
	f, cfg := createMCPInstance(t, false)
	data, err := os.ReadFile(filepath.Join(f.instanceRoot, ".mcp.json"))
	if err != nil {
		t.Fatalf("the ordinary instance has no .mcp.json: %v", err)
	}
	if !strings.Contains(string(data), zetaServerCommand) {
		t.Errorf("the ordinary instance's .mcp.json doesn't carry the declared server:\n%s", data)
	}
	if got, ok := rootSettingsApprovals(t, f.instanceRoot); !ok || len(got) != 1 || got[0] != "zeta" {
		t.Errorf("the ordinary instance's settings.json approves %v (key present %v), want [zeta]", got, ok)
	}

	worktree := applyMCPWorktree(t, f, cfg)
	if hits := filesContaining(t, worktree, zetaServerCommand); len(hits) == 0 {
		t.Error("a worktree of the ordinary instance holds no MCP configuration")
	}
}
