package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Tests for niwa watch staged: the order, the six columns, text and JSON
// parity, the legacy record, the sanitizer, and that it never touches the
// network. The tests change the working directory and a package flag, so none
// runs in parallel.

// stagedListEnv is a workspace with HOME isolated and the cwd inside it.
func stagedListEnv(t *testing.T) string {
	t.Helper()
	root, _ := setupWatchCharEnv(t)
	chdir(t, root)
	return root
}

// runStagedList runs niwa watch staged (asJSON picks --json) and returns its
// stdout and stderr.
func runStagedList(t *testing.T, asJSON bool) (string, string) {
	t.Helper()
	prev := watchStagedJSON
	watchStagedJSON = asJSON
	t.Cleanup(func() { watchStagedJSON = prev })
	cmd, out, errOut := newWatchCharCmd()
	if err := runWatchStaged(cmd, nil); err != nil {
		t.Fatalf("niwa watch staged: %v\nstderr:\n%s", err, errOut.String())
	}
	return out.String(), errOut.String()
}

func saveStaged(t *testing.T, root string, rec watch.StagedRecord) {
	t.Helper()
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatalf("SaveStagedRecord %s: %v", rec.Handle, err)
	}
}

// ghRec is a staged github record with the order fields set as a pass sets them.
func ghRec(handle, owner, repo string, number int, createdAt string, draft bool, state string) watch.StagedRecord {
	return watch.StagedRecord{Handle: handle, Owner: owner, Repo: repo, Number: number,
		Source: watch.SourceGitHub, CreatedAt: createdAt, Draft: draft, State: state}
}

var tableGap = regexp.MustCompile(`  +`)

// textRows parses the text table into rows of cells, header dropped. Cells are
// separated by two or more spaces; no cell holds two spaces in a row.
func textRows(t *testing.T, out string) [][]string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "SOURCE") {
		t.Fatalf("no header row:\n%s", out)
	}
	var rows [][]string
	for _, l := range lines[1:] {
		rows = append(rows, tableGap.Split(strings.TrimRight(l, " "), -1))
	}
	return rows
}

func jsonDoc(t *testing.T, out string) clidoc.WatchStaged {
	t.Helper()
	var doc clidoc.WatchStaged
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decoding --json output: %v\n%s", err, out)
	}
	if doc.Schema != clidoc.KindWatchStaged {
		t.Fatalf("schema = %q", doc.Schema)
	}
	return doc
}

// assertParity checks the JSON rows equal the text rows in order and field
// for field.
func assertParity(t *testing.T, text [][]string, doc clidoc.WatchStaged) {
	t.Helper()
	if len(text) != len(doc.Sessions) {
		t.Fatalf("text has %d rows, JSON %d", len(text), len(doc.Sessions))
	}
	for i, s := range doc.Sessions {
		want := []string{s.Source, s.Request, s.Handle, s.State, s.Reason, s.Open}
		if !slices.Equal(text[i], want) {
			t.Errorf("row %d: text %q, JSON %q", i, text[i], want)
		}
	}
}

func column(rows [][]string, i int) []string {
	out := make([]string, len(rows))
	for k, r := range rows {
		out[k] = r[i]
	}
	return out
}

func TestWatchStaged_ReadyOldestFirstThenDraft(t *testing.T) {
	root := stagedListEnv(t)
	saveStaged(t, root, ghRec("watch_acme_widget_1", "acme", "widget", 1, "2026-12-01T09:00:00Z", true, watch.StateFresh))
	saveStaged(t, root, ghRec("watch_acme_widget_2", "acme", "widget", 2, "2026-12-02T09:00:00Z", false, watch.StateFresh))
	saveStaged(t, root, ghRec("watch_acme_widget_3", "acme", "widget", 3, "2026-12-03T09:00:00Z", false, watch.StateFresh))

	text, _ := runStagedList(t, false)
	rows := textRows(t, text)
	if got := column(rows, 1); !slices.Equal(got, []string{"acme/widget#2", "acme/widget#3", "acme/widget#1"}) {
		t.Fatalf("requests = %v\n%s", got, text)
	}
	wantReasons := []string{"ready, opened 2026-12-02T09:00:00Z", "ready, opened 2026-12-03T09:00:00Z", "draft, opened 2026-12-01T09:00:00Z"}
	if got := column(rows, 4); !slices.Equal(got, wantReasons) {
		t.Fatalf("reasons = %q", got)
	}
	js, _ := runStagedList(t, true)
	assertParity(t, rows, jsonDoc(t, js))
}

