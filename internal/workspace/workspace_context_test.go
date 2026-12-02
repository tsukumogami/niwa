package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// minimalCfg returns a *config.WorkspaceConfig suitable for calling
// InstallWorkspaceContext. The workspace name is set to "test-ws".
func minimalCfg() *config.WorkspaceConfig {
	return &config.WorkspaceConfig{
		Workspace: config.WorkspaceMeta{
			Name: "test-ws",
		},
	}
}

// TestInstallWorkspaceContextWritesRulesFile verifies that InstallWorkspaceContext
// creates .claude/rules/workspace-imports.md with an absolute @import, and does
// not add any @import to CLAUDE.md.
func TestInstallWorkspaceContextWritesRulesFile(t *testing.T) {
	tmpDir := t.TempDir()
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	paths, err := InstallWorkspaceContext(minimalCfg(), nil, instanceRoot)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("expected 2 returned paths, got %d: %v", len(paths), paths)
	}

	// Verify rules file contains absolute @import.
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	data, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	wantImport := "@" + contextPath
	if !strings.Contains(string(data), wantImport) {
		t.Errorf("rules file missing absolute import %q:\n%s", wantImport, string(data))
	}

	// CLAUDE.md should not contain the old relative import.
	claudePath := filepath.Join(instanceRoot, "CLAUDE.md")
	if _, err := os.Stat(claudePath); err == nil {
		claudeData, _ := os.ReadFile(claudePath)
		if strings.Contains(string(claudeData), workspaceContextImport) {
			t.Errorf("CLAUDE.md should not contain %q:\n%s", workspaceContextImport, string(claudeData))
		}
	}
}

// TestInstallWorkspaceContextMigratesOldImport verifies that if CLAUDE.md has
// the old relative @workspace-context.md import, it is removed after install.
func TestInstallWorkspaceContextMigratesOldImport(t *testing.T) {
	tmpDir := t.TempDir()
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate old format.
	oldContent := "@workspace-context.md\n\n# Workspace\n"
	claudePath := filepath.Join(instanceRoot, "CLAUDE.md")
	if err := os.WriteFile(claudePath, []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallWorkspaceContext(minimalCfg(), nil, instanceRoot); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Old import must be gone from CLAUDE.md.
	claudeData, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatalf("reading CLAUDE.md: %v", err)
	}
	if strings.Contains(string(claudeData), workspaceContextImport) {
		t.Errorf("old relative import still present in CLAUDE.md:\n%s", string(claudeData))
	}

	// Absolute import must be in rules file.
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	rulesData, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	if !strings.Contains(string(rulesData), "@"+contextPath) {
		t.Errorf("rules file missing absolute import for workspace-context:\n%s", string(rulesData))
	}
}

// TestInstallWorkspaceContextIdempotent verifies that calling
// InstallWorkspaceContext twice produces exactly one @workspace-context line in
// the rules file.
func TestInstallWorkspaceContextIdempotent(t *testing.T) {
	tmpDir := t.TempDir()
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallWorkspaceContext(minimalCfg(), nil, instanceRoot); err != nil {
		t.Fatalf("first call error: %v", err)
	}
	if _, err := InstallWorkspaceContext(minimalCfg(), nil, instanceRoot); err != nil {
		t.Fatalf("second call error: %v", err)
	}

	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	data, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	count := strings.Count(string(data), "@"+contextPath)
	if count != 1 {
		t.Errorf("workspace-context import appears %d times in rules file, want 1:\n%s", count, string(data))
	}
}

