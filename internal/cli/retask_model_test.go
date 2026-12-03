package cli

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Claude Code saves --model in a session's options at launch even when the
// launch passed none: the model the session resolved (measured on Claude
// Code 2.1.335, an alias such as opus). A launch record with no model is
// checked against the model the transcript shows the session first ran on.

// TestSavedOptionsModelRule pins the rule on its own.
func TestSavedOptionsModelRule(t *testing.T) {
	rec := workspace.LaunchRecord{PermissionMode: "default", SessionName: "w"}
	base := []string{"--permission-mode", "default", "--name", "w"}
	first := func(m string, err error) func() (string, error) {
		return func() (string, error) { return m, err }
	}
	cases := []struct {
		name     string
		rec      workspace.LaunchRecord
		saved    string
		first    func() (string, error)
		wantFlag string
		wantWhy  string
	}{
		{name: "the full id the transcript shows", saved: "claude-opus-5-5", first: first("claude-opus-5-5", nil)},
		{name: "an alias of the transcript's model", saved: "opus", first: first("claude-opus-5-5", nil)},
		{name: "another alias", saved: "sonnet", first: first("claude-opus-5-5", nil), wantFlag: "--model", wantWhy: "isn't the one the session first ran on"},
		{name: "another full id", saved: "claude-opus-5-4", first: first("claude-opus-5-5", nil), wantFlag: "--model", wantWhy: "isn't the one the session first ran on"},
		{name: "an unknown name", saved: "op", first: first("claude-op-1", nil), wantFlag: "--model", wantWhy: "isn't the one the session first ran on"},
		{name: "an unreadable transcript model", saved: "opus", first: first("", errors.New("no model")), wantFlag: "--model", wantWhy: "can't be read from its transcript"},
		{name: "no reader", saved: "opus", wantFlag: "--model", wantWhy: "saved, but the record has none"},
		{
			// A record that names a model is compared exactly; the
			// transcript isn't asked.
			name: "a recorded model compared exactly", rec: workspace.LaunchRecord{PermissionMode: "default", SessionName: "w", Model: "opus"},
			saved: "claude-opus-5-5", first: first("claude-opus-5-5", nil), wantFlag: "--model", wantWhy: "the saved value isn't the recorded one",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := rec
			if tc.rec.SessionName != "" {
				r = tc.rec
			}
			opts := append(slices.Clone(base), "--model", tc.saved)
			flag, why := savedOptionsDriftWith(opts, r, tc.first)
			if flag != tc.wantFlag || !strings.Contains(why, tc.wantWhy) {
				t.Errorf("drift = %q, %q; want %q, %q", flag, why, tc.wantFlag, tc.wantWhy)
			}
		})
	}
}

// noModelRecord is the fixture's record with no model, and saved the model
// Claude Code saved at the launch.
func noModelRecord(saved string) func(*retaskFixture, *retaskSetup) {
	return func(rf *retaskFixture, s *retaskSetup) {
		stoppedWorker(rf, s)
		s.Record.Model = ""
		s.Session.Respawn = append(recordRespawn(s.Record), "--model", saved)
	}
}

// TestRetaskRecordWithoutModel: a worker launched with no --model is woken
// when its saved model is the one its transcript shows, and refused, before
// or after the wake, when it isn't or can't be read.
func TestRetaskRecordWithoutModel(t *testing.T) {
	for _, saved := range []string{"opus", guardModel} {
		t.Run("passes with "+saved, func(t *testing.T) {
			rf := newRetaskFixture(t, noModelRecord(saved))
			rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
		})
	}
	t.Run("a mismatch refuses before the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, noModelRecord("sonnet"))
		rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskOptionsDrift)
		if !strings.Contains(msg, "--model") || strings.Contains(msg, "sonnet") {
			t.Errorf("refusal names the flag and never its value: %s", msg)
		}
		rf.assertNoAction(t)
	})
	t.Run("an unreadable model refuses before the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, noModelRecord("opus"))
		rf.writeTranscriptLines(t, tUserPrompt("first task"))
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskOptionsDrift)
		if !strings.Contains(msg, "can't be read from its transcript") {
			t.Errorf("refusal: %s", msg)
		}
		rf.assertNoAction(t)
	})
	t.Run("a mismatch after the wake refuses woke-with-drift", func(t *testing.T) {
		rf := newRetaskFixture(t, noModelRecord("opus"))
		rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
		after := append(recordRespawn(rf.rec), "--model", "fable")
		data, err := json.Marshal(after)
		if err != nil {
			t.Fatal(err)
		}
		setKnob(t, rf, "WAKE_RESPAWN", string(data))
		_, _, err = rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskWokeWithDrift)
		if !strings.Contains(msg, "--model") || strings.Contains(msg, "fable") {
			t.Errorf("refusal names the flag and never its value: %s", msg)
		}
	})
}
