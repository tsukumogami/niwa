package watch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readGuardFixture is a home directory holding the developer's koto home,
// a workspace with an instance, and two handles' koto stores, one of them
// this session's with a decided/ copy beside its live/.
type readGuardFixture struct {
	home, inst string
	store      KotoStore
	other      string
}

func newReadGuardFixture(t *testing.T) readGuardFixture {
	t.Helper()
	home := t.TempDir()
	ws := filepath.Join(home, "ws")
	store, err := NewKotoStore(home, ws, filepath.Join(home, ".koto"), "doc_alpha-1a2b3c4d")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(store.StoresRoot, "doc_beta-5e6f7a8b", "live")
	inst := filepath.Join(ws, "inst")
	for _, d := range []string{inst, filepath.Join(store.KotoHome, "owner"), filepath.Join(store.Decided(), "sessions"), other, filepath.Join(store.Live, "sessions")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(store.KotoHome, "owner", "key"), filepath.Join(inst, "notes.md"), filepath.Join(store.Live, "sessions", "s.jsonl")} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	return readGuardFixture{home: home, inst: inst, store: store, other: other}
}

// call runs the read guard on one tool call made from the instance.
func (f readGuardFixture) call(t *testing.T, tool string, input map[string]any) (int, string) {
	t.Helper()
	return f.callFrom(t, f.inst, tool, input)
}

func (f readGuardFixture) callFrom(t *testing.T, cwd, tool string, input map[string]any) (int, string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": input, "cwd": cwd})
	var stderr strings.Builder
	code := GuardReadDecision(strings.NewReader(string(payload)), &stderr, f.store.Live, f.store.StoresRoot, f.store.KotoHome)
	return code, stderr.String()
}

// The read guard refuses a Read, a search root or a Glob pattern that equals,
// lies inside, or contains the developer's koto home, another handle's store
// or this handle's decided/, ancestors and absolute patterns included.
func TestGuardReadDecision_Refuses(t *testing.T) {
	f := newReadGuardFixture(t)
	s := f.store
	cases := []struct {
		name  string
		tool  string
		input map[string]any
	}{
		{"read koto home file", "Read", map[string]any{"file_path": filepath.Join(s.KotoHome, "owner", "key")}},
		{"read koto home", "Read", map[string]any{"file_path": s.KotoHome}},
		{"read koto home other case", "Read", map[string]any{"file_path": filepath.Join(f.home, ".KOTO", "owner", "key")}},
		{"read koto home by tilde", "Read", map[string]any{"file_path": "~/.koto/owner/key"}},
		{"read decided", "Read", map[string]any{"file_path": filepath.Join(s.Decided(), "sessions", "s.jsonl")}},
		{"read decided through live", "Read", map[string]any{"file_path": filepath.Join(s.Live, "..", "decided", "x")}},
		{"read other store", "Read", map[string]any{"file_path": filepath.Join(f.other, "sessions", "x")}},
		{"read handle dir", "Read", map[string]any{"file_path": s.Dir()}},
		{"read stores root", "Read", map[string]any{"file_path": s.StoresRoot}},
		{"grep home", "Grep", map[string]any{"pattern": "key", "path": f.home}},
		{"grep niwa dir", "Grep", map[string]any{"pattern": "key", "path": filepath.Join(f.home, ".niwa")}},
		{"grep filesystem root", "Grep", map[string]any{"pattern": "key", "path": "/"}},
		{"grep tilde", "Grep", map[string]any{"pattern": "key", "path": "~"}},
		{"grep relative climb", "Grep", map[string]any{"pattern": "key", "path": "../.."}},
		{"grep decided", "Grep", map[string]any{"pattern": "key", "path": s.Decided()}},
		{"glob absolute into koto home", "Glob", map[string]any{"pattern": s.KotoHome + "/**"}},
		{"glob absolute from home", "Glob", map[string]any{"pattern": f.home + "/**/*.toml"}},
		{"glob absolute from root", "Glob", map[string]any{"pattern": "/**/key"}},
		{"glob tilde", "Glob", map[string]any{"pattern": "~/**"}},
		{"glob path at niwa dir", "Glob", map[string]any{"pattern": "**/*", "path": filepath.Join(f.home, ".niwa")}},
		{"glob relative climb", "Glob", map[string]any{"pattern": "../../.koto/*"}},
		{"glob climb after wildcard", "Glob", map[string]any{"pattern": "*/../../../.koto/owner/key"}},
		{"glob brace alternative", "Glob", map[string]any{"pattern": "{notes.md," + s.Decided() + "/*}"}},
		{"glob nested brace", "Glob", map[string]any{"pattern": "{a,{b," + f.other + "}}/*"}},
		{"glob other store", "Glob", map[string]any{"pattern": "*", "path": f.other}},
	}
	for _, tc := range cases {
		if code, stderr := f.call(t, tc.tool, tc.input); code != 2 {
			t.Errorf("%s: %s %v = %d; want 2 (denied)\n%s", tc.name, tc.tool, tc.input, code, stderr)
		}
	}
	// With no path, a search runs from the working directory: from the home
	// directory it holds the koto home.
	if code, _ := f.callFrom(t, f.home, "Grep", map[string]any{"pattern": "key"}); code != 2 {
		t.Errorf("a Grep with no path from the home directory = %d; want 2", code)
	}
	if code, _ := f.callFrom(t, f.home, "Glob", map[string]any{"pattern": "**/key"}); code != 2 {
		t.Errorf("a Glob with no path from the home directory = %d; want 2", code)
	}
}

