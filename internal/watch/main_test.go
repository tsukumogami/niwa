package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/kotoenv"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// TestMain unsets the calling shell's koto session settings, then hands the
// test binary to livegate: when a live gate starts this binary as one of its
// helper processes, livegate does that job and exits without running any test.
func TestMain(m *testing.M) {
	if err := kotoenv.Clear(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(livegate.Main(kotoGuarded{m}))
}

// kotoGuarded runs the package's tests behind kotoenv's guard, and fails the
// run when one of them starts an installed koto with a session backend in its
// environment (niwa#1654).
type kotoGuarded struct{ m *testing.M }

func (g kotoGuarded) Run() int {
	dir, err := os.MkdirTemp("", "niwa-watch-koto-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating the koto guard directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	leaks, err := kotoenv.Guard(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "putting the koto guard on PATH: %v\n", err)
		return 1
	}
	if err := throwawayHome(dir); err != nil {
		fmt.Fprintf(os.Stderr, "giving the tests a home of their own: %v\n", err)
		return 1
	}
	code := g.m.Run()
	if got := leaks(); got != "" {
		fmt.Fprintf(os.Stderr, "FAIL: a test in this package started koto with a session backend in its environment:\n%s", got)
		return 1
	}
	return code
}

// throwawayHome points the home, configuration and state folders below dir, so
// no test reads or writes the developer's, and drops the variables that name a
// git configuration elsewhere. Some tests build niwa, so go's own folders are
// looked up first and kept.
func throwawayHome(dir string) error {
	for _, name := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		if err := os.Unsetenv(name); err != nil {
			return err
		}
	}
	env := map[string]string{
		"HOME":              filepath.Join(dir, "home"),
		"XDG_CONFIG_HOME":   filepath.Join(dir, "config"),
		"XDG_STATE_HOME":    filepath.Join(dir, "state"),
		"CLAUDE_CONFIG_DIR": "",
		"KOTO_HOME":         "",
	}
	out, err := exec.Command("go", "env", "-json", "GOCACHE", "GOMODCACHE", "GOPATH").Output()
	if err == nil {
		err = json.Unmarshal(out, &env)
	}
	if err != nil && !errors.Is(err, exec.ErrNotFound) {
		return err
	}
	for name, value := range env {
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}
	return os.Mkdir(env["HOME"], 0o700)
}
