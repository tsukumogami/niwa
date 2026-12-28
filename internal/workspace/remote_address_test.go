package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/guardrail"
)

// oldCheckout makes a config directory that is a git checkout without a
// snapshot marker, with origin as its one remote, or none for "".
func oldCheckout(t *testing.T, origin string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	dir := filepath.Join(t.TempDir(), ".niwa")
	steps := [][]string{{"init", "-q", dir}}
	if origin != "" {
		steps = append(steps, []string{"-C", dir, "remote", "add", "origin", origin})
	}
	for _, args := range steps {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// An old checkout is converted to a snapshot, and the plaintext check then
// goes by the marker instead of the git remote. Both must give one answer: an
// address the conversion records as github.com counts as github.com before the
// conversion too. The guardrail package can't call parseRemoteURLToSource, so
// this test holds its reading of an address to that function's.
func TestPlaintextCheckReadsARemoteAsTheConversionDoes(t *testing.T) {
	for _, tc := range []struct {
		remote string
		github bool
	}{
		{"https://github.com/acme/cfg.git", true},
		{"https://github.com/acme/cfg", true},
		{"https://github.com/acme/cfg/", true},
		{"https://github.com/acme/cfg/tree/main", true},
		{"https://github.com/acme/cfg.git?x=1", true},
		{"http://github.com/acme/cfg.git", true},
		{"http://github.com/acme/cfg", true},
		{"git@github.com:acme/cfg.git", true},
		{"git@github.com:acme/cfg", true},
		{"git@github.com:acme/sub/cfg.git", true},
		{"git@github.com:my org/cfg", true},
		{"git@:acme/cfg.git", true},
		{"ssh://git@github.com/acme/cfg.git", true},
		{"ssh://git@github.com/acme/cfg", true},
		{"ssh://github.com/acme/cfg.git", true},
		{"git://github.com/acme/cfg.git", true},
		{"git://github.com/acme/cfg", true},
		{"git+ssh://git@github.com/acme/cfg.git", true},
		{"https://someone@github.com/acme/cfg.git", true},
		{"https://someone:made-up@github.com/acme/cfg.git", true},
		{"https://someone:made-up@github.com/acme/cfg", true},
		{"https://:made-up@github.com/acme/cfg.git", true},
		{"ssh://someone:made-up@github.com/acme/cfg.git", true},

		// Upper and lower case, in the scheme and in the host.
		{"HTTPS://GitHub.com/acme/cfg.git", true},
		{"Http://GITHUB.COM/acme/cfg", true},
		{"SSH://git@GitHub.Com/acme/cfg.git", true},
		{"Git://github.COM/acme/cfg.git", true},
		{"git@GitHub.com:acme/cfg.git", true},
		{"git@GITHUB.COM:acme/cfg", true},
		{"https://someone:made-up@GitHub.com/acme/cfg.git", true},

		// A port is part of the host the conversion records.
		{"https://github.com:443/acme/cfg.git", false},
		{"ssh://git@github.com:22/acme/cfg.git", false},
		{"git://github.com:9418/acme/cfg", false},

		// Other hosts, some of them close to the name.
		{"https://github.mycorp.example/acme/cfg.git", false},
		{"git@github.mycorp.example:acme/cfg.git", false},
		{"ssh://git@github.mycorp.example/acme/cfg.git", false},
		{"https://github.com.example.org/acme/cfg.git", false},
		{"git@github.com.example.org:acme/cfg.git", false},
		{"https://notgithub.com/acme/cfg.git", false},
		{"https://www.github.com/acme/cfg.git", false},
		{"https://github.com@example.org/acme/cfg.git", false},
		{"https://example.org/github.com/acme/cfg.git", false},
		{"https://gitlab.example/acme/cfg.git", false},
		{"file:///srv/github.com/acme/cfg.git", false},
		{"file://github.com/acme/cfg.git", false},
		{"https://github.com/acme", false},
	} {
		t.Run(tc.remote, func(t *testing.T) {
			dir := oldCheckout(t, tc.remote)
			if early, converted := checkoutAnswers(t, dir); early != tc.github || converted != tc.github {
				t.Errorf("github.com by the remotes: %v, by the converted marker: %v; want %v for both", early, converted, tc.github)
			}
		})
	}
}

// checkoutAnswers says whether the check counts the checkout at dir as
// github.com by its remotes, and whether it would by the marker a conversion
// of it writes.
func checkoutAnswers(t *testing.T, dir string) (early, converted bool) {
	t.Helper()
	if origin, err := readGitOrigin(t.Context(), dir); err == nil {
		src, err := parseRemoteURLToSource(origin)
		if err == nil && src.Owner != "" && src.Repo != "" {
			snapshot := t.TempDir()
			if err := WriteProvenance(snapshot, Provenance{
				SourceURL: origin, Host: src.Host, Owner: src.Owner, Repo: src.Repo,
				ResolvedCommit: "abc", FetchedAt: time.Now(), FetchMechanism: FetchMechanismGitHubTarball,
			}); err != nil {
				t.Fatal(err)
			}
			matches, _, markerErr := guardrail.EnumerateGitHubRemotes(t.Context(), snapshot)
			if markerErr != nil {
				t.Fatal(markerErr)
			}
			converted = len(matches) > 0
		}
	}
	matches, _, markerErr := guardrail.EnumerateGitHubRemotes(t.Context(), dir)
	if markerErr != nil {
		t.Fatal(markerErr)
	}
	return len(matches) > 0, converted
}

// Git finds a remote's address in more places than the list of remotes, and
// can rewrite it. The check stops wherever the conversion would record
// github.com. It also counts every other listed address, so it can stop where
// the conversion records another host.
func TestPlaintextCheckFindsOriginAsTheConversionDoes(t *testing.T) {
	const here, elsewhere = "https://github.com/acme/cfg.git", "https://git.example/acme/cfg.git"
	for _, tc := range []struct {
		name             string
		file, text       string // a file in .git
		config           [][2]string
		early, converted bool
	}{
		{name: "remotes file", file: "remotes/origin", text: "URL: " + here + "\n", early: true, converted: true},
		{name: "branches file", file: "branches/origin", text: here + "\n", early: true, converted: true},
		{name: "remotes file, repository elsewhere", file: "remotes/origin", text: "URL: " + elsewhere + "\n"},
		{name: "insteadOf", config: [][2]string{{"url.https://github.com/.insteadOf", "gh:"}, {"remote.origin.url", "gh:acme/cfg.git"}}, early: true, converted: true},
		{name: "insteadOf leading away", config: [][2]string{{"url.https://git.example/.insteadOf", "https://github.com/"}, {"remote.origin.url", here}}},
		{name: "pushurl elsewhere", config: [][2]string{{"remote.origin.url", here}, {"remote.origin.pushurl", elsewhere}}, early: true, converted: true},
		{name: "pushurl here", config: [][2]string{{"remote.origin.url", elsewhere}, {"remote.origin.pushurl", here}}, early: true},
		{name: "two addresses, the first here", config: [][2]string{{"remote.origin.url", here}, {"remote.origin.url", elsewhere}}, early: true, converted: true},
		{name: "two addresses, the second here", config: [][2]string{{"remote.origin.url", elsewhere}, {"remote.origin.url", here}}, early: true},
		{name: "no remote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := oldCheckout(t, "")
			if tc.file != "" {
				path := filepath.Join(dir, ".git", tc.file)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, kv := range tc.config {
				if out, err := exec.Command("git", "-C", dir, "config", "--add", kv[0], kv[1]).CombinedOutput(); err != nil {
					t.Fatalf("git config: %v\n%s", err, out)
				}
			}
			early, converted := checkoutAnswers(t, dir)
			if early != tc.early || converted != tc.converted {
				t.Errorf("github.com by the remotes: %v, want %v; by the converted marker: %v, want %v", early, tc.early, converted, tc.converted)
			}
		})
	}
}

// When the source can't be reached, the checkout stays as it is and the
// check goes by its remote. Create and apply then stop for an address with a
// user and a password in it, and nothing they print repeats either.
func TestCreateAndApplyLeaveTheUserAndPasswordOut(t *testing.T) {
	withFastDriftBackoff(t)
	dir := oldCheckout(t, "https://made-up-user:made-up-word@github.com/acme/cfg.git")
	path := filepath.Join(dir, "workspace.toml")
	if err := os.WriteFile(path, []byte("[workspace]\nname = \"ws\"\n\n[env.secrets]\nAPI_KEY = \"config-value-0451\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(dir)
	var out bytes.Buffer
	applier := NewApplier(unreachableSource{&mockGitHubClient{}, &fakeFetcher{
		headErr: errors.New("no network"), fetchErr: errors.New("no network"),
	}})
	applier.Reporter = NewReporterWithTTY(&out, false)
	steps := map[string]func() error{
		"create": func() error {
			_, err := applier.Create(context.Background(), result.Config, dir, root, "ws")
			return err
		},
		"apply": func() error {
			return applier.Apply(context.Background(), result.Config, dir, filepath.Join(root, "ws"))
		},
	}
	for _, name := range []string{"create", "apply"} {
		applier.AllowPlaintextSecrets = false
		stop := steps[name]()
		if stop == nil || !strings.Contains(stop.Error(), "https://github.com/acme/cfg.git") {
			t.Fatalf("%s: err = %v, want a stop that names the repository", name, stop)
		}
		applier.AllowPlaintextSecrets = true
		if err := steps[name](); err != nil {
			t.Fatalf("%s with the flag: %v", name, err)
		}
		if !strings.Contains(out.String(), "public-GitHub remote(s) https://github.com/acme/cfg.git") {
			t.Errorf("%s with the flag gave no warning that names the repository:\n%s", name, out.String())
		}
		for e := stop; e != nil; e = errors.Unwrap(e) {
			out.WriteString(e.Error())
		}
		for _, part := range []string{"made-up-user", "made-up-word", "config-value-0451"} {
			if strings.Contains(out.String(), part) {
				t.Errorf("%s printed %q:\n%s", name, part, out.String())
			}
		}
		out.Reset()
	}
}
