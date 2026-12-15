package watch

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// kotoRepoURL is where koto's release tags are read from.
const kotoRepoURL = "https://github.com/tsukumogami/koto.git"

// releaseTagRef matches one `git ls-remote --tags --refs` line for a release
// tag, `<sha>\trefs/tags/vX.Y.Z`. A tag with a suffix (a pre-release) is not
// a release and doesn't match.
var releaseTagRef = regexp.MustCompile(`^[0-9a-f]+\trefs/tags/v(\d+\.\d+\.\d+)$`)

// newestReleaseTag returns the highest X.Y.Z among the release tags in
// `git ls-remote --tags --refs` output, and false when there is none.
func newestReleaseTag(lsRemote string) (string, bool) {
	var best [3]int
	var bestS string
	for _, line := range strings.Split(lsRemote, "\n") {
		m := releaseTagRef.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		v, ok := parseVersion("koto " + m[1])
		if !ok {
			continue
		}
		if bestS == "" || compareVersion(v, best) > 0 {
			best, bestS = v, m[1]
		}
	}
	return bestS, bestS != ""
}

func TestNewestReleaseTag(t *testing.T) {
	out := strings.Join([]string{
		"1111111111111111111111111111111111111111\trefs/tags/v0.5.0",
		"2222222222222222222222222222222222222222\trefs/tags/v0.51.0",
		"3333333333333333333333333333333333333333\trefs/tags/v0.50.0",
		"4444444444444444444444444444444444444444\trefs/tags/v0.52.0-rc.1",
		"5555555555555555555555555555555555555555\trefs/tags/latest",
		"6666666666666666666666666666666666666666\trefs/heads/v9.9.9",
		"",
	}, "\n")
	got, ok := newestReleaseTag(out)
	if !ok || got != "0.51.0" {
		t.Errorf("newestReleaseTag = %q, %v; want 0.51.0, true (numeric order, pre-releases and non-tags skipped)", got, ok)
	}
	if got, ok := newestReleaseTag("abc\trefs/tags/nightly\n"); ok {
		t.Errorf("newestReleaseTag with no release tag = %q, true; want false", got)
	}
}

// newestKotoRelease is koto's newest release for
// TestKotoRangeCoversNewestRelease: KOTO_NEWEST_RELEASE when it is set,
// otherwise read from koto's tags over the network, but only in CI outside a
// pull request. Anywhere else the test skips, so an ordinary `go test ./...`
// never reaches the network.
func newestKotoRelease(t *testing.T) string {
	t.Helper()
	if v := strings.TrimPrefix(strings.TrimSpace(os.Getenv("KOTO_NEWEST_RELEASE")), "v"); v != "" {
		return v
	}
	if os.Getenv("CI") == "" {
		t.Skip("not in CI and KOTO_NEWEST_RELEASE is unset; set it to koto's newest release to run this check")
	}
	switch ev := os.Getenv("GITHUB_EVENT_NAME"); ev {
	case "pull_request", "pull_request_target":
		t.Skipf("skipped on %s events: a koto release must not turn unrelated pull requests red; the check runs on pushes to main and on the release's dispatch", ev)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--tags", "--refs", kotoRepoURL)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("reading koto's release tags from %s: %v", kotoRepoURL, err)
	}
	v, ok := newestReleaseTag(string(out))
	if !ok {
		t.Fatalf("no vX.Y.Z release tag in %s", kotoRepoURL)
	}
	return v
}

// TestKotoRangeCoversNewestRelease fails when koto's newest release is outside
// [KotoMinVersion, KotoMaxVersion), so a koto release the document source
// would refuse can't go unnoticed (niwa#986).
//
// Where it runs: in the Tests workflow on a push to main and on the
// workflow_dispatch the release runs at its release commit, where the Test
// checks must be green, so a stale range can't be released. It skips on pull
// requests, which a koto release must not turn red, and outside CI. Set
// KOTO_NEWEST_RELEASE=X.Y.Z to run it anywhere without the network.
//
// When it fails: check the new koto's source, at its release tag, for where it
// keeps each of KotoStoreDeniedNames and any new trust or identity file under
// its home; update the list for anything that moved or was added, then raise
// KotoMaxVersion past the release.
func TestKotoRangeCoversNewestRelease(t *testing.T) {
	newest := newestKotoRelease(t)
	prev := KotoVersionFunc
	t.Cleanup(func() { KotoVersionFunc = prev })
	KotoVersionFunc = func(context.Context) (string, error) { return "koto " + newest, nil }
	if err := CheckKotoVersion(context.Background()); err != nil {
		t.Fatalf("koto's newest release %s is outside the supported range: %v", newest, err)
	}
}
