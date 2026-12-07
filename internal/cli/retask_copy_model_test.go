package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The tests here cover what retask does so a wake that Claude Code turns into
// a copy still runs on the worker's model, and how it reports a copy (issue
// 668): the model pin, the settle gate on the job state, the refused slash
// commands, the copy-left lines and the wake's quoted note, a busy-reading worker
// retask stopped, and the flags a copy lost.

// TestRetaskWakeCarriesSavedModel: the wake's environment carries the saved
// --model, in either spelling, over the caller's own ANTHROPIC_MODEL, and the
// argv stays flagless.
func TestRetaskWakeCarriesSavedModel(t *testing.T) {
	for _, joined := range []bool{false, true} {
		name := "separate value"
		if joined {
			name = "joined value"
		}
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
				opts := recordRespawn(s.Record)
				if joined {
					i := slices.Index(opts, "--model")
					opts = slices.Replace(opts, i, i+2, "--model="+s.Record.Model)
				}
				s.Session.Respawn = opts
			})
			t.Setenv("ANTHROPIC_MODEL", "caller-model")
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
			}
			got, err := rf.stub.LastWakeModel()
			if err != nil || got != rf.rec.Model {
				t.Errorf("the wake ran with ANTHROPIC_MODEL %q (%v), want the saved %q", got, err, rf.rec.Model)
			}
			wakes := wakeCalls(rf.stubCalls(t))
			want := []string{"--bg", "--resume", resumeTestSessionID, "--", retaskTestPrompt}
			if len(wakes) != 1 || !slices.Equal(wakes[0], want) {
				t.Errorf("wake argv %q, want %q", wakes, want)
			}
		})
	}
}

// TestRetaskCopyKeepsSavedModel: a copy the stub starts takes the model from
// the wake's environment, so it records the worker's model and not the
// machine default.
func TestRetaskCopyKeepsSavedModel(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	setKnob(t, rf, "ALWAYS_COPY", "1")
	setKnob(t, rf, "RM_FAIL", "1")
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
	opts := rf.savedOptions(t, "c0de0001")
	if !slices.Contains(opts, "--model") || !slices.Contains(opts, rf.rec.Model) || slices.Contains(opts, "host-default") {
		t.Errorf("the copy saved %q, want --model %s", opts, rf.rec.Model)
	}
}

// TestRetaskNoSavedModelWakes: a worker saved with no --model runs on the
// machine default in place, so it is woken as before, and the caller's own
// ANTHROPIC_MODEL is left out of the wake so a copy gets that default too.
func TestRetaskNoSavedModelWakes(t *testing.T) {
	rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
		s.Record.Model = ""
		s.Session.Respawn = recordRespawn(s.Record)
	})
	t.Setenv("ANTHROPIC_MODEL", "caller-model")
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	got, err := rf.stub.LastWakeModel()
	if err != nil || got != "" {
		t.Errorf("the wake ran with ANTHROPIC_MODEL %q (%v), want it unset", got, err)
	}
}

// TestRetaskUnpinnableModelRefuses: a saved --model the wake can't carry
// refuses before any stop or wake. The CLI's saved-options check refuses such
// options first, so this drives the core as the watch caller does.
func TestRetaskUnpinnableModelRefuses(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	prev := readSavedOptionsFunc
	readSavedOptionsFunc = func(string, string) ([]string, error) {
		return []string{"--model", "a", "--model", "b"}, nil
	}
	t.Cleanup(func() { readSavedOptionsFunc = prev })
	spec, _ := agentplan.For(agent.AgentClaude).LaunchSpec()
	view := workerView{
		SessionID:    resumeTestSessionID,
		ShortID:      retaskTestShort,
		InstancePath: rf.instancePath(),
		Staged:       &watch.StagedRecord{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath()},
		Root:         rf.root,
		Spec:         spec,
	}
	res, err := retaskCore(context.Background(), view, retaskCaller{Kind: retaskCallerWatch, Prompt: retaskTestPrompt})
	msg := assertRefusal(t, err, resumeTestSessionID, retaskOptionsDrift)
	if res.Outcome != retaskRefused || !strings.Contains(msg, "can't be carried into the wake") {
		t.Errorf("core = %+v; refusal %s", res, msg)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
		t.Errorf("%d stops and %d wakes ran, want none", stops, wakes)
	}
}

