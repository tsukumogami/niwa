package watch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// privateDir is a directory the test user owns, mode 0755, outside any
// workspace.
func privateDir(t *testing.T) string {
	t.Helper()
	// Resolve the temp dir's symlinks (macOS's /var is /private/var) so a
	// recorded real path matches what CheckBinary resolves.
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCheckNoControl(t *testing.T) {
	// Format characters (Cf) too: a bidi override or a zero-width character
	// makes a value read as something it isn't. So do the line and paragraph
	// separators (Zl, Zp), which break a line in a terminal (#1619).
	for _, v := range []string{"a\nb", "a\x00b", "a\x1bb", "a\u009bb", "a\tb", "a\u202eb", "a\u200bb", "a\ufeffb", "a\u2028b", "a\u2029b"} {
		if CheckNoControl("X", v) == nil {
			t.Errorf("CheckNoControl(%q) passed", v)
		}
	}
	if err := CheckNoControl("X", "/usr/bin:/bin"); err != nil {
		t.Errorf("a plain value failed: %v", err)
	}
}

func TestCheckPathValue(t *testing.T) {
	uid := os.Getuid()
	ws := t.TempDir()
	good := privateDir(t)

	writable := privateDir(t)
	if err := os.Chmod(writable, 0o777); err != nil {
		t.Fatal(err)
	}
	groupWritable, gid := groupWritableDir(t)
	// A group with another member, whatever the host's own files say: a
	// user-private group is TestCheckPathValue_UserPrivateGroup's case.
	sharedGroupAccounts(t, gid)
	inside := filepath.Join(ws, "bin")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	linkToInside := filepath.Join(good, "link")
	if err := os.Symlink(inside, linkToInside); err != nil {
		t.Fatal(err)
	}

	if err := CheckPathValue("X", good, ws, uid); err != nil {
		t.Errorf("a good directory failed: %v", err)
	}
	if err := CheckPathValue("X", "/usr/bin", ws, uid); err != nil {
		t.Errorf("a root-owned directory failed: %v", err)
	}
	bad := map[string]string{
		"relative":          "bin",
		"empty":             "",
		"missing":           filepath.Join(good, "nope"),
		"world-writable":    writable,
		"group-writable":    groupWritable,
		"inside workspace":  inside,
		"link into ws":      linkToInside,
		"control character": good + "\n",
	}
	for name, v := range bad {
		t.Run(name, func(t *testing.T) {
			err := CheckPathValue("X", v, ws, uid)
			var ve *EnvValueError
			if !errors.As(err, &ve) || ve.Name != "X" {
				t.Errorf("CheckPathValue(%q) = %v, want an EnvValueError naming X", v, err)
			}
		})
	}
	// Owned by another user (neither you nor root): the test can't chown, so
	// it asks as another uid.
	if CheckPathValue("X", good, ws, uid+4242) == nil {
		t.Error("a path owned by someone else passed")
	}
}

func TestCheckEndpointValue(t *testing.T) {
	good := map[string]string{
		"NIWA_GITHUB_API_URL": "https://ghe.example.com/api/v3",
		"GH_HOST":             "ghe.example.com",
		"HTTPS_PROXY":         "http://proxy.example.com:3128",
		"HTTP_PROXY":          "http://proxy.example.com:3128",
		"NO_PROXY":            "localhost,.internal",
	}
	for name, v := range good {
		if err := CheckEndpointValue(name, v); err != nil {
			t.Errorf("%s=%q failed: %v", name, v, err)
		}
	}
	for _, v := range []string{"proxy.example.com:3128", "socks5://proxy.example.com:1080"} {
		if err := CheckEndpointValue("HTTPS_PROXY", v); err != nil {
			t.Errorf("HTTPS_PROXY=%q failed: %v", v, err)
		}
	}
	bad := []struct{ name, value string }{
		{"NIWA_GITHUB_API_URL", "http://ghe.example.com/api/v3"},
		{"NIWA_GITHUB_API_URL", "https://user:pw@ghe.example.com/api/v3"},
		{"NIWA_GITHUB_API_URL", "https://user@ghe.example.com"},
		{"NIWA_GITHUB_API_URL", "https://"},
		{"GH_HOST", "https://ghe.example.com"},
		{"GH_HOST", "ghe.example.com:8443"},
		{"GH_HOST", "user@ghe.example.com"},
		{"GH_HOST", "ghe.example.com/x"},
		{"GH_HOST", ""},
		{"GH_HOST", "-bad.example.com"},
		{"HTTPS_PROXY", "http://user:pw@proxy.example.com"},
		{"HTTP_PROXY", "http://user@proxy.example.com"},
		{"HTTPS_PROXY", "alice:s3cret@proxy.example.com:3128"},
		{"HTTP_PROXY", "alice@proxy.example.com"},
		{"HTTPS_PROXY", "http://proxy.example.com/@x"},
		{"HTTPS_PROXY", "http://"},
		{"NIWA_GITHUB_API_URL", "https://ghe.example.com/api/v3?access_token=x"},
		{"NIWA_GITHUB_API_URL", "https://ghe.example.com/api/v3?"},
		{"NIWA_GITHUB_API_URL", "https://ghe.example.com/api/v3#token"},
		{"HTTPS_PROXY", "http://proxy.example.com:3128?token=x"},
		{"HTTP_PROXY", "proxy.example.com:3128?"},
		{"HTTPS_PROXY", "http://proxy.example.com:3128/#token"},
		// A bare # opens an empty fragment that url.URL doesn't record (#1619).
		{"NIWA_GITHUB_API_URL", "https://ghe.example.com/api/v3#"},
		{"HTTPS_PROXY", "http://proxy.example.com:3128/#"},
		{"NIWA_GITHUB_API_URL", "https://ghe.example.com/api/v3\u202e"},
		{"NO_PROXY", "localhost\nevil"},
	}
	for _, tc := range bad {
		if CheckEndpointValue(tc.name, tc.value) == nil {
			t.Errorf("%s=%q passed", tc.name, tc.value)
		}
	}
}

// TestCheckScheduleEnv_DropsBadPathEntries: a PATH entry that fails the path
// check is dropped, not refused, and every other variable keeps its value.
func TestCheckScheduleEnv_DropsBadPathEntries(t *testing.T) {
	ws := t.TempDir()
	good := privateDir(t)
	writable := privateDir(t)
	if err := os.Chmod(writable, 0o777); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(ws, "bin")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	path := strings.Join([]string{good, "relative/bin", writable, inside, "/usr/bin"}, string(os.PathListSeparator))

	got, err := CheckScheduleEnv(map[string]string{
		"PATH":              path,
		"LANG":              "C.UTF-8",
		"CLAUDE_CONFIG_DIR": good,
		"GH_HOST":           "github.com",
	}, ws, os.Getuid())
	if err != nil {
		t.Fatalf("CheckScheduleEnv: %v", err)
	}
	if want := good + string(os.PathListSeparator) + "/usr/bin"; got.Values["PATH"] != want {
		t.Errorf("PATH = %q, want %q", got.Values["PATH"], want)
	}
	if len(got.Dropped) != 3 {
		t.Errorf("dropped %v, want the relative, writable and in-workspace entries", got.Dropped)
	}
	if got.Values["LANG"] != "C.UTF-8" || got.Values["CLAUDE_CONFIG_DIR"] != good || got.Values["GH_HOST"] != "github.com" {
		t.Errorf("values = %v", got.Values)
	}
}

// TestCheckScheduleEnv_ReportsByName: a path-valued variable other than PATH
// that fails is reported by name, as is an endpoint, a control character, a
// name outside the allowlist and a secret-looking name.
func TestCheckScheduleEnv_ReportsByName(t *testing.T) {
	ws := t.TempDir()
	writable := privateDir(t)
	if err := os.Chmod(writable, 0o777); err != nil {
		t.Fatal(err)
	}
	_, err := CheckScheduleEnv(map[string]string{
		"SSL_CERT_FILE":       writable,
		"GH_CONFIG_DIR":       "relative",
		"NIWA_GITHUB_API_URL": "http://ghe.example.com",
		"LANG":                "C\nX",
		"EDITOR":              "vi",
		"GITHUB_TOKEN":        "x",
	}, ws, os.Getuid())
	if err == nil {
		t.Fatal("bad values passed")
	}
	for _, name := range []string{"SSL_CERT_FILE", "GH_CONFIG_DIR", "NIWA_GITHUB_API_URL", "LANG", "EDITOR", "GITHUB_TOKEN"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error doesn't name %s:\n%v", name, err)
		}
	}
}

