package watch

import (
	"strings"
	"testing"
)

// readGuardEntries returns the PreToolUse entries on the Read, Glob and Grep
// matcher whose one handler runs niwa's read guard.
func readGuardEntries(merged map[string]any) []map[string]any {
	var out []map[string]any
	for _, raw := range preToolUseEntries(merged) {
		e, _ := raw.(map[string]any)
		if m, _ := e["matcher"].(string); m != "Read|Glob|Grep" {
			continue
		}
		if strings.Contains(hookCommand(e), " watch guard-read ") {
			out = append(out, e)
		}
	}
	return out
}

// A document session's settings carry the read guard hook on Read, Glob and
// Grep, naming the developer's koto home, the stores root and the handle's
// live/ directory, in both postures; the settings check refuses settings
// without it; and a review's settings don't carry it.
func TestApplyDocumentSettings_ReadGuardHook(t *testing.T) {
	for _, ask := range []bool{false, true} {
		inst := t.TempDir()
		store := testKotoStore(t)
		if err := ApplyDocumentSettings(inst, ask, store, "flow"); err != nil {
			t.Fatal(err)
		}
		merged := readSettings(t, inst)
		entries := readGuardEntries(merged)
		if len(entries) != 1 {
			t.Errorf("ask=%v: the document settings carry no read guard hook on Read Glob and Grep (%d entries)", ask, len(entries))
			continue
		}
		cmd := hookCommand(entries[0])
		for _, want := range []string{
			"--koto-home " + shellQuote(store.KotoHome),
			"--stores-root " + shellQuote(store.StoresRoot),
			"--store " + shellQuote(store.Live),
		} {
			if !strings.Contains(cmd, want) {
				t.Errorf("ask=%v: the read guard hook %q lacks %q", ask, cmd, want)
			}
		}

		// Without it, the document settings check refuses the settings.
		hooks := merged["hooks"].(map[string]any)
		var kept []any
		for _, raw := range hooks["PreToolUse"].([]any) {
			e, _ := raw.(map[string]any)
			if m, _ := e["matcher"].(string); m == "Read|Glob|Grep" {
				continue
			}
			kept = append(kept, raw)
		}
		hooks["PreToolUse"] = kept
		if err := VerifyDocumentSettings(merged, inst, ask, store); err == nil {
			t.Errorf("ask=%v: VerifyDocumentSettings accepted settings without the read guard hook", ask)
		}

		review := t.TempDir()
		if err := ApplyReviewSettings(review, true, ask); err != nil {
			t.Fatal(err)
		}
		if got := readGuardEntries(readSettings(t, review)); len(got) != 0 {
			t.Errorf("ask=%v: a review's settings carry the read guard hook: %v", ask, got)
		}
	}
}
