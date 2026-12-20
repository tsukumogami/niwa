package reviewdraft

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func draftJSON(t *testing.T, body string, comments []Comment) []byte {
	t.Helper()
	if comments == nil {
		comments = []Comment{}
	}
	data, err := json.Marshal(map[string]any{
		"reviewed_commit": head, "verdict": VerdictComment, "body": body, "comments": comments,
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestParseRefusesCharactersOutsideTheAllowlist: each refused class is
// draft-invalid text naming the field, line, column and code point.
func TestParseRefusesCharactersOutsideTheAllowlist(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    string
	}{
		{"control character", "\x07"},
		{"carriage return", "\r"},
		{"C1 control", "\u0085"},
		{"bidirectional override", "\u202e"},
		{"bidirectional isolate", "\u2066"},
		{"zero-width space", "\u200b"},
		{"zero-width joiner", "\u200d"},
		{"byte order mark", "\ufeff"},
		{"soft hyphen", "\u00ad"},
		{"tag character", "\U000E0041"},
		{"variation selector", "\ufe0f"},
		{"supplementary variation selector", "\U000E0100"},
		{"Mongolian variation selector", "\u180b"},
		{"line separator", "\u2028"},
		{"private use", "\ue000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(draftJSON(t, "ok\nab"+tc.r+"c", nil))
			var inv *InvalidError
			if !errors.As(err, &inv) || inv.Field != "body" {
				t.Fatalf("err = %v, want an InvalidError on body", err)
			}
			if !strings.Contains(inv.Problem, "line 2, column 3") || !strings.Contains(inv.Problem, "U+") {
				t.Fatalf("problem = %q, want the line, column and code point", inv.Problem)
			}
		})
	}
}

// TestParseNamesTheFieldOfARefusedCharacter: a comment's body and path are
// checked too, and a path takes no newline or tab.
func TestParseNamesTheFieldOfARefusedCharacter(t *testing.T) {
	_, err := Parse(draftJSON(t, "ok", []Comment{{Path: "a.go", Line: 1, Side: SideRight, Body: "x\u202ey"}}))
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Field != "comments[0].body" || !strings.Contains(inv.Problem, "line 1, column 2") {
		t.Fatalf("err = %v, want comments[0].body at line 1, column 2", err)
	}
	_, err = Parse(draftJSON(t, "ok", []Comment{{Path: "a\tb.go", Line: 1, Side: SideRight, Body: "x"}}))
	if !errors.As(err, &inv) || inv.Field != "comments[0].path" {
		t.Fatalf("err = %v, want comments[0].path", err)
	}
}

// TestParseKeepsTextInsideTheAllowlist: letters of other scripts, combining
// marks, symbols, emoji, the no-break space, newline and tab all pass.
func TestParseKeepsTextInsideTheAllowlist(t *testing.T) {
	body := "Caf\u00e9 e\u0301 \u4f8b\u3048 \u043f\u0440\u0438\u043c\u0435\u0440 \U0001F600 \u00a0x\n\tindented ~ <b>&</b>"
	d, err := Parse(draftJSON(t, body, nil))
	if err != nil || d.Body != body {
		t.Fatalf("Parse = %v, %v", d.Body, err)
	}
}

// TestParseCapsSizes: a body or comment over MaxTextChars characters and more
// than MaxComments comments are refused; text at the cap passes, counted in
// characters, not bytes.
func TestParseCapsSizes(t *testing.T) {
	atCap := strings.Repeat("\u00e9", MaxTextChars)
	if _, err := Parse(draftJSON(t, atCap, nil)); err != nil {
		t.Fatalf("a body of %d characters: %v", MaxTextChars, err)
	}
	var inv *InvalidError
	if _, err := Parse(draftJSON(t, atCap+"x", nil)); !errors.As(err, &inv) || inv.Field != "body" || !strings.Contains(inv.Problem, "65537 characters") {
		t.Fatalf("an over-long body: %v", err)
	}
	long := []Comment{{Path: "a.go", Line: 1, Side: SideRight, Body: strings.Repeat("x", MaxTextChars+1)}}
	if _, err := Parse(draftJSON(t, "ok", long)); !errors.As(err, &inv) || inv.Field != "comments[0].body" {
		t.Fatalf("an over-long comment: %v", err)
	}
	many := make([]Comment, MaxComments+1)
	for i := range many {
		many[i] = Comment{Path: "a.go", Line: 1, Side: SideRight, Body: "x"}
	}
	if _, err := Parse(draftJSON(t, "ok", many)); !errors.As(err, &inv) || inv.Field != "comments" {
		t.Fatalf("too many comments: %v", err)
	}
	if _, err := Parse(draftJSON(t, "ok", many[:MaxComments])); err != nil {
		t.Fatalf("%d comments: %v", MaxComments, err)
	}
	longPath := []Comment{{Path: strings.Repeat("a", MaxPathBytes+1), Line: 1, Side: SideRight, Body: "x"}}
	if _, err := Parse(draftJSON(t, "ok", longPath)); !errors.As(err, &inv) || inv.Field != "comments[0].path" {
		t.Fatalf("an over-long path: %v", err)
	}
}

// TestSaveRefusesTextOutsideTheAllowlist: the store holds only text the
// parser would take, so an edit can't write what a capture refuses.
func TestSaveRefusesTextOutsideTheAllowlist(t *testing.T) {
	c := captured()
	c.Body = "fine\u202e"
	if err := Save(t.TempDir(), "/ws", c); err == nil || !strings.Contains(err.Error(), "U+202E") {
		t.Fatalf("Save = %v, want a refusal naming U+202E", err)
	}
}

// TestDraftDocumentParsesBack: the editor's copy is a draft document that
// parses to the captured text, with the suggested verdict as its verdict,
// and HTML characters as themselves.
func TestDraftDocumentParsesBack(t *testing.T) {
	c := captured()
	c.Verdict, c.SuggestedVerdict = VerdictApprove, VerdictRequestChanges
	c.Body = "a <b> & c"
	data, err := c.DraftDocument()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "a <b> & c") {
		t.Fatalf("document escapes HTML: %s", data)
	}
	d, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if d.ReviewedCommit != c.Commit || d.Verdict != VerdictRequestChanges || d.Body != c.Body || len(d.Comments) != len(c.Comments) {
		t.Fatalf("parsed back %+v from %s", d, data)
	}
}

func TestPunycodeVectors(t *testing.T) {
	for in, want := range map[string]string{
		"b\u00fccher":                          "bcher-kva",
		"m\u00fcnchen":                         "mnchen-3ya",
		"\u043f\u0440\u0438\u043c\u0435\u0440": "e1afmkfd",
		"\u4f8b\u3048":                         "r8jz45g",
	} {
		if got, ok := punycode(in); !ok || got != want {
			t.Errorf("punycode(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func TestASCIIHost(t *testing.T) {
	for in, want := range map[string]string{
		"Example.COM":         "example.com",
		"example.com.":        "example.com",
		"\u0430pple.com":      "xn--pple-43d.com",
		"b\u00fccher.example": "xn--bcher-kva.example",
		"[::1]":               "[::1]",
		// Full-width letters aren't mapped to ASCII: the host shows as
		// punycode, never as the example.com it looks like.
		"\uff45xample.com": "xn--xample-hy68a.com",
		"%65vil.com":       "",
		"a b.com":          "",
		"":                 "",
	} {
		got, ok := asciiHost(in)
		if got != want || ok != (want != "") {
			t.Errorf("asciiHost(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}
