package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Reset checks the workspace config for plaintext secrets before it removes
// anything, with and without --force. A stop there leaves the instance as it
// was; without a finding the reset goes on.

const resetConfigValue = "config-value-0451"

// resetConfig sets up the workspace config of root: its secrets table, its
// snapshot marker and the remotes of a config that is a git checkout.
type resetConfig struct {
	secret  string
	marker  string
	remotes []string // name, address, name, address
	gitFile string   // a file in the checkout's .git that holds origin
	gitText string
}

func (c resetConfig) write(t *testing.T, root string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := filepath.Join(root, workspace.StateDir)
	path := filepath.Join(dir, workspace.WorkspaceConfigFile)
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.secret != "" {
		text = append(text, []byte("\n[env.secrets]\nAPI_KEY = \""+c.secret+"\"\n")...)
	}
	if strings.HasPrefix(c.secret, "vault://") {
		text = append(text, []byte("\n[vault.provider]\nkind = \"fake\"\n")...)
	}
	writeTestFile(t, path, string(text))
	if c.marker != "" {
		writeTestFile(t, filepath.Join(dir, workspace.ProvenanceFile), c.marker)
		// The refresh of a marked config asks its source. It keeps the files
		// it has when the source can't be reached, as this one does.
		prev := reconcileConfigFunc
		t.Cleanup(func() { reconcileConfigFunc = prev })
		reconcileConfigFunc = func(_ context.Context, _ string, _ workspace.FetchClient, _ *workspace.Reporter, current *config.ParseResult) (*config.ParseResult, error) {
			return current, nil
		}
		return
	}
	passGit(t, root, "init", "-q", dir)
	for i := 0; i < len(c.remotes); i += 2 {
		passGit(t, dir, "remote", "add", c.remotes[i], c.remotes[i+1])
	}
	if c.gitFile != "" {
		writeTestFile(t, filepath.Join(dir, ".git", c.gitFile), c.gitText)
	}
}

const (
	resetMarkerPublic  = "source_url = \"acme/cfg\"\nhost = \"github.com\"\nowner = \"acme\"\nrepo = \"cfg\"\n"
	resetMarkerNoOwner = "source_url = \"acme/cfg\"\nhost = \"github.com\"\nrepo = \"cfg\"\n"
	resetMarkerNoRepo  = "source_url = \"acme/cfg\"\nhost = \"github.com\"\nowner = \"acme\"\n"
	resetPublicAddress = "github.com/acme/cfg.git"
	resetElsewhere     = "https://git.example/acme/cfg.git"
	resetPublicStop    = "plaintext secrets in a public-remote config repo are blocked"
)

func TestReset_StopsAtPlaintextSecretsBeforeItRemovesAnything(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  resetConfig
		want []string
	}{
		{"marker without owner", resetConfig{marker: resetMarkerNoOwner}, []string{"the snapshot marker can't be used", ": names no owner\n"}},
		{"marker without repository", resetConfig{marker: resetMarkerNoRepo}, []string{"the snapshot marker can't be used", ": names no repository\n"}},
		{"public repository by its marker", resetConfig{marker: resetMarkerPublic}, []string{resetPublicStop, "https://" + resetPublicAddress}},
		{"checkout with an ssh:// remote", resetConfig{remotes: []string{"origin", "ssh://git@" + resetPublicAddress}}, []string{resetPublicStop, "ssh://" + resetPublicAddress}},
		{"checkout with a git:// remote", resetConfig{remotes: []string{"origin", "git://" + resetPublicAddress}}, []string{resetPublicStop, "git://" + resetPublicAddress}},
		{"checkout with a user and password", resetConfig{remotes: []string{"origin", "https://made-up-user:made-up-word@" + resetPublicAddress}}, []string{resetPublicStop, "https://" + resetPublicAddress}},
		{"checkout with origin in a remotes file", resetConfig{gitFile: "remotes/origin", gitText: "URL: https://" + resetPublicAddress + "\n"}, []string{resetPublicStop, "https://" + resetPublicAddress}},
		{"checkout with origin in a branches file", resetConfig{gitFile: "branches/origin", gitText: "https://" + resetPublicAddress + "\n"}, []string{resetPublicStop, "https://" + resetPublicAddress}},
		{"checkout with a remote without host", resetConfig{remotes: []string{"origin", "git@:acme/cfg.git"}}, []string{resetPublicStop, "git@:acme/cfg.git"}},
		{"checkout with a second remote", resetConfig{remotes: []string{"origin", resetElsewhere, "upstream", "https://" + resetPublicAddress}}, []string{resetPublicStop, "https://" + resetPublicAddress}},
	} {
		tc.cfg.secret = resetConfigValue
		check := func(t *testing.T, root, name string) {
			t.Helper()
			tc.cfg.write(t, root)
			inst := filepath.Join(root, name)
			before := retryFolderTree(t, inst)

			err, stderr := runResetCheckNamed(t, name)
			if err == nil || errors.Is(err, errResetSeam) {
				t.Fatalf("reset = %v, want a stop before the removal\nstderr:\n%s", err, stderr)
			}
			if changes := retryTreeChanges(before, retryFolderTree(t, inst)); len(changes) > 0 {
				t.Errorf("the stopped reset changed the instance: %q", changes)
			}
			for _, want := range append(tc.want, "API_KEY", "run the command again") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the message lacks %q:\n%v", want, err)
				}
			}
			for _, unwanted := range []string{resetConfigValue, "made-up-user", "made-up-word", "re-run", "pass `--allow-plaintext-secrets`"} {
				if strings.Contains(err.Error()+stderr, unwanted) {
					t.Errorf("the output holds %q:\n%v\n%s", unwanted, err, stderr)
				}
			}
		}
		// Work no remote has, let go by a release: reset would write the
		// removal record and delete it.
		t.Run(tc.name+"/plain", func(t *testing.T) {
			root, home, _ := destroyReleaseFixture(t)
			resetToSeam(t)
			check(t, root, "alpha")
			if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 0 {
				t.Errorf("removal records %+v, %v; want none", recs, err)
			}
		})
		// A running session and work no remote has: reset --force would end
		// the one and delete the other.
		t.Run(tc.name+"/force", func(t *testing.T) {
			f := newResetStop(t)
			commitUnpushed(t, filepath.Join(f.root, "held", "app"))
			check(t, f.root, "held")
			if len(f.log) != 0 {
				t.Errorf("the stopped reset went on to %q", f.log)
			}
			if recs, err := release.Removals(enginebase.HomeDir(), f.root, time.Now(), ""); err != nil || len(recs) != 0 {
				t.Errorf("removal records %+v, %v; want none", recs, err)
			}
		})
	}
}

