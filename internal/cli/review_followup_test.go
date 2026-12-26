package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const followupText = "Please also check the error path in widget.go; reply in the draft."

// followupDraftedCommit is the drafted commit the follow-up fixtures' record
// holds, so a test can show a follow-up leaves it alone.
const followupDraftedCommit = "dddddddddddddddddddddddddddddddddddddddd"

// newFollowupFixture is the continuation fixture with a drafted commit, and
// the follow-up's sandbox plan pinned to the fixture's.
func newFollowupFixture(t *testing.T, sandbox bool, mod func(*watchContinueFixture, *watchContinueSetup)) *watchContinueFixture {
	t.Helper()
	f := newWatchContinueFixture(t, sandbox, func(f *watchContinueFixture, s *watchContinueSetup) {
		s.Record.DraftedCommit = followupDraftedCommit
		if mod != nil {
			mod(f, s)
		}
	})
	prev := reviewFollowupPlanFunc
	reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) { return f.plan, nil }
	t.Cleanup(func() { reviewFollowupPlanFunc = prev })
	return f
}

// followup runs niwa retask's follow-up path on the fixture's review, named
// by its handle, and returns what it printed.
func (f *watchContinueFixture) followup(t *testing.T, jsonOut, interrupt bool) (string, string, error) {
	t.Helper()
	cmd, out, errOut := newWatchCharCmd()
	cmd.SetContext(context.Background())
	m := reviewMatch{Root: f.root, Record: f.loadRecord(t)}
	err := runReviewFollowup(cmd, m, watchContinueHandle, followupText, jsonOut, interrupt)
	return out.String(), errOut.String(), err
}

// exitCodeFor is the code Execute exits with for a retask error: an
// *exitCodeError's code, or 1.
func exitCodeFor(err error) int {
	if err == nil {
		return 0
	}
	var xe *exitCodeError
	if errors.As(err, &xe) {
		return xe.code
	}
	return 1
}

// assertFollowupRefused checks a follow-up refusal: the word in the text and
// in the refusal document, the unchanged note, nothing stopped or woken, and
// the staged record byte for byte as it was.
func (f *watchContinueFixture) assertFollowupRefused(t *testing.T, err error, word string, recBefore []byte) {
	t.Helper()
	if err == nil {
		t.Fatalf("the follow-up was sent, want it refused %s", word)
	}
	if !strings.Contains(err.Error(), ": "+word+": ") {
		t.Errorf("refusal %q doesn't carry the word %s", err, word)
	}
	if !strings.Contains(err.Error(), reviewUnchangedNote) {
		t.Errorf("refusal %q doesn't say the review is as it was", err)
	}
	if reason, _ := refusalReasonAndDetail(err); reason != word {
		t.Errorf("refusal document reason = %q, want %q", reason, word)
	}
	if exitCodeFor(err) != 1 {
		t.Errorf("exit code = %d, want 1", exitCodeFor(err))
	}
	f.assertNothingDone(t, recBefore)
	if _, err := os.Stat(f.loadRecord(t).DraftPath); err == nil {
		// The fixture writes no draft; a refusal must not have made one.
		t.Errorf("a draft appeared at %s", f.loadRecord(t).DraftPath)
	}
	// The review is still listed, by the same record.
	if recs := sessionlist.StagedReviewRecords(f.root); len(recs) != 1 || recs[0].Handle != watchContinueHandle {
		t.Errorf("staged reviews = %+v, want the one review still listed", recs)
	}
}

