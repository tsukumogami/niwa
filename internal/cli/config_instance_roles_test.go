package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
)

// instanceRolesConfig is a machine config with a registry entry, a [global]
// key and two [[instance_roles]] entries, with a comment a rewrite would
// drop.
const instanceRolesConfig = `# hand-edited
[global]
clone_protocol = "ssh"

[registry.ws]
source = "/ws/.niwa/workspace.toml"
root = "/ws"

[registry.other]
source = "/other/.niwa/workspace.toml"
root = "/other"

[[instance_roles]]
instance = "/ws/inst-1"
instance_created = 2026-03-04T05:06:07Z
host = "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
roles = ["upkeep"]

[[instance_roles]]
instance = "/ws/inst-2"
instance_created = 2026-03-04T05:06:08.5Z
host = "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
roles = ["upkeep", "triage"]
`

// runConfigSubcommand finds niwa config <verb> <args...> in the real command
// tree, name or alias, and runs it.
func runConfigSubcommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	parent := configSetCmd
	if args[0] == "unset" {
		parent = configUnsetCmd
	}
	c, rest, err := parent.Find(args[1:])
	if err != nil || c == parent || c.RunE == nil {
		t.Fatalf("niwa config %s: no such command (%v)", strings.Join(args, " "), err)
	}
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	if c.Args != nil {
		if err := c.Args(c, rest); err != nil {
			return out.String(), err
		}
	}
	err = c.RunE(c, rest)
	return out.String(), err
}

// TestConfigInstanceRolesRefused: niwa config set instance-roles and niwa
// config unset instance-roles exist only to refuse, saying instance_roles is
// hand-edited in config.toml, and leave config.toml byte for byte as it was,
// or absent when it was absent.
func TestConfigInstanceRolesRefused(t *testing.T) {
	for _, args := range [][]string{
		{"set", "instance-roles"},
		{"set", "instance-roles", "upkeep"},
		{"set", "instance_roles", "upkeep"},
		{"unset", "instance-roles"},
		{"unset", "instance_roles"},
	} {
		label := strings.Join(args, " ")
		t.Run(label+" with a config", func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			path, err := config.GlobalConfigPath()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(instanceRolesConfig), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := runConfigSubcommand(t, args...)
			if err == nil {
				t.Fatalf("niwa config %s succeeded:\n%s", label, out)
			}
			if !strings.Contains(err.Error(), "instance_roles") || !strings.Contains(err.Error(), "config.toml") || !strings.Contains(err.Error(), "hand") {
				t.Errorf("err = %v, want it to say instance_roles is hand-edited in config.toml", err)
			}
			after, rerr := os.ReadFile(path)
			if rerr != nil || string(after) != instanceRolesConfig {
				t.Errorf("config.toml changed (%v):\n%s", rerr, after)
			}
		})
		t.Run(label+" with no config", func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", xdg)
			if _, err := runConfigSubcommand(t, args...); err == nil {
				t.Fatalf("niwa config %s succeeded", label)
			}
			if _, err := os.Lstat(filepath.Join(xdg, "niwa", "config.toml")); !os.IsNotExist(err) {
				t.Errorf("a config.toml was created (%v)", err)
			}
		})
	}
}

// TestConfigSettersKeepInstanceRoles: every niwa rewrite of config.toml
// through an existing setter keeps the [[instance_roles]] entries.
func TestConfigSettersKeepInstanceRoles(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t *testing.T) error
	}{
		{"config set default-dispatch-harness", func(t *testing.T) error {
			_, err := runConfigDefaultHarness(t, runConfigSetDefaultHarness, []string{"codex"})
			return err
		}},
		{"config unset default-dispatch-harness", func(t *testing.T) error {
			_, err := runConfigDefaultHarness(t, runConfigUnsetDefaultHarness, nil)
			return err
		}},
		{"config set authority-level", func(t *testing.T) error {
			return runConfigSetAuthorityLevel(quietCommand(), []string{"supervised"})
		}},
		{"config set dispatch-permission-mode", func(t *testing.T) error {
			return runConfigSetPermissionMode(quietCommand(), []string{"default"})
		}},
		{"config unset registry", func(t *testing.T) error {
			return runConfigUnsetRegistry(quietCommand(), []string{"other"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			path, err := config.GlobalConfigPath()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(instanceRolesConfig), 0o600); err != nil {
				t.Fatal(err)
			}
			before := machineInstanceRoles(t)
			if len(before) != 2 {
				t.Fatalf("entries before = %+v", before)
			}
			if err := tc.run(t); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if after := machineInstanceRoles(t); !reflect.DeepEqual(before, after) {
				t.Errorf("entries after %s = %+v, want %+v", tc.name, after, before)
			}
		})
	}
}

func quietCommand() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return cmd
}

// machineInstanceRoles is the machine config's [[instance_roles]] entries
// as the authority policy resolves them, under a base config declaring
// upkeep and triage.
func machineInstanceRoles(t *testing.T) []authority.InstanceRoleEntry {
	t.Helper()
	g, err := config.LoadGlobalConfig()
	if err != nil {
		t.Fatal(err)
	}
	res, err := config.Parse([]byte("[workspace]\nname = \"ws\"\n\n[authority.roles.upkeep]\nauthorities = []\n\n[authority.roles.triage]\nauthorities = []\n"))
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := config.AuthorityPolicy(res.Config, nil, g)
	if err != nil {
		t.Fatal(err)
	}
	return p.InstanceRoles
}
