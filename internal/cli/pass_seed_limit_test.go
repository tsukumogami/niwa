package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// TestPassGivesAUnitsStoresOneLimit runs a pass over a unit whose work landed
// as a squash, so it fills one store of commits and one of main, with a git
// that is slow to read the mirror. Each store alone is done within the limit
// on local work; both together are not, so the second is fetched. With a
// limit for each, nothing would be.
func TestPassGivesAUnitsStoresOneLimit(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	// The fixture's remote doesn't name main as its default branch.
	remote := strings.TrimPrefix(strings.TrimSpace(passGitOut(t, f.clone, "config", "--get", "remote.origin.url")), "file://")
	passGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	passGit(t, f.clone, "checkout", "-q", "main")
	gapSetup(t, f.root, f.clone, "", true, false)

	log := filepath.Join(canonicalTempDir(t), "calls")
	newEnv := removalpass.NewRemovalEnv
	removalpass.NewRemovalEnv = func(root, home, path string, opts ...removal.EnvOption) *removal.Env {
		e := newEnv(root, home, path, opts...)
		slow := filepath.Join(filepath.Dir(log), "git")
		script := "#!/bin/sh\ncase \"$*\" in\n" +
			"*/mirrors/*cat-file*) echo mirror >>'" + log + "'; sleep 4.5 ;;\n" +
			"*' fetch '*) echo fetch >>'" + log + "' ;;\nesac\n" +
			"exec '" + e.Git + "' \"$@\"\n"
		if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
			t.Error(err)
		}
		e.Git = slow
		return e
	}
	t.Cleanup(func() { removalpass.NewRemovalEnv = newEnv })

	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(log)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if strings.Count(string(body), "mirror\n") < 2 {
		t.Fatalf("the mirror was read %q; want two stores filled, or this shows nothing\n%s", body, f.stderr.String())
	}
	if !strings.Contains(string(body), "fetch\n") {
		t.Errorf("nothing was fetched: the two stores didn't share a limit\n%s", f.stderr.String())
	}
}
