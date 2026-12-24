package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A person's own destroy and reset act whatever the session facts say; the
// transcript read stays bounded; and nothing a person typed reaches a keep.

const bypassSession = "0c000000-0000-4000-8000-00000000000c"

// holdEveryFact maps a dispatch session to inst and gives it a wait record,
// an interactive mode record set at dispatch, and a person's turn an hour
// ago, with a job entry so it doesn't read as deleted.
func holdEveryFact(t *testing.T, root, inst string) {
	t.Helper()
	jobsDir := filepath.Join(enginebase.HomeDir(), ".claude", "jobs")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: bypassSession, InstanceName: filepath.Base(inst), InstancePath: inst,
		Ephemeral: true, Origin: workspace.MappingOriginDispatch, DispatchMode: "interactive",
		Created: time.Now().Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	writeJobEntry(t, jobsDir, bypassSession)
	if _, err := workspace.WriteHold(root, bypassSession, "needs the release token"); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.UpdateSessionState(context.Background(), root, bypassSession, "test", func(st *workspace.SessionState) error {
		st.Mode = &workspace.ModeFact{Value: "interactive", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside, SetAt: time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour).UTC()
	writeBypassTranscript(t, inst,
		transcriptTurn(at.Add(-time.Minute).Format(time.RFC3339Nano), "human", "say hello")+
			transcriptTurn(at.Format(time.RFC3339Nano), "human", "go"))
}

func writeBypassTranscript(t *testing.T, inst, content string) {
	t.Helper()
	p := sessionattach.TranscriptPath(enginebase.HomeDir(), inst, bypassSession)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The same facts keep the unit from the reap's rule, so the destroy and
// reset below act despite a keep, not for want of one.
func TestBypass_TheFactsKeepTheUnitFromTheRule(t *testing.T) {
	f := newRBFixture(t)
	holdEveryFact(t, f.root, f.inst)
	kept, out := f.judge(t)
	if !kept || !strings.Contains(out, "mode interactive, set by") || !strings.Contains(out, "waiting on a person") || !strings.Contains(out, "a person was active at") {
		t.Fatalf("want the facts to keep the unit:\n%s", out)
	}
}

func TestBypass_DestroyRemovesAnInstanceItsSessionsKeep(t *testing.T) {
	lockTestHome(t)
	claudeListingOnPath(t)
	root := destroyTestSetup(t, []string{"alpha"})
	chdirTo(t, root)
	setDestroyFlags(t, false, false, "")
	inst := filepath.Join(root, "alpha")
	holdEveryFact(t, root, inst)
	stderr := quietDestroyCmd()

	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy refused: %v\nstderr:\n%s", err, stderr.String())
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Fatalf("the instance is still there (%v)", err)
	}
	if strings.Contains(stderr.String(), "kept") {
		t.Errorf("destroy printed a kept line:\n%s", stderr.String())
	}
}

func TestBypass_ResetsCheckPassesOnAnInstanceItsSessionsKeep(t *testing.T) {
	lockTestHome(t)
	claudeListingOnPath(t)
	root, inst, _ := resetCheckInstance(t, nil)
	holdEveryFact(t, root, inst)

	err, stderr := runResetCheck(t)
	assertResetChecked(t, root, err, stderr)
}

// A person's turn beyond the read keeps nothing: the transcript is longer
// than activity.MaxRead and its only person's turn is at the start.
func TestBypass_APersonsTurnPastTheReadDoesNotKeep(t *testing.T) {
	f := newRBFixture(t)
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID: bypassSession, InstanceName: filepath.Base(f.inst), InstancePath: f.inst,
		Ephemeral: true, Origin: workspace.MappingOriginDispatch,
	}); err != nil {
		t.Fatal(err)
	}
	writeJobEntry(t, f.jobsDir, bypassSession)
	start := time.Now().Add(-time.Hour).UTC()
	var b strings.Builder
	b.WriteString(transcriptTurn(start.Format(time.RFC3339Nano), "human", "say hello"))
	b.WriteString(transcriptTurn(start.Add(time.Second).Format(time.RFC3339Nano), "human", "the only reply a person typed"))

	// The control: the same turns in a short transcript do keep.
	writeBypassTranscript(t, f.inst, b.String())
	if short, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard); !read || len(short) != 1 || short[0].Activity.IsZero() {
		t.Fatalf("control: facts %+v read %v; want the turn seen in a short transcript", short, read)
	}

	filler := transcriptTurn(start.Add(time.Minute).Format(time.RFC3339Nano), "task_notification", strings.Repeat("x", 4096))
	for int64(b.Len()) <= activity.MaxRead+int64(len(filler)) {
		b.WriteString(filler)
	}
	writeBypassTranscript(t, f.inst, b.String())

	facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
	if !read || len(facts) != 1 {
		t.Fatalf("facts %+v read %v; want one session", facts, read)
	}
	if !facts[0].Activity.IsZero() {
		t.Fatalf("activity %v past the read; want none", facts[0].Activity)
	}
	if kept, out := f.judge(t); kept {
		t.Fatalf("kept for a turn past the read:\n%s", out)
	}
}

