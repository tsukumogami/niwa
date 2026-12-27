package niwa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/brokentoml"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// A broken configuration file comes back from the calls as an error or an
// answer that names the file and the line, and repeats nothing from the file.
func TestABrokenFileIsNamedAndNotQuoted(t *testing.T) {
	const words = ", line 2: not valid TOML;"
	for name, pathIn := range map[string]func(w *fixturews.Workspace) string{
		"workspace config": func(w *fixturews.Workspace) string { return filepath.Join(w.Root, ".niwa", "workspace.toml") },
		"machine config":   func(w *fixturews.Workspace) string { return w.RegistryPath() },
	} {
		for _, tc := range brokentoml.Cases {
			t.Run(name+"/"+tc.Name, func(t *testing.T) {
				w := fixturews.New(t)
				w.Register(t, map[string]string{"ws": w.Root})
				w.Use(t)
				path := pathIn(w)
				if err := os.WriteFile(path, []byte(tc.Content), 0o600); err != nil {
					t.Fatal(err)
				}

				want := path + words
				var said []string
				_, err := SessionAuthority(t.Context(), w.Running.Dir, w.Running.ID, AuthorityOptions{})
				if err == nil {
					t.Fatal("SessionAuthority gave no error")
				}
				said = append(said, err.Error())
				if name == "machine config" {
					_, err = ListSessions(t.Context(), SessionsOptions{})
					if err == nil {
						t.Fatal("ListSessions gave no error")
					}
					said = append(said, err.Error())
				}
				v, err := RemovalVerdict(t.Context(), w.Stopped.Dir, VerdictOptions{})
				if err != nil {
					t.Fatal(err)
				}
				var evidence strings.Builder
				for _, r := range v.Reasons {
					evidence.WriteString(r.Evidence + "\n")
				}
				// A verdict cuts a long error short, so behind a temporary path
				// as long as macOS's, only the file and the line are sure to be there.
				wantEvidence := path + ", line 2"
				if name == "workspace config" {
					// A removal gives the shorter message, after the file's path.
					wantEvidence = path + ": workspace.toml could not be parsed (line 2)"
				}
				if got := evidence.String(); !strings.Contains(got, wantEvidence) || strings.Contains(got, tc.Value) {
					t.Errorf("got %q, want it to say %q and not hold %q", got, wantEvidence, tc.Value)
				}

				for _, got := range said {
					if !strings.Contains(got, want) || strings.Contains(got, tc.Value) {
						t.Errorf("got %q, want it to say %q and not hold %q", got, want, tc.Value)
					}
				}
			})
		}
	}
}