// TestRetaskModelShapes pins which saved models ride the wake's environment.
func TestRetaskModelShapes(t *testing.T) {
	for _, c := range []struct {
		opts    []string
		want    string
		present bool
		ok      bool
	}{
		{[]string{"--model", "opus"}, "opus", true, true},
		{[]string{"--model=claude-opus-5-5"}, "claude-opus-5-5", true, true},
		{[]string{"--model", "sonnet[1m]"}, "sonnet[1m]", true, true},
		{[]string{"--model", "us.anthropic/x@1+b"}, "us.anthropic/x@1+b", true, true},
		{[]string{"--name", "x"}, "", false, false},
		{nil, "", false, false},
		{[]string{"--model"}, "", true, false},
		{[]string{"--model", "a b"}, "", true, false},
		{[]string{"--model", "x;rm"}, "", true, false},
		{[]string{"--model", "-x"}, "", true, false},
		{[]string{"--model", "a", "--model", "b"}, "", true, false},
	} {
		got, present, ok := savedModel(c.opts)
		if got != c.want || present != c.present || ok != c.ok {
			t.Errorf("savedModel(%q) = %q, %v, %v; want %q, %v, %v", c.opts, got, present, ok, c.want, c.present, c.ok)
		}
	}
}

// TestRetaskSettleGateOnJobState: after the stop the listing settles, but a
// job state that never reads done or stopped refuses settle-timeout, with no
// wake.
func TestRetaskSettleGateOnJobState(t *testing.T) {
	rf := newRetaskFixture(t, busyWorker)
	setKnob(t, rf, "STOP_KEEPS_STATE", "1")
	// The listing settles at once, so only the job state holds the wake back.
	setKnob(t, rf, "SETTLE_LISTINGS", "0")
	shortenRetaskBounds(t, 300*time.Millisecond, 5*time.Second)
	_, _, err := rf.runInterrupt(t, resumeTestInstance, retaskTestPrompt)
	msg := assertRefusal(t, err, resumeTestInstance, retaskSettleTimeout)
	for _, w := range []string{"job state", `"working"`, "starts a copy", "left stopped"} {
		if !strings.Contains(msg, w) {
			t.Errorf("refusal lacks %q: %s", w, msg)
		}
	}
	stops, _, wakes := actionCount(rf.stubCalls(t))
	if stops != 1 || wakes != 0 {
		t.Errorf("%d stops and %d wakes, want 1 and 0", stops, wakes)
	}
}

// TestRetaskStubStopWritesStoppedState: the stub's stop moves a live session's
// job state to stopped, as Claude Code does, unless the knob holds it.
func TestRetaskStubStopWritesStoppedState(t *testing.T) {
	for _, c := range []struct {
		before string
		keep   bool
		want   string
	}{
		{"working", false, "stopped"},
		{"working", true, "working"},
		{"blocked", false, "stopped"},
		{"done", false, "done"},
	} {
		rf := newRetaskFixture(t, nil)
		if c.keep {
			setKnob(t, rf, "STOP_KEEPS_STATE", "1")
		}
		if err := rf.stub.WriteJobState(retaskTestShort, map[string]any{
			"sessionId": resumeTestSessionID,
			"state":     c.before,
			"tempo":     "idle",
		}); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("claude", "stop", retaskTestShort).Run(); err != nil {
			t.Fatal(err)
		}
		js, err := readJobStateChecked(filepath.Join(rf.home, ".claude", "jobs"), resumeTestSessionID)
		if err != nil {
			t.Fatal(err)
		}
		if js.State != c.want {
			t.Errorf("state %s, keep=%v: job state reads %q after the stop, want %q", c.before, c.keep, js.State, c.want)
		}
	}
}

// TestRetaskRefusesSessionSlashCommands: /compact and /clear refuse before any
// lock, stop or wake; other prompts that hold the words don't.
func TestRetaskRefusesSessionSlashCommands(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	for _, prompt := range []string{"/compact", "/clear", "  /compact keep the plan", "\n/clear now"} {
		t.Run(strings.TrimSpace(prompt), func(t *testing.T) {
			_, _, err := rf.run(t, resumeTestInstance, prompt)
			if err == nil {
				t.Fatal("retask accepted the prompt")
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, `niwa: error: cannot retask "`+resumeTestInstance+`":`) {
				t.Errorf("error %q is not a retask refusal", err)
			}
			for _, w := range []string{"claude -p --resume <session id>", "niwa retask"} {
				if !strings.Contains(msg, w) {
					t.Errorf("refusal lacks %q: %s", w, msg)
				}
			}
			if calls := rf.stubCalls(t); len(calls) != 0 {
				t.Errorf("claude was invoked:\n%s", claudestub.Quote(calls))
			}
		})
	}
	for _, prompt := range []string{"please /compact later", "/compactor", "/clearing the way"} {
		t.Run("allowed "+prompt, func(t *testing.T) {
			if err := checkRetaskPrompt(resumeTestInstance, prompt); err != nil {
				t.Errorf("checkRetaskPrompt refused %q: %v", prompt, err)
			}
		})
	}
}

