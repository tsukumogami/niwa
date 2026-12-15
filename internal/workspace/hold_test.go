package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

const holdSID = "b2222222-2222-4222-8222-222222222222"

func TestWriteHold(t *testing.T) {
	root := t.TempDir()
	before := time.Now().UTC().Add(-2 * time.Second)
	h, err := WriteHold(root, holdSID, "need the API key")
	if err != nil {
		t.Fatal(err)
	}
	if h.Schema != HoldSchema || h.SessionID != holdSID || h.Reason != "need the API key" {
		t.Errorf("hold = %+v", h)
	}
	if h.SetAt.Before(before) || h.SetAt.Location() != time.UTC {
		t.Errorf("set_at = %v, want a UTC time near now", h.SetAt)
	}
	for path, want := range map[string]fs.FileMode{
		LaunchDir(root): 0o700,
		HoldDir(root):   0o700,
		filepath.Join(HoldDir(root), holdSID+".json"): 0o600,
	} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want mode %04o", path, info, err, want)
		}
	}
	entries, _ := os.ReadDir(HoldDir(root))
	if len(entries) != 1 {
		t.Errorf("the hold directory holds %d entries, want only the hold", len(entries))
	}
	// The file is the document: schema first, set_at as RFC 3339.
	raw, err := os.ReadFile(filepath.Join(HoldDir(root), holdSID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "{\n  \"schema\": \"niwa.held-for-person/v1\"") || !strings.Contains(string(raw), "\"set_at\": \""+h.SetAt.Format(time.RFC3339)+"\"") {
		t.Errorf("hold file = %s", raw)
	}

	// A second write replaces the first.
	if _, err := WriteHold(root, holdSID, "waiting on the owner"); err != nil {
		t.Fatal(err)
	}
	got, err := ReadHold(root, holdSID)
	if err != nil || got.Reason != "waiting on the owner" {
		t.Errorf("after a rewrite: %+v, %v", got, err)
	}
}

func TestWriteHold_Refusals(t *testing.T) {
	root := t.TempDir()
	if _, err := WriteHold(root, "../x", "why"); err == nil {
		t.Error("wrote a hold for a path, not a session id")
	}
	if _, err := WriteHold(root, holdSID, "line\nbreak"); err == nil {
		t.Error("wrote a hold with an invalid reason")
	}
	if _, err := os.Stat(HoldDir(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused write created the hold directory: %v", err)
	}
}

func TestReadHold(t *testing.T) {
	root := t.TempDir()
	if _, err := ReadHold(root, holdSID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read with no hold: %v, want not-exist", err)
	}
	if _, err := ReadHold(root, "not-a-session"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read of a bad session id: %v, want a plain error", err)
	}
	if _, err := WriteHold(root, holdSID, "why"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(HoldDir(root), holdSID+".json")
	valid := `{"schema":"niwa.held-for-person/v1","session_id":"` + holdSID + `","reason":"why","set_at":"2026-01-02T03:04:05Z"}`

	cases := []struct {
		name string
		body string
		mode os.FileMode
	}{
		{"not json", "{", 0o600},
		{"wrong schema", strings.Replace(valid, "held-for-person/v1", "held-for-person/v2", 1), 0o600},
		{"another session", strings.Replace(valid, holdSID, "c3333333-3333-4333-8333-333333333333", 1), 0o600},
		{"a control character in the reason", strings.Replace(valid, `"why"`, `"a\u001bb"`, 1), 0o600},
		{"no set_at", strings.Replace(valid, `,"set_at":"2026-01-02T03:04:05Z"`, "", 1), 0o600},
		{"too large", strings.Repeat(" ", MaxHoldBytes+1) + valid, 0o600},
		{"loose mode", valid, 0o644},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, c.mode); err != nil {
				t.Fatal(err)
			}
			_, err := ReadHold(root, holdSID)
			if err == nil {
				t.Fatal("read an unusable hold")
			}
			if errors.Is(err, fs.ErrNotExist) {
				t.Errorf("an unusable hold reads as absent: %v", err)
			}
		})
	}

	t.Run("valid", func(t *testing.T) {
		if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		h, err := ReadHold(root, holdSID)
		if err != nil || h.Reason != "why" || !h.SetAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
			t.Errorf("hold = %+v, err %v", h, err)
		}
	})

	t.Run("a symlink", func(t *testing.T) {
		other := filepath.Join(t.TempDir(), "elsewhere.json")
		if err := os.WriteFile(other, []byte(valid), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, path); err != nil {
			t.Fatal(err)
		}
		_, err := ReadHold(root, holdSID)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("read through a symlink: %v, want a plain error", err)
		}
	})
}

