// Package installscript tests install.sh, the script at the root of the
// repository that people pipe into a shell to install niwa.
//
// Every test runs the real script with a stand-in curl first on PATH, a
// throwaway home and, where it sets one, a made-up token, so nothing here
// reaches the network or the niwa installed on this machine.
package installscript

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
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
	releasesURL = "https://github.com/tsukumogami/niwa/releases/"
	latestURL   = releasesURL + "latest"
	downloadURL = releasesURL + "download/" + releaseTag + "/"
	niwaPayload = "a stand-in for the niwa binary\n"
	binaryName  = "niwa-" + runtime.GOOS + "-" + runtime.GOARCH

	// fakeToken has the shape of a GitHub token and is not one.
	fakeToken = "ghp_madeUpForThisTest0000000000000000000"

	// curlFailure is what the stand-in prints when told to fail, in curl's
	// own words for an HTTP error under -f.
	curlFailure = "curl: (22) The requested URL returned error: 403"
)

// standInHead starts every stand-in. Asked --stand-in, it only says that it is
// one, which is how checkStandIns knows it runs.
const standInHead = `#!/bin/sh
if [ "$*" = --stand-in ]; then echo stand-in; exit 0; fi
`

// curlStandIn records each call in its own directory under $CURL_RECORD: the
// arguments, one per line, and the config when --config - names standard
// input. The script passes no config; TestTokenIsNotUsed looks for a token in
// one. Like curl, the stand-in leaves standard input alone otherwise.
//
// It answers the three requests the script makes and refuses every other.
// The lookup ends at the address in $CURL_LATEST. A newer release comes out
// right after the first lookup: a second one would end there, and so would a
// download through releases/latest, which is refused.
//
// $CURL_FAIL names the request that fails: lookup, binary or checksums.txt.
// $CURL_CUT cuts the binary short, and is curl's exit code for it.
// $INTERRUPT=curl:TERM ends the script with that signal during the binary's
// download; cpStandIn does the same for cp.
const curlStandIn = standInHead + `n=1
while ! mkdir "$CURL_RECORD/$n" 2>/dev/null; do n=$((n + 1)); done
call="$CURL_RECORD/$n"
out= url= prev= format=
: > "$call/args"
for arg in "$@"; do
    printf '%s\n' "$arg" >> "$call/args"
    case "$prev" in
        -o) out=$arg ;;
        -w) format=$arg ;;
        --config) [ "$arg" = - ] && cat > "$call/config" ;;
    esac
    case "$arg" in https://*) url=$arg ;; esac
    prev=$arg
done
fail_if() {
    if [ "${CURL_FAIL:-}" = "$1" ]; then
        echo "` + curlFailure + `" >&2
        exit 22
    fi
}
case "$url" in
    ` + latestURL + `)
        fail_if lookup
        [ "$format" = '%{url_effective}' ] || { echo "stand-in curl: the lookup doesn't ask where it ended" >&2; exit 99; }
        if mkdir "$CURL_RECORD/looked-up" 2>/dev/null; then
            printf '%s' "$CURL_LATEST"
        else
            printf '%s' "` + releasesURL + `tag/v9.9.10"
        fi
        ;;
    ` + downloadURL + `checksums.txt)
        fail_if checksums.txt
        cat "$CURL_FIXTURES/checksums.txt" > "$out"
        ;;
    ` + downloadURL + `niwa-*)
        fail_if binary
        if [ -n "${CURL_CUT:-}" ]; then
            head -c 10 "$CURL_FIXTURES/niwa" > "$out"
            [ "$CURL_CUT" = 0 ] || echo "curl: ($CURL_CUT) transfer closed with 21 bytes remaining to read" >&2
            exit "$CURL_CUT"
        fi
        cat "$CURL_FIXTURES/niwa" > "$out"
        case "${INTERRUPT:-}" in curl:*) kill -s "${INTERRUPT#curl:}" "$PPID" ;; esac
        ;;
    *) echo "stand-in curl: unexpected request $url" >&2; exit 99 ;;
esac
`

// cpStandIn is a copy that stops half way, as on a full disk.
const cpStandIn = standInHead + `for arg in "$@"; do from=$to to=$arg; done
[ -d "$to" ] && to="$to/${from##*/}"
head -c 10 "$from" > "$to"
case "${INTERRUPT:-}" in cp:*) kill -s "${INTERRUPT#cp:}" "$PPID"; exit 0 ;; esac
echo "cp: $to: No space left on device" >&2
exit 1
`

