package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// A person can switch a session's model or rename it after launch, and
// Claude Code may save the new value in the session's options. Retask wakes
// the session on the saved --model and --name, whatever they are, and never
// compares them with the launch record, before the stop or after the wake.
// The permission mode, settings and plugin directories still are.

// withSaved returns the record's saved options with flag's value replaced.
func withSaved(rec workspace.LaunchRecord, flag, value string) []string {
	opts := recordRespawn(rec)
	opts[slices.Index(opts, flag)+1] = value
	return opts
}

// TestSavedOptionsModelAndNameNotCompared pins the rule on its own.
func TestSavedOptionsModelAndNameNotCompared(t *testing.T) {
	rec := workspace.LaunchRecord{PermissionMode: "default", SessionName: "w", Model: "opus", Settings: `{"a":1}`}
	noModel := rec
	noModel.Model = ""
	noName := rec
	noName.SessionName = ""
	cases := []struct {
		name string
		rec  workspace.LaunchRecord
		opts []string
	}{
		{"another model", rec, withSaved(rec, "--model", "sonnet")},
		{"another model, joined", rec, []string{"--permission-mode", "default", "--name=w", "--model=sonnet", "--settings", rec.Settings}},
		{"a model the record has none for", noModel, append(recordRespawn(noModel), "--model", "claude-opus-5-5")},
		{"no saved model", rec, slices.Delete(recordRespawn(rec), 4, 6)},
		{"another name", rec, withSaved(rec, "--name", "renamed by hand")},
		{"a name the record has none for", noName, append(recordRespawn(noName), "--name", "named later")},
		{"no saved name", rec, slices.Delete(recordRespawn(rec), 2, 4)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if flag, why := savedOptionsDrift(tc.opts, tc.rec); flag != "" {
				t.Errorf("%q drifts at %s (%s), want no drift", tc.opts, flag, why)
			}
		})
	}
	// Both stay value-taking flags saved at most once.
	for _, flag := range []string{"--model", "--name"} {
		opts := append(recordRespawn(rec), flag, "again")
		if got, _ := savedOptionsDrift(opts, rec); got != flag {
			t.Errorf("a second %s drifts at %q, want %s", flag, got, flag)
		}
		if got, _ := savedOptionsDrift([]string{"--permission-mode", "default", "--settings", rec.Settings, flag}, rec); got != flag {
			t.Errorf("a %s with no value drifts at %q, want %s", flag, got, flag)
		}
	}
}

// TestRetaskModelChangedAfterLaunch: a worker whose saved --model isn't the
// recorded one is woken, and the wake carries the saved model, not the
// recorded one.
func TestRetaskModelChangedAfterLaunch(t *testing.T) {
	for _, live := range []bool{true, false} {
		name := "live idle"
		if !live {
			name = "stopped"
		}
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
				if !live {
					stoppedWorker(rf, s)
				}
				s.Session.Respawn = withSaved(s.Record, "--model", "haiku")
			})
			t.Setenv("ANTHROPIC_MODEL", "caller-model")
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			if got, err := rf.stub.LastWakeModel(); err != nil || got != "haiku" {
				t.Errorf("the wake ran with ANTHROPIC_MODEL %q (%v), want the saved haiku, not the recorded %q", got, err, rf.rec.Model)
			}
			if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 1 {
				t.Errorf("%d wakes ran, want 1", wakes)
			}
		})
	}
}

// TestRetaskRecordWithoutModel: a worker launched with no --model, which
// Claude Code saved the model it resolved for, is woken on that model
// whatever its transcript shows or lacks.
func TestRetaskRecordWithoutModel(t *testing.T) {
	for _, lines := range [][]string{
		{tUserPrompt("first task"), tAssistantEnd(guardModel)},
		{tUserPrompt("first task")},
	} {
		rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
			stoppedWorker(rf, s)
			s.Record.Model = ""
			s.Session.Respawn = append(recordRespawn(s.Record), "--model", "sonnet")
		})
		rf.writeTranscriptLines(t, lines...)
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		if got, err := rf.stub.LastWakeModel(); err != nil || got != "sonnet" {
			t.Errorf("the wake ran with ANTHROPIC_MODEL %q (%v), want the saved sonnet", got, err)
		}
	}
}

// TestRetaskModelOrNameChangedByTheWake: options the wake saved with another
// model or name aren't drift, so the woken session is left running.
func TestRetaskModelOrNameChangedByTheWake(t *testing.T) {
	for flag, value := range map[string]string{"--model": "fable", "--name": "renamed by hand"} {
		t.Run(flag, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			data, err := json.Marshal(withSaved(rf.rec, flag, value))
			if err != nil {
				t.Fatal(err)
			}
			setKnob(t, rf, "WAKE_RESPAWN", string(data))
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
				t.Errorf("%d stops and %d wakes ran, want 1 and 1 (no stop after the wake)", stops, wakes)
			}
		})
	}
}

// TestRetaskRenamedSession: a session renamed after launch is found by every
// identifier retask takes, the recorded session name included, and woken.
// Claude Code's listing matches the worker by session id and short id, never
// by name, so the rename changes only the saved --name.
func TestRetaskRenamedSession(t *testing.T) {
	for _, target := range []string{
		resumeTestInstance,
		resumeTestName,
		resumeTestSessionID,
		retaskTestShort,
		resumeTestDispatchID,
	} {
		t.Run(target, func(t *testing.T) {
			rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
				s.Session.Respawn = withSaved(s.Record, "--name", "renamed by hand")
			})
			if _, stderr, err := rf.run(t, target, retaskTestPrompt); err != nil {
				t.Fatalf("retask %s: %v\n%s", target, err, stderr)
			}
			wakes := wakeCalls(rf.stubCalls(t))
			want := []string{"--bg", "--resume", resumeTestSessionID, "--", retaskTestPrompt}
			if len(wakes) != 1 || !slices.Equal(wakes[0], want) {
				t.Errorf("wake argv %q, want %q", wakes, want)
			}
			if opts := rf.savedOptions(t, retaskTestShort); !slices.Contains(opts, "renamed by hand") {
				t.Errorf("the woken session's saved options %q lost its current name", opts)
			}
		})
	}
}

// TestRetaskGuardedOptionsStillDrift: a saved permission mode or settings
// document that isn't the recorded one still refuses with options-drift
// before any action, alone or alongside a changed model and name.
func TestRetaskGuardedOptionsStillDrift(t *testing.T) {
	for _, alsoRenamed := range []bool{false, true} {
		for _, c := range []struct{ flag, value string }{
			{"--permission-mode", "bypassPermissions"},
			{"--settings", `{"permissions":{"allow":["Bash"]}}`},
		} {
			name := c.flag
			if alsoRenamed {
				name += " with a new model and name"
			}
			t.Run(name, func(t *testing.T) {
				rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
					opts := withSaved(s.Record, c.flag, c.value)
					if alsoRenamed {
						opts[slices.Index(opts, "--model")+1] = "haiku"
						opts[slices.Index(opts, "--name")+1] = "renamed by hand"
					}
					s.Session.Respawn = opts
				})
				_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
				msg := assertRefusal(t, err, resumeTestInstance, retaskOptionsDrift)
				if !strings.Contains(msg, c.flag) || strings.Contains(msg, c.value) {
					t.Errorf("refusal names %s and never its value: %s", c.flag, msg)
				}
				rf.assertNoAction(t)
			})
		}
	}
}
