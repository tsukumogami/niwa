package watch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// sandboxView stands in for Claude Code's OS sandbox as a staged document
// session sees its store. The sandbox enforces denyWrite on a path that
// exists by binding it read-only in place, and on a path that doesn't exist
// by mounting an unreadable /dev/null placeholder there. The stand-in applies
// the same rule to the store's denyWrite list: an existing path is left
// readable, and a missing one gets a placeholder file nobody can read.
func sandboxView(t *testing.T, s KotoStore) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode, so the placeholder can't be modelled")
	}
	for _, p := range s.deniedPaths() {
		path := p.(string)
		if strings.ContainsAny(filepath.Base(path), "*?[") {
			// A glob is matched against names as they appear; it names no path
			// to mount.
			continue
		}
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	}
}

// kotoStartup stands in for the reads koto 0.49 through 0.51 makes from its
// home before any command runs. load_config (src/config/resolve.rs) reads the
// user config <KOTO_HOME>/config.toml whenever the path exists and fails the
// command when it can't be read or parsed; an absent file means defaults.
// trust.toml, host-id, owner/ and prompt-uses/ aren't modelled: koto reads
// each as absent when it can't be read (TrustStore::load, read_host_id,
// the owner key and the use markers), so none of them fails a command.
// home-id.json, there from koto 0.64 on, isn't modelled either: a koto that
// can't read it writes no home id and goes on.
func kotoStartup(home string) error {
	path := filepath.Join(home, "config.toml")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("loading user config from %s: %w", path, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("loading user config from %s: Permission denied", path)
		}
		return fmt.Errorf("loading user config from %s: %w", path, err)
	}
	var v map[string]any
	if _, err := toml.Decode(string(content), &v); err != nil {
		return fmt.Errorf("parsing user config %s: %w", path, err)
	}
	if len(v) != 0 {
		return fmt.Errorf("user config %s sets %d keys; a staged store's config must set none", path, len(v))
	}
	return nil
}

// A staged document session's store, as the session sees it under the
// sandbox, lets koto start: its config.toml is readable and sets nothing,
// and no other denied name stops koto. The file is written read-only, so
// nothing but the sandbox's deny stands between the session and a write
// either.
func TestKotoStore_SessionViewLetsKotoStart(t *testing.T) {
	s := testKotoStore(t)
	sandboxView(t, s)
	if err := kotoStartup(s.Live); err != nil {
		t.Fatalf("koto status in the staged session's store fails before it reads any workflow: %v", err)
	}
	fi, err := os.Lstat(filepath.Join(s.Live, "config.toml"))
	if err != nil {
		t.Fatalf("config.toml is missing: %v", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o222 != 0 {
		t.Errorf("config.toml is %v; want a regular file nobody may write", fi.Mode())
	}
}

// The same view, with a real koto in the supported range when one is
// installed: `koto status` on a session that doesn't exist must get as far as
// looking the session up (koto's "not found"), not stop on its config. CI
// installs no koto, so there the stand-in above is the check.
func TestKotoStore_SessionViewLetsInstalledKotoStatusRun(t *testing.T) {
	if _, err := exec.LookPath("koto"); err != nil {
		t.Skip("no koto on PATH")
	}
	if err := CheckKotoVersion(context.Background()); err != nil {
		t.Skipf("installed koto is outside the range: %v", err)
	}
	s := testKotoStore(t)
	sandboxView(t, s)
	scratch := t.TempDir()
	cmd := exec.Command("koto", "status", "niwa-seed-probe")
	cmd.Dir = scratch
	// Only what koto needs to find its home: never the developer's own koto
	// home or any KOTO_SESSION_* setting from the environment.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + scratch, "KOTO_HOME=" + s.Live}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	if cmd.ProcessState.ExitCode() == 1 || !strings.Contains(string(out), "not found") {
		t.Fatalf("koto status in the staged session's store failed (exit %d): %s", cmd.ProcessState.ExitCode(), out)
	}
}
