package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// fakeResumedJobs stands in for Claude Code's job list once a resume has
// launched: the launch adds a running row for the id the capture reports,
// claude stop settles it and claude rm takes it out of the list.
type fakeResumedJobs struct {
	rows    []removalpass.ClaudeSessionRow
	stopped []string
	removed []string
	// rmFor is the full session id each claude rm named on its context.
	rmFor []string
	rmErr error
}

func installFakeResumedJobs(t *testing.T, f *resumeFixture, newID string) *fakeResumedJobs {
	t.Helper()
	jobs := &fakeResumedJobs{}
	// Claude Code has its jobs directory by the time it lists a job, and the
	// check before the removal reads it.
	if err := os.MkdirAll(testJobsRoot(), 0o700); err != nil {
		t.Fatal(err)
	}
	// The rows' pid is made up, so no process of this machine is looked at.
	prevObserve := observeWorkerProcessFunc
	observeWorkerProcessFunc = func(int) workerProcess { return workerProcess{} }
	t.Cleanup(func() { observeWorkerProcessFunc = prevObserve })
	prevLaunch, prevList, prevStop, prevRemove := resumeLaunchFunc, removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc
	resumeLaunchFunc = func(ctx context.Context, bin string, args []string, dir string, env []string) error {
		if err := prevLaunch(ctx, bin, args, dir, env); err != nil {
			return err
		}
		jobs.rows = append(jobs.rows, removalpass.ClaudeSessionRow{ID: newID[:8], SessionID: newID, Cwd: dir, PID: 4242, Status: "busy"})
		return nil
	}
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		return append(slices.Clone(f.sessions), jobs.rows...), nil
	}
	stopSessionFunc = func(_ context.Context, short string) error {
		jobs.stopped = append(jobs.stopped, short)
		for i := range jobs.rows {
			if jobs.rows[i].ID == short {
				jobs.rows[i].PID, jobs.rows[i].Status = 0, ""
			}
		}
		return nil
	}
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
		jobs.removed = append(jobs.removed, short)
		jobs.rmFor = append(jobs.rmFor, removalpass.RemovalSessionFrom(ctx))
		if jobs.rmErr != nil {
			return "", jobs.rmErr
		}
		jobs.rows = slices.DeleteFunc(jobs.rows, func(r removalpass.ClaudeSessionRow) bool { return r.ID == short })
		return "", nil
	}
	t.Cleanup(func() {
		resumeLaunchFunc, removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc = prevLaunch, prevList, prevStop, prevRemove
	})
	return jobs
}

// envValues returns every value env gives name, in order.
func envValues(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		if n, v, _ := strings.Cut(kv, "="); n == name {
			out = append(out, v)
		}
	}
	return out
}

// readStateFileAs reads dir/<id>.json the way a program inside the session
// does: the file must parse and name id as its session.
func readStateFileAs(t *testing.T, dir, id string) (workspace.SessionState, bool) {
	t.Helper()
	root := filepath.Dir(filepath.Dir(dir))
	st, err := workspace.ReadSessionState(root, id)
	if err != nil || st.SessionID != id {
		return workspace.SessionState{}, false
	}
	return st, true
}

