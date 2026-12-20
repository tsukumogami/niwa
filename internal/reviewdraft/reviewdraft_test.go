package reviewdraft

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

const head = "1111111111111111111111111111111111111111"

func ptr[T any](v T) *T { return &v }

// TestDigestVectors pins the digest to values computed outside this package:
// each is sha256sum over the canonical text in the comment, typed by hand
// after the prefix line.
func TestDigestVectors(t *testing.T) {
	for _, tc := range []struct {
		name string
		a    Approval
		want string
	}{
		{
			// ["acme/widget",7,"1111...","reviewer","COMMENT","Looks good.",[]]
			name: "no comments, owner and repository in mixed case",
			a:    Approval{Owner: "Acme", Repository: "Widget", Number: 7, Commit: head, Account: "reviewer", Verdict: VerdictComment, Body: "Looks good."},
			want: "d82064c35eb7ac183f59219408943bf4f1fd7ddb9d5e02509f4def708af7bdda",
		},
		{
			// Body "Two \"things\":\n\tone \\ <b>&\u0001 caf(e acute) (U+2028)end",
			// the last two characters raw in UTF-8; <, > and & unescaped;
			// the first comment's absent optionals as nulls.
			name: "escapes, raw Unicode, comments in the order written",
			a: Approval{
				Owner: "acme", Repository: "widget", Number: 7, Commit: head, Account: "reviewer", Verdict: VerdictRequestChanges,
				Body: "Two \"things\":\n\tone \\ <b>&\x01 caf\u00e9 \u2028end",
				Comments: []Comment{
					{Path: "cmd/main.go", Line: 12, Side: SideRight, Body: "First."},
					{Path: "a b.txt", Line: 9, Side: SideLeft, StartLine: ptr(3), StartSide: ptr(SideRight), Body: "Second."},
				},
			},
			want: "8242ca2ac1ddd3793a7e859d9115bff952f19560c62cac8b02a2767b4be548ed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.a.Digest(); got != tc.want {
				t.Fatalf("digest = %s, want %s\ncanonical: %s", got, tc.want, tc.a.canonical())
			}
		})
	}
}

// TestDigestCoversEveryField: a change to any one field changes the digest.
func TestDigestCoversEveryField(t *testing.T) {
	base := func() Approval {
		return Approval{Owner: "acme", Repository: "widget", Number: 7, Commit: head, Account: "reviewer", Verdict: VerdictComment, Body: "b",
			Comments: []Comment{{Path: "a", Line: 5, Side: SideRight, Body: "x"}, {Path: "b", Line: 6, Side: SideRight, Body: "y"}}}
	}
	seen := map[string]string{base().Digest(): "base"}
	for name, change := range map[string]func(*Approval){
		"owner":      func(a *Approval) { a.Owner = "other" },
		"repository": func(a *Approval) { a.Repository = "other" },
		"number":     func(a *Approval) { a.Number = 8 },
		"commit":     func(a *Approval) { a.Commit = strings.Repeat("2", 40) },
		"account":    func(a *Approval) { a.Account = "someone" },
		"verdict":    func(a *Approval) { a.Verdict = VerdictApprove },
		"body":       func(a *Approval) { a.Body = "c" },
		"path":       func(a *Approval) { a.Comments[0].Path = "c" },
		"line":       func(a *Approval) { a.Comments[0].Line = 9 },
		"side":       func(a *Approval) { a.Comments[0].Side = SideLeft },
		"start line": func(a *Approval) { a.Comments[0].StartLine = ptr(1) },
		"start side": func(a *Approval) { a.Comments[0].StartSide = ptr(SideLeft) },
		"comment":    func(a *Approval) { a.Comments[0].Body = "z" },
		"order":      func(a *Approval) { a.Comments[0], a.Comments[1] = a.Comments[1], a.Comments[0] },
		"dropped":    func(a *Approval) { a.Comments = a.Comments[:1] },
	} {
		a := base()
		change(&a)
		d := a.Digest()
		if other, dup := seen[d]; dup {
			t.Errorf("changing the %s gives the digest of %s", name, other)
		}
		seen[d] = name
	}
}

