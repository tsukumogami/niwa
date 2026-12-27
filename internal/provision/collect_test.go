package provision

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A run with Collect whose clone fails says nothing on Output, returns an error
// without git's words and leaves no folder; the words are in the failure.
func TestInstance_Collect(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	// The token's lookup runs nothing when the environment has one.
	t.Setenv("GITHUB_TOKEN", "not-a-token")
	t.Setenv("GH_TOKEN", "not-a-token")
	orig := LookClaude
	LookClaude = func() (string, error) { return "", errors.New("no claude") }
	t.Cleanup(func() { LookClaude = orig })

	root := t.TempDir()
	config := `[workspace]
name = "w"

[groups.g]
repos = ["a"]

[repos.a]
url = "file://` + filepath.Join(root, "missing") + `"
group = "g"
`
	if err := os.Mkdir(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	res, err := Instance(t.Context(), Options{
		WorkspaceRoot: root, Dir: root, TakeLock: true, Output: &out, Collect: true,
		InstanceName: func(name string) (string, bool, error) { return name + "+1", false, nil },
		Create:       workspace.CreateOptions{RemoveOnFailure: true},
	})
	var f *childoutput.Failure
	if !errors.As(err, &f) {
		t.Fatalf("Instance = %+v, %v; want a clone that failed", res, err)
	}
	if strings.Contains(err.Error(), "fatal:") || !strings.Contains(err.Error(), f.Message()) {
		t.Errorf("the error is %q", err)
	}
	if !strings.Contains(f.Output(), "fatal:") {
		t.Errorf("the output is %q", f.Output())
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "fatal:") {
			t.Errorf("a warning has git's words: %q", w)
		}
	}
	if out.Len() != 0 {
		t.Errorf("Output got %q", out.String())
	}
	if _, err := os.Lstat(filepath.Join(root, "w+1")); !os.IsNotExist(err) {
		t.Errorf("looking for the folder gave %v", err)
	}
}
