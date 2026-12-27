package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// stageFactsReview stages a review in the mode fixture's workspace, with its
// instance directly under the root as niwa watch makes it, and returns the
// record.
func stageFactsReview(t *testing.T, f *modeFixture) watch.StagedRecord {
	t.Helper()
	inst := filepath.Join(f.root, "ws-review")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := reviewRowRecord(inst)
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// writeReviewTranscript writes a transcript for the review's session under the
// test home, ending with an assistant message holding text.
func writeReviewTranscript(t *testing.T, inst, sessionID, text string) {
	t.Helper()
	path := claudeconfig.TranscriptPath(filepath.Join(os.Getenv("HOME"), ".claude"), inst, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(map[string]any{
		"type":      "assistant",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"message": map[string]any{
			"id": "msg_review", "role": "assistant",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSessionsReviewTargetFacts: niwa sessions <handle>, <session id> and
// <short id> answer a staged review with its facts, mode auto set by watch,
// no wait, instead of refusing it not-dispatched; the read writes no session
// state.
func TestSessionsReviewTargetFacts(t *testing.T) {
	f := newModeFixture(t, "auto")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	rec := stageFactsReview(t, f)
	for _, target := range []string{rec.Handle, rec.SessionID, rec.ShortID} {
		for _, args := range [][]string{
			{target, "--workspace", f.root, "--json"},
			{target, "--json"},
		} {
			out, _, err := runSessionsCommand(t, args...)
			if err != nil {
				t.Fatalf("%v: %v (%s)", args, err, out)
			}
			var facts clidoc.SessionFacts
			if err := json.Unmarshal([]byte(out), &facts); err != nil {
				t.Fatalf("%v: %v: %s", args, err, out)
			}
			if facts.Schema != clidoc.KindSessionFacts || facts.Mode.Value != watch.ModeAuto || facts.Mode.SetBy != clidoc.ModeSetByWatch {
				t.Fatalf("%v: facts = %+v", args, facts)
			}
			if facts.Wait != nil {
				t.Fatalf("%v: a review has a wait: %+v", args, facts.Wait)
			}
			if facts.Session.SessionID != rec.SessionID || facts.Session.SessionName != rec.Handle {
				t.Fatalf("%v: session = %+v", args, facts.Session)
			}
		}
	}
	out, _, err := runSessionsCommand(t, rec.Handle, "--workspace", f.root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "mode:     auto, set by watch") || !strings.Contains(out, "wait:     none") {
		t.Fatalf("text facts:\n%s", out)
	}
	if _, err := os.Stat(workspace.SessionStateDir(f.root)); err == nil {
		t.Error("the facts read created the state store")
	}
}

// TestSessionsReviewTargetLastMessage: --last-message on a review prints its
// last reply; a review with no reply yet says so and exits 1, and a review
// whose record has no session id is refused no-transcript.
func TestSessionsReviewTargetLastMessage(t *testing.T) {
	f := newModeFixture(t, "auto")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	rec := stageFactsReview(t, f)

	out, _, err := runSessionsCommand(t, rec.Handle, "--last-message", "--json")
	if err == nil {
		t.Fatalf("no transcript gave no refusal: %s", out)
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonNoTranscript {
		t.Fatalf("no transcript: refusal = %+v", doc)
	}

	writeReviewTranscript(t, rec.InstancePath, rec.SessionID, "Reviewed; draft written.")
	out, _, err = runSessionsCommand(t, rec.Handle, "--last-message", "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var msg clidoc.SessionMessage
	if err := json.Unmarshal([]byte(out), &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Schema != clidoc.KindSessionMessage || msg.Text != "Reviewed; draft written." {
		t.Fatalf("message = %+v", msg)
	}

	noID := rec
	noID.Handle, noID.SessionID, noID.ShortID = "watch_acme_widget_8", "", ""
	noID.Number = 8
	if err := watch.SaveStagedRecord(f.root, noID); err != nil {
		t.Fatal(err)
	}
	out, _, err = runSessionsCommand(t, noID.Handle, "--last-message", "--json")
	if err == nil {
		t.Fatal("a review with no session id gave a message")
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonNoTranscript {
		t.Fatalf("no session id: refusal = %+v", doc)
	}
}

// TestSessionsUnknownTargetStillRefused: a name no review and no session has
// is still refused unknown-target by the dispatched lookup.
func TestSessionsUnknownTargetStillRefused(t *testing.T) {
	f := newModeFixture(t, "auto")
	stageFactsReview(t, f)
	out, _, err := runSessionsCommand(t, "watch_nope", "--workspace", f.root, "--json")
	if err == nil {
		t.Fatal("no refusal")
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != retaskUnknownTarget {
		t.Fatalf("refusal = %+v", doc)
	}
}

// TestSessionsReviewTargetNeedUnavailable: niwa sessions <handle> says why a
// review's need is unavailable, in words of its own for every reason, and
// --json prints what it prints for a review with no need.
func TestSessionsReviewTargetNeedUnavailable(t *testing.T) {
	f := newModeFixture(t, "auto")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	rec := stageFactsReview(t, f)
	facts := func(need, reason string, args ...string) string {
		t.Helper()
		rec.Need, rec.NeedReason = need, reason
		if err := watch.SaveStagedRecord(f.root, rec); err != nil {
			t.Fatal(err)
		}
		out, _, err := runSessionsCommand(t, append([]string{rec.Handle, "--workspace", f.root}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, need := range []string{watch.NeedNone, watch.NeedOpen} {
		if out := facts(need, ""); strings.Contains(out, "need:") {
			t.Errorf("a review whose need is %s shows a need line:\n%s", need, out)
		}
	}
	wantJSON := facts(watch.NeedNone, "", "--json")
	unknown := reviewNeedReasonText(clidoc.ReviewNeedReasonUnknown)
	says := map[string]string{
		clidoc.ReviewNeedReasonKotoVersion:    "koto was missing or older than " + watch.KotoReviewNeedMinVersion,
		clidoc.ReviewNeedReasonNoSessionID:    "no usable session id",
		clidoc.ReviewNeedReasonAnchorForeign:  "opened with a key that isn't this review's",
		clidoc.ReviewNeedReasonInvalidRecord:  "the need fields in its record",
		clidoc.ReviewNeedReasonTooManyNeeds:   "the limit on open needs",
		clidoc.ReviewNeedReasonRaiseFailed:    "need may not have been raised",
		clidoc.ReviewNeedReasonWithdrawFailed: "replacing an earlier draft's need",
		clidoc.ReviewNeedReasonWaitFailed:     "couldn't read or record",
		clidoc.ReviewNeedReasonClearFailed:    "couldn't read or clear",
		clidoc.ReviewNeedReasonUnknown:        "no reason this niwa knows",
	}
	for _, reason := range clidoc.ReviewNeedReasons() {
		text := reviewNeedReasonText(reason)
		if says[reason] == "" || !strings.Contains(text, says[reason]) {
			t.Errorf("%s reads %q, want it to say %q", reason, text, says[reason])
		}
		if out := facts(watch.NeedUnavailable, reason); !strings.Contains(out, "\n  need:     "+text+" ("+reason+")\n") {
			t.Errorf("%s: text facts:\n%s", reason, out)
		}
		if out := facts(watch.NeedUnavailable, reason, "--json"); out != wantJSON {
			t.Errorf("%s: --json changed:\n%s\nwant\n%s", reason, out, wantJSON)
		}
	}
	if out := facts(watch.NeedUnavailable, "made-up\x07"); !strings.Contains(out, "\n  need:     "+unknown+" (unknown)\n") {
		t.Errorf("a reason niwa doesn't know: text facts:\n%s", out)
	}
}
