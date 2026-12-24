package provision

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/githubclient"
)

// Instance checks where the token would go itself, whatever its caller did.
func TestInstance_RefusesAGitHubAddress(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"work\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIWA_GITHUB_API_URL", "https://planted-user:planted-other@planted-host.example")
	_, err := Instance(t.Context(), Options{
		WorkspaceRoot: root, Dir: root, Output: io.Discard,
		InstanceName: func(string) (string, bool, error) {
			t.Error("it went on to name an instance")
			return "", false, errors.New("the address was accepted")
		},
	})
	var address *githubclient.AddressError
	if !errors.As(err, &address) || strings.Contains(err.Error(), "planted") {
		t.Errorf("the error is %v, want a *githubclient.AddressError without the value", err)
	}
}
