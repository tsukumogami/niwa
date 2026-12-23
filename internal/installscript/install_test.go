// Package installscript tests install.sh, the script at the root of the
// repository that people pipe into a shell to install niwa.
//
// Every test runs the real script with a stand-in curl first on PATH and a
// throwaway home, so nothing here reaches the network or the niwa installed
// on this machine.
package installscript

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	releaseTag  = "v9.9.9"
	latestURL   = "https://api.github.com/repos/tsukumogami/niwa/releases/latest"
	downloadURL = "https://github.com/tsukumogami/niwa/releases/download/" + releaseTag + "/"
	niwaPayload = "a stand-in for the niwa binary\n"
)

// curlStandIn records each call's arguments, one per line, in its own
// directory under $CURL_RECORD, and answers anything shaped like the three
// requests the script makes; checkInstalled compares the exact URLs.
const curlStandIn = `#!/bin/sh
n=1
while ! mkdir "$CURL_RECORD/$n" 2>/dev/null; do n=$((n + 1)); done
call="$CURL_RECORD/$n"
out= url= prev=
: > "$call/args"
for arg in "$@"; do
    printf '%s\n' "$arg" >> "$call/args"
    case "$prev" in
        -o) out=$arg ;;
    esac
    case "$arg" in https://*) url=$arg ;; esac
    prev=$arg
done
case "$url" in
    */releases/latest)
        printf '{\n  "tag_name": "` + releaseTag + `",\n  "draft": false\n}\n'
        ;;
    */` + releaseTag + `/checksums.txt) cat "$CURL_FIXTURES/checksums.txt" > "$out" ;;
    */` + releaseTag + `/niwa-*) cat "$CURL_FIXTURES/niwa" > "$out" ;;
    *) echo "stand-in curl: unexpected request $url" >&2; exit 99 ;;
esac
`

// standIns is the directory that comes first on the script's PATH.
var standIns string

// TestMain writes the stand-in once, before any test starts a shell. Written
// by each parallel test, it could be busy when a shell ran it: a process
// another test was starting would still hold it open for writing.
func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "installscript")
		if err == nil {
			defer os.RemoveAll(dir)
			err = os.WriteFile(filepath.Join(dir, "curl"), []byte(curlStandIn), 0o755)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		standIns = dir
		return m.Run()
	}())
}

// curlCall is one recorded call of the stand-in.
type curlCall struct {
	args []string
}

// url returns the call's last argument, where the script puts the URL.
func (c curlCall) url() string { return c.args[len(c.args)-1] }

type result struct {
	exit           int
	stdout, stderr string
	home           string
	calls          []curlCall
}

type options struct {
	// piped gives the script to the shell on standard input, as
	// "curl ... | sh" does, instead of by name.
	piped bool
	// checksummed is the content the release's checksums are for; the
	// downloaded file itself when empty.
	checksummed string
	// noSHELL leaves $SHELL out of the environment, as in a container or CI;
	// bash then sets it itself, dash and busybox sh don't. It is /bin/bash
	// otherwise, whichever shell runs the script.
	noSHELL bool
}

// shells returns the command line of every shell on this machine that the
// script is meant to run in. sh is required: it is what the README names.
func shells(t *testing.T) map[string][]string {
	t.Helper()
	found := map[string][]string{}
	for name, argv := range map[string][]string{
		"sh":         {"sh"},
		"dash":       {"dash"},
		"bash":       {"bash"},
		"zsh":        {"zsh", "-f"},
		"busybox sh": {"busybox", "sh"},
	} {
		path, err := exec.LookPath(argv[0])
		if err != nil {
			if name == "sh" {
				t.Fatalf("no sh on PATH: %v", err)
			}
			t.Logf("not tested here, not installed: %s", name)
			continue
		}
		found[name] = append([]string{path}, argv[1:]...)
	}
	return found
}

func eachShell(t *testing.T, test func(t *testing.T, shell []string)) {
	for name, argv := range shells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, argv)
		})
	}
}

