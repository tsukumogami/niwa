package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The niwa mode set and niwa sessions <target> tests run against a registered
// scratch workspace holding one dispatched session: its session record, its
// launch record and its job state.

const (
	modeTestSession  = "aaaaaaaa-1111-4222-8333-444444444444"
	modeTestDispatch = "bbbbbbbb-1111-4222-8333-444444444444"
	modeTestOther    = "cccccccc-1111-4222-8333-444444444444"
)

var modeTestWrittenAt = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

type modeFixture struct {
	root string
	jobs string
}

// newModeFixture is a registered workspace with one session niwa dispatch
// started in dispatchMode ("" for a launch record written before dispatch
// recorded a mode). The session id variable is cleared, so commands run as
// from outside any session.
func newModeFixture(t *testing.T, dispatchMode string) *modeFixture {
	t.Helper()
	f := &modeFixture{jobs: sessionsHome(t), root: probeWorkspace(t)}
	probeRegistry(t, probeEntry("ws", f.root))
	t.Setenv(waitSessionEnv(), "")
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    modeTestSession,
		DispatchID:   modeTestDispatch,
		InstanceName: "inst-mode",
		InstancePath: filepath.Join(f.root, "inst-mode"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
		Origin:       workspace.MappingOriginDispatch,
		DispatchMode: dispatchMode,
	})
	if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID:   modeTestDispatch,
		SessionID:    modeTestSession,
		Agent:        "claude",
		InstanceName: "inst-mode",
		Settings:     `{"env":{"NIWA_DISPATCH_MODE":"auto"}}`,
		DispatchMode: dispatchMode,
		WrittenAt:    modeTestWrittenAt,
	}); err != nil {
		t.Fatal(err)
	}
	sessionsJob(t, f.jobs, modeTestSession, `{"state":"idle","options":{"settings":"x"}}`)
	return f
}

func (f *modeFixture) statePath() string {
	return filepath.Join(workspace.SessionStateDir(f.root), modeTestSession+".json")
}

// postureFiles are the files a mode switch must leave byte for byte: the
// launch record, the session record and the job state Claude Code saved.
func (f *modeFixture) postureFiles(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	paths := []string{
		filepath.Join(workspace.LaunchDir(f.root), modeTestDispatch+".json"),
		filepath.Join(f.jobs, modeTestSession[:8], "state.json"),
	}
	mappings, _ := filepath.Glob(filepath.Join(f.root, ".niwa", "sessions", "*.json"))
	paths = append(paths, mappings...)
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[p] = data
	}
	return out
}

func runModeCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newModeCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(append([]string{"set"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func (f *modeFixture) set(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runModeCommand(t, append(args, "--workspace", f.root)...)
}

func decodeModeDoc(t *testing.T, out string) modeDoc {
	t.Helper()
	if !strings.HasPrefix(out, `{"schema":"niwa.mode/v1",`) {
		t.Fatalf("not a niwa.mode/v1 document with schema first: %q", out)
	}
	var doc modeDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func assertModeRefused(t *testing.T, err error, out, word string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no refusal, output %q", out)
	}
	doc := decodeRefusal(t, []byte(out))
	if doc.Command != modeSetCommand || doc.Reason != word {
		t.Errorf("refusal = %+v, want command %q, reason %q", doc, modeSetCommand, word)
	}
}

func TestModeSetFromOutside(t *testing.T) {
	f := newModeFixture(t, "auto")
	before := f.postureFiles(t)

	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatalf("mode set: %v", err)
	}
	doc := decodeModeDoc(t, out)
	if doc.Mode != "interactive" || doc.SetBy != "person" || doc.Via != "outside" || !doc.Changed || doc.SetAt == "" {
		t.Errorf("document = %+v", doc)
	}
	if doc.Session.SessionID != modeTestSession || doc.Session.DispatchID != modeTestDispatch {
		t.Errorf("session = %+v", doc.Session)
	}
	info, err := os.Stat(f.statePath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v, want 0600", info, err)
	}
	if dir, err := os.Stat(workspace.SessionStateDir(f.root)); err != nil || dir.Mode().Perm() != 0o700 {
		t.Errorf("state dir: %v %v, want 0700", dir, err)
	}
	stateBytes, _ := os.ReadFile(f.statePath())
	if strings.Contains(out, string(stateBytes)) || strings.Contains(out, workspace.SessionStateSchema) {
		t.Error("the output carries the state file's contents")
	}

	// The same switch again changes nothing, set_at included.
	out2, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc2 := decodeModeDoc(t, out2)
	if doc2.Changed || doc2.SetAt != doc.SetAt || doc2.SetBy != "person" || doc2.Via != "outside" {
		t.Errorf("repeat = %+v, want changed false with the first set_at", doc2)
	}
	if again, _ := os.ReadFile(f.statePath()); !bytes.Equal(again, stateBytes) {
		t.Error("the repeat rewrote the state file")
	}

	out3, err := f.set(t, "auto", "--session", "inst-mode", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if doc3 := decodeModeDoc(t, out3); !doc3.Changed || doc3.Mode != "auto" {
		t.Errorf("switch back = %+v", doc3)
	}

	after := f.postureFiles(t)
	for p, b := range before {
		if !bytes.Equal(after[p], b) {
			t.Errorf("%s changed under a mode switch", p)
		}
	}
	rec, err := workspace.ReadLaunchRecordChecked(f.root, modeTestDispatch)
	if err != nil || rec.DispatchMode != "auto" {
		t.Errorf("launch record = %+v, %v; want its dispatch mode kept", rec, err)
	}
}

func TestModeSetToTheDispatchModeWritesNothing(t *testing.T) {
	f := newModeFixture(t, "auto")
	out, err := f.set(t, "auto", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeModeDoc(t, out)
	if doc.Changed || doc.SetBy != "dispatch" || doc.Mode != "auto" || doc.SetAt != modeTestWrittenAt.Format(time.RFC3339) {
		t.Errorf("document = %+v", doc)
	}
	if _, err := os.Stat(workspace.SessionStateDir(f.root)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.statePath()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a no-change switch wrote the state file: %v", err)
	}
}

func TestModeSetTextOutput(t *testing.T) {
	f := newModeFixture(t, "auto")
	out, err := f.set(t, "interactive", "--session", modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "is now interactive") || !strings.Contains(out, "outside") {
		t.Errorf("text = %q", out)
	}
	out, err = f.set(t, "interactive", "--session", modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "already interactive") || !strings.Contains(out, "set by person (outside, unverified)") {
		t.Errorf("text = %q", out)
	}
}

func TestModeSetRefusals(t *testing.T) {
	f := newModeFixture(t, "auto")
	// A session whose record wasn't written by dispatch.
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    modeTestOther,
		InstanceName: "inst-hook",
		InstancePath: filepath.Join(f.root, "inst-hook"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
	})

	out, err := f.set(t, "interactive", "--session", modeTestOther, "--json")
	assertModeRefused(t, err, out, clidoc.ReasonNotDispatched)
	if !strings.Contains(err.Error(), "not-dispatched") {
		t.Errorf("human line %q doesn't name not-dispatched", err.Error())
	}

	out, err = f.set(t, "interactive", "--session", "no-such-id", "--json")
	assertModeRefused(t, err, out, "unknown-target")
	if !strings.Contains(err.Error(), "unknown-target") {
		t.Errorf("human line %q doesn't name unknown-target", err.Error())
	}

	for _, args := range [][]string{
		{"maybe", "--session", modeTestSession, "--json"},
		{"interactive", "--json"},
		{"interactive", "--session", "", "--json"},
	} {
		out, err = f.set(t, args...)
		assertModeRefused(t, err, out, clidoc.ReasonUsage)
		if wsExitCode(err) != 2 {
			t.Errorf("%v: exit %d, want 2", args, wsExitCode(err))
		}
	}

	if _, err := os.Stat(workspace.SessionStateDir(f.root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused switch created the state store: %v", err)
	}
}

func TestModeSetRefusesAWatchReviewSession(t *testing.T) {
	f := newModeFixture(t, "auto")
	dir := filepath.Join(f.root, ".niwa", "watch")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := `{"handle":"rev1","session_id":"` + modeTestOther + `"}`
	if err := os.WriteFile(filepath.Join(dir, "rev1.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{modeTestOther, "rev1"} {
		out, err := f.set(t, "interactive", "--session", target, "--json")
		assertModeRefused(t, err, out, clidoc.ReasonNotDispatched)
	}
	if _, err := os.Stat(workspace.SessionStateDir(f.root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused switch created the state store: %v", err)
	}
}

// Inside a session, --session naming another dispatched session is refused
// with session-context, for either mode, and neither session's state file is
// written. The in-session switch of the calling session itself is covered in
// mode_in_session_test.go.
func TestModeSetInsideASessionNamingAnotherIsSessionContext(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.addOtherDispatched(t)
	t.Setenv(waitSessionEnv(), modeTestSession)
	for _, value := range []string{"interactive", "auto"} {
		for _, target := range []string{modeTestOther, "inst-other"} {
			out, err := f.set(t, value, "--session", target, "--json")
			assertModeRefused(t, err, out, clidoc.ReasonSessionContext)
		}
	}
	for _, id := range []string{modeTestSession, modeTestOther} {
		p := filepath.Join(workspace.SessionStateDir(f.root), id+".json")
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a refused switch wrote %s: %v", p, err)
		}
	}
}

func TestModeSetRepairsAnUnreadableRecord(t *testing.T) {
	f := newModeFixture(t, "auto")
	if _, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.statePath(), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if doc := decodeModeDoc(t, out); !doc.Changed || doc.Mode != "interactive" {
		t.Errorf("document = %+v, want the switch from the dispatch mode", doc)
	}
	if kept, err := os.ReadFile(f.statePath() + ".unreadable"); err != nil || string(kept) != "garbage" {
		t.Errorf("set-aside file = %q, %v", kept, err)
	}
	if _, err := workspace.ReadSessionState(f.root, modeTestSession); err != nil {
		t.Errorf("the record wasn't repaired: %v", err)
	}
}

func TestModeSetBusyLockIsConcurrency(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the five-second lock timeout")
	}
	f := newModeFixture(t, "auto")
	if err := os.MkdirAll(workspace.SessionStateDir(f.root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(workspace.SessionStateDir(f.root), 0o700); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(filepath.Join(workspace.SessionStateDir(f.root), modeTestSession+".lock"), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	err = modeSet(ctx, &out, true, true, f.root, true, modeTestSession, "interactive")
	var wr *workerRefusal
	if !errors.As(err, &wr) || wr.State != "concurrency" {
		t.Fatalf("error = %v, want concurrency", err)
	}
	if _, err := os.Stat(f.statePath()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a busy switch wrote the state file: %v", err)
	}
}

func TestModeCmdIsWiredIntoRoot(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"mode", "set"})
	if err != nil || cmd.Name() != "set" || cmd.Parent().Name() != "mode" {
		t.Fatalf("niwa mode set isn't registered: %v", err)
	}
}
