package niwa_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// removedAfterItsHold is a composed session that has run, whose program ended its
// hold, and whose instance a removal pass took after that. Its transcript stays,
// as Claude Code keeps it.
func removedAfterItsHold(t *testing.T, kind recordedKind) (*launchFixture, *niwa.PreparedInstance, *niwa.Registration) {
	t.Helper()
	w, opts := prepareKind(t, kind)
	fileRemotes(t)
	inst, reg := registerHere(t, opts)
	_, err := niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)
	w.transcript(t, inst.Path, registeredSession)
	must(t, niwa.EndHold(t.Context(), niwa.EndHoldOptions{InstancePath: inst.Path, SessionID: registeredSession, Holder: registeredHolder}))
	if said := w.pass(t, time.Now().Add(removalpass.DispatchBackstopTTL+time.Hour)); isThere(inst.Path) {
		t.Fatalf("the instance is still there after the hold ended:\n%s", said)
	}
	return w, inst, reg
}

// transcript leaves the transcript of a session that ran in dir.
func (w *launchFixture) transcript(t *testing.T, dir, session string) {
	t.Helper()
	transcripts := claudeconfig.ProjectDir(filepath.Join(w.home, ".claude"), dir)
	must(t, os.MkdirAll(transcripts, 0o700))
	must(t, os.WriteFile(filepath.Join(transcripts, session+".jsonl"), []byte("{}\n"), 0o600))
}

// backgroundStarts is the sessions the stand-in was asked to start in the
// background since the last look.
func (w *launchFixture) backgroundStarts(t *testing.T) []agentStart {
	t.Helper()
	return slices.DeleteFunc(w.newStarts(t), func(s agentStart) bool { return len(s.Args) == 0 || s.Args[0] != "--bg" })
}

// niwa resume makes the instance of a composed session again at its place and goes
// on with that session's conversation, not with a later one of the same folder.
func TestResumeRestoresAComposedSessionsInstance(t *testing.T) {
	const stranger = "55555555-5555-4555-8555-555555555555"
	w, inst, reg := removedAfterItsHold(t, recordedKind{name: "skips"})
	w.transcript(t, inst.Path, stranger)
	job, err := json.Marshal(map[string]string{"sessionId": stranger, "template": "bg", "state": "done", "cwd": inst.Path})
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(w.home, ".claude", "jobs", stranger[:8]), 0o700))
	w.write(t, filepath.Join("home/.claude/jobs", stranger[:8], "state.json"), string(job), 0o600)
	w.backgroundStarts(t)

	w.quiet(t, "resume", registeredSession, "carry on")

	for _, name := range []string{"all/app/README.md", "all/market/.claude-plugin/marketplace.json", ".niwa/instance.json"} {
		if !isThere(filepath.Join(inst.Path, name)) {
			t.Errorf("the restored instance has no %s", name)
		}
	}
	starts := w.backgroundStarts(t)
	if len(starts) != 1 {
		t.Fatalf("the resume started %d sessions, want 1", len(starts))
	}
	args := starts[0].Args
	if i := slices.Index(args, "--resume"); i < 0 || i+1 == len(args) || args[i+1] != registeredSession || starts[0].Dir != inst.Path {
		t.Errorf("the resume started %q in %s, want session %s in %s", args, starts[0].Dir, registeredSession, inst.Path)
	}
	if m, err := workspace.ReadSessionMapping(w.root, registeredSession); err != nil || m.InstancePath != inst.Path || m.DispatchID != reg.DispatchID {
		t.Errorf("the session's mapping is %+v, %v", m, err)
	}
	if rec, err := workspace.ReadLaunchRecord(w.root, reg.DispatchID); err != nil || rec.SessionID != registeredSession {
		t.Errorf("the launch record names session %q, %v", rec.SessionID, err)
	}
}

// In a workspace that leaves the person's Claude Code configuration alone, the
// launch names plugin folders inside the instance. They are gone with it, so niwa
// resume refuses, starts nothing and changes no file.
func TestResumeRefusesAComposedSessionWithoutItsPluginFolders(t *testing.T) {
	w, inst, _ := removedAfterItsHold(t, recordedKind{name: "asks", asks: true})
	w.backgroundStarts(t)
	before := w.files(t)

	r := w.run(t, "resume", "--json", registeredSession, "carry on")

	var refusal struct{ Schema, Reason string }
	if err := json.Unmarshal([]byte(r.stdout), &refusal); err != nil || r.exit == 0 || refusal.Schema != "niwa.refusal/v1" || refusal.Reason != "environment-unusable" {
		t.Errorf("the resume exits %d with %+v, %v:\n%s", r.exit, refusal, err, r.stderr)
	}
	if starts := w.backgroundStarts(t); len(starts) > 0 {
		t.Errorf("the refused resume started %q", starts[0].Args)
	}
	if isThere(inst.Path) {
		t.Error("the refused resume restored the instance")
	}
	after := w.files(t)
	for path, was := range before {
		if is, ok := after[path]; !ok || !sameFile(was, is) {
			t.Errorf("the refused resume changed or removed %s", path)
		}
		delete(after, path)
	}
	for path := range after {
		t.Errorf("the refused resume wrote %s", path)
	}
}
