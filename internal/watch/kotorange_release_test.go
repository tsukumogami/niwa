package watch

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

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
// otherwise the newest release tag in the file KOTO_TAGS_FILE names, which
// holds `git ls-remote --tags --refs` output for koto. With neither set the
// test skips: it never reads the network itself, so no suite run depends on
// koto publishing.
func newestKotoRelease(t *testing.T) string {
	t.Helper()
	if v := strings.TrimPrefix(strings.TrimSpace(os.Getenv("KOTO_NEWEST_RELEASE")), "v"); v != "" {
		return v
	}
	path := os.Getenv("KOTO_TAGS_FILE")
	if path == "" {
		t.Skip("KOTO_NEWEST_RELEASE and KOTO_TAGS_FILE are unset; the nightly koto-range workflow sets KOTO_TAGS_FILE")
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading koto's release tags: %v", err)
	}
	v, ok := newestReleaseTag(string(out))
	if !ok {
		t.Fatalf("no vX.Y.Z release tag in %s", path)
	}
	return v
}

// TestKotoRangeCoversNewestRelease fails when koto's newest release is outside
// [KotoMinVersion, KotoMaxVersion), so a koto release the document source
// would refuse can't go unnoticed (niwa#986).
//
// Where it runs: only in the nightly koto-range workflow
// (.github/workflows/koto-range.yml), which passes koto's tags in
// KOTO_TAGS_FILE. In every other run it skips, so pushes, pull requests and
// releases never depend on koto publishing. When the release is outside the
// range, the test writes its version to the file KOTO_RANGE_REPORT names, and
// the workflow opens or updates one issue naming it. Set
// KOTO_NEWEST_RELEASE=X.Y.Z to run the check locally.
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
	err := CheckKotoVersion(context.Background())
	if err == nil {
		return
	}
	if report := os.Getenv("KOTO_RANGE_REPORT"); report != "" {
		if werr := os.WriteFile(report, []byte(newest+"\n"), 0o644); werr != nil {
			t.Errorf("writing %s: %v", report, werr)
		}
	}
	t.Fatalf("koto's newest release %s is outside the supported range: %v", newest, err)
}