// A delivered follow-up's turn is exactly the text, through one flagless
// wake of the same session from the instance, and the staged record keeps
// every byte: drafted_commit and dispatched_sha among them. --json gives the
// niwa.retask/v1 document with the review's identity, and the row still
// reports the pr-reviewer role.
func TestReviewFollowup_DeliversTheTextExactly(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		t.Run(map[bool]string{false: "nosandbox", true: "sandbox"}[sandbox], func(t *testing.T) {
			f := newFollowupFixture(t, sandbox, nil)
			before := f.recordBytes(t)

			out, _, err := f.followup(t, true, false)
			if err != nil {
				t.Fatalf("follow-up refused: %v", err)
			}
			want := []string{"--bg", "--resume", watchCharSessionID, "--", followupText}
			if wakes := wakeCalls(f.calls(t)); len(wakes) != 1 || !slices.Equal(wakes[0], want) {
				t.Fatalf("wake calls = %q, want exactly [%q]", wakes, want)
			}
			if dir, err := f.stub.LastWakeDir(); err != nil || dir != f.inst {
				t.Errorf("the wake ran in %q (err %v), want the instance %q", dir, err, f.inst)
			}
			prompts, err := claudestub.TranscriptPrompts(sessionattach.TranscriptPath(f.home, f.inst, watchCharSessionID))
			if err != nil {
				t.Fatal(err)
			}
			if len(prompts) == 0 || prompts[len(prompts)-1] != followupText {
				t.Errorf("the session's last turn = %q, want the follow-up text", prompts)
			}
			if slices.Contains(f.eventLog(), "fetch") {
				t.Errorf("a follow-up fetched the head: events %q", f.eventLog())
			}
			if got := f.recordBytes(t); !bytes.Equal(got, before) {
				t.Errorf("the staged record changed:\n before %s\n after  %s", before, got)
			}
			rec := f.loadRecord(t)
			if rec.DraftedCommit != followupDraftedCommit || rec.DispatchedSHA != watchCharOldSHA {
				t.Errorf("commits = (drafted %q, dispatched %q), want (%q, %q)", rec.DraftedCommit, rec.DispatchedSHA, followupDraftedCommit, watchCharOldSHA)
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("--json printed %q: %v", out, err)
			}
			if doc["schema"] != clidoc.KindRetask {
				t.Errorf("schema = %v, want %s", doc["schema"], clidoc.KindRetask)
			}
			sess, _ := doc["session"].(map[string]any)
			if sess["session_id"] != watchCharSessionID {
				t.Errorf("session = %v, want the review's session id", doc["session"])
			}
			if row := sessionlist.ReviewSessionRow(f.root, rec, time.Now(), idleGraceWarning); row.SessionRole != watch.SessionRolePRReviewer {
				t.Errorf("session_role = %q, want %q", row.SessionRole, watch.SessionRolePRReviewer)
			}
		})
	}
}

// After a follow-up the review's containment still holds: the instance
// settings pass the continuation's precheck (the settings sources, the
// merged-settings verification and the MCP stage check), the saved options
// still pass the review's check and still digest to the record's, and the
// Bash post guard the settings carry still blocks gh pr review and
// gh pr comment.
func TestReviewFollowup_ContainmentHoldsAfter(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		t.Run(map[bool]string{false: "nosandbox", true: "sandbox"}[sandbox], func(t *testing.T) {
			f := newFollowupFixture(t, sandbox, nil)
			if _, _, err := f.followup(t, false, false); err != nil {
				t.Fatalf("follow-up refused: %v", err)
			}
			rec := f.loadRecord(t)
			if err := reviewWakePrecheck(f.inst, rec); err != nil {
				t.Errorf("the review's settings fail the precheck after a follow-up: %v", err)
			}
			opts, err := readSavedOptionsFunc(defaultJobsDir(), watchCharSessionID)
			if err != nil {
				t.Fatal(err)
			}
			if err := watch.CheckReviewSavedOptions(opts, f.inst, sandbox, rec.ReadPlaces); err != nil {
				t.Errorf("the saved options fail the review's check after a follow-up: %v", err)
			}
			if d, err := watch.LaunchOptionsDigest(opts); err != nil || d != rec.LaunchOptionsDigest {
				t.Errorf("saved options digest %q (err %v), want the record's %q", d, err, rec.LaunchOptionsDigest)
			}
			assertPostGuardBlocks(t, f.inst)
		})
	}
}

