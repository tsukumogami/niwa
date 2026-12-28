package guardrail

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/tomlread"
)

func TestEnumerateGitHubRemotes_FromMarker(t *testing.T) {
	dir := t.TempDir()
	marker := `source_url = "tsukumogami/niwa:.niwa@main"
host = "github.com"
owner = "tsukumogami"
repo = "niwa"
subpath = ".niwa"
ref = "main"
resolved_commit = "abc123"
fetched_at = 2026-04-23T10:00:00Z
fetch_mechanism = "github-tarball"
`
	if err := os.WriteFile(filepath.Join(dir, ".niwa-snapshot.toml"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}

	matches, haveGit, markerErr := EnumerateGitHubRemotes(t.Context(), dir)
	if markerErr != nil {
		t.Errorf("markerErr = %v for a marker niwa can use", markerErr)
	}
	if !haveGit {
		t.Fatal("expected haveGit=true when marker present")
	}
	if len(matches) != 1 {
		t.Fatalf("expected 1 match, got %d: %v", len(matches), matches)
	}
	if matches[0] != "https://github.com/tsukumogami/niwa.git" {
		t.Errorf("synthesized URL: %q", matches[0])
	}
}

func TestEnumerateGitHubRemotes_MarkerNonGitHubHostReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	marker := `source_url = "gitlab.com/group/repo"
host = "gitlab.com"
owner = "group"
repo = "repo"
subpath = ""
ref = ""
resolved_commit = "abc"
fetched_at = 2026-04-23T10:00:00Z
fetch_mechanism = "git-clone-fallback"
`
	if err := os.WriteFile(filepath.Join(dir, ".niwa-snapshot.toml"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}

	matches, haveGit, markerErr := EnumerateGitHubRemotes(t.Context(), dir)
	if markerErr != nil {
		t.Errorf("markerErr = %v for a marker niwa can use", markerErr)
	}
	if !haveGit {
		t.Error("expected haveGit=true (marker present), the guardrail just doesn't fire")
	}
	if len(matches) != 0 {
		t.Errorf("expected 0 matches for non-github marker, got %v", matches)
	}
}

func TestEnumerateGitHubRemotes_MalformedMarkerIsReported(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".niwa-snapshot.toml"), []byte("not toml at all !!!"), 0o644); err != nil {
		t.Fatal(err)
	}
	// No git either, so haveGit is false, and the marker's problem comes with it.
	_, haveGit, markerErr := EnumerateGitHubRemotes(t.Context(), dir)
	if haveGit {
		t.Error("malformed marker + no git should yield haveGit=false")
	}
	if markerErr == nil {
		t.Error("a malformed marker was treated as missing")
	}
}

func TestEnumerateGitHubRemotes_MissingMarkerFallsThroughToGit(t *testing.T) {
	dir := t.TempDir()
	// Empty dir, no marker, no git.
	_, haveGit, markerErr := EnumerateGitHubRemotes(t.Context(), dir)
	if haveGit {
		t.Error("empty dir should yield haveGit=false")
	}
	if markerErr != nil {
		t.Errorf("a missing marker is no problem, got: %v", markerErr)
	}
}

// markerValue and configValue are made-up values that no message may repeat.
const (
	markerValue = "marker-value-0451"
	configValue = "config-value-0451"
)

// unusableMarkers puts a marker that can't be used in dir, one way per entry,
// and says what the message has to give as the reason.
var unusableMarkers = []struct {
	name   string
	put    func(t *testing.T, path string)
	reason string
}{
	{"a value without quotes", markerText("owner = " + markerValue + "\n"), "line 1: not valid TOML"},
	{"a name used twice", markerText("\"" + markerValue + "\" = 1\n\"" + markerValue + "\" = 2\n"), "line 2: not valid TOML"},
	{"a value of the wrong type", markerText("owner = [\"" + markerValue + "\"]\nrepo = \"tools\"\n"), "owner has the wrong type"},
	{"nested too deeply", markerText("x = " + strings.Repeat("[", tomlread.MaxDepth+1)), "nested too deeply"},
	{"too large", func(t *testing.T, path string) {
		markerText("")(t, path)
		if err := os.Truncate(path, tomlread.MaxBytes+1); err != nil {
			t.Fatal(err)
		}
	}, "too large"},
	{"can't be opened", func(t *testing.T, path string) {
		// A link to itself can't be opened by any user, root included.
		if err := os.Symlink(filepath.Base(path), path); err != nil {
			t.Fatal(err)
		}
	}, "open "},
	{"a directory", func(t *testing.T, path string) {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}, "is a directory"},
	{"empty", markerText(""), "names no owner and no repository"},
	{"no owner", markerText("host = \"github.com\"\nrepo = \"" + markerValue + "\"\n"), "names no owner"},
	{"no repository", markerText("host = \"github.com\"\nowner = \"" + markerValue + "\"\n"), "names no repository"},
	{"no owner, another host", markerText("host = \"gitlab.com\"\nrepo = \"" + markerValue + "\"\n"), "names no owner"},
}

