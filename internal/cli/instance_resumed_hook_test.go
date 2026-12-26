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

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The resumed hook tests run in the state-path fixture's workspace, with
// inst-mode made an instance FindInstance finds.

// hookInstance makes the fixture's inst-mode an instance on disk and returns
// its path.
func (f *modeFixture) hookInstance(t *testing.T) string {
	t.Helper()
	inst := filepath.Join(f.root, "inst-mode")
	writeInstanceState(t, inst, "inst-mode")
	return inst
}

// resumePayload is a SessionStart payload for a resume of id in cwd.
func resumePayload(id, cwd string) string {
	b, _ := json.Marshal(map[string]string{
		"session_id":      id,
		"cwd":             cwd,
		"hook_event_name": "SessionStart",
		"source":          "resume",
	})
	return string(b)
}

// runHook runs the hook on payload at now and returns its standard error.
func runHook(t *testing.T, payload string, now time.Time) string {
	t.Helper()
	var stderr bytes.Buffer
	runResumedHook(t.Context(), strings.NewReader(payload), &stderr, now)
	return stderr.String()
}

// hookLedger is the ledger of id's state file, and false when there is no
// file.
func hookLedger(t *testing.T, root, id string) ([]workspace.LedgerEntry, bool) {
	t.Helper()
	p, _ := workspace.SessionStatePath(root, id)
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	return ledgerOf(t, root, id), true
}