// assertPostGuardBlocks requires the instance's settings to still carry the
// Bash post guard and the session-command deny as PreToolUse hooks, the post
// guard to block gh pr review and gh pr comment and let a read-only command
// through, and the deny to block niwa retask.
func assertPostGuardBlocks(t *testing.T, inst string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// The post guard is a shell grep, run here as the hook runs it. The
	// session-command deny names the running executable, the test binary
	// here, so its decision is called in process instead.
	var postGuard string
	sessionDeny := false
	for _, e := range doc.Hooks.PreToolUse {
		for _, h := range e.Hooks {
			if e.Matcher != "Bash" {
				continue
			}
			switch {
			case strings.HasPrefix(h.Command, "grep -qE "):
				postGuard = h.Command
			case strings.Contains(h.Command, " watch guard-bash"):
				sessionDeny = true
			}
		}
	}
	if postGuard == "" || !sessionDeny {
		t.Fatalf("the review settings no longer carry the Bash post guard and the session-command deny:\n%s", raw)
	}
	payload := func(command string) string {
		return `{"tool_name":"Bash","tool_input":{"command":"` + command + `"}}`
	}
	runGuard := func(command string) int {
		c := exec.Command("sh", "-c", postGuard)
		c.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
		c.Stdin = strings.NewReader(payload(command))
		if err := c.Run(); err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return ee.ExitCode()
			}
			t.Fatalf("running the post guard: %v", err)
		}
		return 0
	}
	for _, posting := range []string{"gh pr review 7 --approve", "gh pr comment 7 --body hi"} {
		if code := runGuard(posting); code != 2 {
			t.Errorf("the post guard lets %q through after a follow-up (exit %d), want 2", posting, code)
		}
	}
	if code := runGuard("git log -1"); code != 0 {
		t.Errorf("the post guard blocks a read-only command (exit %d)", code)
	}
	if code := watch.GuardBashDecision(strings.NewReader(payload("niwa retask x y")), io.Discard); code != 2 {
		t.Errorf("the session-command deny lets niwa retask through after a follow-up (exit %d), want 2", code)
	}
}

// Each refusal sends nothing, leaves the record, the draft and the listing as
// they were, says so, and carries its word in the text and the document.
func TestReviewFollowup_Refusals(t *testing.T) {
	t.Run("review-locked", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		release, err := workspace.TryFileLock(workspace.InstanceLockPath(f.home, f.inst), "someone")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		before := f.recordBytes(t)
		_, _, err = f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskReviewLocked, before)
		if !strings.Contains(err.Error(), "held by someone") {
			t.Errorf("refusal %q doesn't name the holder", err)
		}
	})
	t.Run("review-locked-unsupported", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		prev := instancelock.TryFunc
		instancelock.TryFunc = func(string, string) (func(), error) { return nil, workspace.ErrLockUnsupported }
		t.Cleanup(func() { instancelock.TryFunc = prev })
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskReviewLocked, before)
	})
	t.Run("review-working", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Session.Status = "busy"
		})
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskReviewWorking, before)
	})
	t.Run("no-session-id", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Record.SessionID, s.Record.ShortID = "", ""
		})
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskNoSessionID, before)
		if calls := f.calls(t); len(calls) != 0 {
			t.Errorf("the stub was called:\n%s", claudestub.Quote(calls))
		}
	})
	t.Run("invalid-record-no-launch-digest", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.OmitLaunchDigest = true
		})
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskInvalidRecord, before)
		if !strings.Contains(err.Error(), "launch options digest") {
			t.Errorf("refusal %q doesn't name the missing digest", err)
		}
		if calls := f.calls(t); len(calls) != 0 {
			t.Errorf("the stub was called:\n%s", claudestub.Quote(calls))
		}
	})
	t.Run("invalid-record-malformed-launch-digest", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Record.LaunchOptionsDigest = "sha256:not-a-digest"
		})
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskInvalidRecord, before)
		if !strings.Contains(err.Error(), "isn't one niwa writes") {
			t.Errorf("refusal %q doesn't say the digest is malformed", err)
		}
		if calls := f.calls(t); len(calls) != 0 {
			t.Errorf("the stub was called:\n%s", claudestub.Quote(calls))
		}
	})
	t.Run("invalid-record-no-settings-digest", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.OmitDigest = true
		})
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskInvalidRecord, before)
	})
	t.Run("options-drift", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Record.LaunchOptionsDigest = "sha256:" + strings.Repeat("0", 64)
		})
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskOptionsDrift, before)
		if calls := f.calls(t); len(calls) != 0 {
			t.Errorf("the stub was called:\n%s", claudestub.Quote(calls))
		}
	})
	t.Run("settings-drift", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		settings := filepath.Join(f.inst, ".claude", "settings.json")
		raw, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		doc["permissions"] = map[string]any{"allow": []any{"Bash(gh pr review:*)"}}
		edited, _ := json.Marshal(doc)
		if err := os.WriteFile(settings, edited, 0o600); err != nil {
			t.Fatal(err)
		}
		before := f.recordBytes(t)
		_, _, err = f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskSettingsDrift, before)
		if !strings.Contains(err.Error(), ".claude/settings.json") {
			t.Errorf("refusal %q doesn't name the changed file", err)
		}
		if calls := f.calls(t); len(calls) != 0 {
			t.Errorf("the stub was called:\n%s", claudestub.Quote(calls))
		}
	})
	t.Run("interrupt", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		before := f.recordBytes(t)
		out, _, err := f.followup(t, true, true)
		if err == nil || !strings.Contains(err.Error(), "--"+retaskInterruptFlag) {
			t.Fatalf("follow-up with --interrupt = %v, want refused naming the flag", err)
		}
		if !strings.Contains(out, `"reason":"usage"`) && !strings.Contains(out, `"reason": "usage"`) {
			t.Errorf("refusal document %q, want reason usage", out)
		}
		f.assertNothingDone(t, before)
	})
}

