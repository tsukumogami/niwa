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

// A repository's folder in an instance holds files but no .git, and niwa
// apply runs with no flags. Every file is still there afterwards, and the
// command fails with a message that names the folder and the way out.
func TestApply_KeepsFilesInARepoFolderThatIsNotAClone(t *testing.T) {
	isolateProvisioning(t)
	src := filepath.Join(canonicalTempDir(t), "myapp")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", src},
		{"-C", src, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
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
	newCmd := func(stderr *bytes.Buffer) *cobra.Command {
		cmd := &cobra.Command{}
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(stderr)
		cmd.SetContext(context.Background())
		return cmd
	}
	chdir(t, root)
	var stderr bytes.Buffer
	if err := runCreate(newCmd(&stderr), nil); err != nil {
		t.Fatalf("create: %v\n%s", err, stderr.String())
	}
	instance := filepath.Join(root, "scratch")
	repo := filepath.Join(instance, "tools", "myapp")
	if err := os.RemoveAll(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(repo, "work.txt")
	if err := os.WriteFile(work, []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}

	chdir(t, instance)
	savedCascade, savedNoCascade := applyCascade, applyNoCascade
	t.Cleanup(func() { applyCascade, applyNoCascade = savedCascade, savedNoCascade })
	applyCascade, applyNoCascade = false, false
	stderr.Reset()
	err := runApply(newCmd(&stderr), nil)

	if got, readErr := os.ReadFile(work); readErr != nil || string(got) != "work" {
		_, gitErr := os.Stat(filepath.Join(repo, ".git"))
		t.Fatalf("work.txt is gone and the folder is a new clone (.git there: %v); apply returned %v\n%s", gitErr == nil, err, stderr.String())
	}
	if _, gitErr := os.Lstat(filepath.Join(repo, ".git")); gitErr == nil {
		t.Error("apply cloned into the folder")
	}
	if err == nil {
		t.Fatalf("apply succeeded over a folder that isn't a clone\n%s", stderr.String())
	}
	for _, want := range []string{repo, "isn't a git clone", "or remove the folder, then run the command again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error doesn't say %q: %v", want, err)
		}
	}
}