// A prompted resume that Claude Code runs under a new id: at the launch the
// entry is readable through NIWA_RESUMED_FROM (the recorded id's file, naming
// that id), set once and to the recorded id even when the shell exported
// another value; once resume returns it is readable under the new id, and
// nothing is left under the old one.
func TestResumeNewIDEntryReadableBeforeTheTurn(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	t.Setenv(config.ResumedFromEnv, "99999999-9999-4999-8999-999999999999")

	var atLaunch struct {
		resumedFrom []string
		dir         []string
		readable    bool
		ledger      []workspace.LedgerEntry
	}
	prevLaunch := resumeLaunchFunc
	resumeLaunchFunc = func(ctx context.Context, bin string, args []string, dir string, env []string) error {
		atLaunch.resumedFrom = envValues(env, config.ResumedFromEnv)
		atLaunch.dir = envValues(env, config.SessionStateDirEnv)
		if len(atLaunch.resumedFrom) == 1 && len(atLaunch.dir) == 1 {
			var st workspace.SessionState
			st, atLaunch.readable = readStateFileAs(t, atLaunch.dir[0], atLaunch.resumedFrom[0])
			atLaunch.ledger = st.Ledger
		}
		return prevLaunch(ctx, bin, args, dir, env)
	}
	t.Cleanup(func() { resumeLaunchFunc = prevLaunch })

	if _, stderr, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if !slices.Equal(atLaunch.resumedFrom, []string{resumeTestSessionID}) {
		t.Fatalf("%s at launch = %q, want exactly the recorded id %s", config.ResumedFromEnv, atLaunch.resumedFrom, resumeTestSessionID)
	}
	if !atLaunch.readable || len(atLaunch.ledger) != 1 || atLaunch.ledger[0].Kind != workspace.LedgerKindResume {
		t.Errorf("at launch the %s file read %v with ledger %+v, want the resume entry", config.ResumedFromEnv, atLaunch.readable, atLaunch.ledger)
	}
	st, ok := readStateFileAs(t, workspace.SessionStateDir(f.root), lifecycleNewID)
	if !ok || len(st.Ledger) != 1 || st.Ledger[0].Kind != workspace.LedgerKindResume {
		t.Errorf("after the resume the new id reads %v with ledger %+v, want the resume entry", ok, st.Ledger)
	}
	nothingUnder(t, f.root, resumeTestSessionID)
}

// A resume with no prompt writes no entry, so it sets no NIWA_RESUMED_FROM,
// and an inherited value doesn't reach the worker either.
func TestResumeWithoutPromptSetsNoResumedFrom(t *testing.T) {
	newLifecycleResumeFixture(t)
	captureAs(t, resumeTestSessionID)
	t.Setenv(config.ResumedFromEnv, resumeTestSessionID)
	var envs, launches [][]string
	prevLaunch := resumeLaunchFunc
	t.Cleanup(func() { resumeLaunchFunc = prevLaunch })
	countResumeLaunches(&launches, &envs)

	if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if len(envs) != 1 {
		t.Fatalf("%d launches, want 1", len(envs))
	}
	if got := envValues(envs[0], config.ResumedFromEnv); len(got) != 0 {
		t.Errorf("a resume with no prompt launched with %s=%q", config.ResumedFromEnv, got)
	}
}

// A prompted resume that keeps its id is unchanged: the entry stays under the
// recorded id, the mapping and the launch record keep that id, and nothing is
// stopped or removed.
func TestResumeSameIDUnchanged(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	st, _ := seedSessionState(t, f.root, resumeTestSessionID)
	captureAs(t, resumeTestSessionID)
	jobs := installFakeResumedJobs(t, f, resumeTestSessionID)

	if _, stderr, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	got, ok := readStateFileAs(t, workspace.SessionStateDir(f.root), resumeTestSessionID)
	if !ok || *got.Mode != *st.Mode || len(got.Ledger) != 1 || got.Ledger[0].Kind != workspace.LedgerKindResume {
		t.Errorf("state under the recorded id = %+v (%v), want its mode and the resume entry", got, ok)
	}
	if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err != nil {
		t.Errorf("the mapping under the recorded id is gone: %v", err)
	}
	rec, err := workspace.ReadLaunchRecord(f.root, resumeTestDispatchID)
	if err != nil || rec.SessionID != resumeTestSessionID {
		t.Errorf("launch record session %q (%v), want %s", rec.SessionID, err, resumeTestSessionID)
	}
	if len(jobs.stopped) != 0 || len(jobs.removed) != 0 {
		t.Errorf("a same-id resume stopped %q and removed %q", jobs.stopped, jobs.removed)
	}
}

