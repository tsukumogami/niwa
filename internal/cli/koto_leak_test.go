package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// kotoLeakChild is set only in the test binary TestKotoLeakFailsTheRun
// starts.
const kotoLeakChild = "NIWA_TEST_KOTO_LEAK_CHILD"

// TestKotoLeakFailsTheRun starts this test binary again with a stand-in koto
// on PATH and one test that sets a session backend, starts koto and ignores
// the result. That test passes, and TestMain fails the run for it.
func TestKotoLeakFailsTheRun(t *testing.T) {
	if os.Getenv(kotoLeakChild) != "" {
		t.Setenv("KOTO_SESSION_BACKEND", "cloud")
		_, _ = watch.KotoVersionFunc(context.Background())
		return
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "koto"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestKotoLeakFailsTheRun$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), kotoLeakChild+"=1", "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the run passed:\n%s", out)
	}
	for _, want := range []string{"--- PASS: TestKotoLeakFailsTheRun", "koto version", "saw KOTO_SESSION_BACKEND"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the run's output has no %q:\n%s", want, out)
		}
	}
}
