package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/github"
)

// renamedFetcher answers with a repository that has another name now.
type renamedFetcher struct {
	*fakeFetcher
	to *github.RenameRedirect
}

func (f renamedFetcher) FetchTarball(ctx context.Context, owner, repo, ref, etag string) (io.ReadCloser, string, int, *github.RenameRedirect, error) {
	body, tag, status, _, err := f.fakeFetcher.FetchTarball(ctx, owner, repo, ref, etag)
	return body, tag, status, f.to, err
}

// Each text that quotes a variable is what it always was, and with
// childoutput's mark it names the variable and leaves the value out.
func TestTextsKeepAVariablesValueApart(t *testing.T) {
	for _, c := range []struct {
		name         string
		variable     string
		value        string
		today, apart string
		text         func(t *testing.T, ctx context.Context) string
	}{
		{"the Codex configuration a session reads", "CODEX_HOME", "planted/codex",
			`CODEX_HOME is set to "planted/codex", which isn't an absolute path, so niwa can't tell which Codex config a session reads`,
			"CODEX_HOME isn't set to an absolute path, so niwa can't tell which Codex config a session reads",
			func(t *testing.T, ctx context.Context) string {
				_, err := CodexConfigPath(ctx, t.TempDir())
				return fmt.Sprint(err)
			}},
		{"the names of the declared servers", "CODEX_HOME", "planted/codex",
			`CODEX_HOME is set to "planted/codex", which isn't an absolute path, so niwa can't tell which configuration a session reads`,
			"CODEX_HOME isn't set to an absolute path, so niwa can't tell which configuration a session reads",
			func(t *testing.T, ctx context.Context) string {
				_, reason := declaredMCPConfigPath(ctx, t.TempDir(), agentplan.For(agent.AgentCodex).MCPCollisionSpec())
				return reason
			}},
		{"the folder for temporary files", "TMPDIR", "/planted/folder",
			"fallback: create temp dir: stat /planted/folder: no such file or directory",
			"fallback: the folder for temporary files, which TMPDIR can name, can't be used: no such file or directory",
			func(t *testing.T, ctx context.Context) string {
				_, _, err := shallowCloneToTemp(ctx, "file:///nowhere", "")
				if !errors.Is(err, os.ErrNotExist) {
					t.Error("the error doesn't say that the folder isn't there")
				}
				return fmt.Sprint(err)
			}},
		{"a repository's new name", "NIWA_GITHUB_API_URL", "https://api.example/repos/planted/name",
			"note: source repo renamed from org/repo to planted/name; update your registry to avoid future redirects",
			"note: the configuration's source repo was renamed; update your registry to avoid future redirects",
			func(t *testing.T, ctx context.Context) string {
				dir := filepath.Join(t.TempDir(), ".niwa")
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				mustWriteMarker(t, dir, Provenance{SourceURL: "org/repo", Owner: "org", Repo: "repo", ResolvedCommit: "old", FetchedAt: time.Now(), FetchMechanism: "github-tarball"})
				var said bytes.Buffer
				fetcher := renamedFetcher{
					&fakeFetcher{tarball: makeFakeTarball(t, map[string]string{"wrap/": "", "wrap/workspace.toml": "[workspace]"}), commitOID: "new"},
					&github.RenameRedirect{OldOwner: "org", OldRepo: "repo", NewOwner: "planted", NewRepo: "name"},
				}
				if err := EnsureConfigSnapshot(ctx, dir, fetcher, NewReporter(&said)); err != nil {
					t.Fatal(err)
				}
				return strings.TrimSpace(said.String())
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.TempDir() // the first one is made in TMPDIR
			t.Setenv(c.variable, c.value)
			if got := c.text(t, t.Context()); got != c.today {
				t.Errorf("without the mark it's\n%s, want\n%s", got, c.today)
			}
			if got := c.text(t, childoutput.Apart(t.Context())); got != c.apart {
				t.Errorf("with the mark it's\n%s, want\n%s", got, c.apart)
			}
		})
	}
}