// A refusal leaves the review discardable: niwa watch decide's discard still
// finds it by its handle afterwards.
func TestReviewFollowup_RefusedReviewStaysResolvable(t *testing.T) {
	f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		s.OmitLaunchDigest = true
	})
	if _, _, err := f.followup(t, false, false); err == nil {
		t.Fatal("follow-up sent, want refused")
	}
	m, found, err := resolveReview([]string{f.root}, verbRetask, watchContinueHandle)
	if err != nil || !found || m.Record.Handle != watchContinueHandle {
		t.Errorf("resolveReview after a refusal = (%+v, %v, %v), want the review", m, found, err)
	}
	if _, err := watch.LoadStagedRecord(f.root, watchContinueHandle); err != nil {
		t.Errorf("the staged record can't be loaded after a refusal: %v", err)
	}
}

// The review guard by caller kind: a kind with no review handling is refused
// not-dispatched before anything runs; watch is let through to its own
// hooks; the wake is checked first, so drifted settings refuse it before its
// PreStop, and a clean review reaches PreStop.
func TestReviewGuard_ByCallerKind(t *testing.T) {
	view := func(f *watchContinueFixture, t *testing.T) workerView {
		return reviewFollowupView(reviewMatch{Root: f.root, Record: f.loadRecord(t)})
	}
	for _, kind := range []string{retaskCallerCLI, retaskCallerObserve, retaskCallerAuthorityChange, "unknown-kind"} {
		t.Run(kind, func(t *testing.T) {
			f := newFollowupFixture(t, false, nil)
			before := f.recordBytes(t)
			stopped := false
			_, err := retaskCore(context.Background(), view(f, t), retaskCaller{
				Kind: kind, Prompt: "x", Target: watchContinueHandle,
				PreStop: func(context.Context, workerSnapshot) error { stopped = true; return nil },
			})
			if reason, _ := refusalReasonAndDetail(err); reason != retaskNotDispatched {
				t.Fatalf("kind %s: refusal %v, want %s", kind, err, retaskNotDispatched)
			}
			if stopped {
				t.Error("PreStop ran")
			}
			f.assertNothingDone(t, before)
		})
	}
	// A view built from a launch record whose instance is a review's is the
	// review's too.
	t.Run("by-instance", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		v := view(f, t)
		v.Staged = nil
		_, err := retaskCore(context.Background(), v, retaskCaller{Kind: retaskCallerCLI, Prompt: "x", Target: "w"})
		if reason, _ := refusalReasonAndDetail(err); reason != retaskNotDispatched {
			t.Fatalf("refusal %v, want %s", err, retaskNotDispatched)
		}
	})
	t.Run("wake-drifted", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		if err := os.WriteFile(filepath.Join(f.inst, ".claude", "settings.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		reached := false
		_, err := retaskCore(context.Background(), view(f, t), retaskCaller{
			Kind: retaskCallerWake, Prompt: "x", Target: watchCharSessionID,
			PreStop: func(context.Context, workerSnapshot) error { reached = true; return nil },
		})
		if reason, _ := refusalReasonAndDetail(err); reason != retaskSettingsDrift {
			t.Fatalf("refusal %v, want %s", err, retaskSettingsDrift)
		}
		if reached {
			t.Error("the wake's PreStop ran before the guard refused")
		}
		if calls := f.calls(t); len(calls) != 0 {
			t.Errorf("the stub was called:\n%s", claudestub.Quote(calls))
		}
	})
	t.Run("wake-no-launch-digest", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.OmitLaunchDigest = true
		})
		_, err := retaskCore(context.Background(), view(f, t), retaskCaller{Kind: retaskCallerWake, Prompt: "x", Target: watchCharSessionID})
		if reason, _ := refusalReasonAndDetail(err); reason != retaskInvalidRecord {
			t.Fatalf("refusal %v, want %s", err, retaskInvalidRecord)
		}
	})
	t.Run("wake-clean-reaches-prestop", func(t *testing.T) {
		f := newFollowupFixture(t, false, nil)
		reached := false
		_, err := retaskCore(context.Background(), view(f, t), retaskCaller{
			Kind: retaskCallerWake, Prompt: "x", Target: watchCharSessionID,
			PreStop: func(context.Context, workerSnapshot) error {
				reached = true
				return &retaskHookRefusal{Reason: wakeReasonSwitchOff, Detail: "held"}
			},
		})
		if !reached {
			t.Fatalf("the wake's PreStop wasn't reached: %v", err)
		}
		if _, _, wakes := actionCount(f.calls(t)); wakes != 0 {
			t.Errorf("the hold woke the review")
		}
	})
	t.Run("watch-unchecked", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.OmitLaunchDigest = true
		})
		reached := false
		_, _ = retaskCore(context.Background(), view(f, t), retaskCaller{
			Kind: retaskCallerWatch, Prompt: "x", Target: watchContinueHandle,
			PreStop: func(context.Context, workerSnapshot) error {
				reached = true
				return &retaskHookRefusal{Reason: "stop-here", Detail: "test"}
			},
		})
		if !reached {
			t.Error("a watch continuation was stopped by the guard, want it let through to its hooks")
		}
	})
}

