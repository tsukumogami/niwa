package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// destroyCron is a caller cron starts: every ancestor read and none an
// agent, no caller key, no agent variable, and no controlling terminal.
var destroyCron = attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal}

// writeNiwaConfig writes body to <configHome>/niwa/config.toml.
func writeNiwaConfig(t *testing.T, configHome, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(configHome, "niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configHome, "niwa", "config.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// unattendedMachine makes an account home whose machine config,
// <home>/.config/niwa/config.toml, holds body, points the account home seam
// and HOME at it, leaves XDG_CONFIG_HOME unset, and returns the home, under
// which the use log is written.
func unattendedMachine(t *testing.T, body string) string {
	t.Helper()
	home := t.TempDir()
	writeNiwaConfig(t, filepath.Join(home, ".config"), body)
	prev := unattendedAccountHome
	t.Cleanup(func() { unattendedAccountHome = prev })
	unattendedAccountHome = func() (string, error) { return home, nil }
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	return home
}

// unattendedKey is the machine config that names destroy.
const unattendedKey = "[global]\nunattended_person_commands = [\"destroy\"]\n"

// runDestroyCaptured is runDestroyAs that also returns what destroy wrote
// to stderr.
func runDestroyCaptured(t *testing.T, place attribution.Attribution, args ...string) (error, string) {
	t.Helper()
	prevPlace, prevForce := destroyPlace, destroyForce
	t.Cleanup(func() {
		destroyPlace, destroyForce = prevPlace, prevForce
		destroyCmd.SetOut(nil)
		destroyCmd.SetErr(nil)
	})
	destroyPlace = func(string) attribution.Attribution { return place }
	destroyForce = false
	var stderr bytes.Buffer
	cmd := destroyCmd
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&stderr)
	err := runDestroy(cmd, args)
	return err, stderr.String()
}

// unattendedUses is every line of the use log under home.
func unattendedUses(t *testing.T, home string) []map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(home, ".niwa", unattendedLogName))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]string
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("use log line %q: %v", sc.Text(), err)
		}
		out = append(out, m)
	}
	return out
}

// A cron-shaped caller is refused destroy with no key, and with a key that
// names no command.
func TestDestroyUnattendedRefusedWithoutTheKey(t *testing.T) {
	for _, body := range []string{"", "[global]\nunattended_person_commands = []\n"} {
		home := unattendedMachine(t, body)
		root, locks := destroyCallerFixture(t)
		err, _ := runDestroyCaptured(t, destroyCron, destroyBareInst)
		assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
		if err != nil && !strings.Contains(err.Error(), "unattended_person_commands") {
			t.Errorf("refusal %q doesn't name the machine key a scheduled job can use", err.Error())
		}
		if uses := unattendedUses(t, home); len(uses) != 0 {
			t.Errorf("config %q: the use log has %v", body, uses)
		}
	}
}

// With the machine key, a cron-shaped caller destroys an instance as a
// person would, says so on stderr, and the use is logged with the command
// and the instance.
func TestDestroyUnattendedPassesWithTheKey(t *testing.T) {
	home := unattendedMachine(t, unattendedKey)
	root, _ := destroyCallerFixture(t)
	err, stderr := runDestroyCaptured(t, destroyCron, destroyBareInst)
	assertDestroyed(t, root, err, destroyBareInst)
	if !strings.Contains(stderr, "unattended_person_commands") {
		t.Errorf("stderr %q doesn't name the key that let the caller through", stderr)
	}
	uses := unattendedUses(t, home)
	if len(uses) != 1 {
		t.Fatalf("use log has %d lines, want 1: %v", len(uses), uses)
	}
	u := uses[0]
	if u["command"] != "destroy" || u["target"] != filepath.Join(root, destroyBareInst) || u["evidence"] != callerplace.EvidenceNoTerminal || u["time"] == "" {
		t.Errorf("use log line %v, want command destroy, target %s, the placement's evidence and a time", u, filepath.Join(root, destroyBareInst))
	}
}

// XDG_CONFIG_HOME set to the account's own .config is the account's machine
// config, so the key in it applies.
func TestDestroyUnattendedReadsTheAccountsConfigNamedByXDG(t *testing.T) {
	home := unattendedMachine(t, unattendedKey)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	root, _ := destroyCallerFixture(t)
	err, _ := runDestroyCaptured(t, destroyCron, destroyBareInst)
	assertDestroyed(t, root, err, destroyBareInst)
}

// The caller sets XDG_CONFIG_HOME and HOME for its own command, so a config
// either names outside the account's home is one the caller could have
// written: the key there is ignored, stderr says so, and nothing is logged,
// neither under the account's home nor under the one the caller named.
func TestDestroyUnattendedIgnoresARedirectedConfig(t *testing.T) {
	t.Run("XDG_CONFIG_HOME", func(t *testing.T) {
		home := unattendedMachine(t, "")
		xdg := t.TempDir()
		writeNiwaConfig(t, xdg, unattendedKey)
		t.Setenv("XDG_CONFIG_HOME", xdg)
		root, locks := destroyCallerFixture(t)
		err, stderr := runDestroyCaptured(t, destroyCron, destroyBareInst)
		assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
		if !strings.Contains(stderr, "XDG_CONFIG_HOME") {
			t.Errorf("stderr %q doesn't say XDG_CONFIG_HOME was why the key was ignored", stderr)
		}
		if uses := unattendedUses(t, home); len(uses) != 0 {
			t.Errorf("the use log has %v", uses)
		}
	})
	t.Run("HOME", func(t *testing.T) {
		home := unattendedMachine(t, "")
		other := t.TempDir()
		writeNiwaConfig(t, filepath.Join(other, ".config"), unattendedKey)
		t.Setenv("HOME", other)
		root, locks := destroyCallerFixture(t)
		err, stderr := runDestroyCaptured(t, destroyCron, destroyBareInst)
		assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
		if !strings.Contains(stderr, "HOME") {
			t.Errorf("stderr %q doesn't say HOME was why the key was ignored", stderr)
		}
		for _, h := range []string{home, other} {
			if uses := unattendedUses(t, h); len(uses) != 0 {
				t.Errorf("the use log under %s has %v", h, uses)
			}
		}
	})
}

