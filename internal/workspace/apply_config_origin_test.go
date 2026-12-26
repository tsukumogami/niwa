package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// unreachableSource is a GitHub client whose requests all fail.
type unreachableSource struct {
	*mockGitHubClient
	*fakeFetcher
}

// The refresh warns and goes on when it can't learn the source's state, so
// create and apply reach the plaintext check with a marker that names no owner
// or no repository. Both stop there when the config holds plaintext values,
// and --allow-plaintext-secrets lets either go on. The message offers that
// flag for apply; other commands build an instance the way create does and
// don't take it.
func TestCreateAndApplyStopWhenTheMarkerNamesNoSource(t *testing.T) {
	const value = "config-value-0451"
	for name, marker := range map[string]string{
		"no owner":      "source_url = \"acme/cfg\"\nhost = \"github.com\"\nrepo = \"cfg\"\n",
		"no repository": "source_url = \"acme/cfg\"\nhost = \"github.com\"\nowner = \"acme\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			withFastDriftBackoff(t)
			root := t.TempDir()
			configDir := filepath.Join(root, ".niwa")
			if err := os.MkdirAll(configDir, 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(name, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(configDir, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("workspace.toml", "[workspace]\nname = \"ws\"\n\n[env.secrets]\nAPI_KEY = \""+value+"\"\n")
			write(ProvenanceFile, marker)
			result, err := config.Load(filepath.Join(configDir, "workspace.toml"))
			if err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer
			applier := NewApplier(unreachableSource{&mockGitHubClient{}, &fakeFetcher{headErr: errors.New("no network")}})
			applier.Reporter = NewReporterWithTTY(&out, false)
			instance := filepath.Join(root, "ws")
			create := func() error {
				_, err := applier.Create(context.Background(), result.Config, configDir, root, "ws")
				return err
			}
			apply := func() error { return applier.Apply(context.Background(), result.Config, configDir, instance) }

			for _, step := range []struct {
				name    string
				run     func() error
				hasFlag bool
			}{{"create", create, false}, {"apply", apply, true}} {
				out.Reset()
				applier.AllowPlaintextSecrets = false
				err := step.run()
				if err == nil || !strings.Contains(err.Error(), ProvenanceFile+": names "+name) {
					t.Fatalf("%s: err = %v, want a stop that says the marker names %s", step.name, err, name)
				}
				if got := strings.Contains(err.Error(), "--allow-plaintext-secrets"); got != step.hasFlag {
					t.Errorf("%s: the message names the flag: %v, want %v: %v", step.name, got, step.hasFlag, err)
				}
				applier.AllowPlaintextSecrets = true
				if err := step.run(); err != nil {
					t.Fatalf("%s with the flag: %v", step.name, err)
				}
				if !strings.Contains(out.String(), "the snapshot marker can't be used") {
					t.Errorf("%s with the flag gave no warning about the marker:\n%s", step.name, out.String())
				}
				if strings.Contains(err.Error()+out.String(), value) {
					t.Errorf("%s printed the config's value:\n%v\n%s", step.name, err, out.String())
				}
			}
		})
	}
}
