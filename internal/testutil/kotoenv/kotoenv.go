// Package kotoenv keeps the calling shell's koto session settings away from
// the koto processes niwa's tests start. koto takes its session backend from
// the environment ahead of any config file, so a temporary HOME or KOTO_HOME
// alone doesn't keep a test's koto off a backend the shell names.
package kotoenv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// prefix starts the name of every variable koto reads a session setting from,
// KOTO_SESSION_BACKEND, KOTO_SESSION_CLOUD_BUCKET and the credentials among
// them.
const prefix = "KOTO_SESSION_"

// Clear unsets every koto session setting in the process environment. A
// TestMain calls it before anything copies the environment, so whatever the
// tests start inherits none. A test that wants one sets it with t.Setenv.
func Clear() error {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if err := os.Unsetenv(name); err != nil {
			return fmt.Errorf("unsetting %s: %w", name, err)
		}
	}
	return nil
}

// guardScript stands before the koto it is given (%[1]s, quoted for the
// shell). When it sees either variable it writes the call to its log
// (%[2]s) and exits without starting koto. It logs names, never values.
const guardScript = `#!/bin/sh
saw=
[ -z "${KOTO_SESSION_BACKEND+x}" ] || saw="$saw KOTO_SESSION_BACKEND"
[ -z "${KOTO_SESSION_CLOUD_BUCKET+x}" ] || saw="$saw KOTO_SESSION_CLOUD_BUCKET"
if [ -n "$saw" ]; then
	echo "koto $* (in $PWD) saw$saw" >> %[2]s
	echo "koto: not started, a test passed it$saw" >&2
	exit 97
fi
exec %[1]s "$@"
`

// Guard puts a wrapper first on PATH, in dir, for the koto PATH resolves to.
// The wrapper runs that koto, unless KOTO_SESSION_BACKEND or
// KOTO_SESSION_CLOUD_BUCKET is set. leaks returns the calls it refused, one a
// line, for TestMain to fail the run on: a test can ignore koto's exit code.
// With no koto on PATH it adds nothing, so a test that skips without koto
// still skips.
//
// A test that replaces PATH, puts a koto of its own ahead on it or starts one
// by its path isn't guarded. Nor is anything where no koto is installed, as in
// CI: there the TestKotoSeesNoCallerSessionBackend tests, which bring a
// stand-in, are what fails when a caller's setting gets through.
func Guard(dir string) (leaks func() string, err error) {
	koto, err := exec.LookPath("koto")
	if err != nil {
		return func() string { return "" }, nil
	}
	if koto, err = filepath.Abs(koto); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	log := filepath.Join(dir, "leaks.log")
	script := fmt.Sprintf(guardScript, shellQuote(koto), shellQuote(log))
	if err := os.WriteFile(filepath.Join(dir, "koto"), []byte(script), 0o755); err != nil {
		return nil, err
	}
	if err := os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return nil, err
	}
	return func() string {
		b, err := os.ReadFile(log)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Sprintf("reading %s: %v\n", log, err)
		}
		return string(b)
	}, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