// TestInstallOverlayClaudeContentPresent verifies that CLAUDE.overlay.md is
// copied to the instance root, and the rules file contains both workspace-context
// and overlay imports. CLAUDE.md must not contain @CLAUDE.overlay.md.
func TestInstallOverlayClaudeContentPresent(t *testing.T) {
	tmpDir := t.TempDir()
	overlayDir := filepath.Join(tmpDir, "overlay")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(overlayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	overlayContent := "# Overlay Claude Content\n"
	if err := os.WriteFile(filepath.Join(overlayDir, "CLAUDE.overlay.md"), []byte(overlayContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate prior workspace-context install by creating the rules file.
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := writeWorkspaceRulesFile(rulesPath, contextPath); err != nil {
		t.Fatal(err)
	}

	path, err := InstallOverlayClaudeContent(overlayDir, instanceRoot)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if path == "" {
		t.Fatal("expected non-empty path when CLAUDE.overlay.md is present")
	}

	// Verify the file was copied.
	data, err := os.ReadFile(filepath.Join(instanceRoot, "CLAUDE.overlay.md"))
	if err != nil {
		t.Fatalf("reading CLAUDE.overlay.md: %v", err)
	}
	if string(data) != overlayContent {
		t.Errorf("CLAUDE.overlay.md content = %q, want %q", string(data), overlayContent)
	}

	// Rules file must contain both imports.
	rulesData, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	rulesContent := string(rulesData)
	overlayDestPath := filepath.Join(instanceRoot, overlayClaudeFile)
	if !strings.Contains(rulesContent, "@"+contextPath) {
		t.Errorf("rules file missing workspace-context import:\n%s", rulesContent)
	}
	if !strings.Contains(rulesContent, "@"+overlayDestPath) {
		t.Errorf("rules file missing overlay import:\n%s", rulesContent)
	}

	// CLAUDE.md must not contain the relative overlay import.
	claudePath := filepath.Join(instanceRoot, "CLAUDE.md")
	if _, err := os.Stat(claudePath); err == nil {
		claudeData, _ := os.ReadFile(claudePath)
		if strings.Contains(string(claudeData), overlayClaudeImport) {
			t.Errorf("CLAUDE.md should not contain %q:\n%s", overlayClaudeImport, string(claudeData))
		}
	}
}

// TestInstallOverlayClaudeContentAbsent verifies that when CLAUDE.overlay.md
// does not exist in the overlay clone, the function returns ("", nil) and the
// rules file is unchanged.
func TestInstallOverlayClaudeContentAbsent(t *testing.T) {
	tmpDir := t.TempDir()
	overlayDir := filepath.Join(tmpDir, "overlay")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(overlayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate prior workspace-context install.
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := writeWorkspaceRulesFile(rulesPath, contextPath); err != nil {
		t.Fatal(err)
	}
	originalRules, _ := os.ReadFile(rulesPath)

	path, err := InstallOverlayClaudeContent(overlayDir, instanceRoot)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if path != "" {
		t.Errorf("expected empty path when CLAUDE.overlay.md is absent, got %q", path)
	}

	// Rules file should be unchanged.
	rulesData, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	if string(rulesData) != string(originalRules) {
		t.Errorf("rules file modified unexpectedly:\ngot  %q\nwant %q", string(rulesData), string(originalRules))
	}

	// CLAUDE.overlay.md should not exist in instance root.
	if _, err := os.Stat(filepath.Join(instanceRoot, "CLAUDE.overlay.md")); err == nil {
		t.Error("CLAUDE.overlay.md should not exist when absent from overlay")
	}
}

// TestInstallOverlayClaudeContentImportOrdering verifies that workspace-context
// import appears before overlay import in the rules file.
func TestInstallOverlayClaudeContentImportOrdering(t *testing.T) {
	tmpDir := t.TempDir()
	overlayDir := filepath.Join(tmpDir, "overlay")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(overlayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(overlayDir, "CLAUDE.overlay.md"), []byte("# overlay\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Step 1: workspace-context install.
	if _, err := InstallWorkspaceContext(minimalCfg(), nil, instanceRoot); err != nil {
		t.Fatalf("InstallWorkspaceContext error: %v", err)
	}

	// Step 2: overlay install.
	if _, err := InstallOverlayClaudeContent(overlayDir, instanceRoot); err != nil {
		t.Fatalf("InstallOverlayClaudeContent error: %v", err)
	}

	// Step 3: global install.
	globalDir := filepath.Join(tmpDir, "global")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalDir, "CLAUDE.global.md"), []byte("# global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallGlobalClaudeContent(globalDir, instanceRoot); err != nil {
		t.Fatalf("InstallGlobalClaudeContent error: %v", err)
	}

	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	rulesData, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	rulesContent := string(rulesData)

	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	overlayDestPath := filepath.Join(instanceRoot, overlayClaudeFile)

	wsIdx := strings.Index(rulesContent, "@"+contextPath)
	overlayIdx := strings.Index(rulesContent, "@"+overlayDestPath)

	if wsIdx < 0 || overlayIdx < 0 {
		t.Fatalf("missing expected imports in rules file:\n%s", rulesContent)
	}
	if wsIdx >= overlayIdx {
		t.Errorf("workspace-context import should appear before overlay import in rules file:\n%s", rulesContent)
	}
}

// TestInstallOverlayClaudeContentIdempotent verifies that calling
// InstallOverlayClaudeContent twice produces exactly one overlay import in the
// rules file.
func TestInstallOverlayClaudeContentIdempotent(t *testing.T) {
	tmpDir := t.TempDir()
	overlayDir := filepath.Join(tmpDir, "overlay")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(overlayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(overlayDir, "CLAUDE.overlay.md"), []byte("# overlay\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate prior workspace-context install.
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := writeWorkspaceRulesFile(rulesPath, contextPath); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallOverlayClaudeContent(overlayDir, instanceRoot); err != nil {
		t.Fatalf("first call error: %v", err)
	}
	if _, err := InstallOverlayClaudeContent(overlayDir, instanceRoot); err != nil {
		t.Fatalf("second call error: %v", err)
	}

	rulesData, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	overlayDestPath := filepath.Join(instanceRoot, overlayClaudeFile)
	count := strings.Count(string(rulesData), "@"+overlayDestPath)
	if count != 1 {
		t.Errorf("overlay import appears %d times in rules file, want 1:\n%s", count, string(rulesData))
	}
}

// TestInstallOverlayClaudeContentMigratesOldImport verifies that the old
// relative @CLAUDE.overlay.md import is removed from CLAUDE.md after install.
func TestInstallOverlayClaudeContentMigratesOldImport(t *testing.T) {
	tmpDir := t.TempDir()
	overlayDir := filepath.Join(tmpDir, "overlay")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(overlayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(overlayDir, "CLAUDE.overlay.md"), []byte("# overlay\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate old CLAUDE.md with relative import.
	oldContent := "@workspace-context.md\n\n@CLAUDE.overlay.md\n\n# Workspace\n"
	claudePath := filepath.Join(instanceRoot, "CLAUDE.md")
	if err := os.WriteFile(claudePath, []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallOverlayClaudeContent(overlayDir, instanceRoot); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	claudeData, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatalf("reading CLAUDE.md: %v", err)
	}
	if strings.Contains(string(claudeData), overlayClaudeImport) {
		t.Errorf("old relative overlay import still present in CLAUDE.md:\n%s", string(claudeData))
	}
}

// TestInstallGlobalClaudeContentOrderingWithOverlay verifies that when
// workspace-context and overlay imports are already in the rules file, the
// global import is appended after them in the correct order.
func TestInstallGlobalClaudeContentOrderingWithOverlay(t *testing.T) {
	tmpDir := t.TempDir()
	globalDir := filepath.Join(tmpDir, "global")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(globalDir, "CLAUDE.global.md"), []byte("# global\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate state after workspace-context and overlay installs.
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	overlayDestPath := filepath.Join(instanceRoot, overlayClaudeFile)
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := writeWorkspaceRulesFile(rulesPath, contextPath); err != nil {
		t.Fatal(err)
	}
	if err := appendToWorkspaceRulesFile(rulesPath, overlayDestPath); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallGlobalClaudeContent(globalDir, instanceRoot); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	rulesData, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	rulesContent := string(rulesData)

	globalDestPath := filepath.Join(instanceRoot, globalClaudeFile)
	wsIdx := strings.Index(rulesContent, "@"+contextPath)
	overlayIdx := strings.Index(rulesContent, "@"+overlayDestPath)
	globalIdx := strings.Index(rulesContent, "@"+globalDestPath)

	if wsIdx < 0 || overlayIdx < 0 || globalIdx < 0 {
		t.Fatalf("missing expected imports in rules file:\n%s", rulesContent)
	}
	if !(wsIdx < overlayIdx && overlayIdx < globalIdx) {
		t.Errorf("import ordering incorrect: workspace=%d, overlay=%d, global=%d\n%s",
			wsIdx, overlayIdx, globalIdx, rulesContent)
	}
}

// TestInstallGlobalClaudeContentOrderingWithoutOverlay verifies that when only
// the workspace-context import is in the rules file, the global import is
// appended after it.
func TestInstallGlobalClaudeContentOrderingWithoutOverlay(t *testing.T) {
	tmpDir := t.TempDir()
	globalDir := filepath.Join(tmpDir, "global")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(globalDir, "CLAUDE.global.md"), []byte("# global\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate state after workspace-context install only (no overlay).
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := writeWorkspaceRulesFile(rulesPath, contextPath); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallGlobalClaudeContent(globalDir, instanceRoot); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	rulesData, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("reading rules file: %v", err)
	}
	rulesContent := string(rulesData)

	globalDestPath := filepath.Join(instanceRoot, globalClaudeFile)
	wsIdx := strings.Index(rulesContent, "@"+contextPath)
	globalIdx := strings.Index(rulesContent, "@"+globalDestPath)

	if wsIdx < 0 || globalIdx < 0 {
		t.Fatalf("missing expected imports in rules file:\n%s", rulesContent)
	}
	if wsIdx >= globalIdx {
		t.Errorf("workspace-context import should appear before global import:\n%s", rulesContent)
	}
}

// TestInstallGlobalClaudeContentMigratesOldImport verifies that the old
// relative @CLAUDE.global.md import is removed from CLAUDE.md after install.
func TestInstallGlobalClaudeContentMigratesOldImport(t *testing.T) {
	tmpDir := t.TempDir()
	globalDir := filepath.Join(tmpDir, "global")
	instanceRoot := filepath.Join(tmpDir, "instance")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(instanceRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(globalDir, "CLAUDE.global.md"), []byte("# global\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate old CLAUDE.md with relative global import.
	oldContent := "@workspace-context.md\n\n@CLAUDE.global.md\n\n# Workspace\n"
	claudePath := filepath.Join(instanceRoot, "CLAUDE.md")
	if err := os.WriteFile(claudePath, []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Also need rules file to exist for appendToWorkspaceRulesFile to work.
	contextPath := filepath.Join(instanceRoot, workspaceContextFile)
	rulesPath := filepath.Join(instanceRoot, workspaceRulesFile)
	if err := writeWorkspaceRulesFile(rulesPath, contextPath); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallGlobalClaudeContent(globalDir, instanceRoot); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	claudeData, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatalf("reading CLAUDE.md: %v", err)
	}
	if strings.Contains(string(claudeData), globalClaudeImport) {
		t.Errorf("old relative global import still present in CLAUDE.md:\n%s", string(claudeData))
	}
}

// stubResolver installs a fake release resolver for the duration of a test and
// restores the original on cleanup, so unit tests never hit the network. The
// fake returns (tag, ok) for any repo.
func stubResolver(t *testing.T, tag string, ok bool) {
	t.Helper()
	orig := resolveLatestStableRelease
	resolveLatestStableRelease = func(context.Context, string) (string, bool) { return tag, ok }
	t.Cleanup(func() { resolveLatestStableRelease = orig })
}

// localMarketplaceRepo writes a minimal marketplace under tmp/tools and returns
// a repoIndex pointing at it.
func localMarketplaceRepo(t *testing.T, manifest string) map[string]string {
	t.Helper()
	tmpDir := t.TempDir()
	repoDir := filepath.Join(tmpDir, "tools")
	pluginDir := filepath.Join(repoDir, ".claude-plugin")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "marketplace.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"tools": repoDir}
}

// TestMapMarketplaceSourceAutoUpdateDefaultOff verifies that an unconfigured
// marketplace (AutoUpdate false) emits autoUpdate: false for both github and
// local sources.
func TestMapMarketplaceSourceAutoUpdateDefaultOff(t *testing.T) {
	stubResolver(t, "v1.0.0", true)
	// GitHub source.
	_, entry, _, err := mapMarketplaceSourceWithIndex(context.Background(), "tsukumogami/shirabe", nil, false, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entry["autoUpdate"] != false {
		t.Errorf("github autoUpdate = %v, want false", entry["autoUpdate"])
	}

	// Local source.
	repoIndex := localMarketplaceRepo(t, "{}")
	_, entry, _, err = mapMarketplaceSourceWithIndex(context.Background(), "repo:tools/.claude-plugin/marketplace.json", repoIndex, false, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entry["autoUpdate"] != false {
		t.Errorf("local autoUpdate = %v, want false", entry["autoUpdate"])
	}
}

// TestMapMarketplaceSourceAutoUpdateOptedIn verifies that a marketplace with
// AutoUpdate true emits autoUpdate: true for both github and local sources.
func TestMapMarketplaceSourceAutoUpdateOptedIn(t *testing.T) {
	stubResolver(t, "v1.0.0", true)
	// GitHub source.
	_, entry, _, err := mapMarketplaceSourceWithIndex(context.Background(), "tsukumogami/shirabe", nil, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entry["autoUpdate"] != true {
		t.Errorf("github autoUpdate = %v, want true", entry["autoUpdate"])
	}

	// Local source.
	repoIndex := localMarketplaceRepo(t, "{}")
	_, entry, _, err = mapMarketplaceSourceWithIndex(context.Background(), "repo:tools/.claude-plugin/marketplace.json", repoIndex, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entry["autoUpdate"] != true {
		t.Errorf("local autoUpdate = %v, want true", entry["autoUpdate"])
	}
}

// TestMapMarketplaceTrackDefaultRelease verifies that a github marketplace with
// no track override resolves to its latest stable release tag and registers
// against it (R14): the source carries a "ref" equal to the resolved tag.
func TestMapMarketplaceTrackDefaultRelease(t *testing.T) {
	stubResolver(t, "v1.2.3", true)
	_, entry, report, err := mapMarketplaceSourceWithIndex(context.Background(), "tsukumogami/shirabe", nil, false, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report != "" {
		t.Errorf("unexpected report: %q", report)
	}
	src := entry["source"].(map[string]any)
	if src["source"] != "github" {
		t.Errorf("source type = %v, want github", src["source"])
	}
	if src["ref"] != "v1.2.3" {
		t.Errorf("ref = %v, want v1.2.3 (resolved release, not main)", src["ref"])
	}
}

// TestMapMarketplaceTrackMain verifies that an explicit track=main registers
// against the default branch and emits no ref (R15).
func TestMapMarketplaceTrackMain(t *testing.T) {
	// Resolver must not be consulted for main; make it fail loudly if it is.
	resolveLatestStableRelease = func(context.Context, string) (string, bool) {
		t.Fatalf("resolver should not be called for track=main")
		return "", false
	}
	t.Cleanup(func() { resolveLatestStableRelease = defaultResolveLatestStableRelease })

	_, entry, report, err := mapMarketplaceSourceWithIndex(context.Background(), "tsukumogami/shirabe", nil, false, "main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report != "" {
		t.Errorf("unexpected report: %q", report)
	}
	src := entry["source"].(map[string]any)
	if _, hasRef := src["ref"]; hasRef {
		t.Errorf("track=main must not emit a ref, got %v", src["ref"])
	}
}

// TestMapMarketplaceTrackExplicitRef verifies that an explicit ref/tag is
// emitted verbatim and the resolver is not consulted (R17).
func TestMapMarketplaceTrackExplicitRef(t *testing.T) {
	resolveLatestStableRelease = func(context.Context, string) (string, bool) {
		t.Fatalf("resolver should not be called for an explicit ref")
		return "", false
	}
	t.Cleanup(func() { resolveLatestStableRelease = defaultResolveLatestStableRelease })

	_, entry, report, err := mapMarketplaceSourceWithIndex(context.Background(), "tsukumogami/shirabe", nil, false, "v2.0.0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report != "" {
		t.Errorf("unexpected report: %q", report)
	}
	src := entry["source"].(map[string]any)
	if src["ref"] != "v2.0.0" {
		t.Errorf("ref = %v, want v2.0.0 (explicit ref emitted verbatim)", src["ref"])
	}
}

// TestMapMarketplaceTrackNoReleaseFallback verifies that a github marketplace
// with no stable release falls back to the default branch (no ref) and returns
// a report describing the fallback (R16).
func TestMapMarketplaceTrackNoReleaseFallback(t *testing.T) {
	stubResolver(t, "", false)
	_, entry, report, err := mapMarketplaceSourceWithIndex(context.Background(), "tsukumogami/shirabe", nil, false, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report == "" {
		t.Error("expected a fallback report for a marketplace with no stable release")
	}
	src := entry["source"].(map[string]any)
	if _, hasRef := src["ref"]; hasRef {
		t.Errorf("no-release fallback must not emit a ref, got %v", src["ref"])
	}
}

// TestMapMarketplaceTrackLocalEmitsNoRef verifies that mapping a local source
// emits no ref and no report even when a track is configured: a repo:
// source's track picks the commit of the managed copy the repo index already
// resolves to, so the settings entry carries only the directory.
func TestMapMarketplaceTrackLocalEmitsNoRef(t *testing.T) {
	resolveLatestStableRelease = func(context.Context, string) (string, bool) {
		t.Fatalf("resolver should not be called for a local source")
		return "", false
	}
	t.Cleanup(func() { resolveLatestStableRelease = defaultResolveLatestStableRelease })

	repoIndex := localMarketplaceRepo(t, "{}")
	_, entry, report, err := mapMarketplaceSourceWithIndex(context.Background(), "repo:tools/.claude-plugin/marketplace.json", repoIndex, false, "v1.2.3")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report != "" {
		t.Errorf("local source should produce no report, got %q", report)
	}
	src := entry["source"].(map[string]any)
	if _, hasRef := src["ref"]; hasRef {
		t.Errorf("local source must not emit a ref, got %v", src["ref"])
	}
}

// TestParseStableSemver covers semver parsing/filtering used by the default
// resolver: stable releases parse, prereleases and malformed tags are rejected.
func TestParseStableSemver(t *testing.T) {
	cases := []struct {
		tag  string
		want bool
	}{
		{"v1.2.3", true},
		{"1.2.3", true},
		{"v0.0.1", true},
		{"v1.2.3-rc.1", false},
		{"v1.2.3-dev", false},
		{"v1.2", false},
		{"v1.2.3.4", false},
		{"latest", false},
		{"v1.2.3+build", false},
	}
	for _, c := range cases {
		if _, ok := parseStableSemver(c.tag); ok != c.want {
			t.Errorf("parseStableSemver(%q) ok = %v, want %v", c.tag, ok, c.want)
		}
	}
}

// TestMapMarketplaceSourceNameKeying verifies that a local marketplace whose
// manifest declares a name different from its source ref registers under the
// manifest-declared name (R8).
func TestMapMarketplaceSourceNameKeying(t *testing.T) {
	tmpDir := t.TempDir()
	repoDir := filepath.Join(tmpDir, "tools")
	pluginDir := filepath.Join(repoDir, ".claude-plugin")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Manifest declares "tsukumogami" while the source ref is "tools".
	manifest := `{"name": "tsukumogami"}`
	if err := os.WriteFile(filepath.Join(pluginDir, "marketplace.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	repoIndex := map[string]string{"tools": repoDir}

	name, entry, _, err := mapMarketplaceSourceWithIndex(context.Background(), "repo:tools/.claude-plugin/marketplace.json", repoIndex, false, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "tsukumogami" {
		t.Errorf("marketplace name = %q, want %q (manifest-declared name)", name, "tsukumogami")
	}
	source := entry["source"].(map[string]any)
	if source["source"] != "directory" {
		t.Errorf("source type = %v, want directory", source["source"])
	}
	if source["path"] != repoDir {
		t.Errorf("path = %v, want %v", source["path"], repoDir)
	}
}

// TestMapMarketplaceSourceNameKeyingFallback verifies that a local marketplace
// whose manifest cannot supply a name falls back to the repo-ref-derived name.
func TestMapMarketplaceSourceNameKeyingFallback(t *testing.T) {
	tmpDir := t.TempDir()
	repoDir := filepath.Join(tmpDir, "tools")
	pluginDir := filepath.Join(repoDir, ".claude-plugin")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Manifest has no name field -> fall back to ref-derived "tools".
	if err := os.WriteFile(filepath.Join(pluginDir, "marketplace.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	repoIndex := map[string]string{"tools": repoDir}

	name, _, _, err := mapMarketplaceSourceWithIndex(context.Background(), "repo:tools/.claude-plugin/marketplace.json", repoIndex, false, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "tools" {
		t.Errorf("marketplace name = %q, want %q (ref-derived fallback)", name, "tools")
	}
}