// niwa retask names a review by its handle, its session id or its short id
// from inside the workspace, and the follow-up goes to it.
func TestRetaskNamesAReview(t *testing.T) {
	for _, name := range []string{watchContinueHandle, watchCharSessionID, watchCharShortID} {
		t.Run(name, func(t *testing.T) {
			f := newFollowupFixture(t, false, nil)
			t.Chdir(f.root)
			cmd := &cobra.Command{}
			cmd.Flags().Bool(retaskJSONFlag, false, "")
			cmd.Flags().Bool(retaskInterruptFlag, false, "")
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			cmd.SetContext(context.Background())
			if err := runRetask(cmd, []string{name, followupText}); err != nil {
				t.Fatalf("niwa retask %s: %v", name, err)
			}
			want := []string{"--bg", "--resume", watchCharSessionID, "--", followupText}
			if wakes := wakeCalls(f.calls(t)); len(wakes) != 1 || !slices.Equal(wakes[0], want) {
				t.Fatalf("wake calls = %q, want exactly [%q]", wakes, want)
			}
			if !strings.Contains(out.String(), "Sent a follow-up to review session "+watchCharSessionID) {
				t.Errorf("stdout = %q", out.String())
			}
		})
	}
}

// A refusal of a name that matches more than one review exits 1, as every
// retask refusal does, not the usage code niwa sessions gives.
func TestLookupRetaskReviewAmbiguousExitsOne(t *testing.T) {
	f := newFollowupFixture(t, false, nil)
	t.Chdir(f.root)
	rec := f.loadRecord(t)
	rec.Handle = "acme_widget_8"
	rec.Number = 8
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	_, found, err := lookupRetaskReview(watchCharSessionID)
	if err == nil || found {
		t.Fatalf("lookup = (%v, %v), want an ambiguous-target refusal", found, err)
	}
	if reason, _ := refusalReasonAndDetail(err); reason != retaskAmbiguousTarget {
		t.Errorf("reason = %q, want %s", reason, retaskAmbiguousTarget)
	}
	if code := exitCodeFor(err); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
}