// A symlink in the instance that points at a denied path is resolved before
// the guard matches, for a file, a search root and a Glob pattern.
func TestGuardReadDecision_ResolvesSymlinks(t *testing.T) {
	f := newReadGuardFixture(t)
	s := f.store
	links := map[string]string{
		"koto":    s.KotoHome,
		"decided": s.Decided(),
		"other":   f.other,
		"up":      f.home,
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(f.inst, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Read", map[string]any{"file_path": filepath.Join(f.inst, "koto", "owner", "key")}},
		{"Read", map[string]any{"file_path": filepath.Join(f.inst, "decided", "sessions", "s.jsonl")}},
		{"Read", map[string]any{"file_path": filepath.Join(f.inst, "other", "x")}},
		{"Grep", map[string]any{"pattern": "k", "path": filepath.Join(f.inst, "up")}},
		{"Grep", map[string]any{"pattern": "k", "path": "decided"}},
		{"Glob", map[string]any{"pattern": "koto/**"}},
		{"Glob", map[string]any{"pattern": "*", "path": filepath.Join(f.inst, "other")}},
	} {
		if code, stderr := f.call(t, c.tool, c.input); code != 2 {
			t.Errorf("%s %v through a symlink = %d; want 2\n%s", c.tool, c.input, code, stderr)
		}
	}
	// A ".." after a symlink climbs out of the link's target, not back to
	// the directory holding the link: inst/sub/../x reads decided/x when sub
	// points at decided/sessions. The raw strings keep the ".." in place.
	sub := filepath.Join(s.Decided(), "sessions")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, filepath.Join(f.inst, "sub")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Read", map[string]any{"file_path": f.inst + "/sub/../x"}},
		{"Grep", map[string]any{"pattern": "k", "path": f.inst + "/sub/.."}},
		{"Grep", map[string]any{"pattern": "k", "path": "sub/.."}},
		{"Glob", map[string]any{"pattern": "sub/../*"}},
		{"Glob", map[string]any{"pattern": f.inst + "/sub/../**"}},
	} {
		if code, stderr := f.call(t, c.tool, c.input); code != 2 {
			t.Errorf("%s %v climbing out of a symlink = %d; want 2\n%s", c.tool, c.input, code, stderr)
		}
	}
	// A dangling link can't be resolved, so the guard can't say where it
	// reads and denies.
	if err := os.Symlink(filepath.Join(f.home, "gone", "x"), filepath.Join(f.inst, "dangling")); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.call(t, "Read", map[string]any{"file_path": filepath.Join(f.inst, "dangling", "y")}); code != 2 {
		t.Errorf("a Read through a dangling link = %d; want 2", code)
	}
	if err := os.Symlink(filepath.Join(f.inst, "loop"), filepath.Join(f.inst, "loop")); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.call(t, "Read", map[string]any{"file_path": filepath.Join(f.inst, "loop", "x")}); code != 2 {
		t.Errorf("a Read through a looping link = %d; want 2", code)
	}
}

