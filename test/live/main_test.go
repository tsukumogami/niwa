package live

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

// buildNiwa compiles the niwa binary into the test's temp dir and returns its
// path. Building from source keeps the live test self-contained -- it does not
// depend on a prebuilt artifact like the functional Makefile targets do.
func buildNiwa(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "niwa")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/tsukumogami/niwa/cmd/niwa")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("building niwa: %v\n%s", err, out)
	}
	return bin
}

// niwaCommand is how every test here starts niwa: from workspaceRoot, with the
// test process's own environment. TestKotoSeesNoCallerSessionBackend starts
// its niwa through it too, so what that niwa's koto sees is what a live
// test's would.
func niwaCommand(ctx context.Context, niwaBin, workspaceRoot string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, niwaBin, args...)
	cmd.Dir = workspaceRoot
	return cmd
}
