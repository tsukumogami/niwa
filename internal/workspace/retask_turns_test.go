package workspace

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

var retaskAt = time.Date(2026, 12, 7, 10, 0, 0, 123456789, time.UTC)

func retaskTurn(at time.Time) RetaskTurn {
	return RetaskTurn{
		At:         at,
		By:         attribution.Attribution{Kind: attribution.Agent, Session: movedSID, Evidence: "its caller key"},
		TextSHA256: strings.Repeat("ab", 32),
	}
}

func recordedTurns(t *testing.T, root string, turns ...RetaskTurn) string {
	t.Helper()
	for _, turn := range turns {
		if err := RecordRetaskTurn(t.Context(), root, stateSID, turn); err != nil {
			t.Fatal(err)
		}
	}
	path, err := RetaskTurnsPath(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRetaskTurnsRoundTrip(t *testing.T) {
	root := t.TempDir()
	first, second := retaskTurn(retaskAt), retaskTurn(retaskAt.Add(time.Hour))
	// A time in another zone names the same instant when it is read back.
	first.At = first.At.In(time.FixedZone("elsewhere", 3600))
	path := recordedTurns(t, root, first, second)
	got, err := ReadRetaskTurns(root, stateSID)
	if err != nil || len(got) != 2 {
		t.Fatalf("read %+v, %v; want both", got, err)
	}
	for i, want := range []RetaskTurn{first, second} {
		if !got[i].At.Equal(want.At) || got[i].By != want.By || got[i].TextSHA256 != want.TextSHA256 {
			t.Errorf("turn %d = %+v, want %+v", i, got[i], want)
		}
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file is %v, %v; want mode 0600", info, err)
	}
}

func TestRetaskTurnsKeepTheNewest(t *testing.T) {
	root := t.TempDir()
	for i := range MaxRetaskTurns + 3 {
		recordedTurns(t, root, retaskTurn(retaskAt.Add(time.Duration(i)*time.Minute)))
	}
	got, err := ReadRetaskTurns(root, stateSID)
	if err != nil || len(got) != MaxRetaskTurns || !got[0].At.Equal(retaskAt.Add(3*time.Minute)) {
		t.Errorf("%d turns from %v, %v; want the newest %d", len(got), got[0].At, err, MaxRetaskTurns)
	}
}

// A turn that can't stand in the file isn't written, and leaves what is there.
func TestRecordRetaskTurnRefuses(t *testing.T) {
	root := t.TempDir()
	recordedTurns(t, root, retaskTurn(retaskAt))
	for name, spoil := range map[string]func(*RetaskTurn){
		"no time":              func(r *RetaskTurn) { r.At = time.Time{} },
		"no kind":              func(r *RetaskTurn) { r.By.Kind = "" },
		"a session that isn't": func(r *RetaskTurn) { r.By.Session = "../x" },
		"no digest":            func(r *RetaskTurn) { r.TextSHA256 = "" },
		"the text itself":      func(r *RetaskTurn) { r.TextSHA256 = "please go on" },
		"a short digest":       func(r *RetaskTurn) { r.TextSHA256 = "abab" },
	} {
		turn := retaskTurn(retaskAt.Add(time.Hour))
		spoil(&turn)
		if err := RecordRetaskTurn(t.Context(), root, stateSID, turn); err == nil {
			t.Errorf("%s: recorded", name)
		}
	}
	if err := RecordRetaskTurn(t.Context(), root, "../x", retaskTurn(retaskAt)); err == nil {
		t.Error("recorded under something that isn't a session id")
	}
	if got, err := ReadRetaskTurns(root, stateSID); err != nil || len(got) != 1 {
		t.Errorf("read %+v, %v; want the one turn", got, err)
	}
}

// A file that can't be trusted is an error, never a list, and the next record
// replaces it.
func TestReadRetaskTurnsRefuses(t *testing.T) {
	good := `{"session_id":"` + stateSID + `","turns":[{"at":"2026-12-07T10:00:00.123456789Z","by":{"kind":"agent","session":"` + movedSID + `","evidence":"its caller key"},"text_sha256":"` + strings.Repeat("ab", 32) + `"}]}`
	write := func(data string, mode os.FileMode) func(t *testing.T, path string) {
		return func(t *testing.T, path string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		put func(*testing.T, string)
		ok  bool
	}{
		"as written":          {write(good, 0o600), true},
		"readable by others":  {write(good, 0o644), false},
		"cut short":           {write(good[:len(good)-3], 0o600), false},
		"another session's":   {write(strings.Replace(good, stateSID, movedSID, 1), 0o600), false},
		"an unknown kind":     {write(strings.Replace(good, `"agent"`, `"robot"`, 1), 0o600), false},
		"a digest in capital": {write(strings.Replace(good, "abab", "ABAB", 1), 0o600), false},
		"no time":             {write(strings.Replace(good, "2026-12-07T10:00:00.123456789Z", "0001-01-01T00:00:00Z", 1), 0o600), false},
		"too large":           {write(good+strings.Repeat(" ", MaxRetaskTurnsBytes), 0o600), false},
		"a link": {func(t *testing.T, path string) {
			t.Helper()
			write(good, 0o600)(t, path+".elsewhere")
			if err := os.Symlink(path+".elsewhere", path); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := recordedTurns(t, root, retaskTurn(retaskAt))
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			c.put(t, path)
			got, err := ReadRetaskTurns(root, stateSID)
			if (err == nil) != c.ok || c.ok != (len(got) == 1) {
				t.Errorf("read %+v, %v; want it read: %v", got, err, c.ok)
			}
			if errors.Is(err, fs.ErrNotExist) {
				t.Error("a file that is there reads as missing")
			}
			if c.ok {
				return
			}
			recordedTurns(t, root, retaskTurn(retaskAt.Add(time.Hour)))
			if got, err := ReadRetaskTurns(root, stateSID); err != nil || len(got) != 1 {
				t.Errorf("after the next record: %+v, %v; want that one alone", got, err)
			}
		})
	}
}

func TestReadRetaskTurnsMissing(t *testing.T) {
	if _, err := ReadRetaskTurns(t.TempDir(), stateSID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}

// The record goes with the session's state, and doesn't follow it to another
// session id.
func TestRetaskTurnsGoWithTheState(t *testing.T) {
	gone := func(t *testing.T, root string) {
		t.Helper()
		for _, id := range []string{stateSID, movedSID} {
			if _, err := ReadRetaskTurns(root, id); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("session %s: %v, want no record", id, err)
			}
		}
	}
	t.Run("removed", func(t *testing.T) {
		root := t.TempDir()
		seedState(t, root)
		recordedTurns(t, root, retaskTurn(retaskAt))
		if err := RemoveSessionState(root, stateSID); err != nil {
			t.Fatal(err)
		}
		gone(t, root)
	})
	t.Run("moved", func(t *testing.T) {
		root := t.TempDir()
		seedState(t, root)
		recordedTurns(t, root, retaskTurn(retaskAt))
		if err := MoveSessionState(t.Context(), root, stateSID, movedSID, "t"); err != nil {
			t.Fatal(err)
		}
		gone(t, root)
	})
}

// A file niwa writes states its version. One from before it did, which has no
// schema member, reads the same, and the next record gives it one.
func TestRetaskTurnsStateTheirVersion(t *testing.T) {
	root := t.TempDir()
	path := recordedTurns(t, root, retaskTurn(retaskAt))
	stated := func() any {
		t.Helper()
		doc := turnsDocument(t, path)
		return doc["schema"]
	}
	if got := stated(); got != "niwa.retask-turns/v1" {
		t.Errorf("the file states %v, want niwa.retask-turns/v1", got)
	}

	doc := turnsDocument(t, path)
	delete(doc, "schema")
	putTurnsDocument(t, path, doc)
	if got, err := ReadRetaskTurns(root, stateSID); err != nil || len(got) != 1 || got[0] != retaskTurn(retaskAt) {
		t.Errorf("without a schema member: %+v, %v; want the turn it holds", got, err)
	}
	recordedTurns(t, root, retaskTurn(retaskAt.Add(time.Hour)))
	if got, err := ReadRetaskTurns(root, stateSID); err != nil || len(got) != 2 {
		t.Errorf("after the next record: %+v, %v; want both turns", got, err)
	}
	if got := stated(); got != "niwa.retask-turns/v1" {
		t.Errorf("after the next record the file states %v, want niwa.retask-turns/v1", got)
	}
}

// A file with no schema member follows an older niwa's rules for a person, so
// the next record, which gives the file its version, keeps such a turn as
// unknown. The other kinds stay, and so does every turn of a file that states
// its version.
func TestAnOlderPersonsRetaskTurnReadsAsUnknown(t *testing.T) {
	of := func(at time.Duration, by attribution.Attribution) RetaskTurn {
		turn := retaskTurn(retaskAt.Add(at * time.Minute))
		turn.By = by
		return turn
	}
	held := []RetaskTurn{
		of(0, attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"}),
		of(1, attribution.Attribution{Kind: attribution.Agent, Session: movedSID, Evidence: "its caller key"}),
		of(2, attribution.Attribution{Kind: attribution.Agent, Evidence: "an agent variable"}),
		of(3, attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"}),
	}
	next := of(4, attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"})
	unknown := held[0]
	unknown.By = attribution.Attribution{Kind: attribution.Unknown, Evidence: olderPersonEvidence}

	for name, tc := range map[string]struct {
		stated bool
		want   []RetaskTurn
	}{
		"no version":       {false, append(append([]RetaskTurn{unknown}, held[1:]...), next)},
		"states a version": {true, append(append([]RetaskTurn{}, held...), next)},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := recordedTurns(t, root, held...)
			if !tc.stated {
				doc := turnsDocument(t, path)
				delete(doc, "schema")
				putTurnsDocument(t, path, doc)
			}
			recordedTurns(t, root, next)
			got, err := ReadRetaskTurns(root, stateSID)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("after the next record: %+v, %v; want %+v", got, err, tc.want)
			}
			if doc := turnsDocument(t, path); doc["schema"] != RetaskTurnsSchema {
				t.Errorf("the file states %v, want %s", doc["schema"], RetaskTurnsSchema)
			}
		})
	}
}

// A file of a version niwa doesn't know isn't read, and the next record
// replaces it.
func TestRetaskTurnsOfAnUnknownVersion(t *testing.T) {
	root := t.TempDir()
	path := recordedTurns(t, root, retaskTurn(retaskAt))
	doc := turnsDocument(t, path)
	doc["schema"] = "niwa.retask-turns/v2"
	putTurnsDocument(t, path, doc)
	if got, err := ReadRetaskTurns(root, stateSID); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read %+v, %v; want an error that says a file is there", got, err)
	}
	next := retaskTurn(retaskAt.Add(time.Hour))
	recordedTurns(t, root, next)
	if got, err := ReadRetaskTurns(root, stateSID); err != nil || len(got) != 1 || got[0] != next {
		t.Errorf("after the next record: %+v, %v; want that one alone", got, err)
	}
}

// A niwa from before the schema member decodes the file into this type with
// json.Unmarshal, and still finds what it did.
func TestAnOlderNiwaReadsTheRetaskTurns(t *testing.T) {
	path := recordedTurns(t, t.TempDir(), retaskTurn(retaskAt))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var older struct {
		SessionID string       `json:"session_id"`
		Turns     []RetaskTurn `json:"turns"`
	}
	if err := json.Unmarshal(data, &older); err != nil {
		t.Fatal(err)
	}
	if older.SessionID != stateSID || len(older.Turns) != 1 || older.Turns[0] != retaskTurn(retaskAt) {
		t.Errorf("an older niwa reads %+v, want the session and its turn", older)
	}
}

func turnsDocument(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func putTurnsDocument(t *testing.T, path string, doc map[string]any) {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