// The key never lets an agent through: an agent ancestor, an agent
// variable, and an identified agent outside its subtree are refused as
// without it, and nothing is logged.
func TestDestroyUnattendedNeverPromotesAnAgent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place attribution.Attribution
		inst  string
		want  string
	}{
		{"agent ancestor", attribution.Attribution{Kind: attribution.Agent, Evidence: "process 12 is claude"}, destroyBareInst, clidoc.ReasonUnboundSession},
		{"agent variable", attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}, destroyBareInst, clidoc.ReasonUnboundSession},
		{"identified agent", destroyManagerA, destroySibInst, clidoc.ReasonSessionContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := unattendedMachine(t, unattendedKey)
			root, locks := destroyCallerFixture(t)
			err, _ := runDestroyCaptured(t, tc.place, tc.inst)
			assertDestroyRefused(t, root, locks, err, tc.inst, tc.want)
			if uses := unattendedUses(t, home); len(uses) != 0 {
				t.Errorf("the use log has %v", uses)
			}
		})
	}
}

// The key never lets through a caller with an ancestor niwa couldn't read,
// even with no controlling terminal too.
func TestDestroyUnattendedNeverPromotesAnUnreadAncestor(t *testing.T) {
	for _, ev := range []string{
		"process 12 couldn't be read (permission denied)",
		"process 12's environment couldn't be read",
		"the process tree is deeper than 64 levels",
	} {
		home := unattendedMachine(t, unattendedKey)
		root, locks := destroyCallerFixture(t)
		err, _ := runDestroyCaptured(t, attribution.Attribution{Kind: attribution.Unknown, Evidence: ev}, destroyBareInst)
		assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
		if uses := unattendedUses(t, home); len(uses) != 0 {
			t.Errorf("%s: the use log has %v", ev, uses)
		}
	}
}

// The key in the workspace's own config does nothing: only the machine
// config is read for it.
func TestDestroyUnattendedIgnoresTheWorkspaceConfig(t *testing.T) {
	unattendedMachine(t, "")
	root, locks := destroyCallerFixture(t)
	ws := filepath.Join(root, ".niwa", "workspace.toml")
	data, err := os.ReadFile(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ws, append(data, []byte("\n"+unattendedKey)...), 0o644); err != nil {
		t.Fatal(err)
	}
	err, _ = runDestroyCaptured(t, destroyCron, destroyBareInst)
	assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
}

// A use that can't be logged isn't let through, and a key niwa can't read
// lets nothing through and says why.
func TestDestroyUnattendedFailsClosed(t *testing.T) {
	t.Run("log unwritable", func(t *testing.T) {
		home := unattendedMachine(t, unattendedKey)
		if err := os.WriteFile(filepath.Join(home, ".niwa"), []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		root, locks := destroyCallerFixture(t)
		err, stderr := runDestroyCaptured(t, destroyCron, destroyBareInst)
		assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
		if !strings.Contains(stderr, unattendedLogName) {
			t.Errorf("stderr %q doesn't say the use couldn't be logged", stderr)
		}
	})
	for _, body := range []string{
		"[global]\nunattended_person_commands = \"destroy\"\n",
		"[global]\nunattended_person_commands = [\"destroy\", \"merge\"]\n",
	} {
		t.Run(body, func(t *testing.T) {
			unattendedMachine(t, body)
			root, locks := destroyCallerFixture(t)
			err, stderr := runDestroyCaptured(t, destroyCron, destroyBareInst)
			assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonCallerUnplaced)
			if !strings.Contains(stderr, "unattended_person_commands") {
				t.Errorf("stderr %q doesn't name the key it couldn't read", stderr)
			}
		})
	}
}

// The key reaches the destroys that remove the workspace root as well.
func TestDestroyUnattendedRemovesAnEmptyWorkspace(t *testing.T) {
	home := unattendedMachine(t, unattendedKey)
	empty := destroyTestSetup(t, nil)
	chdirTo(t, empty)
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(empty)) })
	prevPlace := destroyPlace
	t.Cleanup(func() { destroyPlace = prevPlace })
	if err, _ := runDestroyCaptured(t, destroyCron); err != nil {
		t.Fatalf("destroy of an empty workspace with the key: %v", err)
	}
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Errorf("the empty workspace root is still there: %v", err)
	}
	uses := unattendedUses(t, home)
	if len(uses) != 1 || uses[0]["target"] != empty {
		t.Errorf("use log %v, want one line naming %s", uses, empty)
	}
}
