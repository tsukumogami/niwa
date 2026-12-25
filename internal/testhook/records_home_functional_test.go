//go:build niwa_functional

package testhook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Run with go test -tags niwa_functional ./internal/testhook/.

func TestFunctional_CallerRecordsHomeTakesOnlyAnExistingAbsoluteDirectory(t *testing.T) {
	enableForTest(t)
	dir := t.TempDir()
	t.Chdir(dir)
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv(callerRecordsHomeEnv, dir)
	if home, set, err := CallerRecordsHome(); home != dir || !set || err != nil {
		t.Errorf("CallerRecordsHome() with a directory = %q, %v, %v, want it", home, set, err)
	}
	for name, value := range map[string]string{
		"empty":     "",
		"relative":  "sub",
		"not there": filepath.Join(dir, "gone"),
		"a file":    file,
	} {
		t.Setenv(callerRecordsHomeEnv, value)
		home, set, err := CallerRecordsHome()
		if home != "" || !set || err == nil || !strings.Contains(err.Error(), callerRecordsHomeEnv) {
			t.Errorf("%s: CallerRecordsHome() = %q, %v, %v, want an error naming the variable", name, home, set, err)
		}
	}

	if err := os.Unsetenv(callerRecordsHomeEnv); err != nil {
		t.Fatal(err)
	}
	if home, set, err := CallerRecordsHome(); home != "" || set || err != nil {
		t.Errorf("CallerRecordsHome() with no variable = %q, %v, %v, want nothing set", home, set, err)
	}
}
