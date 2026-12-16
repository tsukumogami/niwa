package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests point HOME and XDG_CONFIG_HOME at temp directories; the real
// config is never read or written.

const unsetRegistryHead = "# machine config, edited by hand\n" +
	"[global]\n" +
	"  clone_protocol = \"https\"\n" +
	"  some_future_key = true\n" +
	"\n" +
	"[registry]\n"

const unsetRegistryStale = "  [registry.stale]\n" +
	"    source = \"/nowhere/stale/.niwa/workspace.toml\"\n" +
	"    root = \"/nowhere/stale\"\n"

const unsetRegistryKept = "  [registry.kept]\n" +
	"    # still in use\n" +
	"    source = \"/somewhere/kept/.niwa/workspace.toml\"\n" +
	"    root = \"/somewhere/kept\"\n"

func seedUnsetRegistryConfig(t *testing.T) string {
	t.Helper()
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(cfgHome, "niwa", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := unsetRegistryHead + unsetRegistryStale + unsetRegistryKept
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigUnsetRegistryRemovesOnlyTheNamedEntry(t *testing.T) {
	path := seedUnsetRegistryConfig(t)
	var out bytes.Buffer
	configUnsetRegistryCmd.SetOut(&out)
	configUnsetRegistryCmd.SetErr(&bytes.Buffer{})

	if err := runConfigUnsetRegistry(configUnsetRegistryCmd, []string{"stale"}); err != nil {
		t.Fatalf("unset registry stale: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := unsetRegistryHead + unsetRegistryKept; string(got) != want {
		t.Errorf("config after unset:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(out.String(), "Removed registry entry: stale (root /nowhere/stale)") {
		t.Errorf("output = %q", out.String())
	}
}

// An entry written as an inline table can't be cut out of the text, so the
// command fails and leaves the file as it was.
func TestConfigUnsetRegistryRefusesAnInlineEntry(t *testing.T) {
	path := seedUnsetRegistryConfig(t)
	content := unsetRegistryHead +
		"  inline = { source = \"/nowhere/inline/.niwa/workspace.toml\", root = \"/nowhere/inline\" }\n" +
		unsetRegistryKept
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	configUnsetRegistryCmd.SetOut(&bytes.Buffer{})
	var errOut bytes.Buffer
	configUnsetRegistryCmd.SetErr(&errOut)

	err := runConfigUnsetRegistry(configUnsetRegistryCmd, []string{"inline"})
	got, _ := os.ReadFile(path)
	if string(got) != content {
		t.Errorf("the reformat fallback rewrote the config:\n%s", got)
	}
	if err == nil || !strings.Contains(err.Error(), "couldn't be edited safely") {
		t.Fatalf("err = %v, want the refusal", err)
	}
}

func TestConfigUnsetRegistryUnknownNameChangesNothing(t *testing.T) {
	path := seedUnsetRegistryConfig(t)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	configUnsetRegistryCmd.SetOut(&bytes.Buffer{})
	configUnsetRegistryCmd.SetErr(&bytes.Buffer{})

	err = runConfigUnsetRegistry(configUnsetRegistryCmd, []string{"missing"})
	if err == nil || !strings.Contains(err.Error(), `no registry entry named "missing"`) {
		t.Fatalf("err = %v, want the unknown-name error", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("the config file was rewritten for an unknown name")
	}
}
