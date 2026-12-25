package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// errStagedEarlier is the refusal, in every command, of a session whose record
// holds no list of read places: nothing can hold it to one.
var errStagedEarlier = errors.New("an older niwa staged this session, and its settings aren't the ones this niwa requires")

// stagedEarlierText is errStagedEarlier with what to do about rec.
func stagedEarlierText(rec watch.StagedRecord) string {
	return errStagedEarlier.Error() + ". " + stagedEarlierAdvice(rec)
}

func stagedEarlierAdvice(rec watch.StagedRecord) string {
	if rec.IsDocument() {
		return discardDocumentAdvice(rec)
	}
	return discardDocumentAdvice(rec) + ". Once it's gone, " + freshReviewAfterDiscard
}

// sayStagedEarlier prints, once per review, that an older niwa staged rec, and
// returns the record with that noted. When the note can't be written the next
// pass prints the line again. The caller holds the instance's lock.
func sayStagedEarlier(out io.Writer, root string, rec watch.StagedRecord) watch.StagedRecord {
	if rec.ReadPlaces != nil || rec.StagedEarlierSaid {
		return rec
	}
	fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", stagedLabel(rec), rec.Handle, stagedEarlierText(rec))
	said := rec
	said.StagedEarlierSaid = true
	if err := saveStagedRecordFunc(root, said); err != nil {
		return rec
	}
	return said
}