func forms(t *testing.T, test func(t *testing.T, piped bool)) {
	t.Run("run by name", func(t *testing.T) { test(t, false) })
	t.Run("piped into the shell", func(t *testing.T) { test(t, true) })
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runInstaller(t *testing.T, shell []string, opts options) result {
	t.Helper()
	script, err := filepath.Abs("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	dir := func(name string) string {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	home, record, fixtures, tmp := dir("home"), dir("record"), dir("fixtures"), dir("tmp")

	write(t, filepath.Join(fixtures, "niwa"), niwaPayload)
	checksummed := opts.checksummed
	if checksummed == "" {
		checksummed = niwaPayload
	}
	var sums strings.Builder
	for _, platform := range []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"} {
		fmt.Fprintf(&sums, "%x  niwa-%s\n", sha256.Sum256([]byte(checksummed)), platform)
	}
	write(t, filepath.Join(fixtures, "checksums.txt"), sums.String())

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	args := append([]string{}, shell[1:]...)
	var stdin *bytes.Reader
	if opts.piped {
		content, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		args = append(args, "-s")
		stdin = bytes.NewReader(content)
	} else {
		args = append(args, script)
	}
	cmd := exec.CommandContext(ctx, shell[0], args...)
	if stdin != nil {
		// Not an *os.File, so os/exec hands it over through a pipe.
		cmd.Stdin = stdin
	}
	cmd.Dir = home
	// The whole environment, so nothing set here (INSTALL_DIR, GITHUB_TOKEN)
	// can reach the script.
	cmd.Env = []string{
		"HOME=" + home,
		"PATH=" + standIns + string(os.PathListSeparator) + os.Getenv("PATH"),
		"TMPDIR=" + tmp,
		"CURL_RECORD=" + record,
		"CURL_FIXTURES=" + fixtures,
		// Were the stand-in ever missed, a real curl would reach nothing.
		"https_proxy=http://127.0.0.1:1",
	}
	if !opts.noSHELL {
		cmd.Env = append(cmd.Env, "SHELL=/bin/bash")
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	res := result{home: home}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || ctx.Err() != nil {
			t.Fatalf("running the script: %v\nstderr: %s", err, stderr.String())
		}
		res.exit = exit.ExitCode()
	}
	res.stdout, res.stderr = stdout.String(), stderr.String()

	for n := 1; ; n++ {
		call := filepath.Join(record, fmt.Sprint(n))
		args, err := os.ReadFile(filepath.Join(call, "args"))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		res.calls = append(res.calls, curlCall{
			args: strings.Split(strings.TrimSuffix(string(args), "\n"), "\n"),
		})
	}
	return res
}

// checkInstalled checks the script succeeded, what it installed, and where it
// downloaded it from.
func checkInstalled(t *testing.T, res result) {
	t.Helper()
	if res.exit != 0 {
		t.Fatalf("exit %d, want 0\nstdout: %s\nstderr: %s", res.exit, res.stdout, res.stderr)
	}
	installed := filepath.Join(res.home, ".niwa", "bin", "niwa")
	got, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != niwaPayload {
		t.Errorf("installed %q, want the downloaded file", got)
	}
	info, err := os.Stat(installed)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o100 == 0 {
		t.Errorf("the installed file isn't executable: %v", info.Mode())
	}
	env, err := os.ReadFile(filepath.Join(res.home, ".niwa", "env"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `export PATH="` + filepath.Dir(installed) + `:$PATH"`; !strings.Contains(string(env), want) {
		t.Errorf("the env file is %q, want a line %s", env, want)
	}
	// Everything downloaded comes from this repository's own releases, and
	// the binary is the one for this machine.
	want := []string{latestURL, downloadURL + "niwa-" + runtime.GOOS + "-" + runtime.GOARCH, downloadURL + "checksums.txt"}
	var urls []string
	for _, call := range res.calls {
		urls = append(urls, call.url())
	}
	if !slices.Equal(urls, want) {
		t.Fatalf("curl fetched %q, want %q", urls, want)
	}
}

func TestInstall(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		forms(t, func(t *testing.T, piped bool) {
			res := runInstaller(t, shell, options{piped: piped})
			checkInstalled(t, res)
			// The last file the script writes, with $SHELL bash and no rc files.
			profile, err := os.ReadFile(filepath.Join(res.home, ".bash_profile"))
			if err != nil {
				t.Fatal(err)
			}
			if want := `. "` + filepath.Join(res.home, ".niwa", "env") + `"` + "\n"; !strings.HasSuffix(string(profile), want) {
				t.Errorf(".bash_profile is %q, want it to end with %q", profile, want)
			}
		})
	})
}

func TestInstallWithoutSHELL(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		forms(t, func(t *testing.T, piped bool) {
			checkInstalled(t, runInstaller(t, shell, options{piped: piped, noSHELL: true}))
		})
	})
}

func TestWrongChecksumIsRefused(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		forms(t, func(t *testing.T, piped bool) {
			res := runInstaller(t, shell, options{piped: piped, checksummed: "some other file\n"})
			if res.exit == 0 {
				t.Errorf("exit 0, want a failure\nstdout: %s\nstderr: %s", res.stdout, res.stderr)
			}
			// The refusal is the checksum's, not an earlier step failing.
			if !strings.HasSuffix(res.stdout, "Verifying checksum...\n") {
				t.Errorf("the script didn't stop at the checksum\nstdout: %s\nstderr: %s", res.stdout, res.stderr)
			}
			for _, name := range []string{".niwa", ".bash_profile"} {
				if _, err := os.Stat(filepath.Join(res.home, name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the script left ~/%s behind: %v", name, err)
				}
			}
		})
	})
}