// A state file already under the new id is never overwritten, and a move
// that can't be made fails the resume closed: the job it launched is
// stopped and removed so nothing is left running, the mapping and the launch
// record keep the recorded id, both state files stay as they were, and the
// resume exits non-zero.
func TestResumeRekeyNeverOverwritesState(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	seedSessionState(t, f.root, resumeTestSessionID)
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, lifecycleNewID, "test", func(st *workspace.SessionState) error {
		st.Mode = &workspace.ModeFact{Value: "interactive", SetBy: workspace.ModeSetByAgent, SetAt: time.Now().UTC().Truncate(time.Second)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	jobs := installFakeResumedJobs(t, f, lifecycleNewID)

	stdout, stderr, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatalf("a resume whose state move failed succeeded\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	if !strings.Contains(err.Error(), "couldn't be moved to the new id") || !strings.Contains(err.Error(), "stopped and removed") {
		t.Errorf("refusal %q, want the failed move and the withdrawn job", err)
	}
	if doc := decodeRefusal(t, []byte(stdout)); doc.Reason == "" {
		t.Errorf("refusal document %s carries no reason", stdout)
	}
	short := lifecycleNewID[:8]
	if !slices.Equal(jobs.stopped, []string{short}) || !slices.Equal(jobs.removed, []string{short}) {
		t.Errorf("stopped %q, removed %q; want %s each once", jobs.stopped, jobs.removed, short)
	}
	if !slices.Equal(jobs.rmFor, []string{lifecycleNewID}) {
		t.Errorf("claude rm named %q, want %s", jobs.rmFor, lifecycleNewID)
	}
	rows, _ := removalpass.ListClaudeSessionsFunc(context.Background())
	if _, still := findSessionRow(rows, lifecycleNewID); still {
		t.Errorf("the resumed job is still listed: %+v", rows)
	}
	if old, err := workspace.ReadSessionState(f.root, resumeTestSessionID); err != nil || old.Mode.Value != "auto" || len(old.Ledger) != 1 {
		t.Errorf("the recorded id's state = %+v, %v; want its mode and the resume entry", old, err)
	}
	if other, err := workspace.ReadSessionState(f.root, lifecycleNewID); err != nil || other.Mode.Value != "interactive" || other.Checkpoint != nil || len(other.Ledger) != 0 {
		t.Errorf("the existing state under the new id changed: %+v, %v", other, err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err != nil {
		t.Errorf("no mapping under the recorded id after the refusal: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, lifecycleNewID); err == nil {
		t.Errorf("a mapping was left under the new id")
	}
	if rec, err := workspace.ReadLaunchRecord(f.root, resumeTestDispatchID); err != nil || rec.SessionID != resumeTestSessionID {
		t.Errorf("launch record session %q (%v), want %s", rec.SessionID, err, resumeTestSessionID)
	}
	if _, err := os.Lstat(filepath.Join(workspace.HoldDir(f.root), lifecycleNewID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the hold moved to the new id (%v)", err)
	}
}

// When the job a failed move launched can't be removed, the refusal still
// fails the resume and says what is left running and how to stop it.
func TestResumeFailedMoveSaysWhatIsLeftRunning(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	seedSessionState(t, f.root, resumeTestSessionID)
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, lifecycleNewID, "test", func(*workspace.SessionState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	jobs := installFakeResumedJobs(t, f, lifecycleNewID)
	jobs.rmErr = errors.New("the job directory failed its vet")

	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("a resume whose state move failed succeeded")
	}
	short := lifecycleNewID[:8]
	for _, want := range []string{"left running", "short id " + short, "a person stops and removes it in Claude Code"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q lacks %q", err, want)
		}
	}
}

// A prompted resume whose ledger entry can't be written (the state file is
// a directory where its file belongs, and another where it would be set
// aside) launches nothing and exits non-zero.
func TestResumeFailedLedgerWriteLaunchesNothing(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	for _, name := range []string{resumeTestSessionID + ".json", resumeTestSessionID + ".json.unreadable"} {
		if err := os.MkdirAll(filepath.Join(workspace.SessionStateDir(f.root), name, "in-the-way"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	captureAs(t, lifecycleNewID)

	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil || !strings.Contains(err.Error(), "nothing was launched") {
		t.Fatalf("resume = %v, want the ledger refusal", err)
	}
	if calls := f.calls(t); len(calls) != 0 {
		t.Errorf("the agent was launched: %q", calls)
	}
}

// A launch record carrying NIWA_RESUMED_FROM, in its environment or its
// settings document's env, is refused before anything runs: only niwa resume
// sets the name, at launch, and never records it.
func TestResumeRefusesARecordedResumedFrom(t *testing.T) {
	for _, where := range []string{"env", "settings"} {
		t.Run(where, func(t *testing.T) {
			f := newResumeFixture(t, "")
			rec := f.record()
			if where == "settings" {
				rec.Settings = editSettingsEnv(t, rec.Settings, func(env map[string]any) { env[config.ResumedFromEnv] = resumeTestSessionID })
			}
			f.writeRecord(t, rec)
			if where == "env" {
				// A record niwa writes never holds the name, so it is
				// planted in the file.
				path := filepath.Join(workspace.LaunchDir(f.root), resumeTestDispatchID+".json")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var doc map[string]any
				if err := json.Unmarshal(data, &doc); err != nil {
					t.Fatal(err)
				}
				env, _ := doc["env"].(map[string]any)
				if env == nil {
					t.Fatalf("the record has no env object: %s", data)
				}
				env[config.ResumedFromEnv] = resumeTestSessionID
				out, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, out, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f.writeTranscript(t, resumeTestSessionID)
			f.presentInstance(t)
			if _, _, err := runResumeCmd(t, resumeTestInstance, retaskTestPrompt); err == nil || !strings.Contains(err.Error(), config.ResumedFromEnv) {
				t.Errorf("resume = %v, want a refusal naming %s", err, config.ResumedFromEnv)
			}
			if calls := f.calls(t); len(calls) != 0 {
				t.Errorf("the agent was launched: %q", calls)
			}
		})
	}
}

// A dispatcher's own NIWA_RESUMED_FROM never reaches a launch: not the
// worker's process environment, not its settings env, not its record.
func TestDispatchDropsAnInheritedResumedFrom(t *testing.T) {
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, func(t *testing.T) {
		t.Setenv(config.ResumedFromEnv, resumeTestSessionID)
	})
	rec, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.Env[config.ResumedFromEnv]; ok {
		t.Errorf("the record's environment carries %s", config.ResumedFromEnv)
	}
	if strings.Contains(rec.Settings, config.ResumedFromEnv) {
		t.Errorf("the settings document carries %s: %s", config.ResumedFromEnv, rec.Settings)
	}
	if got.req.Env != nil && len(envValues(got.req.Env, config.ResumedFromEnv)) != 0 {
		t.Errorf("the worker's environment carries %s", config.ResumedFromEnv)
	}

	proc, env := shapeLaunchEnv([]string{config.ResumedFromEnv + "=" + resumeTestSessionID}, launchEnvShape{Passthrough: []string{config.ResumedFromEnv}})
	if len(envValues(proc, config.ResumedFromEnv)) != 0 || env.Len() != 0 {
		t.Errorf("an inherited %s survived the shaping: %q", config.ResumedFromEnv, proc)
	}
}

// failResumedMappingWrite makes the mapping write after the capture fail.
func failResumedMappingWrite(t *testing.T) {
	t.Helper()
	prev := writeResumedMappingFunc
	writeResumedMappingFunc = func(string, workspace.SessionMapping) error { return errors.New("planted mapping failure") }
	t.Cleanup(func() { writeResumedMappingFunc = prev })
}

// A mapping that can't be written under the new id after the state moved
// fails the resume closed too: the job is stopped and removed, the state goes
// back to the recorded id with the resume's entry, and the mapping, launch
// record and hold stay on the recorded id.
func TestResumeFailedMappingWriteMovesStateBack(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	st, hold := seedSessionState(t, f.root, resumeTestSessionID)
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	jobs := installFakeResumedJobs(t, f, lifecycleNewID)
	failResumedMappingWrite(t)

	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("a resume whose mapping couldn't be written succeeded")
	}
	for _, want := range []string{"session mapping couldn't be written", "stopped and removed", "moved back to " + resumeTestSessionID} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q lacks %q", err, want)
		}
	}
	short := lifecycleNewID[:8]
	if !slices.Equal(jobs.stopped, []string{short}) || !slices.Equal(jobs.removed, []string{short}) {
		t.Errorf("stopped %q, removed %q; want %s each once", jobs.stopped, jobs.removed, short)
	}
	if rows, _ := removalpass.ListClaudeSessionsFunc(context.Background()); len(rows) != len(f.sessions) {
		t.Errorf("the resumed job is still listed: %+v", rows)
	}
	back, ok := readStateFileAs(t, workspace.SessionStateDir(f.root), resumeTestSessionID)
	if !ok || *back.Mode != *st.Mode || len(back.Ledger) != 1 || back.Ledger[0].Kind != workspace.LedgerKindResume {
		t.Errorf("the recorded id's state = %+v (%v), want its mode and the resume entry back", back, ok)
	}
	if _, err := os.Lstat(filepath.Join(workspace.SessionStateDir(f.root), lifecycleNewID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a state file is left under the new id (%v)", err)
	}
	if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err != nil {
		t.Errorf("no mapping under the recorded id: %v", err)
	}
	if rec, err := workspace.ReadLaunchRecord(f.root, resumeTestDispatchID); err != nil || rec.SessionID != resumeTestSessionID {
		t.Errorf("launch record session %q (%v), want %s", rec.SessionID, err, resumeTestSessionID)
	}
	if got, err := workspace.ReadHold(f.root, resumeTestSessionID); err != nil || got.Reason != hold.Reason {
		t.Errorf("the hold under the recorded id = %+v, %v", got, err)
	}
}

// A resume without a prompt writes no entry, and a state move that fails
// still fails it closed, with the job withdrawn.
func TestResumeWithoutPromptFailedMoveFailsClosed(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	seedSessionState(t, f.root, resumeTestSessionID)
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, lifecycleNewID, "test", func(*workspace.SessionState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	jobs := installFakeResumedJobs(t, f, lifecycleNewID)

	_, _, err := runResumeJSON(t, resumeTestInstance)
	if err == nil || !strings.Contains(err.Error(), "stopped and removed") {
		t.Fatalf("resume = %v, want the refusal with the job withdrawn", err)
	}
	if len(jobs.removed) != 1 {
		t.Errorf("removed %q, want the resumed job", jobs.removed)
	}
	if old, err := workspace.ReadSessionState(f.root, resumeTestSessionID); err != nil || len(old.Ledger) != 0 || old.Mode.Value != "auto" {
		t.Errorf("the recorded id's state = %+v, %v; want it as it was", old, err)
	}
	if rec, err := workspace.ReadLaunchRecord(f.root, resumeTestDispatchID); err != nil || rec.SessionID != resumeTestSessionID {
		t.Errorf("launch record session %q (%v), want %s", rec.SessionID, err, resumeTestSessionID)
	}
}

// A job the listing shows under another short id than the capture's is
// never stopped: the refusal says it was left running.
func TestResumeWithdrawChecksTheShortID(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	seedSessionState(t, f.root, resumeTestSessionID)
	if _, err := workspace.UpdateSessionState(context.Background(), f.root, lifecycleNewID, "test", func(*workspace.SessionState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	jobs := installFakeResumedJobs(t, f, lifecycleNewID)
	prevLaunch := resumeLaunchFunc
	resumeLaunchFunc = func(ctx context.Context, bin string, args []string, dir string, env []string) error {
		if err := prevLaunch(ctx, bin, args, dir, env); err != nil {
			return err
		}
		jobs.rows[len(jobs.rows)-1].ID = "zzzzzzzz"
		return nil
	}
	t.Cleanup(func() { resumeLaunchFunc = prevLaunch })

	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil || !strings.Contains(err.Error(), "left running") || !strings.Contains(err.Error(), "another short id") {
		t.Fatalf("resume = %v, want the refusal saying the job was left running", err)
	}
	if len(jobs.stopped) != 0 || len(jobs.removed) != 0 {
		t.Errorf("stopped %q and removed %q under a short id that no longer matches", jobs.stopped, jobs.removed)
	}
}
