package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Every launch passes the two together: the option that leaves the instance's
// settings out, and a file with the hooks and limits the session then runs
// with. It fails when one comes without the other.
func TestLaunches_SettingSourcesWithTheHooks(t *testing.T) {
	f := setupDecide(t)
	inst := t.TempDir()
	for name, tc := range map[string]struct {
		places *watch.ReadPlaces
		launch func(p *watch.ReadPlaces) launchRequest
		guards []string
	}{
		"review": {testPlaces(inst, true), func(p *watch.ReadPlaces) launchRequest {
			return testReviewLaunch(inst, "s", "p", "", true, p, launchplan.EnvShape{})
		}, []string{"guard-tools;", "guard-bash;"}},
		"review, no sandbox": {testPlaces(inst, false), func(p *watch.ReadPlaces) launchRequest {
			return testReviewLaunch(inst, "s", "p", "", false, p, launchplan.EnvShape{})
		}, []string{"guard-tools --no-bash;", "guard-bash;"}},
		"document": {testDocumentPlaces(f.inst, f.store), func(p *watch.ReadPlaces) launchRequest {
			return testDocumentLaunch(f.inst, "s", "p", "", "/p", f.store, p, launchplan.EnvShape{})
		}, []string{"guard-tools --document;", "guard-bash;", "--plugin 'flow';"}},
	} {
		pass := tc.launch(tc.places).Passthrough
		if i := slices.Index(pass, "--setting-sources"); i < 0 || pass[i+1] != "user" {
			t.Errorf("%s: %q doesn't leave the instance's settings out", name, pass)
		}
		if i := slices.Index(pass, "--settings"); i < 0 || pass[i+1] != tc.places.Settings {
			t.Fatalf("%s: %q doesn't name the launch's file", name, pass)
		}
		text := string(settingsText(t, tc.places.Settings))
		for _, want := range append(tc.guards, `"defaultMode":"dontAsk"`, `"disableAllHooks":false`) {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the launch's file lacks %s", name, want)
			}
		}
	}
}