func TestWatchStaged_SameTimeTiesByRepositoryThenNumber(t *testing.T) {
	root := stagedListEnv(t)
	at := "2026-12-01T09:00:00Z"
	saveStaged(t, root, ghRec("hy1", "a", "y", 1, at, false, watch.StateFresh))
	saveStaged(t, root, ghRec("hx10", "a", "x", 10, at, false, watch.StateFresh))
	saveStaged(t, root, ghRec("hx9", "a", "x", 9, at, false, watch.StateFresh))

	text, _ := runStagedList(t, false)
	if got := column(textRows(t, text), 1); !slices.Equal(got, []string{"a/x#9", "a/x#10", "a/y#1"}) {
		t.Fatalf("requests = %v\n%s", got, text)
	}
}

func TestWatchStaged_RowsShowEveryState(t *testing.T) {
	root := stagedListEnv(t)
	at := "2026-12-01T09:00:00Z"
	saveStaged(t, root, ghRec("h1", "acme", "api", 1, at, false, watch.StateFresh))
	saveStaged(t, root, ghRec("h2", "acme", "api", 2, at, false, watch.StateStale))
	halted := ghRec("h3", "acme", "api", 3, at, false, watch.StateFresh)
	halted.ContinuationHalted = "abcdef1"
	saveStaged(t, root, halted)

	text, _ := runStagedList(t, false)
	rows := textRows(t, text)
	want := [][]string{
		{"github", "acme/api#1", "h1", "fresh", "ready, opened " + at, "niwa watch open h1"},
		{"github", "acme/api#2", "h2", "stale", "ready, opened " + at, "niwa watch open h2"},
		{"github", "acme/api#3", "h3", "halted", "ready, opened " + at, "niwa watch open h3"},
	}
	if !slices.EqualFunc(rows, want, slices.Equal) {
		t.Fatalf("rows = %q\nwant %q", rows, want)
	}
	js, _ := runStagedList(t, true)
	assertParity(t, rows, jsonDoc(t, js))
}