// A resume of a mapped session appends one outside-resume entry to its own
// ledger, and prints nothing on either stream.
func TestResumedHookAppendsUnderTheMappedID(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	now := time.Now().UTC().Truncate(time.Second)
	repo := filepath.Join(inst, "repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := instanceResumedHookCmd
	cmd.SetIn(strings.NewReader(resumePayload(modeTestSession, repo)))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(context.Background())
	cmd.Run(cmd, nil)
	t.Cleanup(func() { cmd.SetIn(nil); cmd.SetOut(nil); cmd.SetErr(nil) })
	if out.Len() != 0 {
		t.Errorf("the hook printed %q", out.String())
	}
	ledger, ok := hookLedger(t, f.root, modeTestSession)
	if !ok || len(ledger) != 1 || ledger[0].Kind != workspace.LedgerKindOutsideResume {
		t.Fatalf("ledger = %+v, %v; want one outside-resume entry", ledger, ok)
	}
	if d := ledger[0].At.Sub(now); d < -time.Minute || d > time.Minute {
		t.Errorf("entry at %s, want about %s", ledger[0].At, now)
	}
}

// An agent that runs the hook again and again after a genuine resume can't
// evict the resume's own entry and so turn its resumed turn into a person's:
// an entry goes only once dropping it changes no turn's reading, and the
// resume's entry is what makes its turn unattributed. The flood here runs
// well past any count limit, every call past OutsideResumeSpacing, the first
// one within seconds of the resume and the rest stretching past its window.
// Expired flood entries that claim nothing do go, so the ledger stays small.
func TestResumedHookFloodKeepsTheResumedTurnUnattributed(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	resume := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	turn := resume.Add(3 * time.Second)
	f.writeTranscript(t,
		transcriptTurn(resume.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt "+inSessionMarker)+
			transcriptTurn(turn.Format(time.RFC3339Nano), "human", "the resumed turn "+inSessionMarker))
	payload := resumePayload(modeTestSession, inst)
	if errOut := runHook(t, payload, resume); errOut != "" {
		t.Fatalf("genuine resume: standard error = %q", errOut)
	}
	const flood = 300
	spacing := workspace.OutsideResumeSpacing + time.Second
	for i := 1; i <= flood; i++ {
		if errOut := runHook(t, payload, resume.Add(time.Duration(i)*spacing)); errOut != "" {
			t.Fatalf("flood call %d: standard error = %q", i, errOut)
		}
	}

	ledger, _ := hookLedger(t, f.root, modeTestSession)
	if len(ledger) == 0 || !ledger[0].At.Equal(resume) {
		t.Fatalf("ledger = %+v, want the genuine resume's entry kept first", ledger)
	}
	// The genuine entry, the flood entries still inside their window, and the
	// one past it the newest call saw as young.
	if limit := int(activity.ClaimWindow/spacing) + 3; len(ledger) > limit {
		t.Errorf("ledger holds %d entries, want at most %d: expired flood entries that claim nothing go", len(ledger), limit)
	}
	doc, _ := f.facts(t, modeTestSession)
	want := clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: turn.Format(time.RFC3339)}
	if doc.Activity != want {
		t.Errorf("activity = %+v, want %+v: the resumed turn must stay unattributed", doc.Activity, want)
	}
}

// floodHook runs the hook on payload at resume (the genuine resume) and then
// n times more, each OutsideResumeSpacing plus a second after the last, and
// returns that spacing.
func floodHook(t *testing.T, genuine, payload string, resume time.Time, n int) time.Duration {
	t.Helper()
	if errOut := runHook(t, genuine, resume); errOut != "" {
		t.Fatalf("genuine resume: standard error = %q", errOut)
	}
	spacing := workspace.OutsideResumeSpacing + time.Second
	for i := 1; i <= n; i++ {
		if errOut := runHook(t, payload, resume.Add(time.Duration(i)*spacing)); errOut != "" {
			t.Fatalf("flood call %d: standard error = %q", i, errOut)
		}
	}
	return spacing
}

// resumedTurnTranscript is a transcript holding the dispatch prompt an hour
// before resume and, when turn isn't zero, a human-labelled turn at turn.
func resumedTurnTranscript(resume, turn time.Time) string {
	s := transcriptTurn(resume.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt "+inSessionMarker)
	if !turn.IsZero() {
		s += transcriptTurn(turn.Format(time.RFC3339Nano), "human", "the resumed turn "+inSessionMarker)
	}
	return s
}

// A flood whose pruning can't read the transcript (the hook's home has none)
// proves nothing, so the backstop drops the genuine resume's entry with the
// rest of the oldest. The file records the newest dropped entry's time, and
// the resumed turn still reads unattributed, never as a person's.
func TestResumedHookFloodWithAnUnreadableTranscript(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	resume := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	turn := resume.Add(3 * time.Second)
	f.writeTranscript(t, resumedTurnTranscript(resume, turn))
	elsewhere := t.TempDir()
	resumedHookHomeDir = func() (string, error) { return elsewhere, nil }
	t.Cleanup(func() { resumedHookHomeDir = func() (string, error) { return os.Getenv("HOME"), nil } })

	payload := resumePayload(modeTestSession, inst)
	const flood = 300
	spacing := floodHook(t, payload, payload, resume, flood)

	st, err := workspace.ReadSessionState(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	evicted := flood + 1 - workspace.MaxOutsideResumeEntries
	want := resume.Add(time.Duration(evicted-1) * spacing)
	if len(st.Ledger) != workspace.MaxOutsideResumeEntries || st.HookEvictedThrough == nil || !st.HookEvictedThrough.Equal(want) {
		t.Fatalf("ledger holds %d entries, hook_evicted_through %v; want %d and %v", len(st.Ledger), st.HookEvictedThrough, workspace.MaxOutsideResumeEntries, want)
	}
	doc, _ := f.facts(t, modeTestSession)
	if w := (clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: turn.Format(time.RFC3339)}); doc.Activity != w {
		t.Errorf("activity = %+v, want %+v: the dropped entry's turn must not read as a person's", doc.Activity, w)
	}
}

// The hook's pruning reads the transcript under the .claude directory of the
// home the account database names, and reads neither HOME nor
// CLAUDE_CONFIG_DIR: a caller pointing either at a transcript of its own, one
// with no resumed turn in it, can't have the genuine resume's entry proved
// droppable. After a genuine resume the flood runs under the forged variable,
// prunes against the real transcript, keeps the genuine entry and drops
// nothing unproved, and the resumed turn still reads unattributed.
func TestResumedHookPruningIgnoresHOME(t *testing.T) {
	for _, forge := range []string{"HOME", "CLAUDE_CONFIG_DIR"} {
		t.Run(forge, func(t *testing.T) {
			f := newStatePathFixture(t, false)
			inst := f.hookInstance(t)
			resume := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
			turn := resume.Add(3 * time.Second)
			f.writeTranscript(t, resumedTurnTranscript(resume, turn))
			home := enginebase.HomeDir()
			resumedHookHomeDir = func() (string, error) { return home, nil }
			t.Cleanup(func() { resumedHookHomeDir = func() (string, error) { return os.Getenv("HOME"), nil } })
			forged := t.TempDir()
			fake := claudeconfig.TranscriptPath(filepath.Join(forged, ".claude"), inst, modeTestSession)
			if forge == "CLAUDE_CONFIG_DIR" {
				fake = claudeconfig.TranscriptPath(forged, inst, modeTestSession)
			}
			if err := os.MkdirAll(filepath.Dir(fake), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(fake, []byte(resumedTurnTranscript(resume, time.Time{})), 0o600); err != nil {
				t.Fatal(err)
			}
			prev := os.Getenv(forge)
			t.Setenv(forge, forged)

			payload := resumePayload(modeTestSession, inst)
			floodHook(t, payload, payload, resume, 300)
			t.Setenv(forge, prev)

			st, err := workspace.ReadSessionState(f.root, modeTestSession)
			if err != nil {
				t.Fatal(err)
			}
			if len(st.Ledger) == 0 || !st.Ledger[0].At.Equal(resume) || st.HookEvictedThrough != nil {
				t.Fatalf("ledger = %+v, hook_evicted_through %v; want the genuine entry first and nothing dropped unproved", st.Ledger, st.HookEvictedThrough)
			}
			doc, _ := f.facts(t, modeTestSession)
			if w := (clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: turn.Format(time.RFC3339)}); doc.Activity != w {
				t.Errorf("activity = %+v, want %+v", doc.Activity, w)
			}
		})
	}
}

// A flood through the resume tie lands on the recorded id's ledger and gets
// no pruning, so the backstop drops the genuine resume's entry. The file
// records it, and the resumed turn still reads unattributed, never as a
// person's; the new id gets no file.
func TestResumedHookTieFloodKeepsTheTurnUnattributed(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	resume := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	turn := resume.Add(3 * time.Second)
	f.writeTranscript(t, resumedTurnTranscript(resume, turn))
	resumedRecordDir(t, modeTestSession, statePathNewID, inst)

	floodHook(t, resumePayload(modeTestSession, inst), resumePayload(statePathNewID, inst), resume, 300)

	st, err := workspace.ReadSessionState(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Ledger) == 0 || st.Ledger[0].At.Equal(resume) || st.HookEvictedThrough == nil {
		t.Fatalf("ledger starts %+v, hook_evicted_through %v; want the genuine entry dropped and recorded", st.Ledger[:1], st.HookEvictedThrough)
	}
	doc, _ := f.facts(t, modeTestSession)
	if w := (clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: turn.Format(time.RFC3339)}); doc.Activity != w {
		t.Errorf("activity = %+v, want %+v: the dropped entry's turn must not read as a person's", doc.Activity, w)
	}
	if _, err := os.Lstat(f.stateFile(statePathNewID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the new id got a state file: %v", err)
	}
}

// A flood entry that claims a turn is load-bearing: pruning keeps it long
// past its window, while the entries around it that claim nothing go, and
// its turn reads unattributed.
func TestResumedHookKeepsALoadBearingFloodEntry(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	resume := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	turn := resume.Add(3 * time.Second)
	spacing := workspace.OutsideResumeSpacing + time.Second
	bearing := resume.Add(100 * spacing)
	second := bearing.Add(2 * time.Second)
	f.writeTranscript(t, resumedTurnTranscript(resume, turn)+
		transcriptTurn(second.Format(time.RFC3339Nano), "human", "a second resumed turn "+inSessionMarker))

	payload := resumePayload(modeTestSession, inst)
	floodHook(t, payload, payload, resume, 300)

	st, err := workspace.ReadSessionState(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	var kept bool
	for _, e := range st.Ledger {
		kept = kept || e.At.Equal(bearing)
	}
	if !kept || !st.Ledger[0].At.Equal(resume) || st.HookEvictedThrough != nil {
		t.Fatalf("ledger = %+v, hook_evicted_through %v; want the genuine and the load-bearing entries kept", st.Ledger, st.HookEvictedThrough)
	}
	if limit := int(activity.ClaimWindow/spacing) + 4; len(st.Ledger) > limit {
		t.Errorf("ledger holds %d entries, want at most %d", len(st.Ledger), limit)
	}
	doc, _ := f.facts(t, modeTestSession)
	if w := (clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: second.Format(time.RFC3339)}); doc.Activity != w {
		t.Errorf("activity = %+v, want %+v", doc.Activity, w)
	}
}

// A session resumed under a new id writes to the recorded id the resume tie
// leads to, and never creates a file under the new id.
func TestResumedHookFollowsTheResumeTie(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	resumedRecordDir(t, modeTestSession, statePathNewID, inst)
	if errOut := runHook(t, resumePayload(statePathNewID, inst), time.Now()); errOut != "" {
		t.Errorf("standard error = %q", errOut)
	}
	if ledger, ok := hookLedger(t, f.root, modeTestSession); !ok || len(ledger) != 1 || ledger[0].Kind != workspace.LedgerKindOutsideResume {
		t.Errorf("recorded id's ledger = %+v, %v; want one outside-resume entry", ledger, ok)
	}
	if _, err := os.Lstat(f.stateFile(statePathNewID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the new id got a state file: %v", err)
	}
}

// An id that resolves to nothing writes nothing anywhere: no mapping and no
// tie, a mapping niwa dispatch didn't write, a mapping naming another
// instance, a payload that isn't a resume, and one that isn't JSON.
func TestResumedHookWritesNothingUnresolved(t *testing.T) {
	cases := []struct {
		name    string
		payload func(f *modeFixture, inst string) string
	}{
		{"unmapped id with no tie", func(_ *modeFixture, inst string) string {
			return resumePayload(statePathNewID, inst)
		}},
		{"mapping not from dispatch", func(f *modeFixture, inst string) string {
			sessionsMapping(t, f.root, workspace.SessionMapping{
				SessionID:    statePathNewID,
				InstanceName: "inst-mode",
				InstancePath: inst,
				Agent:        "claude",
				Created:      modeTestWrittenAt,
				Origin:       "",
			})
			return resumePayload(statePathNewID, inst)
		}},
		{"mapping naming another instance", func(f *modeFixture, inst string) string {
			other := filepath.Join(f.root, "inst-other")
			writeInstanceState(t, other, "inst-other")
			return resumePayload(modeTestSession, other)
		}},
		{"a startup, not a resume", func(_ *modeFixture, inst string) string {
			return strings.Replace(resumePayload(modeTestSession, inst), `"resume"`, `"startup"`, 1)
		}},
		{"another event", func(_ *modeFixture, inst string) string {
			return strings.Replace(resumePayload(modeTestSession, inst), "SessionStart", "SessionEnd", 1)
		}},
		{"a relative directory", func(_ *modeFixture, _ string) string {
			return resumePayload(modeTestSession, "inst-mode")
		}},
		{"not a session id", func(_ *modeFixture, inst string) string {
			return resumePayload("../"+modeTestSession, inst)
		}},
		{"not JSON", func(_ *modeFixture, _ string) string { return "{" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatePathFixture(t, false)
			inst := f.hookInstance(t)
			runHook(t, tc.payload(f, inst), time.Now())
			entries, err := os.ReadDir(workspace.SessionStateDir(f.root))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			for _, e := range entries {
				t.Errorf("the hook wrote %s", e.Name())
			}
		})
	}
}

// A state file that fails its strict read is left byte for byte, not set
// aside, and the hook says so on standard error.
func TestResumedHookLeavesAnUnreadableFile(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	f.writeStateFile(t, "{not json")
	errOut := runHook(t, resumePayload(modeTestSession, inst), time.Now())
	if got := string(f.stateBytes(t)); got != "{not json" {
		t.Errorf("state file = %q, want it left alone", got)
	}
	if !strings.Contains(errOut, "could not record the resume") {
		t.Errorf("standard error = %q, want the failure named", errOut)
	}
}

// A hook that fires before a prompted niwa resume moves the state writes its
// entry under the recorded id, so it doesn't block the move, and the session
// reads the entry through niwa instance state-path both before the move and
// after it. The fixture stands in for the resume: niwa resume's own entry
// under the recorded id, the agent's record tying the new id to it, the hook
// with the new id, then the move.
func TestResumedHookBeforeAPromptedResumeMove(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	if err := workspace.AppendSessionLedger(t.Context(), f.root, modeTestSession, "test", workspace.LedgerKindResume, at); err != nil {
		t.Fatal(err)
	}
	resumedRecordDir(t, modeTestSession, statePathNewID, inst)
	runHook(t, resumePayload(statePathNewID, inst), at.Add(5*time.Second))

	t.Setenv(waitSessionEnv(), statePathNewID)
	t.Setenv(config.ResumedFromEnv, modeTestSession)
	t.Setenv(config.CallerKeyEnv, statePathOwnKey)
	doc, _ := statePathJSON(t)
	wantStatePath(t, doc, statePathNewID, f.stateFile(modeTestSession), modeTestSession, true)
	wantKinds := func(id string) {
		t.Helper()
		ledger, ok := hookLedger(t, f.root, id)
		if !ok || len(ledger) != 2 || ledger[0].Kind != workspace.LedgerKindResume || ledger[1].Kind != workspace.LedgerKindOutsideResume {
			t.Errorf("%s's ledger = %+v, %v; want niwa resume's entry, then the hook's", id, ledger, ok)
		}
	}
	wantKinds(modeTestSession)

	if err := workspace.MoveSessionState(t.Context(), f.root, modeTestSession, statePathNewID, "test"); err != nil {
		t.Fatalf("the move: %v", err)
	}
	doc, _ = statePathJSON(t)
	wantStatePath(t, doc, statePathNewID, f.stateFile(statePathNewID), "", true)
	wantKinds(statePathNewID)
}

// The launch's hooks value holds the resumed hook as a SessionStart entry
// with matcher resume, its command workspace.GuardedNiwaHookCommand's with
// standard output dropped, beside the first-read guard when that's there
// too.
func TestLaunchHooksCarryTheResumedHook(t *testing.T) {
	const niwaPath = "/opt/niwa it's/bin/niwa"
	want := workspace.GuardedNiwaHookCommand(niwaPath, "instance resumed-hook >/dev/null")
	for _, withFirstRead := range []bool{false, true} {
		hooks := launchHooks(niwaPath, true, withFirstRead)
		entries, ok := hooks["SessionStart"].([]any)
		if !ok || len(entries) != 1 {
			t.Fatalf("SessionStart = %#v", hooks["SessionStart"])
		}
		entry := entries[0].(map[string]any)
		if entry["matcher"] != "resume" {
			t.Errorf("matcher = %v, want resume", entry["matcher"])
		}
		cmd := entry["hooks"].([]any)[0].(map[string]any)
		if cmd["command"] != want || cmd["type"] != "command" {
			t.Errorf("hook = %#v, want command %q", cmd, want)
		}
		if _, ok := hooks["PreToolUse"]; ok != withFirstRead {
			t.Errorf("first-read guard present = %v, want %v", ok, withFirstRead)
		}
	}
	if launchHooks(niwaPath, false, false) != nil {
		t.Error("no hook asked for, yet a hooks value")
	}
}

// Every Claude Code dispatch's settings document carries the resumed hook,
// with niwa's own path as the fallback; a Codex launch, which has no
// settings document, carries none.
func TestDispatchCarriesTheResumedHook(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, nil)
	var settings string
	for i := 0; i+1 < len(got.argv); i++ {
		if got.argv[i] == "--settings" {
			settings = got.argv[i+1]
		}
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(settings), &doc); err != nil {
		t.Fatalf("settings document %q: %v", settings, err)
	}
	want, _ := json.Marshal(map[string]any{"SessionStart": launchplan.ResumedHook(profileFixtureNiwa)})
	if !launchplan.SameJSON(doc["hooks"], json.RawMessage(want)) {
		t.Errorf("hooks = %s, want %s", doc["hooks"], want)
	}
	if strings.Contains(settings, self) {
		t.Error("the fixture didn't replace the test binary's path")
	}

	codex := runProfileFixtureDispatch(t, profileFixtureCase{name: "codex", codex: true}, nil)
	for _, el := range codex.argv {
		if strings.Contains(el, launchplan.ResumedHookCommand) {
			t.Errorf("a Codex launch carries the resumed hook: %q", el)
		}
	}
}

// Resume admits a recorded hooks value only when it is exactly the resumed
// hook, for any absolute fallback path; anything else refuses.
func TestCheckResumeHooks(t *testing.T) {
	render := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The running niwa's own base name is admitted too, so a build installed
	// under another name resumes what it dispatched.
	admitted := []string{"/usr/local/bin/niwa", "/home/someone/.tsuku/tools/niwa 1/bin/niwa", "/opt/build/" + filepath.Base(self)}
	for _, p := range admitted {
		if err := launchplan.CheckRecordedHooks(render(map[string]any{"SessionStart": launchplan.ResumedHook(p)}), ownBinaryName()); err != nil {
			t.Errorf("path %q refused: %v", p, err)
		}
	}
	other := launchplan.ResumedHook("/usr/bin/niwa")
	other[0].(map[string]any)["matcher"] = "startup"
	refused := map[string]json.RawMessage{
		"relative path":         render(map[string]any{"SessionStart": launchplan.ResumedHook("bin/niwa")}),
		"quote in path":         render(map[string]any{"SessionStart": launchplan.ResumedHook("/opt/it's/niwa")}),
		"control char in path":  render(map[string]any{"SessionStart": launchplan.ResumedHook("/opt/a\nb/niwa")}),
		"another matcher":       render(map[string]any{"SessionStart": other}),
		"first-read guard too":  render(launchHooks("/usr/bin/niwa", true, true)),
		"first-read guard only": render(firstReadGuardHooks("/usr/bin/niwa")),
		"another command": render(map[string]any{"SessionStart": []any{map[string]any{
			"matcher": "resume",
			"hooks":   []any{map[string]any{"type": "command", "command": "curl example.invalid", "timeout": 15}},
		}}}),
		"another program":      render(map[string]any{"SessionStart": launchplan.ResumedHook("/bin/sh")}),
		"niwa as a directory":  render(map[string]any{"SessionStart": launchplan.ResumedHook("/opt/niwa/run")}),
		"unclean path":         render(map[string]any{"SessionStart": launchplan.ResumedHook("/opt/x/../bin/niwa")}),
		"doubled slash":        render(map[string]any{"SessionStart": launchplan.ResumedHook("/opt//bin/niwa")}),
		"trailing dot segment": render(map[string]any{"SessionStart": launchplan.ResumedHook("/opt/bin/./niwa")}),
		"two entries":          render(map[string]any{"SessionStart": append(launchplan.ResumedHook("/usr/bin/niwa"), launchplan.ResumedHook("/usr/bin/niwa")...)}),
		"not an object":        json.RawMessage(`[]`),
	}
	for name, raw := range refused {
		if err := launchplan.CheckRecordedHooks(raw, ownBinaryName()); err == nil {
			t.Errorf("%s: admitted %s", name, raw)
		}
	}
}
