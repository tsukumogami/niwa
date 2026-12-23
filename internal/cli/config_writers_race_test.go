package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
)

// TestConfigWritersRacingKeepEveryUpdate runs the real writers of the user's
// niwa config at the same moment: init's registration, `niwa config unset
// registry` (the remover destroy uses too) and `niwa config set
// authority-level`. Each reads the file, changes its own part and writes it
// back. Every update must survive: none may be lost to a writer that read the
// file before it was written and renamed its own copy over it afterwards.
//
// HOME and XDG_CONFIG_HOME point at temporary directories, so the developer's
// own config is never read or written.
func TestConfigWritersRacingKeepEveryUpdate(t *testing.T) {
	const (
		trials  = 10
		writers = 8
	)
	t.Setenv("HOME", t.TempDir())
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	path := filepath.Join(cfgHome, "niwa", "config.toml")
	level := authority.LevelNames()[0]

	for trial := 0; trial < trials; trial++ {
		seed := &config.GlobalConfig{Registry: map[string]config.RegistryEntry{}}
		for i := 0; i < writers; i++ {
			name := fmt.Sprintf("stale-%d", i)
			seed.Registry[name] = config.RegistryEntry{Root: "/ws/" + name, Source: "/ws/" + name + "/.niwa/workspace.toml"}
		}
		if err := config.SaveGlobalConfigTo(path, seed); err != nil {
			t.Fatalf("seeding the config: %v", err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, 2*writers+1)
		run := func(f func() error) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := f(); err != nil {
					errs <- err
				}
			}()
		}
		for i := 0; i < writers; i++ {
			i := i
			run(func() error {
				root := filepath.Join(t.TempDir(), fmt.Sprintf("new-%d", i))
				return registerInGlobalRegistry(root, filepath.Join(root, ".niwa", "workspace.toml"), fmt.Sprintf("new-%d", i), "")
			})
			run(func() error {
				cmd := &cobra.Command{}
				cmd.SetOut(io.Discard)
				return runConfigUnsetRegistry(cmd, []string{fmt.Sprintf("stale-%d", i)})
			})
		}
		run(func() error {
			cmd := &cobra.Command{}
			cmd.SetOut(io.Discard)
			return runConfigSetAuthorityLevel(cmd, []string{level})
		})
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("trial %d: a writer failed: %v", trial, err)
		}

		cfg, err := config.LoadGlobalConfigFrom(path)
		if err != nil {
			t.Fatalf("trial %d: the config no longer loads: %v", trial, err)
		}
		var lost []string
		for i := 0; i < writers; i++ {
			if cfg.LookupWorkspace(fmt.Sprintf("new-%d", i)) == nil {
				lost = append(lost, fmt.Sprintf("registration of new-%d", i))
			}
			if cfg.LookupWorkspace(fmt.Sprintf("stale-%d", i)) != nil {
				lost = append(lost, fmt.Sprintf("removal of stale-%d", i))
			}
		}
		if got, _ := cfg.Global.AuthorityLevel.(string); got != level {
			lost = append(lost, "authority-level set")
		}
		if len(lost) > 0 {
			data, _ := os.ReadFile(path)
			t.Fatalf("trial %d: writers running at once can each overwrite the other's change; lost: %s\nconfig:\n%s",
				trial, strings.Join(lost, ", "), data)
		}
	}
}
