package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/watch"
)

// mcpServersWorkspaceTOML is a workspace that declares one MCP server, which
// niwa generates into an ordinary instance's .mcp.json.
const mcpServersWorkspaceTOML = `[workspace]
name = "mcp-review"

[mcp.servers.zeta]
command = "zeta-mcp"
`

// stageReviewWithMCPServers stages a review through the real stage path, the
// real provisioner included, in a workspace that declares [mcp.servers], and
// returns the record the stage saved.
func stageReviewWithMCPServers(t *testing.T) watch.StagedRecord {
	t.Helper()
	isolateProvisioning(t)
	root := canonicalTempDir(t)
	writeTestFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), mcpServersWorkspaceTOML)
	chdir(t, root)
	installWatchCharFakes(t)
	// installWatchCharFakes registered the restore of provisionInstanceFunc.
	provisionInstanceFunc = realProvisionInstance
	stubWatchTrust(t, os.Getenv("HOME"), false)

	var saved []watch.StagedRecord
	prevSave := saveStagedRecordFunc
	saveStagedRecordFunc = func(r string, rec watch.StagedRecord) error {
		saved = append(saved, rec)
		return prevSave(r, rec)
	}
	t.Cleanup(func() { saveStagedRecordFunc = prevSave })

	client := newPullHeadServer(t)
	cmd, _, stderr := newWatchCharCmd()
	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{sandbox: true}); err != nil {
		t.Fatalf("stageReview: %v\nstderr:\n%s", err, stderr.String())
	}
	if len(saved) != 1 {
		t.Fatalf("the stage saved %d records, want 1\nstderr:\n%s", len(saved), stderr.String())
	}
	return saved[0]
}

// TestStagedReviewWithMCPServersPassesContinuationPrecheck: a review staged
// from a workspace that declares [mcp.servers] can be continued. The review
// instance gets no .mcp.json, since a review session refuses every MCP call,
// so the continuation precheck, which refuses any .mcp.json, passes.
func TestStagedReviewWithMCPServersPassesContinuationPrecheck(t *testing.T) {
	rec := stageReviewWithMCPServers(t)

	if err := reviewWakePrecheck(rec.InstancePath, rec); err != nil {
		t.Fatalf("the continuation precheck refused a review staged with [mcp.servers]: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(rec.InstancePath, ".mcp.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the review instance holds a .mcp.json (lstat err = %v)", err)
	}
}

// TestStagedReviewWithMCPServersRefusesAWrittenMCPConfig: once the review is
// staged, a .mcp.json written into its instance, by the review agent or
// anyone else, refuses the continuation in the precheck, before any stop.
func TestStagedReviewWithMCPServersRefusesAWrittenMCPConfig(t *testing.T) {
	rec := stageReviewWithMCPServers(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, ".mcp.json"), `{"mcpServers":{"zeta":{"command":"zeta-mcp"}}}`)

	err := reviewWakePrecheck(rec.InstancePath, rec)
	var de *watchDeferError
	if !errors.As(err, &de) {
		t.Fatalf("precheck err = %v, want a *watchDeferError", err)
	}
	if !strings.Contains(err.Error(), ".mcp.json exists in the review instance") {
		t.Errorf("precheck refused for another reason: %v", err)
	}
}