// The stage records the launch options digest of the options Claude Code
// saved, and none for options that fail the review's check or a capture miss.
func TestStagedLaunchOptionsDigest(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		f := newFollowupFixture(t, sandbox, nil)
		opts, err := readSavedOptionsFunc(defaultJobsDir(), watchCharSessionID)
		if err != nil {
			t.Fatal(err)
		}
		want, err := watch.LaunchOptionsDigest(opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := stagedLaunchOptionsDigest(watchCharSessionID, f.inst, sandbox, testPlaces(f.inst, sandbox)); got != want {
			t.Errorf("sandbox=%v: staged digest = %q, want %q", sandbox, got, want)
		}
		if got := stagedLaunchOptionsDigest("", f.inst, sandbox, testReadPlaces(f.inst)); got != "" {
			t.Errorf("a capture miss recorded digest %q", got)
		}
	}
	f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		s.Session.Respawn = []string{"--permission-mode", "bypassPermissions"}
	})
	if got := stagedLaunchOptionsDigest(watchCharSessionID, f.inst, false, testPlaces(f.inst, false)); got != "" {
		t.Errorf("options that fail the review's check recorded digest %q", got)
	}
}

// A pass backfills the digest of a record staged without one, under the
// instance lock, and leaves the record alone while the lock is held.
func TestBackfillLaunchOptionsDigest(t *testing.T) {
	t.Run("records", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.OmitLaunchDigest = true
		})
		rec := f.loadRecord(t)
		if rec.LaunchOptionsDigest != "" {
			t.Fatal("the fixture recorded a digest")
		}
		got := backfillLaunchOptionsDigest(f.root, defaultJobsDir(), rec, false)
		want := stagedLaunchOptionsDigest(watchCharSessionID, f.inst, false, rec.ReadPlaces)
		if want == "" || got.LaunchOptionsDigest != want {
			t.Fatalf("backfilled digest = %q, want %q", got.LaunchOptionsDigest, want)
		}
		if f.loadRecord(t).LaunchOptionsDigest != want {
			t.Error("the backfilled digest wasn't saved")
		}
		// The follow-up the record refused before now goes.
		if _, _, err := f.followup(t, false, false); err != nil {
			t.Errorf("follow-up after the backfill: %v", err)
		}
	})
	// The pass's own call (liveStagedSessions) is covered end to end by the
	// functional scenario that refuses invalid-record until a pass runs.
	t.Run("lock-held", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.OmitLaunchDigest = true
		})
		release, err := workspace.TryFileLock(workspace.InstanceLockPath(f.home, f.inst), "someone")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		before := f.recordBytes(t)
		got := backfillLaunchOptionsDigest(f.root, defaultJobsDir(), f.loadRecord(t), false)
		if got.LaunchOptionsDigest != "" || !bytes.Equal(f.recordBytes(t), before) {
			t.Error("the backfill wrote with the lock held")
		}
	})
	t.Run("bad-options", func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.OmitLaunchDigest = true
			s.Session.Respawn = []string{"--add-dir", "/"}
		})
		before := f.recordBytes(t)
		got := backfillLaunchOptionsDigest(f.root, defaultJobsDir(), f.loadRecord(t), false)
		if got.LaunchOptionsDigest != "" || !bytes.Equal(f.recordBytes(t), before) {
			t.Error("the backfill recorded a digest of options that fail the review's check")
		}
	})
}
