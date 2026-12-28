// Package checkrun is how a check says it did not run. A check that can't do
// its work reports so by name, with one of five reasons, and never passes
// quietly. In CI that fails, unless the check and the reason are one of the
// declared pairs in compat/did-not-run.txt. A pair that stays declared once the
// check can do its work is a failure too, where the check can tell (Outdated).
package checkrun

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Condition is why a check did not run.
type Condition string

const (
	// NoEarlierRelease: no release among the commit's ancestors holds what
	// the check compares with.
	NoEarlierRelease Condition = "no-earlier-release"
	// ReleaseUnfetchable: the checkout can't say what the earlier releases
	// hold, because it has no release tags or not all of its history.
	ReleaseUnfetchable Condition = "release-unfetchable"
	// ToolMissing: a program the check runs isn't installed.
	ToolMissing Condition = "tool-missing"
	// NoPTY: the host gave no pseudo-terminal.
	NoPTY Condition = "no-pty"
	// SessionAbove: an agent session, or a process that could be one, is
	// above every program the check can start.
	SessionAbove Condition = "session-above"
)

// Conditions are the five reasons.
func Conditions() []Condition {
	return []Condition{NoEarlierRelease, ReleaseUnfetchable, ToolMissing, NoPTY, SessionAbove}
}

// Checks are the names a check reports itself under. Each says which part of
// a check didn't run: compatibility is the whole of compat/check's command of
// that name, compat-last-release its comparison with the last release alone,
// standing-terminal the library's tests that run a program at a terminal, and
// standing-alone the ones that run a program with no agent above it.
func Checks() []string {
	return []string{"compatibility", "compat-last-release", "formats-frozen", "standing-terminal", "standing-alone"}
}

// ListFile is the list of declared pairs, relative to the checkout's root.
// Each line is a check's name and a condition.
const ListFile = "compat/did-not-run.txt"

// Pair is a check that is allowed not to run in CI, and why.
type Pair struct {
	Check     string
	Condition Condition
}

// ReadList reads the declared pairs of the checkout at root.
func ReadList(root string) ([]Pair, error) {
	data, err := os.ReadFile(filepath.Join(root, ListFile))
	if err != nil {
		return nil, err
	}
	var pairs []Pair
	for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 2 || !slices.Contains(Checks(), f[0]) || !slices.Contains(Conditions(), Condition(f[1])) {
			return nil, fmt.Errorf("%s:%d: %q isn't a check's name and a condition", ListFile, i+1, line)
		}
		pairs = append(pairs, Pair{f[0], Condition(f[1])})
	}
	return pairs, nil
}

// Report prints that check did not run because of c, and returns an error
// when that is a failure: CI is set and the pair isn't declared in the
// checkout at root, or its list can't be read.
func Report(w io.Writer, root, check string, c Condition) error {
	fmt.Fprintf(w, "%s: did not run: %s\n", check, c)
	if os.Getenv("CI") == "" {
		return nil
	}
	pairs, err := ReadList(root)
	if err != nil {
		return fmt.Errorf("reading the declared cases: %w", err)
	}
	if !slices.Contains(pairs, Pair{check, c}) {
		return fmt.Errorf("%s did not run, which fails in CI: %q isn't declared in %s", check, check+" "+string(c), ListFile)
	}
	return nil
}

// Outdated returns an error when the checkout at root declares check with c, or
// its list can't be read. A check calls it once it knows c isn't so: the line
// would let the check go unmade later with nobody noticing. Unlike Report, it
// fails outside CI too, so whoever runs the check by hand learns of it first.
func Outdated(root, check string, c Condition) error {
	pairs, err := ReadList(root)
	if err != nil {
		return fmt.Errorf("reading the declared cases: %w", err)
	}
	if slices.Contains(pairs, Pair{check, c}) {
		return fmt.Errorf("%s still declares %q, which no longer happens: delete that line", ListFile, check+" "+string(c))
	}
	return nil
}

// TB is the part of testing.TB that DidNotRun uses.
type TB interface {
	Helper()
	Skip(args ...any)
	Fatal(args ...any)
}

// DidNotRun ends the test, which could not make check because of c: failed
// where Report returns an error, and skipped otherwise. A test calls it
// rather than Skip, so none is skipped in CI undeclared.
func DidNotRun(t TB, check string, c Condition) {
	t.Helper()
	root, err := ModuleRoot()
	if err != nil {
		t.Fatal(err)
		return
	}
	var line strings.Builder
	if err := Report(&line, root, check, c); err != nil {
		t.Fatal(line.String() + err.Error())
		return
	}
	t.Skip(strings.TrimSpace(line.String()))
}

// ModuleRoot is the closest directory at or above the working directory that
// holds a go.mod. A test runs in its package's directory, and a command finds
// its checkout this way when git isn't there to ask. Inside compat/consumer, a
// module of its own, that is the consumer's folder and not the checkout's root.
func ModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod at or above the working directory")
		}
		dir = parent
	}
}
