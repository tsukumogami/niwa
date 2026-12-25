package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tellFixture is a mode fixture whose workspace has a mode command: script
// is its body and extra more lines of its table.
func tellFixture(t *testing.T, script, extra string) *modeFixture {
	t.Helper()
	f := newModeFixture(t, "auto")
	dir := filepath.Join(f.root, ".niwa", "answers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mode.sh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[workspace]\nname = \"ws\"\n\n[session.answers.mode]\ncommand = \".niwa/answers/mode.sh\"\n" + extra
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "workspace.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// asks is how many times the mode command ran.
func (f *modeFixture) asks(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "asked"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

// told is what tellModeCommand warns of about the fixture's session.
func (f *modeFixture) told(t *testing.T) string {
	t.Helper()
	c, err := resolveDispatchedSession(f.root, modeSetCommand, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	var warn strings.Builder
	tellModeCommand(c, suitePerson, &warn)
	return warn.String()
}

// The command is asked once after a switch, with the new record and no
// dialog, and again by the same switch, which is how a person retries.
func TestModeSetTellsTheModeCommand(t *testing.T) {
	f := tellFixture(t, modeAnswerScript(`"answer":"interactive"`), "")
	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeModeDoc(t, out)
	var req struct {
		SessionID string `json:"session_id"`
		Dialog    any    `json:"dialog"`
		Record    struct {
			Mode   string `json:"mode"`
			Origin string `json:"origin"`
			SetBy  string `json:"set_by"`
			SetAt  string `json:"set_at"`
		} `json:"record"`
	}
	data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "last-mode.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	if r := req.Record; req.SessionID != modeTestSession || req.Dialog != nil || r.Mode != "interactive" || r.Origin != "hand" || r.SetBy != "person" || r.SetAt != doc.SetAt {
		t.Errorf("request %s, want the switch %+v", data, doc)
	}
	if n := f.asks(t); n != 1 {
		t.Errorf("asked %d times, want 1", n)
	}
	if _, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	if n := f.asks(t); n != 2 {
		t.Errorf("asked %d times after the same switch, want 2", n)
	}
}

// A command that fails changes neither the switch nor the exit code, and is
// one line of warning.
func TestModeSetStandsWhenTheModeCommandFails(t *testing.T) {
	f := tellFixture(t, "cat >/dev/null\necho 'store away' >&2\nexit 3\n", "")
	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if doc := decodeModeDoc(t, out); !doc.Changed || doc.Mode != "interactive" {
		t.Errorf("document %+v", doc)
	}
	if got := f.told(t); strings.Count(got, "\n") != 1 || !strings.Contains(got, "answer-failed") || !strings.Contains(got, "store away") {
		t.Errorf("warning %q", got)
	}
}

// An agent's switch asks a plain command, and not one niwa would hand values
// from its environment or its secrets. A person's asks both.
func TestModeSetByAnAgentLeavesOutACommandWithValues(t *testing.T) {
	for _, c := range []struct {
		name, extra   string
		agent, person int
	}{
		{"plain", "", 1, 2},
		{"env", "env = [\"STORE_PLACE\"]\n", 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := tellFixture(t, modeAnswerScript(`"answer":"interactive"`), c.extra)
			placeAgent(t, modeTestSession)
			if _, err := f.set(t, "interactive"); err != nil {
				t.Fatal(err)
			}
			if n := f.asks(t); n != c.agent {
				t.Errorf("an agent's switch asked %d times, want %d", n, c.agent)
			}
			placeAs(t, suitePerson)
			if _, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
				t.Fatal(err)
			}
			if n := f.asks(t); n != c.person {
				t.Errorf("asked %d times after a person's switch, want %d", n, c.person)
			}
		})
	}
}

// A workspace with no mode command prints nothing.
func TestModeSetWithNoModeCommandSaysNothing(t *testing.T) {
	if got := newModeFixture(t, "auto").told(t); got != "" {
		t.Errorf("warning %q", got)
	}
}