// The other direction of a ".." after a symlink: inst/l -> inst/a/b/c, so
// inst/l/../../../.koto/owner/key walks physically to inst/.koto/owner/key,
// which isn't denied, while a lexical clean, the way the tool may normalize
// the path before it opens it, reads it as the developer's koto home. Either
// spelling being denied refuses the call.
func TestGuardReadDecision_DotDotJudgedBothWays(t *testing.T) {
	f := newReadGuardFixture(t)
	deep := filepath.Join(f.inst, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(deep, filepath.Join(f.inst, "l")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Read", map[string]any{"file_path": f.inst + "/l/../../../.koto/owner/key"}},
		{"Read", map[string]any{"file_path": "l/../../../.koto/owner/key"}},
		{"Grep", map[string]any{"pattern": "k", "path": f.inst + "/l/../../../.koto"}},
		{"Glob", map[string]any{"pattern": "l/../../../.koto/**"}},
	} {
		if code, stderr := f.call(t, c.tool, c.input); code != 2 {
			t.Errorf("%s %v whose lexical spelling is the koto home = %d; want 2\n%s", c.tool, c.input, code, stderr)
		}
	}
	// A ".." whose two spellings agree on an allowed path still goes on.
	if code, stderr := f.call(t, "Read", map[string]any{"file_path": f.inst + "/a/b/../b/c"}); code != 0 {
		t.Errorf("a Read through real directories = %d; want 0\n%s", code, stderr)
	}
}

// An extglob group in a Glob pattern counts as a wildcard, so its static
// prefix stops before it and the guard judges the directory above.
func TestGuardReadDecision_ExtglobIsAWildcard(t *testing.T) {
	f := newReadGuardFixture(t)
	if code, stderr := f.call(t, "Glob", map[string]any{"pattern": f.home + "/@(.koto)/**"}); code != 2 {
		t.Errorf("Glob through @(.koto) = %d; want 2\n%s", code, stderr)
	}
}

// Reads inside the instance, inside this handle's own live/ store and
// elsewhere outside every denied path go on.
func TestGuardReadDecision_Allows(t *testing.T) {
	f := newReadGuardFixture(t)
	s := f.store
	elsewhere := t.TempDir()
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Read", map[string]any{"file_path": filepath.Join(f.inst, "notes.md")}},
		{"Read", map[string]any{"file_path": filepath.Join(s.Live, "sessions", "s.jsonl")}},
		{"Read", map[string]any{"file_path": filepath.Join(elsewhere, "x")}},
		{"Grep", map[string]any{"pattern": "k"}},
		{"Grep", map[string]any{"pattern": "k", "path": f.inst}},
		{"Grep", map[string]any{"pattern": "k", "path": s.Live}},
		{"Grep", map[string]any{"pattern": "k", "path": "notes.md", "glob": "*.md"}},
		{"Glob", map[string]any{"pattern": "**/*.md"}},
		{"Glob", map[string]any{"pattern": "{notes,draft}.md"}},
		{"Glob", map[string]any{"pattern": s.Live + "/**/*.jsonl"}},
		{"Glob", map[string]any{"pattern": "*", "path": s.Live}},
		{"Glob", map[string]any{"pattern": "../inst/*.md"}},
	} {
		if code, stderr := f.call(t, c.tool, c.input); code != 0 {
			t.Errorf("%s %v = %d; want 0 (allowed)\n%s", c.tool, c.input, code, stderr)
		}
	}
}

