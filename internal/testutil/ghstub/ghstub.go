// Package ghstub keeps the developer's gh and their GitHub sign-in away from
// niwa's tests. niwa runs `gh auth token` whenever no token variable is set,
// so a test that goes through apply, init or a destroy starts whatever gh is
// installed.
package ghstub

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Variables carry a GitHub token or name gh's own configuration.
var Variables = []string{"GITHUB_TOKEN", "GH_TOKEN", "GH_CONFIG_DIR"}

// Log is the file in Install's directory the stand-in appends to.
const Log = "invocations.log"

// script stands in for gh. `gh auth token` gets what a gh nobody signed in to
// gives: nothing on standard output and exit code 1. Any other command is
// appended to a log beside the script, for TestMain to fail the run on, and
// fails too. The script locates the log through $0, so no path needs quoting.
const script = `#!/bin/sh
if [ "$*" = "auth token" ]; then
	echo "gh: not signed in (stubbed by TestMain)" >&2
	exit 1
fi
printf 'gh %s (cwd %s, HOME %s)\n' "$*" "$PWD" "$HOME" >> "$(dirname "$0")/` + Log + `"
echo "gh: stubbed by TestMain; tests must not run the real gh" >&2
exit 1
`

// Install puts the stand-in first on the process's PATH, in dir, and unsets
// Variables. A TestMain calls it before anything copies the environment, so
// whatever the tests start gets the stand-in and no token. A test that needs a
// token, or a gh that answers, sets it itself. calls returns the commands the
// stand-in logged, one a line: every one but `gh auth token`.
//
// A test that replaces PATH isn't covered.
func Install(dir string) (calls func() string, err error) {
	for _, name := range Variables {
		if err := os.Unsetenv(name); err != nil {
			return nil, fmt.Errorf("unsetting %s: %w", name, err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		return nil, err
	}
	if err := os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return nil, err
	}
	return func() string {
		b, err := os.ReadFile(filepath.Join(dir, Log))
		if err != nil && !os.IsNotExist(err) {
			return fmt.Sprintf("reading the gh stand-in's log: %v\n", err)
		}
		return string(b)
	}, nil
}

// RunAsDeveloper starts the calling test's binary again for that test alone,
// with the variable child set, from the environment of a developer who is
// signed in: a gh on PATH that prints a token, and Variables set. Both are
// planted. It returns the run's output, the calls that reached the planted gh,
// and the run's error.
func RunAsDeveloper(t *testing.T, child string) (out, reached string, err error) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "gh.log")
	planted := "#!/bin/sh\necho \"gh $*\" >> '" + log + "'\necho developers-token\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(planted), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), child+"=1",
		"GITHUB_TOKEN=developers-token", "GH_TOKEN=developers-token", "GH_CONFIG_DIR="+dir,
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	b, err := cmd.CombinedOutput()
	calls, readErr := os.ReadFile(log)
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	return string(b), string(calls), err
}
