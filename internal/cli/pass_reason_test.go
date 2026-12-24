package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// notReachedWithoutReason returns every line of text that says a unit was
// not reached and gives no reason after it.
func notReachedWithoutReason(text string) []string {
	var bare []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasSuffix(line, ": not reached") || strings.HasSuffix(line, ": "+notReachedLabelUnrecorded()) {
			bare = append(bare, line)
		}
	}
	return bare
}

// notReachedLabelUnrecorded is the label of an unreached unit that carries
// no reason, read from the zero unit so the test doesn't depend on its words.
func notReachedLabelUnrecorded() string {
	return removalpass.UnitVerdict{Name: "x"}.VerdictLabel()
}

// A unit the verdict-only pass doesn't reach always says why, whatever kept
// it from being judged: its instance went away after the pass listed it, or
// the pass's deadline ended before its turn. Neither prints a bare
// "not reached".
func TestPassVerdictOnlyNamesWhyAUnitWasNotReached(t *testing.T) {
	t.Run("instance removed after the pass listed it", func(t *testing.T) {
		f := newPassFixture(t)
		kept := f.addKeptUnit(t, "test-ws-kept", "unpushed-work")
		insts := map[string]string{"test-ws-pass": f.inst, "test-ws-kept": kept}
		var out bytes.Buffer
		removed := ""
		scope := removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), NoPassDeadline: true}
		scope.OnVerdict = func(v removalpass.UnitVerdict) {
			printVerdictsText(&out, []removalpass.UnitVerdict{v})
			if removed != "" {
				return
			}
			// Once the first unit is judged, the other one's instance goes,
			// as another command's removal takes it on a busy host.
			for name, dir := range insts {
				if name != v.Name {
					removed = name
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, scope)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Verdicts) != 2 {
			t.Fatalf("verdicts %+v; want both units listed", res.Verdicts)
		}
		gone := verdictByName(t, res.Verdicts, removed)
		if gone.Reached {
			t.Fatalf("%s reached after its instance was removed: %+v", removed, gone)
		}
		if bare := notReachedWithoutReason(out.String()); len(bare) > 0 {
			t.Errorf("printed %q: `not reached`, with no check named; want the reason the unit wasn't judged\n%s", bare, out.String())
		}
		if _, err := os.Stat(filepath.Join(f.root, removed)); err == nil {
			t.Fatalf("%s is back", removed)
		}
	})

	t.Run("pass deadline before the unit's turn", func(t *testing.T) {
		f := newPassFixture(t)
		f.addKeptUnit(t, "test-ws-kept", "unpushed-work")
		prev := removalpass.PassDeadline
		removalpass.PassDeadline = 0
		t.Cleanup(func() { removalpass.PassDeadline = prev })

		res := runVerdictPass(t, f, "")
		if len(res.Verdicts) != 2 || res.Unreached != 2 {
			t.Fatalf("verdicts %+v, unreached %d; want both units listed, unreached", res.Verdicts, res.Unreached)
		}
		var out bytes.Buffer
		printVerdictsText(&out, res.Verdicts)
		if bare := notReachedWithoutReason(out.String()); len(bare) > 0 {
			t.Errorf("printed %q: `not reached`, with no check named; want the reason the unit wasn't judged\n%s", bare, out.String())
		}
		var js bytes.Buffer
		if err := removalpass.PrintVerdictsJSON(&js, res.Verdicts); err != nil {
			t.Fatal(err)
		}
		if strings.Count(js.String(), `"out_of_time"`) != 2 {
			t.Errorf("JSON %s; want out_of_time on both unreached units", js.String())
		}
	})
}