// Input the guard can't decide is denied.
func TestGuardReadDecision_FailsClosed(t *testing.T) {
	f := newReadGuardFixture(t)
	s := f.store
	run := func(payload, live, stores, home string) int {
		return GuardReadDecision(strings.NewReader(payload), &strings.Builder{}, live, stores, home)
	}
	ok := `{"tool_name":"Read","tool_input":{"file_path":"` + filepath.Join(f.inst, "notes.md") + `"},"cwd":"` + f.inst + `"}`
	if got := run(ok, s.Live, s.StoresRoot, s.KotoHome); got != 0 {
		t.Fatalf("the well-formed read = %d; want 0", got)
	}
	for name, payload := range map[string]string{
		"not json":         "{",
		"no path":          `{"tool_name":"Read","tool_input":{},"cwd":"` + f.inst + `"}`,
		"relative, no cwd": `{"tool_name":"Read","tool_input":{"file_path":"notes.md"}}`,
		"glob no pattern":  `{"tool_name":"Glob","tool_input":{},"cwd":"` + f.inst + `"}`,
		"other user":       `{"tool_name":"Read","tool_input":{"file_path":"~root/x"},"cwd":"` + f.inst + `"}`,
	} {
		if got := run(payload, s.Live, s.StoresRoot, s.KotoHome); got != 2 {
			t.Errorf("%s = %d; want 2", name, got)
		}
	}
	for name, paths := range map[string][3]string{
		"no store":           {"", s.StoresRoot, s.KotoHome},
		"relative koto home": {s.Live, s.StoresRoot, "koto"},
		"store outside root": {filepath.Join(f.home, "live"), s.StoresRoot, s.KotoHome},
	} {
		if got := run(ok, paths[0], paths[1], paths[2]); got != 2 {
			t.Errorf("%s = %d; want 2", name, got)
		}
	}
	braces := strings.Repeat("{a,b}", 9)
	if code, _ := f.call(t, "Glob", map[string]any{"pattern": braces}); code != 2 {
		t.Errorf("a pattern of 512 brace alternatives = %d; want 2", code)
	}
}

// In the operator-approval posture the auto-allow hook allows Read, Glob and
// Grep. The read guard sits beside it on the same tools and blocks with exit
// 2 and no decision object of its own, so its deny wins over the allow for a
// denied path, while a permitted read is left to the allow.
func TestReadGuard_AskPostureDenyStands(t *testing.T) {
	f := newReadGuardFixture(t)
	inst := t.TempDir()
	if err := ApplyDocumentSettings(inst, f.store, testDocumentPlaces(inst, f.store), "flow"); err != nil {
		t.Fatal(err)
	}
	merged := readSettings(t, inst)
	if n := countPreToolUseMatcher(t, merged, autoAllowMatcher); n != 1 {
		t.Fatalf("ask-posture document settings hold %d auto-allow hooks; want 1", n)
	}
	for _, tool := range []string{"Read", "Glob", "Grep"} {
		if !strings.Contains("|"+autoAllowMatcher+"|", "|"+tool+"|") || !strings.Contains("|"+readGuardMatcher+"|", "|"+tool+"|") {
			t.Errorf("%s isn't on both the auto-allow and the read guard matchers", tool)
		}
	}
	entries := readGuardEntries(merged)
	if len(entries) != 1 {
		t.Fatalf("ask-posture document settings hold %d read guard hooks; want 1", len(entries))
	}
	if cmd := hookCommand(entries[0]); !strings.HasSuffix(cmd, failClosedWrapper) {
		t.Errorf("the read guard hook doesn't run under the fail-closed wrapper: %q", cmd)
	}
	if err := VerifyDocumentSettings(merged, inst, f.store, testDocumentPlaces(inst, f.store)); err != nil {
		t.Fatalf("VerifyDocumentSettings: %v", err)
	}
	if code, stderr := f.call(t, "Read", map[string]any{"file_path": filepath.Join(f.store.Decided(), "sessions", "s.jsonl")}); code != 2 || !strings.Contains(stderr, "is denied") {
		t.Errorf("an ask-posture Read of decided/ = %d (%q); want 2 with the refusal", code, stderr)
	}
	if code, _ := f.call(t, "Read", map[string]any{"file_path": filepath.Join(f.inst, "notes.md")}); code != 0 {
		t.Errorf("an ask-posture Read inside the instance = %d; want 0", code)
	}
}