func TestParse(t *testing.T) {
	got, err := Parse([]byte(`{"schema":"niwa.review-draft/v1","reviewed_commit":"` + head + `","verdict":"APPROVE","body":"Fine.",
		"comments":[{"path":"a/b.go","line":4,"side":"RIGHT","start_line":null,"start_side":null,"body":"One."},
		{"path":"c.go","line":9,"side":"RIGHT","start_line":2,"start_side":"LEFT","body":"Two."}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := Draft{ReviewedCommit: head, Verdict: VerdictApprove, Body: "Fine.", Comments: []Comment{
		{Path: "a/b.go", Line: 4, Side: SideRight, Body: "One."},
		{Path: "c.go", Line: 9, Side: SideRight, StartLine: ptr(2), StartSide: ptr(SideLeft), Body: "Two."},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %+v, want %+v", got, want)
	}
	if _, err := Parse([]byte(`{"reviewed_commit":"` + head + `","verdict":"COMMENT","body":"No schema or comments."}`)); err != nil {
		t.Fatalf("schema and comments are optional: %v", err)
	}
}

// TestParseNamesTheField: every document that isn't a draft is an
// InvalidError naming where.
func TestParseNamesTheField(t *testing.T) {
	doc := func(rest string) string {
		return `{"reviewed_commit":"` + head + `","verdict":"COMMENT","body":"b"` + rest + `}`
	}
	comment := func(fields string) string { return doc(`,"comments":[{` + fields + `}]`) }
	for _, tc := range []struct{ name, in, field string }{
		{"empty file", "", "draft"},
		{"not JSON", "Looks good.", "draft"},
		{"cut short", `{"body":"b"`, "draft"},
		{"a list", `[]`, "draft"},
		{"null", `null`, "draft"},
		{"invalid UTF-8", "{\"body\":\"\xff\"}", "draft"},
		{"trailing data", doc("") + "{}", "draft"},
		{"unknown field", doc(`,"owner":"acme"`), `"owner"`},
		{"field in another case", doc(`,"Comments":[]`), `"Comments"`},
		{"repeated field", doc(`,"body":"c"`), "body"},
		{"another schema", doc(`,"schema":"niwa.review-draft/v2"`), "schema"},
		{"missing reviewed_commit", `{"verdict":"COMMENT","body":"b"}`, "reviewed_commit"},
		{"short reviewed_commit", `{"reviewed_commit":"1111111","verdict":"COMMENT","body":"b"}`, "reviewed_commit"},
		{"missing verdict", `{"reviewed_commit":"` + head + `","body":"b"}`, "verdict"},
		{"unknown verdict", `{"reviewed_commit":"` + head + `","verdict":"approve","body":"b"}`, "verdict"},
		{"missing body", `{"reviewed_commit":"` + head + `","verdict":"COMMENT"}`, "body"},
		{"null body", `{"reviewed_commit":"` + head + `","verdict":"COMMENT","body":null}`, "body"},
		{"nothing to post", `{"reviewed_commit":"` + head + `","verdict":"COMMENT","body":" \n"}`, "body"},
		{"null comments", doc(`,"comments":null`), "comments"},
		{"comment not an object", doc(`,"comments":["x"]`), "comments[0]"},
		{"unknown comment field", comment(`"path":"a","line":1,"side":"RIGHT","body":"x","position":3`), `comments[0]."position"`},
		{"comment with no path", comment(`"line":1,"side":"RIGHT","body":"x"`), "comments[0].path"},
		{"path leaving the repository", comment(`"path":"../a","line":1,"side":"RIGHT","body":"x"`), "comments[0].path"},
		{"path with an escape", comment(`"path":"a\u001b[2J","line":1,"side":"RIGHT","body":"x"`), "comments[0].path"},
		{"path with a bidi override", comment(`"path":"a\u202eb","line":1,"side":"RIGHT","body":"x"`), "comments[0].path"},
		{"missing line", comment(`"path":"a","side":"RIGHT","body":"x"`), "comments[0].line"},
		{"line zero", comment(`"path":"a","line":0,"side":"RIGHT","body":"x"`), "comments[0].line"},
		{"fractional line", comment(`"path":"a","line":1.5,"side":"RIGHT","body":"x"`), "comments[0].line"},
		{"unknown side", comment(`"path":"a","line":1,"side":"right","body":"x"`), "comments[0].side"},
		{"start_side alone", comment(`"path":"a","line":2,"side":"RIGHT","start_side":"LEFT","body":"x"`), "comments[0].start_side"},
		{"start_line after line", comment(`"path":"a","line":2,"side":"RIGHT","start_line":2,"body":"x"`), "comments[0].start_line"},
		{"blank comment", comment(`"path":"a","line":2,"side":"RIGHT","body":" "`), "comments[0].body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.in))
			var bad *InvalidError
			if !errors.As(err, &bad) || bad.Field != tc.field {
				t.Fatalf("Parse = %v, want an InvalidError for %s", err, tc.field)
			}
		})
	}
}

// TestParseQuotesAnUnknownName: a name the draft's author chose is printed
// quoted, in ASCII and cut.
func TestParseQuotesAnUnknownName(t *testing.T) {
	_, err := Parse([]byte(`{"\u001b]0;owned\u0007\u202e` + strings.Repeat("x", 500) + `":1}`))
	if err == nil {
		t.Fatal("an unknown field was accepted")
	}
	if msg := err.Error(); len(msg) > 200 || strings.ContainsAny(msg, "\x1b\x07\u202e") {
		t.Fatalf("the message carries the name as it is: %q", msg)
	}
}

func captured() Captured {
	return Captured{
		Schema: StoreSchema, Handle: "watch_acme_widget_7", Owner: "acme", Repository: "widget", Number: 7, Commit: head,
		Account: "reviewer", Verdict: VerdictComment, SuggestedVerdict: VerdictApprove, Body: "Fine.",
		Comments:   []Comment{{Path: "a.go", Line: 4, Side: SideRight, StartLine: ptr(2), StartSide: ptr(SideRight), Body: "One."}},
		CapturedAt: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC),
		Source:     Source{Size: 42, ModTime: time.Date(2026, 12, 20, 8, 0, 0, 123, time.UTC)},
	}
}

func TestStoreRoundTrip(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	if _, present, err := Load(home, root, captured().Handle); present || err != nil {
		t.Fatalf("an empty store: present %v, err %v", present, err)
	}
	if err := Save(home, root, captured()); err != nil {
		t.Fatal(err)
	}
	got, present, err := Load(home, root, captured().Handle)
	if err != nil || !present || !reflect.DeepEqual(got, captured()) {
		t.Fatalf("Load = %+v, %v, %v", got, present, err)
	}
	path := FilePath(home, root, captured().Handle)
	if want := filepath.Join(hostdir.WorkspaceDir(home, root), "review-drafts", "watch_acme_widget_7.json"); path != want {
		t.Fatalf("stored at %s, want %s", path, want)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: mode %v (%v), want %o", p, fi.Mode().Perm(), err, want)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("the store holds %d files, want only the draft", len(entries))
	}
}

func TestSaveRefusesWhatLoadWould(t *testing.T) {
	for name, change := range map[string]func(*Captured){
		"a handle that is a path": func(c *Captured) { c.Handle = "../x" },
		"no account":              func(c *Captured) { c.Account = "" },
		"a short commit":          func(c *Captured) { c.Commit = "1111111" },
		"an unknown verdict":      func(c *Captured) { c.Verdict = "PENDING" },
		"no capture time":         func(c *Captured) { c.CapturedAt = time.Time{} },
	} {
		home, root := t.TempDir(), t.TempDir()
		c := captured()
		change(&c)
		if err := Save(home, root, c); err == nil {
			t.Errorf("%s was written", name)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 0 {
			t.Errorf("%s left %v behind", name, entries)
		}
	}
}

// TestLoadRefusesAFileNiwaDidNotWrite: a stored file that isn't as niwa left
// it is an error, never a missing draft.
func TestLoadRefusesAFileNiwaDidNotWrite(t *testing.T) {
	handle := captured().Handle
	edit := func(old, new string) func(t *testing.T, path string) {
		return func(t *testing.T, path string) {
			data, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(data), old) {
				t.Fatalf("no %s in %s (%v)", old, data, err)
			}
			if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, new, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, spoil := range map[string]func(t *testing.T, path string){
		"a wider mode": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a symlink": func(t *testing.T, path string) {
			if err := os.Rename(path, path+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".real", path); err != nil {
				t.Fatal(err)
			}
		},
		"a second hard link": func(t *testing.T, path string) {
			if err := os.Link(path, path+".link"); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"another schema":   edit(StoreSchema, "niwa.review-capture/v2"),
		"an unknown field": edit(`"handle"`, `"extra": 1, "handle"`),
		"another handle":   edit(`"watch_acme_widget_7"`, `"watch_acme_widget_8"`),
		"a bad comment":    edit(`"a.go"`, `"/etc/passwd"`),
		"trailing data": func(t *testing.T, path string) {
			data, _ := os.ReadFile(path)
			if err := os.WriteFile(path, append(data, '{', '}'), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, root := t.TempDir(), t.TempDir()
			if err := Save(home, root, captured()); err != nil {
				t.Fatal(err)
			}
			spoil(t, FilePath(home, root, handle))
			if _, present, err := Load(home, root, handle); !present || !errors.Is(err, ErrUnreadable) {
				t.Fatalf("Load: present %v, err %v; want an ErrUnreadable", present, err)
			}
		})
	}
}
