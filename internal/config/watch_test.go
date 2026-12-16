package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWatchDocumentsKey pins the [watch] documents switch: off when the table
// or key is absent, on when set, and parsed without an unknown-field warning.
func TestWatchDocumentsKey(t *testing.T) {
	if parseWorkspaceTOML(t, "[workspace]\nname = \"ws\"\n").Watch.Documents {
		t.Error("absent [watch] decoded as documents = true, want off by default")
	}
	if parseWorkspaceTOML(t, "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = false\n").Watch.Documents {
		t.Error("documents = false decoded as true")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "workspace.toml")
	if err := os.WriteFile(path, []byte("[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !res.Config.Watch.Documents {
		t.Error("documents = true decoded as false")
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "watch") {
			t.Errorf("unexpected warning for [watch] documents: %s", w)
		}
	}
}

// TestWatchReviewsKey pins the [watch] reviews switch: on when the table or
// key is absent, so a config written before the key existed keeps its review
// source; off only with reviews = false; parsed without an unknown-field
// warning beside documents.
func TestWatchReviewsKey(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"no [watch] table", "[workspace]\nname = \"ws\"\n", true},
		{"documents only set", "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n", true},
		{"reviews = true", "[workspace]\nname = \"ws\"\n\n[watch]\nreviews = true\n", true},
		{"reviews = false", "[workspace]\nname = \"ws\"\n\n[watch]\nreviews = false\n", false},
		{"documents on, reviews off", "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\nreviews = false\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseWorkspaceTOML(t, c.body).Watch.ReviewsEnabled(); got != c.want {
				t.Errorf("ReviewsEnabled() = %v, want %v", got, c.want)
			}
		})
	}

	path := filepath.Join(t.TempDir(), "workspace.toml")
	if err := os.WriteFile(path, []byte("[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\nreviews = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !res.Config.Watch.Documents || res.Config.Watch.ReviewsEnabled() {
		t.Errorf("documents = true, reviews = false loaded as documents=%v reviews=%v", res.Config.Watch.Documents, res.Config.Watch.ReviewsEnabled())
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "watch") {
			t.Errorf("unexpected warning for [watch] reviews: %s", w)
		}
	}
}

// fixtureDocumentLayout is a document layout of no real workflow plugin, in
// the shape a workspace config gives it.
const fixtureDocumentLayout = `
[watch.document_session]
plugin = "fixture-flow"
command = "next-stage"

[[watch.document_kinds]]
prefix = "IDEA-"
directories = ["notes/ideas"]
watched = true

[[watch.document_kinds]]
prefix = "SPEC_"
directories = ["notes/specs", "notes/specs/v2"]
`

// TestWatchDocumentLayoutKeys pins the layout tables: they decode in order,
// with no unknown-field warning, and a config without them has no layout.
func TestWatchDocumentLayoutKeys(t *testing.T) {
	if parseWorkspaceTOML(t, "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n").Watch.HasDocumentLayout() {
		t.Error("a config with no layout tables has a layout")
	}
	path := filepath.Join(t.TempDir(), "workspace.toml")
	body := "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n" + fixtureDocumentLayout
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "watch") {
			t.Errorf("unexpected warning for the layout: %s", w)
		}
	}
	w := res.Config.Watch
	if w.DocumentSession == nil || w.DocumentSession.Plugin != "fixture-flow" || w.DocumentSession.Command != "next-stage" {
		t.Fatalf("document_session = %+v", w.DocumentSession)
	}
	if len(w.DocumentKinds) != 2 || w.DocumentKinds[0].Prefix != "IDEA-" || !w.DocumentKinds[0].Watched ||
		w.DocumentKinds[1].Prefix != "SPEC_" || w.DocumentKinds[1].Watched || w.DocumentKinds[1].Directories[1] != "notes/specs/v2" {
		t.Fatalf("document_kinds = %+v", w.DocumentKinds)
	}
}

