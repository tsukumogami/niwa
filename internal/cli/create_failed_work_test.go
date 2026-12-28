package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/config"
)

// These run a whole create in process, against a repository in a throwaway
// home whose setup script does what the test says and then lets the create's
// last step fail.

const (
	// failLastStep puts a folder that holds a file where the create saves the
	// finished instance's state, so that save fails.
	failLastStep = `rm "$NIWA_INSTANCE_ROOT/.niwa/instance.json"
mkdir "$NIWA_INSTANCE_ROOT/.niwa/instance.json"
echo x > "$NIWA_INSTANCE_ROOT/.niwa/instance.json/held"
`
	commitWork = `echo work > work.txt
git add work.txt
git -c user.name=t -c user.email=t@example.com commit -q -m "setup work"
`
)

// setupScriptWorkspace is a workspace root named scratch whose one repository,
// tools/myapp, has script as its setup script.
func setupScriptWorkspace(t *testing.T, script string) string {
	t.Helper()
	needGit(t)
	isolateProvisioning(t)
	src := filepath.Join(canonicalTempDir(t), "myapp")
	dir := filepath.Join(src, "scripts", "setup")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "10-setup.sh"), []byte("#!/bin/sh\nset -e\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", src},
		{"-C", src, "add", "."},
		{"-C", src, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "first"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	root := canonicalTempDir(t)
	if err := os.MkdirAll(filepath.Join(root, config.ConfigDir), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[workspace]\nname = \"scratch\"\n\n[groups.tools]\n\n[repos.myapp]\nurl = \"file://" + src + "\"\ngroup = \"tools\"\n"
	if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, root)
	scanFileRemotes(t)
	return root
}

// createInRoot runs niwa create in the current directory.
func createInRoot(t *testing.T) (stderr string, err error) {
	t.Helper()
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&buf)
	cmd.SetContext(context.Background())
	err = runCreate(cmd, nil)
	return buf.String(), err
}

// headSubject is the subject of the last commit in the clone at dir, "" when
// there is no clone.
func headSubject(dir string) string {
	out, err := exec.Command("git", "-C", dir, "log", "-1", "--format=%s").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// A setup script commits, and the create then fails at its last step: the
// folder stays with the commit, and the error names it and what holds it.
func TestRunCreate_FailedLastStepKeepsWhatASetupScriptCommitted(t *testing.T) {
	root := setupScriptWorkspace(t, commitWork+failLastStep)
	folder := filepath.Join(root, "scratch")

	stderr, err := createInRoot(t)
	if err == nil || !strings.Contains(err.Error(), "saving instance state") {
		t.Fatalf("create err = %v, want its last step to fail\n%s", err, stderr)
	}
	if got := headSubject(filepath.Join(folder, "tools", "myapp")); got != "setup work" {
		t.Fatalf("Actual: the folder is removed with the commit; the clone's last commit reads %q, and create said: %v", got, err)
	}
	for _, want := range []string{folder, "tools/myapp"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error doesn't name %q: %v", want, err)
		}
	}
}
