package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// transcriptTurn is one user entry of a Claude Code transcript with the
// labels given and a message body of text.
func transcriptTurn(ts, turnOrigin, text string) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"turnOrigin":%q,"promptSource":"typed","origin":{"kind":%q,"body":%q},"message":{"role":"user","content":%q}}`+"\n",
		ts, turnOrigin, turnOrigin, text, text)
}

// writeFixtureTranscript writes the fixture session's transcript where Claude
// Code keeps it and returns its path.
func (f *modeFixture) writeTranscript(t *testing.T, content string) string {
	t.Helper()
	p := sessionattach.TranscriptPath(userHomeDir(), filepath.Join(f.root, "inst-mode"), modeTestSession)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The opening turn alone (the dispatch prompt) reads none; turns that aren't
// a person's leave it there; a typed turn reads at its time, in JSON and in
// text.
func TestSessionFactsActivityFromTranscript(t *testing.T) {
	f := newModeFixture(t, "auto")
	recent := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	opening := transcriptTurn(recent.Format(time.RFC3339Nano), "human", "say hello")
	others := transcriptTurn(recent.Add(time.Minute).Format(time.RFC3339Nano), "peer", "from a peer") +
		transcriptTurn(recent.Add(2*time.Minute).Format(time.RFC3339Nano), "task_notification", "done") +
		transcriptTurn(recent.Add(3*time.Minute).Format(time.RFC3339Nano), "scheduled", "wake")
	f.writeTranscript(t, opening+others)

	doc, _ := f.facts(t, modeTestSession)
	if doc.Activity != (clidoc.Activity{State: clidoc.ActivityNone}) {
		t.Fatalf("activity = %+v, want none", doc.Activity)
	}

	typed := recent.Add(10 * time.Minute)
	f.writeTranscript(t, opening+others+transcriptTurn(typed.Format(time.RFC3339Nano), "human", "reply with ok"))
	doc, _ = f.facts(t, modeTestSession)
	want := clidoc.Activity{State: clidoc.ActivityAt, At: typed.Format(time.RFC3339)}
	if doc.Activity != want {
		t.Errorf("activity = %+v, want %+v", doc.Activity, want)
	}
	out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "activity: a person was last active at "+want.At) {
		t.Errorf("text form doesn't show %s:\n%s", want.At, out)
	}
}

// A transcript that isn't there, or isn't a regular file, reads unknown with
// no-transcript, never none.
func TestSessionFactsActivityNoTranscript(t *testing.T) {
	f := newModeFixture(t, "auto")
	p := f.writeTranscript(t, transcriptTurn("2026-12-07T10:00:00Z", "human", "go"))
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	doc, _ := f.facts(t, modeTestSession)
	if doc.Activity != (clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript, UnattributedReason: clidoc.ActivityReasonNoTranscript}) {
		t.Errorf("activity = %+v", doc.Activity)
	}
}

// A Codex session has no labels niwa reads.
func TestSessionFactsActivityCodex(t *testing.T) {
	f := newModeFixture(t, "auto")
	const codexSession = "cccccccc-1111-4222-8333-444444444444"
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    codexSession,
		DispatchID:   "dddddddd-1111-4222-8333-444444444444",
		InstanceName: "inst-codex",
		InstancePath: filepath.Join(f.root, "inst-codex"),
		Agent:        "codex",
		Created:      modeTestWrittenAt,
		Origin:       workspace.MappingOriginDispatch,
		DispatchMode: "auto",
	})
	doc, _ := f.facts(t, codexSession)
	if doc.Activity != (clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAgentUnsupported, UnattributedReason: clidoc.ActivityReasonAgentUnsupported}) {
		t.Errorf("activity = %+v", doc.Activity)
	}
}

// A marker typed into the session reaches no output of the read and no file
// written during it.
func TestSessionFactsActivityMarkerNeverPrinted(t *testing.T) {
	const marker = "MARKER-7f3a91"
	f := newModeFixture(t, "auto")
	start := time.Now().UTC().Add(-time.Hour)
	transcript := f.writeTranscript(t, transcriptTurn(start.Format(time.RFC3339Nano), "human", "say hello")+
		transcriptTurn(start.Add(time.Minute).Format(time.RFC3339Nano), "human", "please echo "+marker))
	before := time.Now()

	jsonOut, jsonErr, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root, "--json")
	if err != nil {
		t.Fatal(err)
	}
	textOut, textErr, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{"json stdout": jsonOut, "json stderr": jsonErr, "text stdout": textOut, "text stderr": textErr} {
		if strings.Contains(s, marker) {
			t.Errorf("%s holds the marker", name)
		}
	}
	if !strings.Contains(jsonOut, `"state":"at"`) {
		t.Errorf("json = %s, want activity at", jsonOut)
	}
	for _, dir := range []string{f.root, userHomeDir()} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || p == transcript {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.ModTime().Before(before) {
				return nil
			}
			if data, _ := os.ReadFile(p); strings.Contains(string(data), marker) {
				t.Errorf("%s, written during the read, holds the marker", p)
			}
			return nil
		})
	}
}
