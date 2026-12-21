package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/release"
)

// release add sends the person's GitHub token to the server
// NIWA_GITHUB_API_URL names, so it checks the value the way niwa watch does
// first (#1616): an https URL with no user or password. Anything else is
// refused with release-api-url-invalid, --unchecked or not, before the forge
// is asked anything, and nothing is written. The refusal doesn't repeat the
// value, which can hold a password. In a release build a plain-http loopback
// URL is refused too; only niwa's test build accepts its fake forge there.
func TestReleaseAddChecksTheAPIURLBeforeSendingTheToken(t *testing.T) {
	item := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"}
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, url string
		ok        bool
	}{
		{"unset", "", true},
		{"another https server", "https://ghe.example/api/v3", true},
		{"plain http", "http://ghe.example/api/v3", false},
		{"user and password", "https://someone:hunter2@ghe.example/api/v3", false},
		{"loopback http", "http://127.0.0.1:8080", false},
		{"control character", "https://ghe.example/\x1b[2K", false},
		{"not a URL", "://nope", false},
	} {
		for _, unchecked := range []bool{false, true} {
			t.Run(c.name, func(t *testing.T) {
				t.Setenv("NIWA_GITHUB_API_URL", c.url)
				home := t.TempDir()
				f := newStubReleaseForge()
				rel, err := releaseCheckAndPut(context.Background(), releaseCheck{
					Forge: f, Home: home, Root: "/ws", Instance: "inst", Created: created,
					Item: item, Commit: stubItemCommit, CloneURL: "https://github.com/o/app", Proof: "7", Unchecked: unchecked,
				})
				if c.ok {
					if err != nil || rel.APIBase != c.url {
						t.Fatalf("got %+v, %v; want a release recording api_base %q", rel, err, c.url)
					}
					return
				}
				var rr refusalReasoner
				if !errors.As(err, &rr) || rr.RefusalReason() != "release-api-url-invalid" {
					t.Fatalf("refusal %v, want word release-api-url-invalid", err)
				}
				msg := err.Error()
				if !strings.Contains(msg, "NIWA_GITHUB_API_URL") || !strings.Contains(msg, "nothing was recorded") {
					t.Errorf("refusal %q doesn't name the variable and say nothing was recorded", msg)
				}
				if strings.Contains(msg, "hunter2") || strings.ContainsRune(msg, '\x1b') {
					t.Errorf("refusal %q repeats the value", msg)
				}
				if f.calls != 0 {
					t.Errorf("the forge was asked %d times", f.calls)
				}
				if _, err := os.Stat(release.FilePath(home, "/ws", "inst")); !os.IsNotExist(err) {
					t.Errorf("a refused release wrote the release file: %v", err)
				}
			})
		}
	}
}