// What a person typed never reaches a keep: the keep carries only the
// turn's time, in the cleanup's line and in the preview's text and JSON.
func TestBypass_APersonsWordsNeverReachTheOutput(t *testing.T) {
	const marker = "zq-private-words-7731"
	f := newRBFixture(t)
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID: bypassSession, InstanceName: filepath.Base(f.inst), InstancePath: f.inst,
		Ephemeral: true, Origin: workspace.MappingOriginDispatch,
	}); err != nil {
		t.Fatal(err)
	}
	writeJobEntry(t, f.jobsDir, bypassSession)
	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	writeBypassTranscript(t, f.inst,
		transcriptTurn(at.Add(-time.Minute).Format(time.RFC3339Nano), "human", "say hello")+
			transcriptTurn(at.Format(time.RFC3339Nano), "human", marker))

	kept, out := f.judge(t)
	want := "a person was active at " + at.Format(time.RFC3339)
	if !kept || !strings.Contains(out, want) {
		t.Fatalf("want the turn to keep with its time only:\n%s", out)
	}

	text, textErr, err := runReapCommand(t, f.root, "--verdict-only", filepath.Base(f.inst))
	if err != nil {
		t.Fatalf("preview: %v\n%s", err, textErr)
	}
	doc, docErr, err := runReapCommand(t, f.root, "--verdict-only", "--json", filepath.Base(f.inst))
	if err != nil {
		t.Fatalf("JSON preview: %v\n%s", err, docErr)
	}
	if !strings.Contains(text, want) {
		t.Errorf("the text preview lacks the activity keep:\n%s", text)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(doc), &parsed); err != nil {
		t.Fatalf("the JSON preview doesn't parse: %v\n%s", err, doc)
	}
	if !strings.Contains(doc, want) {
		t.Errorf("the JSON preview lacks the activity keep:\n%s", doc)
	}
	for name, s := range map[string]string{"cleanup line": out, "text preview": text + textErr, "JSON preview": doc + docErr} {
		if strings.Contains(s, marker) {
			t.Errorf("the %s carries the person's words:\n%s", name, s)
		}
	}
}

// A person's niwa cleanup removes a stopped session's instance whatever its
// facts say: the same facts keep the unit from the rule, and cleanup reads
// none of them and prints no kept line.
func TestBypass_CleanupRemovesAnInstanceItsSessionsKeep(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	m, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.Origin = workspace.MappingOriginDispatch
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.WriteHold(f.root, tgtAlpha.sessionID, "needs the release token"); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, tgtAlpha.sessionID, "test", func(st *workspace.SessionState) error {
		st.Mode = &workspace.ModeFact{Value: "interactive", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside, SetAt: time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	facts, ok := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobs, now, io.Discard)
	if !ok || len(facts) != 1 || facts[0].Deleted || !facts[0].Wait.Present || facts[0].Mode.Value != "interactive" {
		t.Fatalf("facts %+v (read %v); want one session the rule keeps for its wait and its mode", facts, ok)
	}

	out, errOut, err := f.run(t, tgtAlpha.instanceName)
	if err != nil {
		t.Fatalf("cleanup refused: %v\n%s%s", err, out, errOut)
	}
	if _, err := os.Lstat(f.inst); !os.IsNotExist(err) {
		t.Fatalf("the instance is still there (%v)", err)
	}
	if strings.Contains(out+errOut, "kept "+tgtAlpha.instanceName) || strings.Contains(out+errOut, "held by session") {
		t.Errorf("cleanup printed a keep:\n%s%s", out, errOut)
	}
}