// TestRetaskCopyLeftNoChmodLine: a copy left behind gets its stop and rm
// lines and no chmod line, whatever its job directory's mode. Claude Code's
// claude rm removes a job whose directory is writable by group or others
// (measured on 2.1.337), so the lines a person runs by hand need none.
func TestRetaskCopyLeftNoChmodLine(t *testing.T) {
	for _, c := range []struct {
		name string
		mode os.FileMode
	}{
		{"group writable", 0o775},
		{"private", 0o700},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			setKnob(t, rf, "ALWAYS_COPY", "1")
			setKnob(t, rf, "RM_FAIL", "1")
			dir := filepath.Join(rf.home, ".claude", "jobs", "c0de0001")
			// The stub creates the copy's job directory during the wake, so
			// the mode is set from the wake seam, once the wake has run.
			prevWake := retaskWakeFunc
			retaskWakeFunc = func(ctx context.Context, bin string, args []string, d string, env []string, stderr io.Writer) error {
				err := prevWake(ctx, bin, args, d, env, stderr)
				if err == nil {
					err = os.Chmod(dir, c.mode)
				}
				return err
			}
			t.Cleanup(func() { retaskWakeFunc = prevWake })
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
			if strings.Contains(msg, "chmod") {
				t.Errorf("message carries a chmod line:\n%s", msg)
			}
			if !strings.Contains(msg, "\nclaude stop c0de0001\nclaude rm c0de0001") {
				t.Errorf("message lacks the stop and rm lines:\n%s", msg)
			}
		})
	}
}

// TestRetaskCopyQuotesWakeNote: a refusal after a wake that started a copy
// quotes Claude Code's note from the wake's standard error, whether retask
// removed the copy or not.
func TestRetaskCopyQuotesWakeNote(t *testing.T) {
	for _, c := range []struct {
		name  string
		rm    bool
		state string
	}{
		{"copy removed", true, retaskCopyStarted},
		{"copy left", false, retaskCopyLeft},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			setKnob(t, rf, "ALWAYS_COPY", "1")
			if !c.rm {
				setKnob(t, rf, "RM_FAIL", "1")
			}
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			msg := assertRefusal(t, err, resumeTestInstance, c.state)
			want := `Claude Code printed on the wake, quoted as data: "note: session `
			if !strings.Contains(msg, want) || !strings.Contains(msg, "so this started a copy as c0de0001") {
				t.Errorf("message lacks the wake's note:\n%s", msg)
			}
		})
	}
}

// TestRetaskNoWakeNoteBeforeWake: a refusal before the wake quotes nothing.
func TestRetaskNoWakeNoteBeforeWake(t *testing.T) {
	r := &retaskRun{target: "t"}
	_, err := r.refuse(retaskBusy, "busy")
	if strings.Contains(err.Error(), "printed on the wake") {
		t.Errorf("refusal before the wake quotes a note: %v", err)
	}
}