func TestSecretEnvName(t *testing.T) {
	for _, n := range []string{"GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY", "api_key", "DB_PASSWORD", "GIT_CREDENTIAL_HELPER"} {
		if !SecretEnvName(n) {
			t.Errorf("%s not seen as secret", n)
		}
	}
	for _, n := range CapturedEnvNames {
		if SecretEnvName(n) {
			t.Errorf("allowlisted %s seen as secret", n)
		}
	}
}

// TestCheckBinary checks a binary against its recorded real path, and the
// owner and mode rule (owned by the caller or root, not writable by another
// user) on the file and its directory. The recorded UID and Mode
// are not compared.
func TestCheckBinary(t *testing.T) {
	uid := os.Getuid()
	dir := privateDir(t)
	bin := filepath.Join(dir, "gh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(privateDir(t), "gh")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	rec := ScheduleBinary{Name: "gh", Path: link, RealPath: bin, UID: uid, Mode: 0o755}

	if err := CheckBinary(rec, link, uid); err != nil {
		t.Fatalf("a good binary failed: %v", err)
	}
	moved := rec
	moved.RealPath = filepath.Join(dir, "gh-old")
	if err := CheckBinary(moved, link, uid); err == nil || !strings.Contains(err.Error(), "now resolves to") {
		t.Errorf("a moved binary: %v", err)
	}
	if CheckBinary(rec, link, uid+4242) == nil {
		t.Error("a binary owned by someone else passed")
	}
	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	sharedGroupAccounts(t, groupOf(t, bin))
	if CheckBinary(rec, link, uid) == nil {
		t.Error("a binary writable by a shared group passed")
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := CheckBinary(rec, link, uid); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("a binary in a world-writable directory: %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if CheckBinary(rec, filepath.Join(dir, "missing"), uid) == nil {
		t.Error("a missing binary passed")
	}
}

// TestCheckBinary_NeedsARecordedRealPath: an entry with no real path fails
// instead of passing unchecked.
func TestCheckBinary_NeedsARecordedRealPath(t *testing.T) {
	dir := privateDir(t)
	bin := filepath.Join(dir, "gh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := CheckBinary(ScheduleBinary{Name: "gh", Path: bin}, bin, os.Getuid())
	if err == nil || !strings.Contains(err.Error(), "no recorded real path") {
		t.Errorf("an entry with no real path: %v", err)
	}
}
