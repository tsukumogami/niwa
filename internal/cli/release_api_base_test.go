package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/release"
)

// apiBaseRelease is a checked branch release recorded with apiBase as its
// api_base.
func apiBaseRelease(apiBase string) release.Release {
	return release.Release{
		Item:    release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feat"},
		Commit:  stubItemCommit,
		Proof:   "https://github.com/o/app/pull/7",
		APIBase: apiBase,
		Checked: true,
	}
}

// A release checked against a server other than GitHub's own API says so in
// release list and in the released line a destroy prints (#1603), so a
// person can tell. GitHub's own API, with or without a trailing slash, and
// no api_base at all print nothing extra, and a value that doesn't show as
// it is reaches the terminal cleaned.
func TestReleaseLinesNameAnotherAPIServer(t *testing.T) {
	for _, c := range []struct {
		name    string
		apiBase string
		want    string // the text after the proof; "" for none
	}{
		{"none", "", ""},
		{"github", "https://api.github.com", ""},
		{"github slash", "https://api.github.com/", ""},
		{"another server", "https://ghe.example/api/v3", " via https://ghe.example/api/v3"},
		{"escape", "https://ghe.example/\x1b[2Kv3", " via https://ghe.example/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := apiBaseRelease(c.apiBase)
			var b bytes.Buffer
			writeReleaseList(&b, "inst", release.NewSet(r), nil, nil)
			listed := b.String()
			lines := map[string]string{"list": listed, "released": releasedLine(r)}
			for which, got := range lines {
				if strings.ContainsRune(got, '\x1b') {
					t.Fatalf("%s line %q carries an escape byte", which, got)
				}
				if c.want == "" {
					if strings.Contains(got, " via ") {
						t.Fatalf("%s line %q names a server for %q", which, got, c.apiBase)
					}
					continue
				}
				if !strings.Contains(got, r.Proof+c.want) {
					t.Fatalf("%s line %q doesn't follow the proof with %q", which, got, c.want)
				}
			}
		})
	}
}