// TestWakeTail: it keeps the last wakeTailBytes, and its note is scrubbed,
// bounded and quoted.
func TestWakeTail(t *testing.T) {
	w := &wakeTail{}
	for range wakeTailBytes {
		_, _ = w.Write([]byte("x"))
	}
	_, _ = w.Write([]byte("END"))
	if len(w.buf) != wakeTailBytes || !strings.HasSuffix(string(w.buf), "END") {
		t.Fatalf("tail kept %d bytes ending %q", len(w.buf), string(w.buf[len(w.buf)-3:]))
	}
	big := &wakeTail{}
	_, _ = big.Write([]byte(strings.Repeat("y", 3*wakeTailBytes) + "TAIL"))
	if len(big.buf) != wakeTailBytes || !strings.HasSuffix(string(big.buf), "TAIL") {
		t.Fatalf("one large write kept %d bytes", len(big.buf))
	}
	if n := len(big.note()); n > wakeNoteMax+80 {
		t.Errorf("note is %d bytes, over the bound", n)
	}

	esc := &wakeTail{}
	_, _ = esc.Write([]byte("note: \x1b[31mred\x1b[0m \u202eevil\n"))
	note := esc.note()
	if strings.ContainsAny(note, "\x1b\u202e") {
		t.Errorf("note keeps a control character: %q", note)
	}
	if !strings.Contains(note, "red") {
		t.Errorf("note lost its text: %q", note)
	}

	if (&wakeTail{}).note() != "" || (*wakeTail)(nil).note() != "" {
		t.Error("an empty or missing tail gives a note")
	}
	blank := &wakeTail{}
	_, _ = blank.Write([]byte(" \n\t "))
	if blank.note() != "" {
		t.Error("a blank tail gives a note")
	}
}

// TestRetaskBusyNoProcessWithoutNote: a busy-reading worker with no process
// and no stop note is still refused, as before.
func TestRetaskBusyNoProcessWithoutNote(t *testing.T) {
	mod := func(_ *retaskFixture, s *retaskSetup) {
		s.Session.Alive = false
		s.Session.Status = ""
		s.Session.State = "working"
		s.Session.Tempo = "active"
	}
	t.Run("interrupt", func(t *testing.T) {
		rf := newRetaskFixture(t, mod)
		_, _, err := rf.runInterrupt(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
		rf.assertNoAction(t)
	})
	t.Run("plain", func(t *testing.T) {
		rf := newRetaskFixture(t, mod)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskBusy)
		rf.assertNoAction(t)
	})
}

// TestRetaskCopyNamesLostFlags: a copy that saved only its model is reported
// with the flags it lacks, by name and never by value, in both copy outcomes.
func TestRetaskCopyNamesLostFlags(t *testing.T) {
	for _, c := range []struct {
		name   string
		rmFail bool
		state  string
	}{
		{"copy removed", false, retaskCopyStarted},
		{"copy left", true, retaskCopyLeft},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			setKnob(t, rf, "ALWAYS_COPY", "1")
			if c.rmFail {
				setKnob(t, rf, "RM_FAIL", "1")
			}
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			msg := assertRefusal(t, err, resumeTestInstance, c.state)
			if !strings.Contains(msg, "The copy saved its launch without ") {
				t.Fatalf("message doesn't name the lost flags:\n%s", msg)
			}
			sentence := msg[strings.Index(msg, "The copy saved its launch without "):]
			sentence = sentence[:strings.Index(sentence, "doesn't run as the worker does")]
			for _, f := range []string{"--permission-mode", "--name", "--settings"} {
				if !strings.Contains(sentence, f) {
					t.Errorf("lost flags lack %s: %s", f, sentence)
				}
			}
			if strings.Contains(sentence, "--model") {
				t.Errorf("the copy kept --model, but the text names it: %s", sentence)
			}
			if strings.Contains(msg, rf.rec.SessionName) && rf.rec.SessionName != "" && strings.Contains(sentence, rf.rec.SessionName) {
				t.Errorf("the text carries a flag value: %s", sentence)
			}
		})
	}
}

// TestRetaskCopyLeftNamesNiwasCheck: a copy whose job directory is writable
// by group or others is left by niwa's own check before claude rm, and the
// reason says it is niwa's, not Claude Code's.
func TestRetaskCopyLeftNamesNiwasCheck(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	setKnob(t, rf, "ALWAYS_COPY", "1")
	dir := filepath.Join(rf.home, ".claude", "jobs", "c0de0001")
	prevWake := retaskWakeFunc
	retaskWakeFunc = func(ctx context.Context, bin string, args []string, d string, env []string, stderr io.Writer) error {
		err := prevWake(ctx, bin, args, d, env, stderr)
		if err == nil {
			err = os.Chmod(dir, 0o775)
		}
		return err
	}
	t.Cleanup(func() { retaskWakeFunc = prevWake })
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
	if !strings.Contains(msg, "niwa's check before claude rm refused it") || !strings.Contains(msg, "writable by group or others") {
		t.Errorf("reason doesn't name niwa's check:\n%s", msg)
	}
	if strings.Contains(msg, "claude rm failed on it") {
		t.Errorf("reason blames claude rm:\n%s", msg)
	}
}
