package niwa_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// startsOver is what the stand-in prints once its start hooks are done. The
// outside program waits for them no longer then, so a refusal takes no 30
// seconds.
const startsOver = "waiting for a message"

// marksOf is the places whose hook left a mark in a start.
func (w *launchFixture) marksOf(t *testing.T, startID string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(workspace.LaunchDir(w.root), launchreg.StartsDirName, registeredSession+"."+startID+".*"))
	must(t, err)
	for i, path := range found {
		found[i] = strings.TrimPrefix(filepath.Ext(path), ".")
	}
	return found
}

// Whatever keeps a start hook from running, the outside program ends the session
// before it gets a message, and says which hook it was. The other cases, where
// both ran, are in TestAComposedLaunchIsADispatchs.
func TestASessionWithoutNiwasHooksIsEnded(t *testing.T) {
	built, agent := buildNiwa(t), buildStandIn(t)
	program, err := outside()
	must(t, err)
	const inFolder, inLaunch = "settings of the folder", "settings file niwa wrote"
	for name, c := range map[string]struct {
		has     string // the one start hook the session's niwa has
		off     bool
		ends    bool // the session's process ends by itself, before it says startsOver
		missing []string
	}{
		"a niwa with neither hook":    {has: "none", ends: true, missing: []string{inFolder, inLaunch}},
		"a niwa without the folder's": {has: "instance resumed-hook", missing: []string{inFolder}},
		"a niwa without the launch's": {has: "instance context", missing: []string{inLaunch}},
		"hooks turned off":            {has: "*", off: true, missing: []string{inFolder, inLaunch}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLaunchFixture(t, built, agent, recordedKind{name: "skips"})
			w.write(t, "other/niwa", "#!/bin/sh\ncase \"$*\" in\n"+strings.ReplaceAll(c.has, " ", "\\ ")+") exec '"+w.niwa+"' \"$@\";;\nesac\necho 'Usage: an older niwa'\nexit 1\n", 0o755)
			if c.off {
				w.write(t, "home/.claude/settings.json", `{"disableAllHooks":true}`, 0o600)
			}
			if c.ends {
				// The stand-in can't write down what its hooks printed. It says so and exits.
				must(t, os.Mkdir(filepath.Join(w.bin, "context"), 0o700))
			}
			options, err := json.Marshal(map[string]any{
				"WorkspaceRoot": w.root, "NiwaPath": filepath.Join(w.base, "other", "niwa"), "Shell": "/bin/sh", "Request": map[string]any{"Task": w.task},
			})
			must(t, err)
			w.write(t, "options.json", string(options), 0o600)
			env := slices.DeleteFunc(slices.Clone(w.env), func(kv string) bool { return strings.HasPrefix(kv, "NIWA_REAP_KEY=") })
			out := runAlone(t, w.base, env, program, "-prepare", filepath.Join(w.base, "options.json"), "-program", "a.program", "-copy", "copy-1", "-session", registeredSession, "-start", "-ready", startsOver)
			if out.exit != 1 || out.stdout != "" || !strings.HasPrefix(out.stderr, "hooks-not-confirmed: ") {
				t.Fatalf("the program exits %d, printing %q, and says %s", out.exit, out.stdout, out.stderr)
			}
			// What it printed can be the cause then. The program ended the others itself.
			if says := strings.Contains(out.stderr, `The session's process ended by itself and printed "stand-in agent: `); says != c.ends {
				t.Errorf("the session's process ended by itself: %v, and the program says %s", c.ends, out.stderr)
			}
			// The stand-in names the file only once its hooks are over.
			if c.ends && !strings.Contains(out.stderr, filepath.Join(w.bin, "context")) {
				t.Errorf("the session's process ended before its start hooks were over, and the program says %s", out.stderr)
			}
			for _, place := range []string{inFolder, inLaunch} {
				if strings.Contains(out.stderr, place) != slices.Contains(c.missing, place) {
					t.Errorf("the hooks that didn't run are in the %q, and the program says %s", c.missing, out.stderr)
				}
			}
			if _, err := os.Stat(filepath.Join(w.bin, "first-message")); err == nil {
				t.Error("the session got a message")
			}
			if !isThere(filepath.Join(w.bin, "context")) {
				t.Error("the session didn't get past its start hooks")
			}
		})
	}
}
