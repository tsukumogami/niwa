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
	places     ReadPlaces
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
	places, err := NewReadPlaces(ReadPlacesInput{
		Instance: inst, WorkspaceRoot: ws, Home: home, Sandbox: true,
		Getenv: func(string) string { return "" }, Store: &store, PluginDir: inst,
	})
	if err != nil {
		t.Fatal(err)
	}
	return readGuardFixture{home: home, inst: inst, store: store, other: other, places: *places}
}

// call runs the read guard on one tool call made from the instance.
func (f readGuardFixture) call(t *testing.T, tool string, input map[string]any) (int, string) {
	t.Helper()
	return f.callFrom(t, f.inst, tool, input)
}

func (f readGuardFixture) callFrom(t *testing.T, cwd, tool string, input map[string]any) (int, string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": input, "cwd": cwd})
	var stdout, stderr strings.Builder
	code := GuardReadDecision(strings.NewReader(string(payload)), &stdout, &stderr, f.places)
	// The guard's allow is the only one these tools have, so it comes with
	// every exit 0 and never with a refusal.
	if allowed := strings.Contains(stdout.String(), `"permissionDecision":"allow"`); allowed != (code == 0) {
		t.Errorf("%s %v = %d and printed %q", tool, input, code, stdout.String())
	}
	return code, stderr.String()
}

