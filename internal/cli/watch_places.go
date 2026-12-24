package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// newSessionPlaces lists what the session about to be staged at instancePath
// may read (watch.NewReadPlaces). store and pluginDir are a document
// session's, nil and "" for a review.
func newSessionPlaces(ctx context.Context, root, instancePath string, sandbox bool, store *watch.KotoStore, pluginDir string) (*watch.ReadPlaces, error) {
	home, err := reviewHomeDir()
	if err != nil {
		return nil, fmt.Errorf("finding the home directory for the session's read places: %w", err)
	}
	in := watch.ReadPlacesInput{
		Instance: instancePath, WorkspaceRoot: root, Home: home,
		Sandbox: sandbox, Getenv: os.Getenv, Store: store, PluginDir: pluginDir,
	}
	if sandbox {
		in.GoDirs = goBuildDirsFunc(ctx)
	}
	return watch.NewReadPlaces(in)
}

// goBuildDirsFunc is a seam so a test needs no go on the PATH.
var goBuildDirsFunc = goBuildDirs

// goBuildDirs asks go for its root, module cache and build cache. It runs at
// the top of the file system, where no go.mod can choose another toolchain.
// Without a go that answers there are none, and the session can't build Go.
func goBuildDirs(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "-json", "GOROOT", "GOMODCACHE", "GOCACHE")
	cmd.Dir = "/"
	out, err := cmd.Output()
	var env struct{ GOROOT, GOMODCACHE, GOCACHE string }
	if err != nil || json.Unmarshal(out, &env) != nil {
		return nil
	}
	return []string{env.GOROOT, env.GOMODCACHE, env.GOCACHE}
}
