package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `niwa init --skip-global` and `niwa init --no-overlay` record their choice at
// the workspace root. The instance a create makes has to carry it, since every
// later apply reads the instance's own state: what the create left out must stay
// out. With neither flag, both layers are there from the start and stay.
func TestCreateHandsTheInitChoicesOn(t *testing.T) {
	const (
		personalKey = "FROM_THE_PERSONAL_CONFIG"
		overlayKey  = "FROM_THE_OVERLAY"
	)
	for _, tc := range []struct {
		name                  string
		skipGlobal            bool
		noOverlay             bool
		wantPersonal, wantOvl bool
	}{
		{name: "neither flag", wantPersonal: true, wantOvl: true},
		{name: "--skip-global", skipGlobal: true, wantOvl: true},
		{name: "--no-overlay", noOverlay: true, wantPersonal: true},
		{name: "both flags", skipGlobal: true, noOverlay: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTrustFixture(t)
			f.applier.GlobalConfigDir = writePersonalConfig(t, "[global.env.vars]\n"+personalKey+" = \"made-up\"\n")
			f.applier.ConfigSourceURL = "testorg/posture-ws"
			clones := 0
			f.applier.cloneOrSync = func(_ context.Context, _, dir string) (bool, int, error) {
				clones++
				if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
					return false, 0, err
				}
				return true, 0, os.WriteFile(filepath.Join(dir, "workspace-overlay.toml"),
					[]byte("[env.vars]\n"+overlayKey+" = \"made-up\"\n"), 0o644)
			}
			if err := SaveState(f.workspaceRoot, &InstanceState{
				SchemaVersion: SchemaVersion,
				SkipGlobal:    tc.skipGlobal,
				NoOverlay:     tc.noOverlay,
			}); err != nil {
				t.Fatal(err)
			}

			// check looks at what the instance's repo was given after step.
			check := func(step string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(f.repoDir(), ".local.env"))
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				for key, want := range map[string]bool{personalKey: tc.wantPersonal, overlayKey: tc.wantOvl} {
					got := strings.Contains(string(data), key)
					switch {
					case got && !want:
						t.Errorf("%s with %s applies the layer after all: the repo has %s", step, tc.name, key)
					case !got && want:
						t.Errorf("%s with %s: the repo hasn't got %s", step, tc.name, key)
					}
				}
				if tc.noOverlay && clones != 0 {
					t.Errorf("%s with %s fetched an overlay %d times, want none", step, tc.name, clones)
				}
				state, err := LoadState(f.instanceRoot)
				if err != nil {
					t.Fatal(err)
				}
				if state.SkipGlobal != tc.skipGlobal || state.NoOverlay != tc.noOverlay {
					t.Errorf("%s with %s: the instance's state has skip_global=%v no_overlay=%v, want %v and %v",
						step, tc.name, state.SkipGlobal, state.NoOverlay, tc.skipGlobal, tc.noOverlay)
				}
			}

			cfg := f.writeConfig(t, "")
			f.mustCreate(t, cfg)
			check("a create")
			f.mustApply(t, cfg)
			check("an apply")
		})
	}
}