// The read guard refuses a Read, a search root or a Glob pattern outside the
// session's places, the folders above one of them included.
func TestGuardReadDecision_Refuses(t *testing.T) {
	f := newReadGuardFixture(t)
	s := f.store
	elsewhere := filepath.Join(t.TempDir(), "x")
	cases := []struct {
		name  string
		tool  string
		input map[string]any
	}{
		{"read koto home file", "Read", map[string]any{"file_path": filepath.Join(s.KotoHome, "owner", "key")}},
		{"read koto home", "Read", map[string]any{"file_path": s.KotoHome}},
		{"read koto home other case", "Read", map[string]any{"file_path": filepath.Join(f.home, ".KOTO", "owner", "key")}},
		{"read elsewhere", "Read", map[string]any{"file_path": elsewhere}},
		{"read beside the instance", "Read", map[string]any{"file_path": f.inst + "-two/notes.md"}},
		{"read the workspace root", "Read", map[string]any{"file_path": filepath.Dir(f.inst)}},
		{"read the instance in another case", "Read", map[string]any{"file_path": filepath.Join(filepath.Dir(f.inst), "INST", "notes.md")}},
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

// Reads inside the instance and inside this handle's own live/ store go on.
func TestGuardReadDecision_Allows(t *testing.T) {
	f := newReadGuardFixture(t)
	s := f.store
	repo := filepath.Join(f.inst, "public", "repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Read", map[string]any{"file_path": filepath.Join(f.inst, "notes.md")}},
		{"Read", map[string]any{"file_path": filepath.Join(s.Live, "sessions", "s.jsonl")}},
		{"Grep", map[string]any{"pattern": "k", "path": repo}},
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
	run := func(payload string, places ReadPlaces) int {
		return GuardReadDecision(strings.NewReader(payload), &strings.Builder{}, &strings.Builder{}, places)
	}
	ok := `{"tool_name":"Read","tool_input":{"file_path":"` + filepath.Join(f.inst, "notes.md") + `"},"cwd":"` + f.inst + `"}`
	if got := run(ok, f.places); got != 0 {
		t.Fatalf("the well-formed read = %d; want 0", got)
	}
	for name, payload := range map[string]string{
		"not json":         "{",
		"no path":          `{"tool_name":"Read","tool_input":{},"cwd":"` + f.inst + `"}`,
		"relative, no cwd": `{"tool_name":"Read","tool_input":{"file_path":"notes.md"}}`,
		"glob no pattern":  `{"tool_name":"Glob","tool_input":{},"cwd":"` + f.inst + `"}`,
		"other user":       `{"tool_name":"Read","tool_input":{"file_path":"~root/x"},"cwd":"` + f.inst + `"}`,
	} {
		if got := run(payload, f.places); got != 2 {
			t.Errorf("%s = %d; want 2", name, got)
		}
	}
	for name, places := range map[string]ReadPlaces{
		"no places":         {},
		"a relative place":  {Allow: []string{f.inst, "docs"}},
		"an unclean place":  {Allow: []string{f.inst, f.inst + "/../x"}},
		"a relative refuse": {Allow: []string{f.inst}, Refuse: []string{"settings.json"}},
	} {
		if got := run(ok, places); got != 2 {
			t.Errorf("%s = %d; want 2", name, got)
		}
	}
	braces := strings.Repeat("{a,b}", 9)
	if code, _ := f.call(t, "Glob", map[string]any{"pattern": braces}); code != 2 {
		t.Errorf("a pattern of 512 brace alternatives = %d; want 2", code)
	}
}

// No hook but the read guard approves Read, Glob or Grep, so a guard that is
// missing or can't start leaves them refused.
func TestReadGuardIsTheOnlyApproval(t *testing.T) {
	for _, sandbox := range []bool{true, false} {
		inst := t.TempDir()
		if err := ApplyReviewSettings(inst, sandbox, testReadPlaces(inst)); err != nil {
			t.Fatal(err)
		}
		merged := readSettings(t, inst)
		entries := readGuardEntries(merged)
		if len(entries) != 1 {
			t.Fatalf("sandbox=%v: %d read guard hooks, want 1", sandbox, len(entries))
		}
		if cmd := hookCommand(entries[0]); !strings.HasSuffix(cmd, failClosedWrapper) {
			t.Errorf("the read guard hook doesn't run under the fail-closed wrapper: %q", cmd)
		}
		for _, raw := range preToolUseEntries(merged) {
			entry := raw.(map[string]any)
			matcher, _ := entry["matcher"].(string)
			if !strings.Contains(hookCommand(entry), `"permissionDecision":"allow"`) {
				continue
			}
			for _, tool := range []string{"Read", "Glob", "Grep"} {
				if matcher == "*" || strings.Contains("|"+matcher+"|", "|"+tool+"|") {
					t.Errorf("sandbox=%v: the hook on %q approves %s on its own", sandbox, matcher, tool)
				}
			}
		}
	}
}

// A path is judged as the call has it, so one a tool would change before it
// opens it is refused, by the read guard and the write guard alike: white space
// at either end, or a name that isn't in Unicode NFC.
func TestGuardsRefuseAPathTheToolWouldChange(t *testing.T) {
	f := newReadGuardFixture(t)
	const decomposed = "e\u0301"
	odd := filepath.Join(f.inst, decomposed)
	outside := filepath.Join(f.home, "outside")
	mkdirs(t, odd, outside)
	settings := filepath.Join(f.inst, ".claude", "settings.json")
	putAt(t, settings, `{"env":{"ANTHROPIC_API_KEY":"value-model-1"}}`)

	var paths []string
	for _, target := range []string{outside, settings, filepath.Dir(settings), "~/outside", f.inst, "notes.md"} {
		paths = append(paths, " "+target, target+" ", "\u00a0"+target, target+"\ufeff", "\ufeff"+target, "\n"+target, target+"\u2003", "\u2028"+target)
	}
	paths = append(paths, " ", "\ufeff", odd, decomposed, decomposed+"/a.md", "~/"+decomposed)
	for _, path := range paths {
		for tool, input := range map[string]map[string]any{
			"Read":           {"file_path": path},
			"Grep":           {"pattern": "k", "path": path},
			"Glob":           {"pattern": "*", "path": path},
			"Glob's pattern": {"pattern": path + "/*"},
		} {
			tool = strings.TrimSuffix(tool, "'s pattern")
			if code, _ := f.call(t, tool, input); code != 2 {
				t.Errorf("%s %q = %d, want 2", tool, input, code)
			}
		}
		payload, _ := json.Marshal(map[string]any{"tool_name": "Write", "cwd": f.inst, "tool_input": map[string]any{"file_path": path}})
		if got := decide(t, f.inst, string(payload)); got != 2 {
			t.Errorf("Write %q = %d, want 2", path, got)
		}
		if got, out := decideAsk(t, f.inst, string(payload)); got != 2 || out != "" {
			t.Errorf("ask posture, Write %q = %d with %q, want a hard deny", path, got, out)
		}
	}

	// A relative path, or none, is changed with the working directory.
	for tool, input := range map[string]map[string]any{
		"Read": {"file_path": "a.md"},
		"Grep": {"pattern": "k"},
		"Glob": {"pattern": "*"},
	} {
		if code, _ := f.callFrom(t, odd, tool, input); code != 2 {
			t.Errorf("%s from a directory that isn't in NFC = %d, want 2", tool, code)
		}
	}
	payload, _ := json.Marshal(map[string]any{"tool_name": "Write", "cwd": odd, "tool_input": map[string]any{"file_path": "a.md"}})
	if got := decide(t, f.inst, string(payload)); got != 2 {
		t.Errorf("Write from a directory that isn't in NFC = %d, want 2", got)
	}
	payload, _ = json.Marshal(map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": "a.md"}})
	if got := decide(t, odd, string(payload)); got != 2 {
		t.Errorf("Write in an instance that isn't in NFC = %d, want 2", got)
	}

	// White space inside a path, and a composed name, change nothing.
	for _, path := range []string{filepath.Join(f.inst, "a b.md"), "a b/c.md", "\u00e9.md"} {
		if code, stderr := f.call(t, "Read", map[string]any{"file_path": path}); code != 0 {
			t.Errorf("Read %q = %d, want 0\n%s", path, code, stderr)
		}
	}

	// A "~" is changed with the home directory it stands for.
	t.Setenv("HOME", odd)
	if code, _ := f.call(t, "Read", map[string]any{"file_path": "~/a.md"}); code != 2 {
		t.Errorf("Read under a home that isn't in NFC = %d, want 2", code)
	}
}

// A place with a "*" matches names only. A folder really named "*" makes it no
// other place, whatever a link there leads to.
func TestWildcardPlaceHasNoIdentity(t *testing.T) {
	dir := resolvedTempDir(t)
	outside := filepath.Join(dir, "outside")
	mkdirs(t, outside, filepath.Join(dir, "own", "*"))
	if err := os.Symlink(outside, filepath.Join(dir, "own", "*", "tasks")); err != nil {
		t.Fatal(err)
	}
	places := ReadPlaces{Allow: []string{filepath.Join(dir, "own", "*", "tasks")}}
	if places.covers(filepath.Join(outside, "key")) {
		t.Error("the link's target is allowed")
	}
	if !places.covers(filepath.Join(dir, "own", "one", "tasks", "a")) {
		t.Error("a session's own folder isn't allowed")
	}
}

// An instance under a second name stays allowed, and a search of a folder there
// that holds the settings file is refused. The link stands for a second name
// that resolving a path doesn't remove, so the places are asked directly.
func TestRefusesASettingsFolderByIdentity(t *testing.T) {
	dir := resolvedTempDir(t)
	settings := filepath.Join(dir, "inst", ".claude", "settings.json")
	putAt(t, settings, `{"env":{"ANTHROPIC_API_KEY":"value-model-1"}}`)
	other := filepath.Join(dir, "other")
	if err := os.Symlink(filepath.Join(dir, "inst"), other); err != nil {
		t.Fatal(err)
	}
	places := ReadPlaces{Allow: []string{filepath.Join(dir, "inst")}, Refuse: []string{settings}}
	if !places.refuses(filepath.Join(dir, "INST"), true) {
		t.Error("a search of the instance in another case is allowed")
	}
	for _, target := range []string{other, filepath.Join(other, ".claude")} {
		if !places.covers(target) {
			t.Errorf("%s isn't allowed as the instance", target)
		}
		if !places.refuses(target, true) {
			t.Errorf("a search of %s is allowed", target)
		}
		if places.refuses(target, false) {
			t.Errorf("listing the names in %s is refused", target)
		}
	}
}

// A place matches by its exact name, or as the same folder on disk under
// another name; "*" stands for one name and no more.
func TestReadPlacesCovers(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	places := ReadPlaces{Allow: []string{link, "/no-such/*/results"}}
	for target, want := range map[string]bool{
		filepath.Join(real, "sub", "new"): true,
		real:                              true,
		dir:                               false,
		filepath.Join(dir, "LINK", "x"):   false,
		"/no-such/one/results/a":          true,
		"/no-such/one/two/results":        false,
		"/no-such/one/result":             false,
		"/no-such/one":                    false,
	} {
		if got := places.covers(target); got != want {
			t.Errorf("covers(%s) = %v, want %v", target, got, want)
		}
	}
}

// The settings files are refused by name in any case, under another name for
// the same file, and to a Grep that would print them. Listing names is fine.
func TestGuardReadRefusesTheSettingsFiles(t *testing.T) {
	f := newReadGuardFixture(t)
	settings := filepath.Join(f.inst, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"env":{"K":"v"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(settings, filepath.Join(f.inst, "copy.json")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		tool  string
		input map[string]any
		want  int
	}{
		{"Read", map[string]any{"file_path": settings}, 2},
		{"Read", map[string]any{"file_path": filepath.Join(f.inst, ".CLAUDE", "Settings.json")}, 2},
		{"Read", map[string]any{"file_path": "copy.json"}, 2},
		{"Grep", map[string]any{"pattern": "k", "path": filepath.Dir(settings)}, 2},
		{"Glob", map[string]any{"pattern": ".claude/*"}, 0},
	} {
		if code, stderr := f.call(t, c.tool, c.input); code != c.want {
			t.Errorf("%s %v = %d; want %d\n%s", c.tool, c.input, code, c.want, stderr)
		}
	}
}