// TestWatchDocumentLayoutRefused pins every value the layout refuses at
// load: each reaches a prompt, a forge query or a launch, so each has a
// fixed form, and a directory can never leave the repository.
func TestWatchDocumentLayoutRefused(t *testing.T) {
	session := "[watch.document_session]\nplugin = \"fixture-flow\"\ncommand = \"next-stage\"\n"
	kind := func(prefix, dirs string, watched bool) string {
		return fmt.Sprintf("\n[[watch.document_kinds]]\nprefix = %q\ndirectories = %s\nwatched = %v\n", prefix, dirs, watched)
	}
	good := kind("IDEA-", `["notes/ideas"]`, true)
	cases := []struct{ name, body, want string }{
		{"kinds without session", good, "[watch.document_session] isn't"},
		{"session without kinds", session, "no [[watch.document_kinds]]"},
		{"plugin with a slash", strings.Replace(session, "fixture-flow", "a/b", 1) + good, "plugin"},
		{"plugin with a colon", strings.Replace(session, "fixture-flow", "a:b", 1) + good, "plugin"},
		{"empty plugin", strings.Replace(session, "fixture-flow", "", 1) + good, "plugin"},
		{"command with a space", strings.Replace(session, "next-stage", "next stage", 1) + good, "command"},
		{"command with a dot dot", strings.Replace(session, "next-stage", "..", 1) + good, "command"},
		{"command with a newline", strings.Replace(session, `"next-stage"`, `"a\nb"`, 1) + good, "command"},
		{"parent directory", session + kind("IDEA-", `["../outside"]`, true), "directory"},
		{"parent part inside", session + kind("IDEA-", `["notes/../../x"]`, true), "directory"},
		{"dot part", session + kind("IDEA-", `["./notes"]`, true), "directory"},
		{"absolute directory", session + kind("IDEA-", `["/etc"]`, true), "directory"},
		{"trailing slash", session + kind("IDEA-", `["notes/"]`, true), "directory"},
		{"empty part", session + kind("IDEA-", `["notes//ideas"]`, true), "directory"},
		{"hidden directory", session + kind("IDEA-", `[".git"]`, true), "directory"},
		{"backslash", session + kind("IDEA-", `["notes\\ideas"]`, true), "directory"},
		{"colon in directory", session + kind("IDEA-", `["HEAD:notes"]`, true), "directory"},
		{"empty directory", session + kind("IDEA-", `[""]`, true), "directory"},
		{"no directories", session + kind("IDEA-", `[]`, true), "directories is empty"},
		{"repeated directory", session + kind("IDEA-", `["notes", "notes"]`, true), "given twice"},
		{"too many parts", session + kind("IDEA-", `["a/b/c/d/e/f/g/h/i"]`, true), "parts"},
		{"too many directories", session + kind("IDEA-", `["a", "b", "c", "d", "e"]`, true), "at most"},
		{"prefix with a slash", session + kind("x/IDEA-", `["notes"]`, true), "prefix"},
		{"prefix with a dot", session + kind("IDEA.", `["notes"]`, true), "prefix"},
		{"empty prefix", session + kind("", `["notes"]`, true), "prefix"},
		{"repeated prefix", session + good + kind("IDEA-", `["other"]`, false), "earlier kind"},
		{"later prefix extends an earlier one", session + kind("PRD-", `["docs/prds"]`, true) + kind("PRD-X-", `["docs/other"]`, false),
			`[[watch.document_kinds]] entry 2: prefix "PRD-X-" and entry 1's prefix "PRD-": one starts with the other`},
		{"earlier prefix extends a later one", session + kind("PRD-X-", `["docs/prds"]`, true) + good + kind("PRD-", `["docs/prds"]`, false),
			`[[watch.document_kinds]] entry 3: prefix "PRD-" and entry 1's prefix "PRD-X-": one starts with the other`},
		{"no watched kind", session + kind("IDEA-", `["notes"]`, false), "watched = true"},
		{"unknown session key", strings.Replace(session, "command", "commnd", 1) + good, "unknown key watch.document_session.commnd"},
		{"unknown kind key", session + strings.Replace(good, "watched", "wached", 1), "unknown key watch.document_kinds.wached"},
	}
	nine := session
	for i := 0; i < MaxDocumentKinds+1; i++ {
		nine += kind(fmt.Sprintf("K%d-", i), fmt.Sprintf(`["d%d"]`, i), true)
	}
	cases = append(cases, struct{ name, body, want string }{"too many kinds", nine, "at most"})
	many := session
	for i := 0; i < 5; i++ {
		many += kind(fmt.Sprintf("K%d-", i), fmt.Sprintf(`["a%d", "b%d", "c%d", "d%d"]`, i, i, i, i), true)
	}
	cases = append(cases, struct{ name, body, want string }{"too many distinct directories", many, "distinct directories"})

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "workspace.toml")
			body := "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n\n" + c.body
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatalf("Load accepted:\n%s", c.body)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want it to mention %q", err, c.want)
			}
		})
	}
}
