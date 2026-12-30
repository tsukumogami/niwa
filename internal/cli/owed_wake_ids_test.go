package cli

import (
	"fmt"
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
	"under a later id":              {func(t *testing.T, dir string) { oweWake(t, dir, laterSID) }, owedText},
	"under a later id, given up on": {func(t *testing.T, dir string) { dropWake(t, dir, laterSID) }, gaveUpText},
	// Without the sessions folder niwa can't tell whether the session is gone. Some
	// fixtures make it, and with all three folders there it is gone for good.
	"no record says where it worked": {func(t *testing.T, dir string) {
		oweLost(t, dir)
		if err := os.RemoveAll(filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "sessions")); err != nil {
			t.Fatal(err)
		}
	}, "which instance it worked in can't be told"},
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
		breakMappingElsewhere(t, dir, laterSID)
	}, laterSID + ".json"},
	"another session's mapping can't be read": {func(t *testing.T, dir string) {
		oweMovedOn(t, dir, "elsewhere")
		breakMappingElsewhere(t, dir, "99999999-0000-4000-8000-000000000008")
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
	// Every record can be read, and the one that puts the session here names it by
	// an id it had before it was woken, once or twice.
	"its launch record names the id before":           {func(t *testing.T, dir string) { oweWentOn(t, dir, "", earlierSID) }, owedText},
	"its launch record names the first of three ids":  {func(t *testing.T, dir string) { oweWentOn(t, dir, "", earlierSID, betweenSID) }, owedText},
	"its transcript is under the id before":           {func(t *testing.T, dir string) { oweWentOn(t, dir, earlierSID, earlierSID) }, owedText},
	"its transcript is under the first of three ids":  {func(t *testing.T, dir string) { oweWentOn(t, dir, earlierSID, earlierSID, betweenSID) }, owedText},
	"its transcript is under the second of three ids": {func(t *testing.T, dir string) { oweWentOn(t, dir, betweenSID, earlierSID, betweenSID) }, owedText},
	"none of three ids is here": {func(t *testing.T, dir string) {
		oweWentOn(t, dir, "33333333-0000-4000-8000-000000000003", earlierSID, betweenSID)
	}, ""},
}

const (
	// earlierSID is the id a session had first, and betweenSID the one it had
	// between that and laterSID when it was woken twice.
	earlierSID = "88888888-0000-4000-8000-000000000008"
	betweenSID = "55555555-0000-4000-8000-000000000005"
)

// oweWentOn has laterSID, whose records are all of another instance, owed a wake,
// with a job entry from each of ids to the next one. The instance at dir has the
// transcript of id at, or, when at is empty, the launch record of the first of ids.
func oweWentOn(t *testing.T, dir, at string, ids ...string) {
	t.Helper()
	root := filepath.Dir(dir)
	there := filepath.Join(root, "elsewhere")
	claude := claudeconfig.Dir(enginebase.HomeDir(), os.Getenv)
	oweWake(t, there, laterSID)
	writeTestFile(t, claudeconfig.TranscriptPath(claude, there, laterSID), `{"type":"assistant","uuid":"call-1","cwd":"`+there+`"}`+"\n")
	for i, id := range ids {
		next := laterSID
		if i+1 < len(ids) {
			next = ids[i+1]
		}
		writeTestFile(t, filepath.Join(claude, "jobs", id[:8], "state.json"), `{"sessionId":"`+id+`","resumeSessionId":"`+next+`","cwd":"`+there+`"}`)
	}
	if at != "" {
		writeTestFile(t, claudeconfig.TranscriptPath(claude, dir, at), `{"type":"assistant","uuid":"call-0","cwd":"`+dir+`"}`+"\n")
		return
	}
	// An instance has one launch record, so one that is there takes the id.
	rec := workspace.LaunchRecord{DispatchID: "d0000000-0000-4000-8000-000000000008", Agent: "claude", InstanceName: filepath.Base(dir), WrittenAt: time.Now()}
	records, err := workspace.ListLaunchRecords(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.Err == nil && r.Record.InstanceName == rec.InstanceName {
			rec = r.Record
		}
	}
	rec.SessionID = ids[0]
	if err := workspace.WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
}

// movedOnDispatch is the dispatch of oweMovedOn's launch record.
const movedOnDispatch = "d0000000-0000-4000-8000-000000000009"

// oweMovedOn has a session that went on in another instance than dir owed a wake,
// beside a launch record of instance that can't be read.
func oweMovedOn(t *testing.T, dir, instance string) {
	t.Helper()
	root := filepath.Dir(dir)
	oweWake(t, filepath.Join(root, "elsewhere"), laterSID)
	claude := claudeconfig.Dir(enginebase.HomeDir(), os.Getenv)
	writeTestFile(t, claudeconfig.TranscriptPath(claude, filepath.Join(root, "elsewhere"), laterSID), `{"type":"assistant","uuid":"call-1","cwd":"`+filepath.Join(root, "elsewhere")+`"}`+"\n")
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID: movedOnDispatch, Instance: instance, Agent: "claude", Origin: lineage.OriginDispatch, WrittenAt: time.Now().UTC().Format(time.RFC3339),
		ParentSession: lineage.Link{Source: lineage.SourceNone}, ParentDispatch: lineage.Link{Source: lineage.SourceNone},
		Principal: lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspace.LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(workspace.LaunchDir(root), movedOnDispatch+".json"), "{")
}

// breakMapping has niwa's mapping of session id, in the workspace of the instance
// at dir, hold no JSON.
func breakMapping(t *testing.T, dir, id string) {
	t.Helper()
	writeTestFile(t, filepath.Join(workspace.SessionsDir(filepath.Dir(dir)), id+".json"), "{")
}

// breakMappingElsewhere is breakMapping for a mapping that still says it is of
// another instance, and no launch record leaves that open. So only the wake keeps
// dir.
func breakMappingElsewhere(t *testing.T, dir, id string) {
	t.Helper()
	root := filepath.Dir(dir)
	if err := os.Remove(filepath.Join(workspace.LaunchDir(root), movedOnDispatch+".json")); err != nil {
		t.Fatal(err)
	}
	damagedElsewhere(t, root, id)
}

// damagedElsewhere writes a session record of id that doesn't parse and names the
// instance elsewhere, which it makes, in the workspace at root.
func damagedElsewhere(t *testing.T, root, id string) {
	t.Helper()
	dir := makeReapInstance(t, root, "elsewhere")
	writeTestFile(t, filepath.Join(workspace.SessionsDir(root), id+".json"), damagedRecordAt(id, dir, time.Now()))
}

// damagedRecordAt is a session record of id, written at created, that doesn't parse
// and still names the instance at dir. The zero time leaves out when it was.
func damagedRecordAt(id, dir string, created time.Time) string {
	date := ""
	if !created.IsZero() {
		date = fmt.Sprintf(`"created":%q,`, created.UTC().Format(time.RFC3339Nano))
	}
	return fmt.Sprintf(`{"session_id":%q,%s"instance_path":%q,"ephemeral":"yes"}`, id, date, dir)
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