func markerText(text string) func(*testing.T, string) {
	return func(t *testing.T, path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// remoteSetups are the git states a config directory can be in beside its marker.
var remoteSetups = []struct {
	name, url string
	git       bool
}{
	{name: "no git"},
	{name: "no remotes", git: true},
	{name: "a remote that isn't public", git: true, url: "git@gitlab.com:foo/bar.git"},
	{name: "a public remote", git: true, url: "https://github.com/acme/tools.git"},
}

// eachUnusableMarker runs f for every unusable marker beside every git state.
func eachUnusableMarker(t *testing.T, f func(t *testing.T, dir, reason, remote string)) {
	for _, m := range unusableMarkers {
		for _, r := range remoteSetups {
			t.Run(m.name+", "+r.name, func(t *testing.T) {
				dir := t.TempDir()
				if r.git {
					initGitRepo(t, dir)
				}
				if r.url != "" {
					addRemote(t, dir, "origin", r.url)
				}
				m.put(t, filepath.Join(dir, ".niwa-snapshot.toml"))
				f(t, dir, m.reason, r.name)
			})
		}
	}
}

func assertNoValues(t *testing.T, text string) {
	t.Helper()
	for _, v := range []string{markerValue, configValue} {
		if strings.Contains(text, v) {
			t.Errorf("the text repeats %q: %s", v, text)
		}
	}
}

// Plaintext values stop the run when the marker is there but can't be used,
// whatever the git remotes say. The message names the file, the reason and
// the key, and no value.
func TestCheckStopsForAnUnusableMarker(t *testing.T) {
	eachUnusableMarker(t, func(t *testing.T, dir, reason, _ string) {
		cfg := newCfgWithPlaintextSecret("API_KEY", configValue)
		for _, takesAllowFlag := range []bool{true, false} {
			var stderr bytes.Buffer
			err := CheckGitHubPublicRemoteSecrets(context.Background(), dir, cfg, false, &stderr, takesAllowFlag)
			if err == nil {
				t.Fatalf("the check went on; stderr: %s", stderr.String())
			}
			msg := err.Error()
			for _, want := range []string{filepath.Join(dir, ".niwa-snapshot.toml"), reason, "- API_KEY\n", "vault://", "niwa can't repair that file itself yet."} {
				if !strings.Contains(msg, want) {
					t.Errorf("the message lacks %q: %s", want, msg)
				}
			}
			if got := strings.Contains(msg, "--allow-plaintext-secrets"); got != takesAllowFlag {
				t.Errorf("the message names the flag: %v, want %v: %s", got, takesAllowFlag, msg)
			}
			if strings.Contains(strings.ToLower(msg), "delete") {
				t.Errorf("the message speaks of deleting: %s", msg)
			}
			assertNoValues(t, msg)
			if stderr.Len() != 0 {
				t.Errorf("a stop has its message in the error only, stderr: %s", stderr.String())
			}
		}
	})
}

// With --allow-plaintext-secrets the run goes on with one warning, which says
// the marker couldn't be used.
func TestCheckAllowsPlaintextWithAnUnusableMarker(t *testing.T) {
	eachUnusableMarker(t, func(t *testing.T, dir, reason, _ string) {
		var stderr bytes.Buffer
		if err := CheckGitHubPublicRemoteSecrets(context.Background(), dir, newCfgWithPlaintextSecret("API_KEY", configValue), true, &stderr, true); err != nil {
			t.Fatalf("the flag didn't let the run go on: %v", err)
		}
		got := stderr.String()
		if strings.Count(got, "\n") != 1 || !strings.HasPrefix(got, "warning: ") {
			t.Errorf("want one warning line, got: %q", got)
		}
		for _, want := range []string{"can't be used", filepath.Join(dir, ".niwa-snapshot.toml"), reason, "API_KEY"} {
			if !strings.Contains(got, want) {
				t.Errorf("the warning lacks %q: %s", want, got)
			}
		}
		assertNoValues(t, got)
	})
}

// Without plaintext values an unusable marker changes nothing: the run goes
// on, with the warning about git remotes where there are none.
func TestCheckGoesOnWithoutPlaintextWhateverTheMarker(t *testing.T) {
	eachUnusableMarker(t, func(t *testing.T, dir, _, remote string) {
		want := ""
		if remote == "no git" || remote == "no remotes" {
			want = "warning: no git remotes detected; public-repo guardrail skipped\n"
		}
		var stderr bytes.Buffer
		if err := CheckGitHubPublicRemoteSecrets(context.Background(), dir, newCfgWithResolvedSecret("API_KEY", configValue), false, &stderr, true); err != nil {
			t.Fatalf("a config without plaintext values stopped: %v", err)
		}
		if got := stderr.String(); got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
}

// A missing marker, and one that names its source in full, decide as before.
func TestCheckWithAUsableOrMissingMarker(t *testing.T) {
	const skipped = "warning: no git remotes detected; public-repo guardrail skipped\n"
	for _, tc := range []struct {
		name  string
		put   func(*testing.T, string)
		stops bool
		warn  string
	}{
		{name: "missing", put: func(*testing.T, string) {}, warn: skipped},
		{name: "a link to nothing", put: func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), path); err != nil {
				t.Fatal(err)
			}
		}, warn: skipped},
		{name: "public GitHub", put: markerText("host = \"github.com\"\nowner = \"acme\"\nrepo = \"tools\"\n"), stops: true},
		{name: "no host", put: markerText("owner = \"acme\"\nrepo = \"tools\"\n"), stops: true},
		{name: "another host", put: markerText("host = \"gitlab.com\"\nowner = \"acme\"\nrepo = \"tools\"\n")},
		{name: "a local source", put: markerText("host = \"file:///srv/tools\"\nowner = \"srv\"\nrepo = \"tools\"\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.put(t, filepath.Join(dir, ".niwa-snapshot.toml"))
			var stderr bytes.Buffer
			err := CheckGitHubPublicRemoteSecrets(context.Background(), dir, newCfgWithPlaintextSecret("API_KEY", configValue), false, &stderr, true)
			if (err != nil) != tc.stops {
				t.Fatalf("err = %v, want a stop: %v", err, tc.stops)
			}
			if err != nil && !strings.Contains(err.Error(), "public-GitHub remote: https://github.com/acme/tools.git") {
				t.Errorf("the message changed: %v", err)
			}
			if got := stderr.String(); got != tc.warn {
				t.Errorf("stderr = %q, want %q", got, tc.warn)
			}
		})
	}
}
