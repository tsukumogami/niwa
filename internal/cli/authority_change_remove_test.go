package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

func TestAuthorityChange_RemovesAndSaysWhatItDoesNotCancel(t *testing.T) {
	f := newChangeFixture(t)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "-w", f.root)
	if err != nil {
		t.Fatalf("change: %v", err)
	}
	if !strings.HasPrefix(out, "removed merge-pr\n") || !strings.Contains(out, "doesn't cancel an action the session already started") || !strings.HasSuffix(out, "notice delivered\n") {
		t.Errorf("output = %q", out)
	}
	cp, inst := f.recordFiles(t)
	if cp != inst {
		t.Errorf("the two copies differ:\n%s\n%s", cp, inst)
	}
	rec, err := authority.ParseRecord([]byte(cp))
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Grant) != 0 || len(rec.Change.Withheld) != 1 || rec.Change.Withheld[0] != authority.MergePR {
		t.Errorf("grant %+v withheld %v, want merge-pr withheld and no entry", rec.Grant, rec.Change.Withheld)
	}
	// Removing it again changes nothing and wakes nothing.
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "-w", f.root)
	if err != nil || out != "no change\n" {
		t.Errorf("second removal: %q, %v", out, err)
	}
	if f.wakes != 1 {
		t.Errorf("woke %d times, want 1", f.wakes)
	}
}

func TestAuthorityChange_MovesTheLevel(t *testing.T) {
	f := newChangeFixture(t)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--level", "strict", "-w", f.root, "--json")
	if err != nil {
		t.Fatalf("change: %v", err)
	}
	for _, want := range []string{`"changed":{"added":[],"removed":[],"level_from":"autonomous","level_to":"strict"}`, `"level":{"from":"autonomous","to":"strict"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("document lacks %s:\n%s", want, out)
		}
	}
	cp, _ := f.recordFiles(t)
	rec, err := authority.ParseRecord([]byte(cp))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Level != authority.Strict || rec.LevelSource != authority.LayerChange {
		t.Errorf("level %s from %s", rec.Level, rec.LevelSource)
	}
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--level", "autonomous", "-w", f.root)
	if err != nil || out != "level strict -> autonomous\nnotice delivered\n" {
		t.Errorf("moving it back: %q, %v", out, err)
	}
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--level", "autonomous", "-w", f.root)
	if err != nil || out != "no change\n" {
		t.Errorf("same level: %q, %v", out, err)
	}
	if f.wakes != 2 {
		t.Errorf("woke %d times, want 2", f.wakes)
	}
}
