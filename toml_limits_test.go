package niwa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// A configuration file nested past niwa's limit comes back from the calls as
// an error or an answer that names the file, in the words the commands use.
func TestAFileNestedTooDeeplyIsAnOrdinaryAnswer(t *testing.T) {
	deep := "zz = " + strings.Repeat("[", 64) + strings.Repeat("]", 64) + "\n"
	const words = " is nested too deeply: niwa reads TOML of at most 64 levels"
	for name, pathIn := range map[string]func(w *fixturews.Workspace) string{
		"workspace config": func(w *fixturews.Workspace) string { return filepath.Join(w.Root, ".niwa", "workspace.toml") },
		"machine config":   func(w *fixturews.Workspace) string { return w.RegistryPath() },
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Register(t, map[string]string{"ws": w.Root})
			w.Use(t)
			path := pathIn(w)
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(deep+string(body)), 0o600); err != nil {
				t.Fatal(err)
			}

			_, err = ListSessions(t.Context(), SessionsOptions{})
			if name == "machine config" && (err == nil || !strings.Contains(err.Error(), path+words)) {
				t.Errorf("ListSessions gave %v, want an error saying %q", err, path+words)
			}
			if name == "workspace config" && err != nil {
				t.Errorf("ListSessions, which doesn't need the workspace's config, gave %v", err)
			}

			_, err = SessionAuthority(t.Context(), w.Running.Dir, w.Running.ID, AuthorityOptions{})
			if err == nil || !strings.Contains(err.Error(), path+words) {
				t.Errorf("SessionAuthority gave %v, want an error saying %q", err, path+words)
			}

			v, err := RemovalVerdict(t.Context(), w.Stopped.Dir, VerdictOptions{})
			if err != nil {
				t.Fatalf("RemovalVerdict: %v", err)
			}
			said := false
			for _, r := range v.Reasons {
				// A verdict cuts a long error short, so behind a long temporary
				// path only the start of the words is sure to be there.
				said = said || strings.Contains(r.Evidence, path+" is nested too deeply")
			}
			if v.Verdict != "keep" || !said {
				t.Errorf("RemovalVerdict gave %s with %+v, want keep and a reason saying %q", v.Verdict, v.Reasons, path+" is nested too deeply")
			}
		})
	}
}
