package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The niwa wait tests run the group's commands against a registered scratch
// workspace, with Claude Code's listing replaced by a seam and the session id
// variable set per test.

const (
	waitTestSession   = "11111111-2222-4333-8444-555555555555"
	waitTestChild     = "66666666-7777-4888-8999-aaaaaaaaaaaa"
	waitTestOtherSess = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
)

type waitFixture struct {
	root string
	// rows is the listing; listErr fails it, and lists counts the reads.
	rows    []removalpass.ClaudeSessionRow
	listErr error
	lists   int
}

// newWaitFixture is a registered workspace holding a dispatched session's
// mapping, the session id variable set to that session.
func newWaitFixture(t *testing.T) *waitFixture {
	t.Helper()
	f := &waitFixture{root: probeWorkspace(t)}
	probeRegistry(t, probeEntry("ws", f.root))
	t.Setenv(waitSessionEnv(), waitTestSession)

	savedList := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = savedList })
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		f.lists++
		return f.rows, f.listErr
	}
	f.mapping(t, waitTestSession, "", workspace.MappingOriginDispatch)
	return f
}

// mapping writes a session mapping for id whose parent is parent. Every
// mapping carries its own dispatch id (waitTestDispatchID), and a mapping
// with a parent gets a lineage entry naming the parent's dispatch with
// source keyed, the link liveDependants follows.
func (f *waitFixture) mapping(t *testing.T, id, parent, origin string) {
	t.Helper()
	source := ""
	if parent != "" {
		source = linksource.Keyed
	}
	f.linkedMapping(t, id, parent, origin, parent, source)
}

