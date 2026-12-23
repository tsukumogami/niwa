package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestApply_AnInstanceWithoutARecordIsFreed: an instance whose record of the
// settings file an earlier apply dropped is kept, and its next apply frees
// it when the file holds only what niwa generates. The workspace declares
// hooks, permissions, env and settings too, to show that none of them reaches
// that file. One more setting in the file still keeps the instance.
func TestApply_AnInstanceWithoutARecordIsFreed(t *testing.T) {
	for _, edited := range []bool{false, true} {
		name := "generated"
		if edited {
			name = "edited"
		}
		t.Run(name, func(t *testing.T) {
			w := newSettingsRecordWorkspace(t)
			configDir := filepath.Join(w.root, config.ConfigDir)
			w.config(t, "v1.0.0")
			path := filepath.Join(configDir, config.ConfigFile)
			writeTestFile(t, filepath.Join(configDir, "hooks", "check.sh"), "#!/bin/sh\nexit 0\n")
			writeTestFile(t, path, `[workspace]
name = "demo-ws"

[[sources]]
org = "testorg"

[groups.default]
repos = ["app"]

[claude]
plugins = ["demo@demo"]

[claude.settings]
permissions = "bypass"

[claude.env.vars]
DEMO = "a&b"

[[claude.hooks.pre_tool_use]]
matcher = "Bash"
scripts = ["hooks/check.sh"]

[[claude.marketplaces]]
source = "testorg/demo"
track = "v1.0.0"
`)
			loaded, err := config.Load(path)
			if err != nil {
				t.Fatalf("loading the configuration: %v", err)
			}
			if _, err := w.applier.Create(context.Background(), loaded.Config, configDir, w.root, "demo-ws"); err != nil {
				t.Fatalf("create: %v", err)
			}

			// Drop the record, as an apply without this fix did.
			settings := filepath.Join(w.instance, ".claude", "settings.local.json")
			state, err := workspace.LoadState(w.instance)
			if err != nil {
				t.Fatal(err)
			}
			var kept []workspace.ManagedFile
			for _, mf := range state.ManagedFiles {
				if mf.Path != settings {
					kept = append(kept, mf)
				}
			}
			if len(kept) != len(state.ManagedFiles)-1 {
				t.Fatal("the new instance has no record of the settings file, so this test proves nothing")
			}
			state.ManagedFiles = kept
			if err := workspace.SaveState(w.instance, state); err != nil {
				t.Fatal(err)
			}
			if got := w.outsideEvidence(t); !strings.Contains(got, ".claude/settings.local.json") {
				t.Fatalf("an instance without the record isn't kept on the file: %q", got)
			}
			if edited {
				writeTestFile(t, settings, `{"model":"demo"}`+"\n")
			}

			if err := w.applier.Apply(context.Background(), loaded.Config, configDir, w.instance); err != nil {
				t.Fatalf("apply: %v", err)
			}

			got := w.outsideEvidence(t)
			if edited && !strings.Contains(got, ".claude/settings.local.json") {
				t.Errorf("the rule doesn't keep an instance whose settings file holds one more setting: %q", got)
			}
			if !edited && got != "" {
				t.Errorf("after an apply, the rule still keeps an instance holding only generated settings: %s", got)
			}
		})
	}
}
