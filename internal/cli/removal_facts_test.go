package cli

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const factsSession = "01a60000-0000-7000-8000-0000000000f1"

// A Claude session is deleted only when the jobs root reads and holds no
// entry that is its: an entry named for it, or for a prefix of its id, whose
// state names it or can't be decoded keeps it not deleted, as does a jobs root
// that can't be read. A prefix entry naming another session isn't its.
func TestSessionDeletedNeedsAPlainlyAbsentEntry(t *testing.T) {
	claude := sessionCandidate{SessionID: factsSession, Agent: "claude"}
	cases := map[string]struct {
		setup func(t *testing.T, jobs string) string
		want  bool
	}{
		"empty jobs root": {func(t *testing.T, jobs string) string { return jobs }, true},
		"entry by full id": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession, `{"sessionId":"`+factsSession+`"}`)
			return jobs
		}, false},
		"entry by prefix": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession[:8], `{"sessionId":"`+factsSession+`"}`)
			return jobs
		}, false},
		"prefix entry that doesn't decode": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession[:8], `{not json`)
			return jobs
		}, false},
		"prefix entry naming another session": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession[:8], `{"sessionId":"01a60000-0000-7000-8000-0000000000f2"}`)
			return jobs
		}, true},
		"other sessions only": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, "0b000000", `{"sessionId":"0b000000-0000-7000-8000-000000000000"}`)
			return jobs
		}, true},
		"jobs root missing": {func(t *testing.T, jobs string) string { return filepath.Join(jobs, "absent") }, false},
		"jobs root is a file": {func(t *testing.T, jobs string) string {
			p := filepath.Join(jobs, "file")
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return p
		}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			jobs := tc.setup(t, t.TempDir())
			if got := sessionDeleted(jobs, claude); got != tc.want {
				t.Errorf("deleted %v; want %v", got, tc.want)
			}
		})
	}
	// An empty agent field is Claude Code, the default.
	if !sessionDeleted(t.TempDir(), sessionCandidate{SessionID: factsSession}) {
		t.Error("a session with no agent recorded: not deleted; want deleted, as Claude")
	}
}

// A Codex session, or one whose agent niwa doesn't know, is never deleted:
// its absence from Claude Code's jobs root says nothing.
func TestSessionDeletedNeverForCodex(t *testing.T) {
	jobs := t.TempDir()
	for _, a := range []string{"codex", "something-else"} {
		if sessionDeleted(jobs, sessionCandidate{SessionID: factsSession, Agent: a}) {
			t.Errorf("agent %q: deleted; want never", a)
		}
	}
	if sessionDeleted("", sessionCandidate{SessionID: factsSession, Agent: "claude"}) {
		t.Error("no jobs root: deleted; want not")
	}
}

// The wait record reaches the rule as niwa's readers report it: absent,
// present with its reason and set time, or unreadable when the file is a
// symlink or doesn't parse, never as a wait with no record behind it.
func TestRemovalWaitReadsTheRecord(t *testing.T) {
	root := t.TempDir()
	if w := removalWait(sessionHold(root, factsSession)); w != (removalWaitZero) {
		t.Errorf("no record: %+v; want none", w)
	}
	h, err := workspace.WriteHold(root, factsSession, "needs the release token")
	if err != nil {
		t.Fatal(err)
	}
	w := removalWait(sessionHold(root, factsSession))
	if !w.Present || w.Unreadable || w.Reason != "needs the release token" || !w.SetAt.Equal(h.SetAt.Truncate(time.Second)) {
		t.Errorf("a record: %+v; want present with its reason and set time %v", w, h.SetAt)
	}

	path := filepath.Join(workspace.HoldDir(root), factsSession+".json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := removalWait(sessionHold(root, factsSession)); !w.Unreadable || w.Present {
		t.Errorf("a malformed record: %+v; want unreadable, not present", w)
	}

	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"schema":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if w := removalWait(sessionHold(root, factsSession)); !w.Unreadable || w.Present {
		t.Errorf("a symlinked record: %+v; want unreadable, not present", w)
	}

	if w := removalWait(&clidoc.HeldForPerson{Reason: "r", SetAt: "yesterday"}); !w.Present || !w.SetAt.IsZero() {
		t.Errorf("a set time that doesn't parse: %+v; want present with no time", w)
	}
}

// removalWaitZero is the wait of a session with no record.
var removalWaitZero = removalWait(nil)