// The list reads local files only: a GitHub endpoint that fails the test on
// any request, no token and no installed schedule change nothing.
func TestWatchStaged_MakesNoNetworkCall(t *testing.T) {
	root := stagedListEnv(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		t.Errorf("niwa watch staged called GitHub: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unreachable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("NIWA_GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	saveStaged(t, root, ghRec("h1", "acme", "api", 1, "2026-12-01T09:00:00Z", false, watch.StateFresh))

	text, _ := runStagedList(t, false)
	if !strings.Contains(text, "acme/api#1") {
		t.Fatalf("list missing the staged review:\n%s", text)
	}
	runStagedList(t, true)
	if hits.Load() != 0 {
		t.Fatalf("GitHub saw %d requests, want 0", hits.Load())
	}
}

func TestWatchStaged_NothingStaged(t *testing.T) {
	stagedListEnv(t)
	text, _ := runStagedList(t, false)
	if text != "nothing staged\n" {
		t.Fatalf("text = %q, want %q", text, "nothing staged\n")
	}
	js, _ := runStagedList(t, true)
	if js != `{"schema":"niwa.watch.staged/v1","sessions":[]}`+"\n" {
		t.Fatalf("json = %q", js)
	}
}

// writeLegacyRecord writes a record file in the shape niwa wrote before the
// order fields existed, bypassing SaveStagedRecord.
func writeLegacyRecord(t *testing.T, root, handle string, number int, halted string) {
	t.Helper()
	body := map[string]any{
		"handle": handle, "owner": "acme", "repo": "api", "number": number,
		"url": "https://github.com/acme/api/pull/1", "draft_path": "/inst/watch-review-draft.md",
		"instance_path": "/inst", "dispatched_sha": "abcdef1234567",
	}
	if halted != "" {
		body["continuation_halted"] = halted
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, ".niwa", "watch", handle+".json"), string(data))
}

func TestWatchStaged_LegacyRecord(t *testing.T) {
	root := stagedListEnv(t)
	saveStaged(t, root, ghRec("h1", "acme", "api", 1, "2026-12-02T09:00:00Z", false, watch.StateFresh))
	saveStaged(t, root, ghRec("h2", "acme", "api", 2, "2026-12-03T09:00:00Z", false, watch.StateFresh))
	saveStaged(t, root, ghRec("h9", "acme", "api", 9, "2026-11-01T09:00:00Z", true, watch.StateFresh))
	writeLegacyRecord(t, root, "legacy", 5, "")
	writeLegacyRecord(t, root, "legacyhalted", 6, "abcdef1")

	text, _ := runStagedList(t, false)
	rows := textRows(t, text)
	if got := column(rows, 2); !slices.Equal(got, []string{"h1", "h2", "legacy", "legacyhalted", "h9"}) {
		t.Fatalf("handles = %v\n%s", got, text)
	}
	if want := []string{"github", "acme/api#5", "legacy", "fresh", "ready, opened unknown", "niwa watch open legacy"}; !slices.Equal(rows[2], want) {
		t.Errorf("legacy row = %q, want %q", rows[2], want)
	}
	if rows[3][3] != "halted" || rows[3][4] != "ready, opened unknown" {
		t.Errorf("halted legacy row = %q", rows[3])
	}
	js, _ := runStagedList(t, true)
	assertParity(t, rows, jsonDoc(t, js))
}

// A record edited to hold a terminal escape or a bidi override is shown with
// those characters removed, in both forms.
func TestWatchStaged_SanitizesRecordText(t *testing.T) {
	root := stagedListEnv(t)
	saveStaged(t, root, ghRec("h1", "ac\x1b[31mme", "a‮pi", 1, "2026-12-01T09:00:00Z", false, watch.StateFresh))

	text, _ := runStagedList(t, false)
	js, _ := runStagedList(t, true)
	for _, out := range []string{text, js} {
		if strings.ContainsRune(out, '\x1b') || strings.ContainsRune(out, '‮') || strings.Contains(out, `\u001b`) || strings.Contains(out, `‮`) {
			t.Fatalf("unsanitized text reached the output:\n%q", out)
		}
	}
	doc := jsonDoc(t, js)
	if got := doc.Sessions[0].Request; got != "ac[31mme/api#1" {
		t.Fatalf("request = %q", got)
	}
	assertParity(t, textRows(t, text), doc)
}

// A record that doesn't decode is skipped with a line on stderr; the rest
// still list.
func TestWatchStaged_SkipsUnreadableRecord(t *testing.T) {
	root := stagedListEnv(t)
	saveStaged(t, root, ghRec("h1", "acme", "api", 1, "2026-12-01T09:00:00Z", false, watch.StateFresh))
	writeCorruptStagedRecord(t, root, "broken")

	text, errOut := runStagedList(t, false)
	if !strings.Contains(text, "acme/api#1") {
		t.Fatalf("good record missing:\n%s", text)
	}
	if errOut != "niwa watch staged: skipped unreadable staged record broken\n" {
		t.Fatalf("stderr = %q", errOut)
	}
}

func TestWatchStaged_OutsideWorkspace(t *testing.T) {
	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	chdir(t, home)
	cmd, out, _ := newWatchCharCmd()
	err := runWatchStaged(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "not inside a niwa workspace") {
		t.Fatalf("err = %v, want not inside a niwa workspace", err)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want nothing", out.String())
	}
}

// The command is registered under niwa watch with its --json flag.
func TestWatchStaged_Registered(t *testing.T) {
	c, _, err := rootCmd.Find([]string{"watch", "staged"})
	if err != nil || c != watchStagedCmd {
		t.Fatalf("niwa watch staged not registered: %v", err)
	}
	if c.Flags().Lookup("json") == nil {
		t.Fatal("niwa watch staged has no --json flag")
	}
}