// linkedMapping writes a session mapping for id whose parent_session_id is
// parent and, when source isn't empty, a lineage entry for id's dispatch
// whose parent_dispatch is parentOf's dispatch with that source.
func (f *waitFixture) linkedMapping(t *testing.T, id, parent, origin, parentOf, source string) {
	t.Helper()
	err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID:       id,
		InstanceName:    "inst-" + id[:8],
		InstancePath:    filepath.Join(f.root, "inst-"+id[:8]),
		Created:         time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Origin:          origin,
		DispatchID:      waitTestDispatchID(id),
		ParentSessionID: parent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if source == "" {
		return
	}
	if err := workspace.CreateLineageEntry(f.root, lineage.Entry{
		DispatchID:     waitTestDispatchID(id),
		Instance:       "inst-" + id[:8],
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-01-02T03:04:05Z",
		SessionID:      id,
		ParentSession:  lineage.Link{ID: parent, Source: source},
		ParentDispatch: lineage.Link{ID: waitTestDispatchID(parentOf), Source: source},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
}

// waitTestDispatchID is the dispatch id the fixture gives the session first
// dispatched as id: fixed per id, so a resumed session keeps it under its
// new id.
func waitTestDispatchID(id string) string {
	sum := sha256.Sum256([]byte(id))
	h := hex.EncodeToString(sum[:])
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

func (f *waitFixture) holdFile(sessionID string) string {
	return filepath.Join(workspace.HoldDir(f.root), sessionID+".json")
}

// runWait runs niwa wait with args and returns its standard output.
func runWait(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newWaitCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// run runs niwa wait against the fixture's workspace.
func (f *waitFixture) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runWait(t, append(args, "--workspace", f.root)...)
}

// assertWaitRefused checks err is a refusal with word and that out holds the
// matching niwa.refusal/v1 document under command; it returns the error text.
func assertWaitRefused(t *testing.T, err error, out, command, word string) string {
	t.Helper()
	var wr *waitRefusal
	if !errors.As(err, &wr) || wr.word != word {
		t.Fatalf("error = %v, want a %s refusal", err, word)
	}
	if got := wr.RefusalReason(); clidoc.ReasonWord(got) != word {
		t.Errorf("reason %q isn't in the closed set", got)
	}
	var doc clidoc.Refusal
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("standard output %q isn't a refusal document: %v", out, jerr)
	}
	if doc.Schema != clidoc.KindRefusal || doc.Command != command || doc.Reason != word {
		t.Errorf("refusal document = %+v, want command %q, reason %q", doc, command, word)
	}
	if !strings.HasPrefix(out, `{"schema":"niwa.refusal/v1",`) {
		t.Errorf("schema isn't the first key: %q", out)
	}
	return err.Error()
}

func TestWaitSet_WritesHold(t *testing.T) {
	f := newWaitFixture(t)
	out, err := f.run(t, "set", "--reason", "need the API key", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, `{"schema":"niwa.wait/v1",`) || strings.Count(out, "\n") != 1 {
		t.Errorf("document = %q, want one niwa.wait/v1 line with schema first", out)
	}
	var doc struct {
		Schema    string `json:"schema"`
		Action    string `json:"action"`
		SessionID string `json:"session_id"`
		Reason    string `json:"reason"`
		SetAt     string `json:"set_at"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != clidoc.KindWait || doc.Action != "set" || doc.SessionID != waitTestSession || doc.Reason != "need the API key" {
		t.Errorf("document = %+v", doc)
	}
	if _, err := time.Parse(time.RFC3339, doc.SetAt); err != nil {
		t.Errorf("set_at %q: %v", doc.SetAt, err)
	}

	hold, err := workspace.ReadHold(f.root, waitTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if hold.Schema != "niwa.held-for-person/v1" || hold.SessionID != waitTestSession || hold.Reason != "need the API key" || hold.SetAt.IsZero() {
		t.Errorf("hold = %+v", hold)
	}
	for path, want := range map[string]fs.FileMode{
		workspace.HoldDir(f.root):   0o700,
		f.holdFile(waitTestSession): 0o600,
	} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want mode %04o", path, info, err, want)
		}
	}
	if f.lists != 0 {
		t.Errorf("the listing was read %d times for a session nobody depends on, want none", f.lists)
	}

	// Without --json the command prints a plain line, and a second set
	// replaces the first.
	text, err := f.run(t, "set", "--reason", "waiting on the owner")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `"waiting on the owner"`) || !strings.Contains(text, "niwa wait clear") {
		t.Errorf("text = %q", text)
	}
	if hold, _ := workspace.ReadHold(f.root, waitTestSession); hold.Reason != "waiting on the owner" {
		t.Errorf("hold after a second set = %+v", hold)
	}
}

func TestWaitSet_RefusesInvalidReason(t *testing.T) {
	cases := map[string]string{
		"empty":           "",
		"over 512 bytes":  strings.Repeat("a", 513),
		"newline":         "a\nb",
		"escape":          "a\x1b[2Jb",
		"C1 control":      "a\u009bb",
		"line separator":  "a b",
		"bidi override":   "a‮b",
		"zero-width mark": "a​b",
		"invalid UTF-8":   "a\xffb",
	}
	for name, reason := range cases {
		t.Run(name, func(t *testing.T) {
			f := newWaitFixture(t)
			out, err := f.run(t, "set", "--reason", reason, "--json")
			msg := assertWaitRefused(t, err, out, waitSetCommand, clidoc.ReasonReasonInvalid)
			if strings.Contains(msg, "\x1b") || strings.Contains(out, "\x1b") {
				t.Errorf("the refusal quotes the reason: %q %q", msg, out)
			}
			if _, serr := os.Stat(f.holdFile(waitTestSession)); !errors.Is(serr, fs.ErrNotExist) {
				t.Errorf("a hold was written: %v", serr)
			}
		})
	}
	t.Run("no --reason", func(t *testing.T) {
		f := newWaitFixture(t)
		out, err := f.run(t, "set", "--json")
		assertWaitRefused(t, err, out, waitSetCommand, clidoc.ReasonReasonInvalid)
	})
}

func TestWaitSet_RefusesWithLiveDependants(t *testing.T) {
	f := newWaitFixture(t)
	f.mapping(t, waitTestChild, waitTestSession, workspace.MappingOriginDispatch)
	f.rows = []removalpass.ClaudeSessionRow{{ID: "aaaa1111", SessionID: waitTestChild}}

	out, err := f.run(t, "set", "--reason", "need the API key", "--json")
	msg := assertWaitRefused(t, err, out, waitSetCommand, clidoc.ReasonHasDependants)
	for _, w := range []string{"depend on it", "hands its question up"} {
		if !strings.Contains(msg, w) {
			t.Errorf("refusal %q lacks %q", msg, w)
		}
	}
	if _, serr := os.Stat(f.holdFile(waitTestSession)); !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("a hold was written: %v", serr)
	}

	// A listing that can't be read doesn't count as no dependants.
	f.listErr = errors.New("claude agents failed")
	out, err = f.run(t, "set", "--reason", "need the API key", "--json")
	if err == nil {
		t.Fatal("set succeeded with an unreadable listing and a mapped child")
	}
	var doc clidoc.Refusal
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil || doc.Reason != clidoc.ReasonFailed {
		t.Errorf("document = %q (%v), want a failed refusal", out, jerr)
	}
	if _, serr := os.Stat(f.holdFile(waitTestSession)); !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("a hold was written: %v", serr)
	}
}

func TestWaitSet_IgnoresGoneDependants(t *testing.T) {
	f := newWaitFixture(t)
	// One child whose job entry is gone, one session of another parent whose
	// entry is listed, and one that names this session as its parent but is
	// itself listed under no row.
	f.mapping(t, waitTestChild, waitTestSession, workspace.MappingOriginDispatch)
	f.mapping(t, waitTestOtherSess, "cccccccc-dddd-4eee-8fff-000000000000", workspace.MappingOriginDispatch)
	f.rows = []removalpass.ClaudeSessionRow{{ID: "bbbb2222", SessionID: waitTestOtherSess}}

	out, err := f.run(t, "set", "--reason", "need the API key", "--json")
	if err != nil {
		t.Fatalf("set refused: %v", err)
	}
	if !strings.HasPrefix(out, `{"schema":"niwa.wait/v1",`) {
		t.Errorf("document = %q", out)
	}
	if f.lists == 0 {
		t.Error("the listing wasn't read although a mapping names this session as its parent")
	}
	if _, err := workspace.ReadHold(f.root, waitTestSession); err != nil {
		t.Errorf("no hold after a successful set: %v", err)
	}
}

func TestWaitSet_RefusesUnboundSession(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *waitFixture)
	}{
		{"variable unset", func(t *testing.T, f *waitFixture) { t.Setenv(waitSessionEnv(), "") }},
		{"variable malformed", func(t *testing.T, f *waitFixture) { t.Setenv(waitSessionEnv(), "../../etc/passwd") }},
		{"variable names no mapping", func(t *testing.T, f *waitFixture) { t.Setenv(waitSessionEnv(), waitTestOtherSess) }},
		{"mapping not written by dispatch", func(t *testing.T, f *waitFixture) {
			f.mapping(t, waitTestSession, "", "")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newWaitFixture(t)
			c.setup(t, f)
			out, err := f.run(t, "set", "--reason", "need the API key", "--json")
			assertWaitRefused(t, err, out, waitSetCommand, clidoc.ReasonUnboundSession)
			if _, serr := os.Stat(workspace.HoldDir(f.root)); !errors.Is(serr, fs.ErrNotExist) {
				t.Errorf("a hold directory was created: %v", serr)
			}
		})
	}
	t.Run("clear too, from an agent no caller key identifies", func(t *testing.T) {
		f := newWaitFixture(t)
		placeAs(t, attribution.Attribution{Kind: attribution.Agent, Evidence: "caller key identifies no session"})
		out, err := f.run(t, "clear", "--json")
		assertWaitRefused(t, err, out, waitClearCommand, clidoc.ReasonUnboundSession)
	})
}

// An agent naming, with --session, a session outside its dispatch subtree is
// refused with session-context and leaves that session's hold alone.
func TestWaitClearSession_OutsideTheSubtreeIsSessionContext(t *testing.T) {
	f := newWaitFixture(t)
	placeAgent(t, waitTestSession)
	if _, err := workspace.WriteHold(f.root, waitTestOtherSess, "someone else's hold"); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, "clear", "--session", waitTestOtherSess, "--json")
	msg := assertWaitRefused(t, err, out, waitClearCommand, clidoc.ReasonSessionContext)
	if !strings.Contains(msg, "ask a person") {
		t.Errorf("refusal %q doesn't tell the agent to ask a person", msg)
	}
	if _, rerr := workspace.ReadHold(f.root, waitTestOtherSess); rerr != nil {
		t.Errorf("the other session's hold was touched: %v", rerr)
	}
}

func TestWaitClear_RemovesHold(t *testing.T) {
	t.Run("inside the session", func(t *testing.T) {
		f := newWaitFixture(t)
		placeAgent(t, waitTestSession)
		by := attribution.Attribution{Kind: attribution.Agent, Session: waitTestSession, Evidence: "caller key"}
		if _, err := workspace.WriteHoldInTurn(f.root, waitTestSession, "why", &by, false); err != nil {
			t.Fatal(err)
		}
		out, err := f.run(t, "clear", "--json")
		if err != nil {
			t.Fatal(err)
		}
		if out != `{"schema":"niwa.wait/v1","action":"clear","session_id":"`+waitTestSession+`","cleared":true,"attribution":{"kind":"agent","session":"`+waitTestSession+`","evidence":"caller key"}}`+"\n" {
			t.Errorf("document = %q", out)
		}
		if _, err := workspace.ReadHold(f.root, waitTestSession); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the hold is still there: %v", err)
		}
		// With none left, a second clear succeeds and says so.
		out, err = f.run(t, "clear", "--json")
		if err != nil {
			t.Fatalf("clear with no hold: %v", err)
		}
		if !strings.Contains(out, `"cleared":false`) {
			t.Errorf("document = %q, want cleared false", out)
		}
	})

	t.Run("from outside, by session id", func(t *testing.T) {
		f := newWaitFixture(t)
		t.Setenv(waitSessionEnv(), "")
		if _, err := workspace.WriteHold(f.root, waitTestOtherSess, "why"); err != nil {
			t.Fatal(err)
		}
		out, err := f.run(t, "clear", "--session", waitTestOtherSess)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, waitTestOtherSess) || !strings.Contains(out, "lifted") {
			t.Errorf("text = %q", out)
		}
		if _, err := workspace.ReadHold(f.root, waitTestOtherSess); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the hold is still there: %v", err)
		}
		// No hold: exit 0.
		out, err = f.run(t, "clear", "--session", waitTestOtherSess, "--json")
		if err != nil || !strings.Contains(out, `"cleared":false`) {
			t.Errorf("clear with no hold: %q, %v", out, err)
		}
	})

	t.Run("an unreadable hold is removed too", func(t *testing.T) {
		f := newWaitFixture(t)
		t.Setenv(waitSessionEnv(), "")
		if err := os.MkdirAll(workspace.HoldDir(f.root), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.holdFile(waitTestOtherSess), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := f.run(t, "clear", "--session", waitTestOtherSess); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(f.holdFile(waitTestOtherSess)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the unreadable hold is still there: %v", err)
		}
	})

	t.Run("a session id that isn't one", func(t *testing.T) {
		f := newWaitFixture(t)
		t.Setenv(waitSessionEnv(), "")
		out, err := f.run(t, "clear", "--session", "../x", "--json")
		if wsExitCode(err) != 2 {
			t.Fatalf("exit = %d (%v), want 2", wsExitCode(err), err)
		}
		var doc clidoc.Refusal
		if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil || doc.Reason != clidoc.ReasonUsage {
			t.Errorf("document = %q (%v), want a usage refusal", out, jerr)
		}
	})
}

// TestWaitSet_DependantsFollowLineageAcrossResume: the children wait set
// counts are found through the lineage links, by dispatch id. A child keeps
// counting after its parent is resumed under a new session id, though its
// mapping still names the old id as its parent session.
func TestWaitSet_DependantsFollowLineageAcrossResume(t *testing.T) {
	f := newWaitFixture(t)
	const resumed = "22222222-3333-4444-8555-666666666666"
	// The parent was resumed: its mapping moved to the new id and kept its
	// dispatch id.
	if err := workspace.DeleteSessionMapping(f.root, waitTestSession); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID:    resumed,
		InstanceName: "inst-" + waitTestSession[:8],
		InstancePath: filepath.Join(f.root, "inst-"+waitTestSession[:8]),
		Created:      time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Origin:       workspace.MappingOriginDispatch,
		DispatchID:   waitTestDispatchID(waitTestSession),
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(waitSessionEnv(), resumed)
	// The child names the parent's first session id and its dispatch, with
	// an observed link.
	f.linkedMapping(t, waitTestChild, waitTestSession, workspace.MappingOriginDispatch, waitTestSession, linksource.Observed)
	f.rows = []removalpass.ClaudeSessionRow{{ID: "aaaa1111", SessionID: waitTestChild}}

	out, err := f.run(t, "set", "--reason", "need the API key", "--json")
	assertWaitRefused(t, err, out, waitSetCommand, clidoc.ReasonHasDependants)
	if _, serr := os.Stat(f.holdFile(resumed)); !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("a hold was written: %v", serr)
	}
}

// TestWaitSet_UnverifiedLinksStillDependants: a listed session whose
// mapping names this session as its parent_session_id still refuses the
// hold when its lineage link has a source other than keyed or observed, or
// when it has no lineage entry or one that can't be read. A session holding
// while such a child runs would strand it, so the refusal counts every
// child either relation names, unlike the subtree, which follows verified
// links only.
func TestWaitSet_UnverifiedLinksStillDependants(t *testing.T) {
	const child = "a0000001-0000-4000-8000-000000000001"
	for _, source := range []string{linksource.Handed, linksource.Mapped, linksource.Unverified, "", "unreadable"} {
		name := source
		if name == "" {
			name = "no lineage entry"
		}
		t.Run(name, func(t *testing.T) {
			f := newWaitFixture(t)
			if source == "unreadable" {
				f.linkedMapping(t, child, waitTestSession, workspace.MappingOriginDispatch, waitTestSession, linksource.Keyed)
				if os.Geteuid() == 0 {
					t.Skip("root reads a file of any mode")
				}
				entry := filepath.Join(workspace.LineageDir(f.root), waitTestDispatchID(child)+".json")
				if err := os.Chmod(entry, 0o000); err != nil {
					t.Fatal(err)
				}
			} else {
				f.linkedMapping(t, child, waitTestSession, workspace.MappingOriginDispatch, waitTestSession, source)
			}
			f.rows = []removalpass.ClaudeSessionRow{{ID: child[:8], SessionID: child}}
			out, err := f.run(t, "set", "--reason", "need the API key", "--json")
			assertWaitRefused(t, err, out, waitSetCommand, clidoc.ReasonHasDependants)
			if _, serr := os.Stat(f.holdFile(waitTestSession)); !errors.Is(serr, fs.ErrNotExist) {
				t.Errorf("a hold was written: %v", serr)
			}
		})
	}
}

// TestWaitSet_GoneUnverifiedChildIsNoDependant: a child named only through
// an unverified link whose job entry is gone doesn't hold its parent up.
func TestWaitSet_GoneUnverifiedChildIsNoDependant(t *testing.T) {
	f := newWaitFixture(t)
	f.linkedMapping(t, "a0000001-0000-4000-8000-000000000001", waitTestSession, workspace.MappingOriginDispatch, waitTestSession, linksource.Unverified)
	f.rows = nil
	if out, err := f.run(t, "set", "--reason", "need the API key", "--json"); err != nil {
		t.Fatalf("set refused: %v\n%s", err, out)
	}
	if _, err := workspace.ReadHold(f.root, waitTestSession); err != nil {
		t.Errorf("no hold was written: %v", err)
	}
}
