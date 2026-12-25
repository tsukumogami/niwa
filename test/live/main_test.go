package live

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/kotoenv"
)

// TestMain unsets the calling shell's koto session settings before any test
// runs, so neither niwa nor claude, nor a koto either of them starts, inherits
// one, whether the tests run through `make test-live` or `go test -tags live`.
//
// It doesn't add kotoenv.Guard's wrapper. The wrapper is a file in a temporary
// folder put first on PATH, and a live test can start claude's background
// daemon, which would keep that PATH after the run has removed the folder.
// TestKotoSeesNoCallerSessionBackend is what fails when a setting gets through.
func TestMain(m *testing.M) {
	if err := kotoenv.Clear(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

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