// mvStandIn records its arguments and the file it is about to replace, then
// does what it was asked. It needs options.installed, which puts that file
// there.
const mvStandIn = standInHead + `printf '%s\n' "$@" >> "$CURL_RECORD/mv"
cat "$HOME/.niwa/bin/niwa" > "$CURL_RECORD/replaced"
exec /bin/mv "$@"
`

// standIns is the directory that comes first on the script's PATH. Its
// subdirectories cp and mv hold the stand-ins only some tests want, and
// no-checksum-tool every program the script needs but sha256sum and shasum.
var standIns string

// TestMain writes the stand-ins once, before any test starts a shell. Written
// by each parallel test, one could be busy when a shell ran it: a process
// another test was starting would still hold it open for writing.
func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "installscript")
		if err == nil {
			defer os.RemoveAll(dir)
			err = errors.Join(
				os.WriteFile(filepath.Join(dir, "curl"), []byte(curlStandIn), 0o755),
				os.Mkdir(filepath.Join(dir, "cp"), 0o755),
				os.WriteFile(filepath.Join(dir, "cp", "cp"), []byte(cpStandIn), 0o755),
				os.Mkdir(filepath.Join(dir, "mv"), 0o755),
				os.WriteFile(filepath.Join(dir, "mv", "mv"), []byte(mvStandIn), 0o755),
				linkTools(filepath.Join(dir, "no-checksum-tool")),
			)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		standIns = dir
		return m.Run()
	}())
}