// The check looks at the config the refresh brings, the one the rebuild uses.
func TestReset_StopsAtPlaintextSecretsTheRefreshBrings(t *testing.T) {
	refreshBrings := func(t *testing.T, root string) {
		t.Helper()
		resetConfig{marker: resetMarkerPublic}.write(t, root)
		reconcileConfigFunc = func(_ context.Context, path string, _ workspace.FetchClient, _ *workspace.Reporter, _ *config.ParseResult) (*config.ParseResult, error) {
			text, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			writeTestFile(t, path, string(text)+"\n[env.secrets]\nAPI_KEY = \""+resetConfigValue+"\"\n")
			return config.Load(path)
		}
	}
	check := func(t *testing.T, root, name string) {
		t.Helper()
		refreshBrings(t, root)
		before := retryFolderTree(t, filepath.Join(root, name))
		err, stderr := runResetCheckNamed(t, name)
		if err == nil || !strings.Contains(err.Error(), resetPublicStop) {
			t.Fatalf("reset = %v, want a stop at the refreshed config\nstderr:\n%s", err, stderr)
		}
		if changes := retryTreeChanges(before, retryFolderTree(t, filepath.Join(root, name))); len(changes) > 0 {
			t.Errorf("the stopped reset changed the instance: %q", changes)
		}
	}
	t.Run("plain", func(t *testing.T) {
		root, _, _ := destroyReleaseFixture(t)
		resetToSeam(t)
		check(t, root, "alpha")
	})
	t.Run("force", func(t *testing.T) {
		f := newResetStop(t)
		check(t, f.root, "held")
		if len(f.log) != 0 {
			t.Errorf("the stopped reset went on to %q", f.log)
		}
	})
}

func TestReset_GoesOnWithoutAConfigFinding(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  resetConfig
	}{
		{"public repository, no plaintext", resetConfig{secret: "vault://API_KEY", marker: resetMarkerPublic}},
		{"marker without owner, no plaintext", resetConfig{marker: resetMarkerNoOwner}},
		{"plaintext, repository elsewhere", resetConfig{secret: resetConfigValue, remotes: []string{"origin", resetElsewhere}}},
		// The rebuild prints the check's warning, so the early look doesn't.
		{"plaintext, no remotes", resetConfig{secret: resetConfigValue}},
	} {
		t.Run(tc.name+"/plain", func(t *testing.T) {
			root, home, _ := destroyReleaseFixture(t)
			resetToSeam(t)
			tc.cfg.write(t, root)
			if stderr := assertResetDeletes(t, root, "alpha"); strings.Contains(stderr, "guardrail skipped") {
				t.Errorf("the early look printed the rebuild's warning:\n%s", stderr)
			}
			if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 1 {
				t.Errorf("removal records %+v, %v; want one", recs, err)
			}
		})
		t.Run(tc.name+"/force", func(t *testing.T) {
			f := newResetStop(t)
			commitUnpushed(t, filepath.Join(f.root, "held", "app"))
			tc.cfg.write(t, f.root)
			if stderr := assertResetDeletes(t, f.root, "held"); strings.Contains(stderr, "guardrail skipped") {
				t.Errorf("the early look printed the rebuild's warning:\n%s", stderr)
			}
			if want := []string{"stop " + ownerSID[:8], "exited", "deleted"}; !slices.Equal(f.log, want) {
				t.Errorf("order = %v, want %v", f.log, want)
			}
		})
	}
}

// resetToSeam makes an unforced reset that goes ahead stop between its
// destroy and its create.
func resetToSeam(t *testing.T) {
	t.Helper()
	prevForce, prevSeam := resetForce, resetBetweenDestroyAndCreate
	t.Cleanup(func() { resetForce, resetBetweenDestroyAndCreate = prevForce, prevSeam })
	resetForce = false
	resetBetweenDestroyAndCreate = func(string) error { return errResetSeam }
}
