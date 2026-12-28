package niwa_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The two programs nearly every fixture needs are built once in a test process.
// Three of the slowest cases built their own before. Sharing took from 19 to 42%
// off their time and about a quarter off the whole package's, in one run before
// and one after on Linux. The tests share the files and only run them or link to
// them: TestMain fails the run when one of them or its folder has changed. The
// first test that asks builds in its own environment, so a test that changes PATH
// or another setting go build reads asks for its programs before that. A test
// that needs another build, or a file it can move, takes buildTool.
var (
	builtNiwa    = &sharedBuild{pkg: "./cmd/niwa", args: []string{"-tags", "niwa_functional"}}
	builtStandIn = &sharedBuild{pkg: "./test/standin/agent"}
)

// sharedBuild is a program the first test that needs it builds, in a folder of
// its own below shared. When the build fails, every test that needs it fails
// with what the build printed.
type sharedBuild struct {
	pkg  string
	args []string

	once  sync.Once
	bin   string
	state string // what its folder held once it was built
	err   error
}

func (b *sharedBuild) path(t *testing.T) string {
	t.Helper()
	bin, err := b.get()
	must(t, err)
	return bin
}

func (b *sharedBuild) get() (string, error) {
	b.once.Do(func() {
		dir, err := os.MkdirTemp(shared, "built-")
		if err != nil {
			b.err = err
			return
		}
		b.bin = filepath.Join(dir, filepath.Base(b.pkg))
		if b.err = goBuild(b.bin, b.pkg, b.args...); b.err == nil {
			b.state, b.err = b.look()
		}
	})
	return b.bin, b.err
}

// look says what the program's folder holds: the names, and the program's mode
// and contents.
func (b *sharedBuild) look() (string, error) {
	dir, err := os.Stat(filepath.Dir(b.bin))
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(filepath.Dir(b.bin))
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(b.bin)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(b.bin)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("folder %v %v, program %v %x", dir.Mode(), entries, info.Mode(), sha256.Sum256(data)), nil
}

// changed says how the program or its folder differs from what was built, and
// is nil when it doesn't or no test needed it.
func (b *sharedBuild) changed() error {
	if b.state == "" {
		return nil
	}
	now, err := b.look()
	if err == nil && now != b.state {
		err = fmt.Errorf("it was %s\nand is %s", b.state, now)
	}
	if err != nil {
		return fmt.Errorf("a test changed the %s that all tests share: %w", b.pkg, err)
	}
	return nil
}

// A shared build that fails gives every test that needs it what the build
// printed, and a test that changes the program or its folder is noticed.
func TestSharedBuild(t *testing.T) {
	broken := &sharedBuild{pkg: "./test/standin/agent", args: []string{"-no-such-flag"}}
	for _, which := range []string{"first", "second"} {
		if _, err := broken.get(); err == nil || !strings.Contains(err.Error(), "building ./test/standin/agent") || !strings.Contains(err.Error(), "no-such-flag") {
			t.Errorf("the %s test that needs a broken build gets %v", which, err)
		}
	}
	if err := broken.changed(); err != nil {
		t.Errorf("a build that failed counts as changed: %v", err)
	}
	if err := (&sharedBuild{}).changed(); err != nil {
		t.Errorf("a build no test needed counts as changed: %v", err)
	}

	// The modes below are ones no usual umask gives a new file or folder.
	for what, change := range map[string]func(bin string) error{
		"":                  func(string) error { return nil },
		"its contents":      func(bin string) error { return os.WriteFile(bin, []byte("another"), 0) },
		"its mode":          func(bin string) error { return os.Chmod(bin, 0o500) },
		"its name":          func(bin string) error { return os.Rename(bin, bin+"-moved") },
		"a file beside it":  func(bin string) error { return os.WriteFile(bin+".log", nil, 0o600) },
		"its folder's mode": func(bin string) error { return os.Chmod(filepath.Dir(bin), 0o711) },
		"a link to its place": func(bin string) error {
			return errors.Join(os.Rename(bin, bin+"-moved"), os.Symlink(bin+"-moved", bin))
		},
	} {
		b := &sharedBuild{pkg: "./cmd/niwa", bin: filepath.Join(t.TempDir(), "niwa")}
		must(t, os.WriteFile(b.bin, []byte("built"), 0o755))
		var err error
		b.state, err = b.look()
		must(t, err)
		must(t, change(b.bin))
		if err := b.changed(); (err != nil) != (what != "") || err != nil && !strings.Contains(err.Error(), "a test changed the ./cmd/niwa that all tests share") {
			t.Errorf("after a change of %q: %v", what, err)
		}
	}
}
