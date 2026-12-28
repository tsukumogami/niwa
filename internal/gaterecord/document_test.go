package gaterecord

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode"
)

// written is r's document, as text and decoded.
func written(t *testing.T, r Record) (string, map[string]any) {
	t.Helper()
	var b bytes.Buffer
	if err := r.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b.Bytes(), &doc); err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	return b.String(), doc
}

func TestDocumentOfNoRecord(t *testing.T) {
	_, doc := written(t, mustRead(t, recordDir(t), sessA))
	entries, ok := doc["entries"].([]any)
	if doc["schema"] != "niwa.gate.record/v1" || !ok || len(entries) != 0 || doc["unread"] != 0.0 {
		t.Errorf("document %v", doc)
	}
}

// An entry is printed with every member it was stored with, one a later niwa
// added too. The mark is the reader's own: a stored one says nothing.
func TestDocumentKeepsTheEntryAndSetsTheMark(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, answer(sessA, 1), step(sessA, 2, Need{"merge-pr", true}))
	line := `{"v":1,"time":"2026-05-04T03:09:01Z","session":"` + sessA + `","entry":"answer","state":"bound","later":{"n":12345678901234567890},"disagrees":["level"]}` + "\n"
	f, err := os.OpenFile(file(dir, sessA), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line); err != nil || f.Close() != nil {
		t.Fatal(err)
	}
	text, doc := written(t, mustRead(t, dir, sessA))
	entries := doc["entries"].([]any)
	if len(entries) != 3 {
		t.Fatalf("%d entries", len(entries))
	}
	marked := entries[1].(map[string]any)
	if d, _ := json.Marshal(marked["disagrees"]); string(d) != `["authority"]` {
		t.Errorf("the step's mark is %s", d)
	}
	if _, ok := entries[2].(map[string]any)["disagrees"]; ok || !strings.Contains(text, "12345678901234567890") {
		t.Errorf("want the later member whole and no stored mark:\n%s", text)
	}
}

// Whatever a program wrote into a record, nothing that doesn't print reaches
// a terminal, in the document or in an entry's fields, and the document's
// values are the stored ones.
func TestHostileEntry(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 1))
	const bad = "a\u202e\u200b\u0085\U000E0041b"
	raw := `{"v":1,"time":"2026-05-04T03:09:01Z","session":"` + sessA + `","entry":"step","instance":"` + bad + `\u001b[2J","` + bad +
		`":1,"steps":[{"operation":"` + bad + strings.Repeat("x", 500) + `","needs":[{"authority":"` + bad + `","held":true}],"reason":"` + "\xff" + bad + `"}]}` + "\n"
	f, err := os.OpenFile(file(dir, sessA), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(raw); err != nil || f.Close() != nil {
		t.Fatal(err)
	}
	r := mustRead(t, dir, sessA)
	if len(r.Entries) != 2 {
		t.Fatalf("%d entries, %d unread", len(r.Entries), r.Unread)
	}
	printable := func(what, s string) {
		t.Helper()
		for _, c := range s {
			if c != '\n' && (!unicode.IsPrint(c) || c == unicode.ReplacementChar) {
				t.Errorf("%s holds %U: %q", what, c, s)
				return
			}
		}
	}
	text, doc := written(t, r)
	printable("the document", text)
	if got := doc["entries"].([]any)[1].(map[string]any)["instance"]; got != bad+"\x1b[2J" {
		t.Errorf("instance = %q, want the stored value", got)
	}
	e := r.Entries[1]
	for what, s := range map[string]string{"instance": e.Instance, "operation": e.Steps[0].Operation, "authority": e.Steps[0].Needs[0].Authority, "reason": e.Steps[0].Reason} {
		printable(what, strings.ReplaceAll(s, "\ufffd", ""))
	}
	if n := len(e.Steps[0].Operation); n > maxField {
		t.Errorf("an operation of %d bytes, want at most %d", n, maxField)
	}
}