// linkTools fills dir with links to the programs the script and the stand-in
// curl run, leaving out the ones that compute a checksum.
func linkTools(dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"awk", "basename", "cat", "chmod", "cp", "grep", "head", "mkdir", "mktemp", "mv", "rm", "tr", "uname"} {
		path, err := exec.LookPath(name)
		if err != nil {
			return err
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// skipIfBuiltIn skips a shell that runs a program of its own by that name
// whatever PATH says, as some builds of busybox do.
func skipIfBuiltIn(t *testing.T, shell []string, program string) {
	t.Helper()
	cmd := exec.Command(shell[0], append(shell[1:len(shell):len(shell)], "-c", "command -v "+program)...)
	cmd.Env = []string{"PATH=" + t.TempDir()}
	if cmd.Run() == nil {
		t.Skipf("this shell has its own %s", program)
	}
}

// curlCall is one recorded call of the stand-in.
type curlCall struct {
	args   []string
	config string
}

// url returns the call's last argument, where the script puts the URL.
func (c curlCall) url() string { return c.args[len(c.args)-1] }

type result struct {
	exit           int
	stdout, stderr string
	home, record   string
	calls          []curlCall
	// before and after are the home folder's files around the run, and
	// leftovers what the script left in the folder $TMPDIR names. On macOS
	// mktemp -d makes the script's temporary folder elsewhere, so only a run
	// on Linux shows one left behind.
	before, after map[string]string
	leftovers     []string
}

type options struct {
	// env holds the variables the case adds: GITHUB_TOKEN, or CURL_FAIL,
	// CURL_CUT and INTERRUPT, which steer the stand-ins (see curlStandIn).
	env []string
	// piped gives the script to the shell on standard input, as
	// "curl ... | sh" does, instead of by name.
	piped bool
	// suffix is added to the end of a piped script.
	suffix string
	// installed puts an older niwa, its env file and some shell files in the
	// home folder first. The shell files don't load the env file yet.
	installed bool
	// latest is the address the lookup ends at; the release's when empty.
	latest string
	// sums is the content of checksums.txt; a line for each platform when
	// empty.
	sums string
	// standIn names a further stand-in to put on PATH: cp or mv.
	standIn string
	// noChecksumTool leaves sha256sum and shasum off PATH.
	noChecksumTool bool
	// folder is a path in the home folder to make a folder at, where the
	// script wants to write a file.
	folder string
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

// oldFiles is a home folder with an older niwa in it.
var oldFiles = map[string]string{
	".niwa/bin/niwa": "an older niwa\n",
	".niwa/env":      "# an older env file\n",
	".bashrc":        "# a .bashrc\n",
	".bash_profile":  "# a .bash_profile\n",
	".zshenv":        "# a .zshenv\n",
}

// tree returns every file and folder below root with its mode and content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		var content []byte
		if info.Mode().IsRegular() {
			if content, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		name, err := filepath.Rel(root, path)
		found[name] = fmt.Sprintf("%v %q", info.Mode(), content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// checkStandIns ends the test before the script starts unless each program of
// want is, in the shell, folder and environment the script gets, the file want
// names, and runs. A shell passes over a program it can't run and takes the
// next one on PATH, and the next curl is the real one.
func checkStandIns(ctx context.Context, t *testing.T, shell []string, dir string, env []string, want map[string]string) {
	t.Helper()
	const ask = `found=$(command -v "$1"); echo "$found"; [ "$found" = "$2" ] && "$2" --stand-in`
	for program, path := range want {
		cmd := exec.CommandContext(ctx, shell[0], append(shell[1:len(shell):len(shell)], "-c", ask, "ask", program, path)...)
		cmd.Dir, cmd.Env = dir, env
		if got, err := cmd.CombinedOutput(); err != nil || string(got) != path+"\nstand-in\n" {
			t.Fatalf("the script was not started: %s has to be the stand-in %s and has to run, but the shell says %q (%v)", program, path, got, err)
		}
	}
}

// runInstaller runs install.sh in the shell with the stand-ins on PATH. It
// starts the script only when checkStandIns finds them there, and ends the test
// when the script made a request the stand-in curl didn't record.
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
	if opts.sums != "" {
		sums.Reset()
		sums.WriteString(opts.sums)
	}
	write(t, filepath.Join(fixtures, "checksums.txt"), sums.String())

	if opts.installed {
		if err := os.MkdirAll(filepath.Join(home, ".niwa", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, content := range oldFiles {
			write(t, filepath.Join(home, name), content)
		}
		if err := os.Chmod(filepath.Join(home, ".niwa", "bin", "niwa"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if opts.folder != "" {
		if err := os.MkdirAll(filepath.Join(home, opts.folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	latest := opts.latest
	if latest == "" {
		latest = releasesURL + "tag/" + releaseTag
	}
	wantStandIns := map[string]string{"curl": filepath.Join(standIns, "curl")}
	path := standIns + string(os.PathListSeparator) + os.Getenv("PATH")
	if opts.noChecksumTool {
		path = standIns + string(os.PathListSeparator) + filepath.Join(standIns, "no-checksum-tool")
	}
	if opts.standIn != "" {
		path = filepath.Join(standIns, opts.standIn) + string(os.PathListSeparator) + path
		wantStandIns[opts.standIn] = filepath.Join(standIns, opts.standIn, opts.standIn)
	}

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
		stdin = bytes.NewReader(append(content, opts.suffix...))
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
		"PATH=" + path,
		"TMPDIR=" + tmp,
		"CURL_RECORD=" + record,
		"CURL_FIXTURES=" + fixtures,
		"CURL_LATEST=" + latest,
		// Were the stand-in ever missed, a real curl would reach nothing.
		"https_proxy=http://127.0.0.1:1",
	}
	if !opts.noSHELL {
		cmd.Env = append(cmd.Env, "SHELL=/bin/bash")
	}
	cmd.Env = append(cmd.Env, opts.env...)
	checkStandIns(ctx, t, shell, cmd.Dir, cmd.Env, wantStandIns)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	res := result{home: home, record: record, before: tree(t, home)}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || ctx.Err() != nil {
			t.Fatalf("running the script: %v\nstderr: %s", err, stderr.String())
		}
		res.exit = exit.ExitCode()
	}
	res.stdout, res.stderr = stdout.String(), stderr.String()
	res.after = tree(t, home)
	for name := range tree(t, tmp) {
		res.leftovers = append(res.leftovers, name)
	}

	for n := 1; ; n++ {
		call := filepath.Join(record, fmt.Sprint(n))
		args, err := os.ReadFile(filepath.Join(call, "args"))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		config, err := os.ReadFile(filepath.Join(call, "config"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		res.calls = append(res.calls, curlCall{
			args:   strings.Split(strings.TrimSuffix(string(args), "\n"), "\n"),
			config: string(config),
		})
	}
	// Every run asks for the version, unless it is refused before that, and one
	// that checks the checksum has downloaded both files.
	requests := 1
	if opts.noChecksumTool {
		requests = 0
	} else if strings.Contains(res.stdout, "Verifying checksum") {
		requests = 3
	}
	if len(res.calls) < requests {
		t.Fatalf("the stand-in curl recorded %d requests, want at least %d: something else answered\nstdout: %s\nstderr: %s", len(res.calls), requests, res.stdout, res.stderr)
	}
	return res
}

// checkInstalled checks the script succeeded, what it installed and says it
// installed, and where it downloaded it from.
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
	if want := "niwa " + releaseTag + " installed to " + installed + "\n"; !strings.Contains(res.stdout, want) {
		t.Errorf("stdout is %q, want a line %q", res.stdout, want)
	}
	if res.leftovers != nil {
		t.Errorf("the script left %q in the temporary folder", res.leftovers)
	}
	if entries, err := os.ReadDir(filepath.Dir(installed)); err != nil || len(entries) != 1 {
		t.Errorf("the install folder holds %v (%v), want only niwa", entries, err)
	}
	// Everything downloaded comes from this repository's own releases, the
	// binary is the one for this machine, and one lookup decides the release
	// of both files, though a newer one is out by the time they're asked for.
	want := []string{latestURL, downloadURL + binaryName, downloadURL + "checksums.txt"}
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

// TestInstallMakesNoAPICall covers the limit GitHub's API puts on the
// requests of one address, which a shared network can use up.
func TestInstallMakesNoAPICall(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		forms(t, func(t *testing.T, piped bool) {
			res := runInstaller(t, shell, options{piped: piped})
			for _, call := range res.calls {
				if strings.Contains(call.url(), "api.github.com") {
					t.Errorf("the script asked %s", call.url())
				}
			}
			checkInstalled(t, res)
		})
	})
}

func TestInstallOverAnOlderNiwa(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		forms(t, func(t *testing.T, piped bool) {
			checkInstalled(t, runInstaller(t, shell, options{piped: piped, installed: true}))
		})
	})
}

// TestTokenIsNotUsed covers GITHUB_TOKEN, which the script has no use for:
// the requests are the same with and without it, and it shows up nowhere.
func TestTokenIsNotUsed(t *testing.T) {
	for name, env := range map[string][]string{
		"unset": nil,
		"empty": {"GITHUB_TOKEN="},
		"set":   {"GITHUB_TOKEN=" + fakeToken},
	} {
		t.Run(name, func(t *testing.T) {
			eachShell(t, func(t *testing.T, shell []string) {
				forms(t, func(t *testing.T, piped bool) {
					res := runInstaller(t, shell, options{piped: piped, env: env})
					checkInstalled(t, res)
					for _, call := range res.calls {
						for _, arg := range call.args {
							if slices.Contains([]string{"-H", "--header", "-K", "--config", "-u", "--user"}, arg) {
								t.Errorf("a request carries more than its address: %q", call.args)
							}
						}
						if strings.Contains(strings.Join(call.args, "\n")+call.config, fakeToken) {
							t.Errorf("curl was given the token: %+v", call)
						}
					}
					if strings.Contains(res.stdout+res.stderr, fakeToken) {
						t.Errorf("the script printed the token\nstdout: %s\nstderr: %s", res.stdout, res.stderr)
					}
				})
			})
		})
	}
}

// TestFailureLeavesEverythingAsItWas covers each step that can fail before
// the new binary is in place, without niwa on the machine and with an older
// one.
func TestFailureLeavesEverythingAsItWas(t *testing.T) {
	const (
		noVersion = "Error: could not learn the newest version of niwa"
		noTag     = noVersion + ": the address GitHub gave names no version; a network's login page can cause this"
		noBinary  = "Error: could not download " + binaryName + " of niwa " + releaseTag
		wrongSum  = "Error: wrong checksum for " + binaryName + " of niwa " + releaseTag +
			"; run the installer again, and if it happens again, report it at https://github.com/tsukumogami/niwa/issues"
		noLine      = "Error: checksums.txt of niwa " + releaseTag + " has no line for " + binaryName
		noChecksums = "Error: could not download checksums.txt of niwa " + releaseTag
	)
	for name, c := range map[string]struct {
		opts options
		// calls is how many requests the script makes before it stops.
		calls int
		want  string
	}{
		"the lookup fails":                                 {options{env: []string{"CURL_FAIL=lookup"}}, 1, noVersion},
		"the lookup names no release":                      {options{latest: "https://github.com/tsukumogami/niwa/releases"}, 1, noTag},
		"the lookup ends somewhere else":                   {options{latest: "https://login.example.com/?next=niwa"}, 1, noTag},
		"the tag is not a version":                         {options{latest: releasesURL + "tag/nightly"}, 1, noTag},
		"the tag has a part missing":                       {options{latest: releasesURL + "tag/v9.9"}, 1, noTag},
		"the tag holds a path":                             {options{latest: releasesURL + "tag/v9.9.9/../v1.0.0"}, 1, noTag},
		"the binary's download fails":                      {options{env: []string{"CURL_FAIL=binary"}}, 2, noBinary},
		"the binary is cut short":                          {options{env: []string{"CURL_CUT=18"}}, 2, noBinary},
		"the binary is cut short and curl does not notice": {options{env: []string{"CURL_CUT=0"}}, 3, wrongSum},
		"the download of checksums.txt fails":              {options{env: []string{"CURL_FAIL=checksums.txt"}}, 3, noChecksums},
		"checksums.txt has no line for the binary": {
			options{sums: fmt.Sprintf("%x  other-%s\n", sha256.Sum256([]byte(niwaPayload)), binaryName)}, 3, noLine,
		},
		"the checksum is wrong": {options{checksummed: "some other file\n"}, 3, wrongSum},
	} {
		t.Run(name, func(t *testing.T) {
			eachShell(t, func(t *testing.T, shell []string) {
				forms(t, func(t *testing.T, piped bool) {
					for _, installed := range []bool{false, true} {
						opts := c.opts
						opts.piped, opts.installed = piped, installed
						res := runInstaller(t, shell, opts)
						if res.exit != 1 {
							t.Errorf("exit %d, want 1", res.exit)
						}
						if want := c.want + ". Nothing was installed.\n"; !strings.HasSuffix(res.stderr, want) {
							t.Errorf("stderr is %q, want it to end with %q", res.stderr, want)
						}
						if len(res.calls) != c.calls {
							t.Errorf("curl ran %d times, want %d", len(res.calls), c.calls)
						}
						checkUntouched(t, res)
					}
				})
			})
		})
	}
}

// checkUntouched checks the home folder is as it was before the script ran,
// and nothing is left where leftovers looks.
func checkUntouched(t *testing.T, res result) {
	t.Helper()
	if !maps.Equal(res.after, res.before) {
		t.Errorf("the home folder was %q and is now %q", res.before, res.after)
	}
	if res.leftovers != nil {
		t.Errorf("the script left %q in the temporary folder", res.leftovers)
	}
}

// TestInterruptedInstallLeavesEverythingAsItWas ends the script while it
// downloads, and while it copies the new binary into the install folder.
func TestInterruptedInstallLeavesEverythingAsItWas(t *testing.T) {
	for _, during := range []string{"curl", "cp"} {
		for _, signal := range []string{"HUP", "INT", "TERM"} {
			t.Run(during+" "+signal, func(t *testing.T) {
				eachShell(t, func(t *testing.T, shell []string) {
					// The failing cp only where the signal comes during the copy: in
					// the download cases it would end a script that ignores the signal.
					standIn := ""
					if during == "cp" {
						skipIfBuiltIn(t, shell, "cp")
						standIn = "cp"
					}
					forms(t, func(t *testing.T, piped bool) {
						res := runInstaller(t, shell, options{piped: piped, installed: true, standIn: standIn, env: []string{"INTERRUPT=" + during + ":" + signal}})
						if res.exit == 0 {
							t.Error("exit 0, want a failure")
						}
						if strings.Contains(res.stdout, "installed to") {
							t.Errorf("the script went on after the signal: %s", res.stdout)
						}
						checkUntouched(t, res)
					})
				})
			})
		}
	}
}

func TestNoChecksumToolIsRefusedBeforeAnyDownload(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		skipIfBuiltIn(t, shell, "sha256sum")
		forms(t, func(t *testing.T, piped bool) {
			for _, installed := range []bool{false, true} {
				res := runInstaller(t, shell, options{piped: piped, installed: installed, noChecksumTool: true})
				if res.exit != 1 {
					t.Errorf("exit %d, want 1", res.exit)
				}
				want := "Error: sha256sum or shasum is needed to check the download; install coreutils (sha256sum) or perl (shasum). Nothing was installed.\n"
				if res.stderr != want {
					t.Errorf("stderr is %q, want %q", res.stderr, want)
				}
				if res.calls != nil {
					t.Errorf("curl ran: %+v", res.calls)
				}
				checkUntouched(t, res)
			}
		})
	})
}

// TestFileThatCannotBeWrittenAfterTheInstall covers the steps after the new
// binary is in place: the script says so, and which file is missing.
func TestFileThatCannotBeWrittenAfterTheInstall(t *testing.T) {
	for _, file := range []string{".niwa/env", ".bash_profile"} {
		t.Run(file, func(t *testing.T) {
			eachShell(t, func(t *testing.T, shell []string) {
				forms(t, func(t *testing.T, piped bool) {
					res := runInstaller(t, shell, options{piped: piped, folder: file})
					if res.exit != 1 {
						t.Errorf("exit %d, want 1", res.exit)
					}
					installed := filepath.Join(res.home, ".niwa", "bin", "niwa")
					want := "Error: niwa " + releaseTag + " is installed at " + installed + ", but " + filepath.Join(res.home, file) + " could not be written.\n"
					if !strings.HasSuffix(res.stderr, want) {
						t.Errorf("stderr is %q, want it to end with %q", res.stderr, want)
					}
					if got, err := os.ReadFile(installed); err != nil || string(got) != niwaPayload {
						t.Errorf("installed %q (%v), want the downloaded file", got, err)
					}
					if res.leftovers != nil {
						t.Errorf("the script left %q in the temporary folder", res.leftovers)
					}
				})
			})
		})
	}
}

// TestRequestsStayOnHTTPS checks no redirect can lead a request to plain http.
func TestRequestsStayOnHTTPS(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		res := runInstaller(t, shell, options{})
		checkInstalled(t, res)
		for _, call := range res.calls {
			at := slices.Index(call.args, "--proto")
			if at < 0 || call.args[at+1] != "=https" {
				t.Errorf("a request isn't limited to https: %q", call.args)
			}
		}
	})
}

// TestCopyThatStopsHalfWay covers the one step that writes into the install
// folder before the new binary is whole.
func TestCopyThatStopsHalfWay(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		skipIfBuiltIn(t, shell, "cp")
		forms(t, func(t *testing.T, piped bool) {
			res := runInstaller(t, shell, options{piped: piped, installed: true, standIn: "cp"})
			if res.exit != 1 {
				t.Errorf("exit %d, want 1", res.exit)
			}
			want := "Error: could not write to " + filepath.Join(res.home, ".niwa", "bin") + ". Nothing was installed.\n"
			if !strings.HasSuffix(res.stderr, want) {
				t.Errorf("stderr is %q, want it to end with %q", res.stderr, want)
			}
			checkUntouched(t, res)

			res = runInstaller(t, shell, options{piped: piped, standIn: "cp"})
			if res.exit != 1 {
				t.Errorf("without niwa: exit %d, want 1", res.exit)
			}
			for name, file := range res.after {
				if !strings.HasPrefix(file, "d") {
					t.Errorf("the script left %s behind: %s", name, file)
				}
			}
		})
	})
}

// TestNewBinaryTakesTheOldOnesPlaceInOneStep checks the last step is a rename
// inside the install folder. From another folder, which can be on another
// filesystem, mv would copy, and an interruption would leave part of a file.
func TestNewBinaryTakesTheOldOnesPlaceInOneStep(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		skipIfBuiltIn(t, shell, "mv")
		forms(t, func(t *testing.T, piped bool) {
			res := runInstaller(t, shell, options{piped: piped, installed: true, standIn: "mv"})
			checkInstalled(t, res)
			args, err := os.ReadFile(filepath.Join(res.record, "mv"))
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(res.home, ".niwa", "bin") + "/"
			words := strings.Split(strings.TrimSuffix(string(args), "\n"), "\n")
			if len(words) != 3 || words[0] != "-f" || !strings.HasPrefix(words[1], bin) || words[2] != bin+"niwa" {
				t.Errorf("mv ran with %q, want -f, a file below %s and %sniwa", words, bin, bin)
			}
			replaced, err := os.ReadFile(filepath.Join(res.record, "replaced"))
			if err != nil {
				t.Fatal(err)
			}
			if want := oldFiles[".niwa/bin/niwa"]; string(replaced) != want {
				t.Errorf("right before the rename niwa was %q, want the old one, %q", replaced, want)
			}
		})
	})
}

// TestPipedScriptKeepsItsStandardInput covers "curl ... | sh", where the
// script is the shell's standard input. A command in the script that read it
// would swallow whatever of the script the shell hasn't read yet. The padding
// puts the last command past any block a shell reads ahead.
func TestPipedScriptKeepsItsStandardInput(t *testing.T) {
	const reached = "the shell read the script to its end"
	suffix := strings.Repeat("# padding\n", 20000) + "echo '" + reached + "'\n"
	eachShell(t, func(t *testing.T, shell []string) {
		res := runInstaller(t, shell, options{piped: true, suffix: suffix})
		checkInstalled(t, res)
		if !strings.HasSuffix(res.stdout, reached+"\n") {
			t.Errorf("the end of the script never ran\nstdout: %s\nstderr: %s", res.stdout, res.stderr)
		}
	})
}
