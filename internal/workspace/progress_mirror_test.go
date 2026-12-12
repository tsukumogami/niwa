package workspace

import (
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// mirrorWatchingSink records every call, and for each repo-started whether
// the repository's host mirror was already on disk when it arrived.
type mirrorWatchingSink struct {
	recordingSink
	home, workspaceRoot string
	mirrorAtStart       map[string]bool
}

func (s *mirrorWatchingSink) RepoStarted(name string) {
	s.recordingSink.RepoStarted(name)
	_, err := os.Lstat(mirror.StablePath(s.home, s.workspaceRoot, name))
	s.mirrorAtStart[name] = err == nil
}

// createWatchingMirrors runs a create with a mirrorWatchingSink and fails on
// a create error.
func createWatchingMirrors(t *testing.T, extra string) (settingCreate, *mirrorWatchingSink) {
	t.Helper()
	sink := &mirrorWatchingSink{mirrorAtStart: map[string]bool{}}
	c := createWithSettingOpts(t, newBorrowSandbox(t), extra, func(c settingCreate) CreateOptions {
		sink.home, sink.workspaceRoot = c.home, c.workspaceRoot
		return CreateOptions{Progress: sink}
	})
	if c.err != nil {
		t.Fatalf("CreateWith: %v\n%s", c.err, c.stderr)
	}
	return c, sink
}

// requireOneStartBeforeFinish fails unless every borrowRepos entry has
// exactly one repo-started, before its one repo-finished.
func requireOneStartBeforeFinish(t *testing.T, calls []string) {
	t.Helper()
	for _, name := range borrowRepos {
		startedAt, finishedAt := -1, -1
		starts, finishes := 0, 0
		for i, c := range calls {
			switch {
			case c == "repo-started "+name:
				starts++
				startedAt = i
			case strings.HasPrefix(c, "repo-finished "+name+" "):
				finishes++
				finishedAt = i
			}
		}
		if starts != 1 || finishes != 1 || startedAt > finishedAt {
			t.Errorf("%s: %d repo-started and %d repo-finished, started at %d and finished at %d; want one of each, started first: %q",
				name, starts, finishes, startedAt, finishedAt, calls)
		}
	}
}

// A new workspace's clones borrow from host mirrors that the clone step fills
// first. Each repository's repo-started is reported as its mirror fill
// begins, so a program reading the stream sees which repositories are
// downloading while they download, not after the fill ends.
func TestCreateWith_RepoStartedArrivesBeforeTheMirrorFill(t *testing.T) {
	c, sink := createWatchingMirrors(t, "")
	c.requireBorrows(t, "app")
	c.requireBorrows(t, "lib")
	for _, name := range borrowRepos {
		built, ok := sink.mirrorAtStart[name]
		if !ok {
			t.Errorf("%s got no repo-started: %q", name, sink.calls)
			continue
		}
		if built {
			t.Errorf("repo-started for %s arrived only after niwa had already fetched it into the host mirror", name)
		}
	}
	requireOneStartBeforeFinish(t, sink.calls)
}

// A repository with borrowing off has no mirror fill: it is still reported
// started once, before it finishes, alongside one that borrows.
func TestCreateWith_RepoStartedOnceWithAndWithoutAMirror(t *testing.T) {
	c, sink := createWatchingMirrors(t, "\n[repos.lib]\nshare_git_history = false\n")
	c.requireBorrows(t, "app")
	c.requireFull(t, "lib")
	if sink.mirrorAtStart["app"] {
		t.Errorf("repo-started for app arrived only after niwa had already fetched it into the host mirror: %q", sink.calls)
	}
	requireOneStartBeforeFinish(t, sink.calls)
}
