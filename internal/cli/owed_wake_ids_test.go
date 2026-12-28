package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// laterSID is an id a session went on under, which no record of niwa's names.
const laterSID = "99999999-0000-4000-8000-000000000009"

// owedUnderAnotherID is the states of a wake whose state file no marker and no
// mapping ties to the instance at dir. An empty want lets the instance go.
var owedUnderAnotherID = map[string]struct {
	owe  func(t *testing.T, dir string)
	want string
}{
	"under a later id":               {func(t *testing.T, dir string) { oweWake(t, dir, laterSID) }, owedText},
	"under a later id, given up on":  {func(t *testing.T, dir string) { dropWake(t, dir, laterSID) }, gaveUpText},
	"no record says where it worked": {func(t *testing.T, dir string) { oweLost(t, dir) }, "which instance it worked in can't be told"},
	"gone for good": {func(t *testing.T, dir string) {
		oweLost(t, dir)
		for _, name := range []string{"jobs", "projects", "sessions"} {
			if err := os.MkdirAll(filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}, ""},
	// Its transcript names another instance, and only the launch record that can't
	// be read may say that it worked in this one first.
	"its launch record can't be read": {func(t *testing.T, dir string) {
		oweMovedOn(t, dir, filepath.Base(dir))
	}, "a launch record can't be read"},
	// The same of a mapping, a marker, a job entry and a line of the transcript.
	"its mapping can't be read": {func(t *testing.T, dir string) {
		oweMovedOn(t, dir, "elsewhere")
		breakMapping(t, dir, laterSID)
	}, laterSID + ".json"},
	"another session's mapping can't be read": {func(t *testing.T, dir string) {
		oweMovedOn(t, dir, "elsewhere")
		breakMapping(t, dir, "99999999-0000-4000-8000-000000000008")
	}, ""},
	"a job entry can't be read": {func(t *testing.T, dir string) {
		oweMovedOn(t, dir, "elsewhere")
		writeTestFile(t, filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "jobs", "88888888", "state.json"), "{")
	}, "a job entry can't be read"},
	"a line of its transcript doesn't parse": {func(t *testing.T, dir string) {
		oweMovedOn(t, dir, "elsewhere")
		elsewhere := filepath.Join(filepath.Dir(dir), "elsewhere")
		writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), elsewhere, laterSID),
			`{"type":"assistant","uuid":"call-1","cwd":"`+elsewhere+`"}`+"\n"+`{"type":"attachment","uuid":"cut-1"`+"\n")
	}, "a line of its transcript doesn't parse"},
	"another instance's launch record can't be read": {func(t *testing.T, dir string) {
		oweMovedOn(t, dir, "elsewhere")
	}, ""},
}

// oweMovedOn has a session that went on in another instance than dir owed a wake,
// beside a launch record of instance that can't be read.
func oweMovedOn(t *testing.T, dir, instance string) {
	t.Helper()
	const dispatch = "d0000000-0000-4000-8000-000000000009"
	root := filepath.Dir(dir)
	oweWake(t, filepath.Join(root, "elsewhere"), laterSID)
	claude := claudeconfig.Dir(enginebase.HomeDir(), os.Getenv)
	writeTestFile(t, claudeconfig.TranscriptPath(claude, filepath.Join(root, "elsewhere"), laterSID), `{"type":"assistant","uuid":"call-1","cwd":"`+filepath.Join(root, "elsewhere")+`"}`+"\n")
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID: dispatch, Instance: instance, Agent: "claude", Origin: lineage.OriginDispatch, WrittenAt: time.Now().UTC().Format(time.RFC3339),
		ParentSession: lineage.Link{Source: lineage.SourceNone}, ParentDispatch: lineage.Link{Source: lineage.SourceNone},
		Principal: lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspace.LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(workspace.LaunchDir(root), dispatch+".json"), "{")
}

// breakMapping has niwa's mapping of session id, in the workspace of the instance
// at dir, hold no JSON.
func breakMapping(t *testing.T, dir, id string) {
	t.Helper()
	writeTestFile(t, filepath.Join(workspace.SessionsDir(filepath.Dir(dir)), id+".json"), "{")
}

// oweLost is oweWake for a session whose transcript is gone.
func oweLost(t *testing.T, dir string) {
	t.Helper()
	oweWake(t, dir, laterSID)
	if err := os.Remove(claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), dir, laterSID)); err != nil {
		t.Fatal(err)
	}
}

func TestDestroy_AWakeUnderAnotherID(t *testing.T) {
	for name, k := range owedUnderAnotherID {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			k.owe(t, held)
			err, stderr := destroyHeld(t, false)
			if k.want != "" {
				assertOwedRefusal(t, root, err, stderr, k.want, laterSID)
				return
			}
			if err != nil {
				t.Fatalf("destroy: %v\n%s", err, stderr)
			}
			assertDirGone(t, held)
		})
	}
}

func TestCleanup_AWakeUnderAnotherID(t *testing.T) {
	for name, k := range owedUnderAnotherID {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			k.owe(t, f.inst)
			_, stderr, err := f.run(t, tgtAlpha.sessionID)
			if k.want == "" {
				if err != nil {
					t.Fatalf("cleanup: %v\n%s", err, stderr)
				}
				assertDirGone(t, f.inst)
				return
			}
			if err == nil {
				t.Fatalf("cleanup removed the instance\n%s", stderr)
			}
			for _, want := range []string{k.want, laterSID} {
				if !strings.Contains(stderr+err.Error(), want) {
					t.Errorf("the refusal doesn't say %q: %v\n%s", want, err, stderr)
				}
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

func TestRetire_AWakeUnderAnotherID(t *testing.T) {
	for name, k := range owedUnderAnotherID {
		t.Run(name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			k.owe(t, f.inst)
			out, _, err := f.run(t, "test-ws-pass")
			if err != nil {
				t.Fatalf("retire: %v", err)
			}
			if k.want == "" {
				if len(*f.removed) != 1 {
					t.Errorf("removed %v, want the instance\n%s", *f.removed, out)
				}
				return
			}
			if !strings.Contains(out, k.want) || !strings.Contains(out, laterSID) {
				t.Errorf("output %q; want the instance kept for session %s because %q", out, laterSID, k.want)
			}
			if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
				t.Errorf("removed %v, claude rm %v; want the unit kept", *f.removed, f.fake.removed)
			}
		})
	}
}