// A mode record that is there but fails its read reaches the rule as
// unreadable with no value, so it keeps rather than reading as no mode.
func TestRemovalModeReadsAnUnreadableRecord(t *testing.T) {
	root := t.TempDir()
	c := sessionCandidate{SessionID: factsSession, WorkspaceRoot: root}
	if m := removalMode(sessionModeFact(root, c)); m.Unreadable || m.SetBy != "not-recorded" {
		t.Errorf("no record and no launch record: %+v; want a readable mode nobody recorded", m)
	}
	path, err := workspace.SessionStatePath(root, factsSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := removalMode(sessionModeFact(root, c)); !m.Unreadable || m.Value != "" {
		t.Errorf("a malformed record: %+v; want unreadable with no value", m)
	}

	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"schema":"x","session_id":"`+factsSession+`","mode":{"value":"auto","set_by":"person"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if m := removalMode(sessionModeFact(root, c)); !m.Unreadable || m.Value != "" {
		t.Errorf("a symlinked record: %+v; want unreadable with no value", m)
	}
}

// A Codex unit whose rollout record is gone entirely still keeps for its
// wait record: the session is never read as deleted, and its activity, which
// can't be read, adds nothing.
func TestCodexSessionWithNoRolloutKeepsForItsWait(t *testing.T) {
	root := t.TempDir()
	if _, err := workspace.WriteHold(root, factsSession, "needs a review"); err != nil {
		t.Fatal(err)
	}
	c := sessionCandidate{SessionID: factsSession, Agent: "codex", WorkspaceRoot: root}
	now := time.Now()
	facts := removal.SessionFacts{
		ID:       c.SessionID,
		Deleted:  sessionDeleted(t.TempDir(), c),
		Mode:     removalMode(sessionModeFact(root, c)),
		Wait:     removalWait(sessionHold(root, c.SessionID)),
		Activity: removalActivity(sessionActivity(c, now)),
	}
	if facts.Deleted || !facts.Wait.Present || !facts.Activity.IsZero() {
		t.Fatalf("facts %+v; want not deleted, a wait, no activity", facts)
	}
	u := removal.Unit{InstancePath: t.TempDir(), Liveness: removal.LivenessGone, Sessions: []removal.SessionFacts{facts}}
	v := removal.Evaluate(context.Background(), u, removal.Policy{Processes: &removal.Listing{}, Now: now})
	if first, _ := v.First(); v.Kind != removal.Keep || len(v.Checks) != 1 || !strings.Contains(first.Evidence, `waiting on a person: "needs a review"`) {
		t.Errorf("verdict %s %+v; want kept for the wait record", v.Kind, v.Checks)
	}
}

// Only an activity reading with a time reaches the rule as a time; none and
// unknown are zero, so they never keep.
func TestRemovalActivityKeepsOnlyAKnownTime(t *testing.T) {
	at := time.Date(2026, 12, 19, 8, 30, 0, 0, time.UTC)
	if got := removalActivity(clidoc.Activity{State: clidoc.ActivityAt, At: at.Format(time.RFC3339)}); !got.Equal(at) {
		t.Errorf("at: %v; want %v", got, at)
	}
	for _, a := range []clidoc.Activity{
		{State: clidoc.ActivityNone},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAgentUnsupported},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonBeyondRead},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAmbiguousClaim},
		{State: clidoc.ActivityAt, At: "not a time"},
	} {
		if got := removalActivity(a); !got.IsZero() {
			t.Errorf("%+v: %v; want zero", a, got)
		}
	}
}

// factReaderCallers is every function outside the readers themselves that
// may call a session fact reader, and why. Only unitSessionFacts feeds the
// removal rule; every other caller shows or uses the facts without removing
// anything. A new caller has to be added here on purpose, which is the point:
// destroy and reset must never start reading the facts that keep a unit.
var factReaderCallers = map[string]string{
	"removal_facts.go:unitSessionFacts":     "the removal rule's facts for the pass and the cleanups",
	"session_facts.go:buildSessionFacts":    "the facts document niwa session facts prints",
	"session_facts.go:sessionFactsCommand":  "niwa session facts",
	"sessions_cmd.go:listWorkspaceSessions": "niwa sessions rows",
	"observe.go:observerFacts":              "the observer's per-session record",
	"stop.go:stopCommand":                   "niwa stop reports a wait record it leaves in place",
	"resume.go:runResume":                   "niwa resume reports a wait record",
}

var factReaders = map[string]bool{
	"sessionModeFact":   true,
	"sessionHold":       true,
	"sessionActivity":   true,
	"buildSessionFacts": true,
}

// Every non-test function in the package that calls a session fact reader
// is on the list above, and every entry on the list still calls one.
func TestSessionFactReadersHaveOnlyKnownCallers(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok || !factReaders[id.Name] || id.Name == fn.Name.Name {
					return true
				}
				key := name + ":" + fn.Name.Name
				if _, ok := factReaderCallers[key]; !ok {
					t.Errorf("%s uses %s, a session fact reader, and isn't on factReaderCallers; destroy and reset must never read the facts that keep a unit", key, id.Name)
				}
				seen[key] = true
				return true
			})
		}
	}
	for key := range factReaderCallers {
		if !seen[key] {
			t.Errorf("factReaderCallers lists %s, which no longer calls a session fact reader", key)
		}
	}
}
