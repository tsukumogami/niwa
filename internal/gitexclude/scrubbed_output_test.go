package gitexclude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A git that fails and prints a made-up token it inherited.
func TestGitErrorHoldsNoInheritedToken(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", "made-up-inherited-token")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: $MADE_UP_TOKEN\" >&2\nexit 128\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := gitCommonDir(t.Context(), t.TempDir())
	if err == nil || !strings.HasSuffix(err.Error(), "fatal: ***") {
		t.Errorf("the error is %v", err)
	}
}