func TestRemoveHold(t *testing.T) {
	root := t.TempDir()
	if removed, err := RemoveHold(root, holdSID); err != nil || removed {
		t.Errorf("removing a gone hold: %v, %v", removed, err)
	}
	if _, err := WriteHold(root, holdSID, "why"); err != nil {
		t.Fatal(err)
	}
	if removed, err := RemoveHold(root, holdSID); err != nil || !removed {
		t.Errorf("removing a hold: %v, %v", removed, err)
	}
	if _, err := ReadHold(root, holdSID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read after remove: %v, want not-exist", err)
	}
	if _, err := RemoveHold(root, "../x"); err == nil {
		t.Error("removed a hold for a path, not a session id")
	}
}

func TestValidateHoldReason(t *testing.T) {
	valid := []string{
		"need the API key",
		"waiting on the owner's go-ahead (ticket 12)",
		"esperando a resposta do usuário",
		strings.Repeat("a", MaxHoldReasonBytes),
	}
	for _, r := range valid {
		if err := ValidateHoldReason(r); err != nil {
			t.Errorf("ValidateHoldReason(%q) = %v, want nil", r, err)
		}
	}
	invalid := map[string]string{
		"empty":               "",
		"blank":               "   ",
		"too long":            strings.Repeat("a", MaxHoldReasonBytes+1),
		"invalid UTF-8":       "a\xffb",
		"newline":             "a\nb",
		"carriage return":     "a\rb",
		"tab":                 "a\tb",
		"NUL":                 "a\x00b",
		"escape":              "a\x1b[31mb",
		"DEL":                 "a\x7fb",
		"C1 control":          "a\u0085b",
		"C1 CSI":              "a\u009bb",
		"line separator":      "a\u2028b",
		"paragraph separator": "a\u2029b",
		"right-to-left mark":  "a\u200fb",
		"bidi override":       "a\u202eb",
		"bidi isolate":        "a\u2066b",
		"zero-width space":    "a\u200bb",
		"byte order mark":     "a\ufeffb",
		"soft hyphen":         "a\u00adb",
	}
	for name, r := range invalid {
		if err := ValidateHoldReason(r); err == nil {
			t.Errorf("%s: ValidateHoldReason(%q) = nil, want an error", name, r)
		}
	}
}

// A hold reads as one a person asked for unless an identified agent set it
// and the hold records that its turn wasn't a person's. The record survives
// a move to a new session id.
func TestHoldPersonAsked(t *testing.T) {
	agent := attribution.Attribution{Kind: attribution.Agent, Session: holdSID, Evidence: "caller key"}
	unidentified := attribution.Attribution{Kind: attribution.Agent, Evidence: "ancestor 1 is claude"}
	person := attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"}
	yes, no := true, false
	cases := []struct {
		name string
		hold Hold
		want bool
	}{
		{"no attribution, no turn record", Hold{}, true},
		{"an agent, no turn record", Hold{Attribution: &agent}, true},
		{"no attribution, an agent's turn", Hold{PersonTurn: &no}, true},
		{"an agent in a person's turn", Hold{Attribution: &agent, PersonTurn: &yes}, true},
		{"a person", Hold{Attribution: &person, PersonTurn: &no}, true},
		{"an unidentified agent", Hold{Attribution: &unidentified, PersonTurn: &no}, true},
		{"an identified agent in its own turn", Hold{Attribution: &agent, PersonTurn: &no}, false},
	}
	for _, tc := range cases {
		if got := tc.hold.PersonAsked(); got != tc.want {
			t.Errorf("%s: PersonAsked = %v, want %v", tc.name, got, tc.want)
		}
	}

	root := t.TempDir()
	if _, err := WriteHoldInTurn(root, holdSID, "why", &agent, false); err != nil {
		t.Fatal(err)
	}
	to := "c3333333-3333-4333-8333-333333333333"
	if _, err := MoveHold(root, holdSID, to); err != nil {
		t.Fatal(err)
	}
	moved, err := ReadHold(root, to)
	if err != nil || moved.PersonTurn == nil || *moved.PersonTurn || moved.PersonAsked() {
		t.Errorf("moved hold = %+v, %v; want person_turn false kept", moved, err)
	}
	if moved.Attribution == nil || *moved.Attribution != agent {
		t.Errorf("moved attribution = %+v, want %+v kept", moved.Attribution, agent)
	}

	// The locked move keeps them too.
	back := "c4444444-4444-4444-8444-444444444444"
	if ok, err := MoveHoldLocked(context.Background(), root, to, back, "test"); err != nil || !ok {
		t.Fatalf("MoveHoldLocked = %v, %v", ok, err)
	}
	moved, err = ReadHold(root, back)
	if err != nil || moved.PersonTurn == nil || *moved.PersonTurn || moved.Attribution == nil || *moved.Attribution != agent {
		t.Errorf("locked move's hold = %+v, %v; want attribution and person_turn kept", moved, err)
	}
}
