package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa mode set run by the agent of a dispatched session: its caller key
// identifies the fixture session, and the session's transcript holds the
// turns each test gives.

const inSessionMarker = "MARKER-5c1e2d"

// addOtherDispatched adds a second session niwa dispatch started, in its own
// instance.
func (f *modeFixture) addOtherDispatched(t *testing.T) {
	t.Helper()
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    modeTestOther,
		InstanceName: "inst-other",
		InstancePath: filepath.Join(f.root, "inst-other"),
		Agent:        "claude",
		Created:      modeTestWrittenAt,
		Origin:       workspace.MappingOriginDispatch,
		DispatchMode: "auto",
	})
}

// inSession places the caller as the agent its caller key identifies as the
// fixture session. The session variable is left unset: it chooses nothing.
func (f *modeFixture) inSession(t *testing.T) {
	t.Helper()
	placeAgent(t, modeTestSession)
}

// typedTranscript writes the dispatch prompt an hour before typed, then a
// person's turn at typed, each holding the marker, and returns typed.
func (f *modeFixture) typedTranscript(t *testing.T) time.Time {
	t.Helper()
	typed := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	f.writeTranscript(t,
		transcriptTurn(typed.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt "+inSessionMarker)+
			transcriptTurn(typed.Format(time.RFC3339Nano), "human", "switch to interactive "+inSessionMarker))
	return typed
}

// stateBytes is the state file's content, or nil when there is none.
func (f *modeFixture) stateBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(f.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (f *modeFixture) appendLedger(t *testing.T, kind string, at time.Time) {
	t.Helper()
	if err := workspace.AppendSessionLedger(context.Background(), f.root, modeTestSession, "test", kind, at); err != nil {
		t.Fatal(err)
	}
}

// assertAgentTurn runs niwa mode set interactive inside the session, from
// auto, and checks it is recorded as the agent's with no via: the turn isn't
// one a person typed. It then switches back to auto, which an agent may do
// for a mode an agent set.
func (f *modeFixture) assertAgentTurn(t *testing.T) {
	t.Helper()
	out, err := f.set(t, "interactive", "--json")
	if err != nil {
		t.Fatalf("mode set interactive: %v (%s)", err, out)
	}
	doc := decodeModeDoc(t, out)
	if doc.Mode != "interactive" || doc.SetBy != clidoc.ModeSetByAgent || doc.Via != "" || !doc.Changed {
		t.Errorf("document = %+v, want interactive set by the agent with no via", doc)
	}
	if strings.Contains(out, inSessionMarker) {
		t.Errorf("the document holds message text: %s", out)
	}
	f.assertAgentAuto(t)
}

// assertAgentAuto runs niwa mode set auto inside the session from interactive
// and checks it is recorded as the agent's.
func (f *modeFixture) assertAgentAuto(t *testing.T) {
	t.Helper()
	out, err := f.set(t, "auto", "--json")
	if err != nil {
		t.Fatalf("mode set auto: %v (%s)", err, out)
	}
	doc := decodeModeDoc(t, out)
	if doc.Mode != "auto" || doc.SetBy != clidoc.ModeSetByAgent || !doc.Changed {
		t.Errorf("document = %+v, want auto set by the agent", doc)
	}
	if doc.Attribution == nil || !doc.Attribution.Identified() || doc.Attribution.Session != modeTestSession {
		t.Errorf("attribution = %+v, want the agent identified as the session", doc.Attribution)
	}
}

// assertPersonSet runs niwa mode set auto inside the session and checks it is
// refused with person-set and leaves the state file as it was.
func (f *modeFixture) assertPersonSet(t *testing.T) {
	t.Helper()
	before := f.stateBytes(t)
	out, err := f.set(t, "auto", "--json")
	assertModeRefused(t, err, out, clidoc.ReasonPersonSet)
	if !strings.Contains(err.Error(), "ask a person") {
		t.Errorf("refusal %q doesn't tell the agent to ask a person", err.Error())
	}
	if after := f.stateBytes(t); !bytes.Equal(before, after) {
		t.Errorf("a refused switch changed the state file:\nbefore %s\nafter  %s", before, after)
	}
}

// An agent switching its own session in a turn a person typed, which no
// ledger entry claims, is recorded as the agent's, via in-session-turn. The
// person asked for that mode, so the agent can't switch it back to auto. Once
// a retask entry claims the turn, the same switch is the agent's alone.
func TestModeSetInSessionPersonTurn(t *testing.T) {
	f := newModeFixture(t, "auto")
	typed := f.typedTranscript(t)
	f.inSession(t)
	before := f.postureFiles(t)

	out, err := f.set(t, "interactive", "--json")
	if err != nil {
		t.Fatalf("mode set interactive: %v (%s)", err, out)
	}
	doc := decodeModeDoc(t, out)
	if doc.Mode != "interactive" || doc.SetBy != clidoc.ModeSetByAgent || doc.Via != clidoc.ModeViaInSessionTurn || !doc.Changed {
		t.Fatalf("document = %+v, want interactive set by the agent in-session-turn", doc)
	}
	if doc.Attribution == nil || doc.Attribution.Session != modeTestSession || doc.Unverified {
		t.Errorf("attribution = %+v, want the agent identified as the session", doc.Attribution)
	}
	if doc.Session.SessionID != modeTestSession {
		t.Errorf("session = %+v, want the calling session", doc.Session)
	}
	if strings.Contains(out, inSessionMarker) {
		t.Errorf("the document holds message text: %s", out)
	}
	if data := f.stateBytes(t); bytes.Contains(data, []byte(inSessionMarker)) {
		t.Errorf("the state file holds message text: %s", data)
	}
	facts, _ := f.facts(t, modeTestSession)
	if facts.Mode.SetBy != clidoc.ModeSetByAgent || facts.Mode.Via != clidoc.ModeViaInSessionTurn {
		t.Errorf("facts mode = %+v, want the agent's in-session switch", facts.Mode)
	}
	for p, data := range f.postureFiles(t) {
		if !bytes.Equal(before[p], data) {
			t.Errorf("%s changed", p)
		}
	}
	f.assertPersonSet(t)

	// The same turn, now claimed by a retask 3 seconds before it.
	g := newModeFixture(t, "auto")
	typed = g.typedTranscript(t)
	g.inSession(t)
	g.appendLedger(t, workspace.LedgerKindRetask, typed.Add(-3*time.Second))
	g.assertAgentTurn(t)
}

// Every turn that isn't certainly a person's records the agent's switch with
// no via, and the agent can switch it back.
func TestModeSetInSessionNotAPersonsTurn(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *modeFixture)
	}{
		{"a retask entry claims the turn", func(t *testing.T, f *modeFixture) {
			typed := f.typedTranscript(t)
			f.appendLedger(t, workspace.LedgerKindRetask, typed.Add(-3*time.Second))
		}},
		{"an observe entry claims the turn", func(t *testing.T, f *modeFixture) {
			typed := f.typedTranscript(t)
			f.appendLedger(t, workspace.LedgerKindObserve, typed.Add(-3*time.Second))
		}},
		{"a watch-continue entry claims the turn", func(t *testing.T, f *modeFixture) {
			typed := f.typedTranscript(t)
			f.appendLedger(t, workspace.LedgerKindWatchContinue, typed.Add(-3*time.Second))
		}},
		{"a resume entry claims the turn", func(t *testing.T, f *modeFixture) {
			typed := f.typedTranscript(t)
			f.appendLedger(t, workspace.LedgerKindResume, typed.Add(-3*time.Second))
		}},
		{"a second human turn inside the entry's window", func(t *testing.T, f *modeFixture) {
			typed := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
			f.writeTranscript(t,
				transcriptTurn(typed.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt")+
					transcriptTurn(typed.Format(time.RFC3339Nano), "human", "the retask")+
					transcriptTurn(typed.Add(20*time.Second).Format(time.RFC3339Nano), "human", "a reply"))
			f.appendLedger(t, workspace.LedgerKindRetask, typed.Add(-3*time.Second))
		}},
		{"the opening dispatch prompt is the only turn", func(t *testing.T, f *modeFixture) {
			f.writeTranscript(t, transcriptTurn(time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano), "human", "the dispatch prompt"))
		}},
		{"a self-wake is the latest turn", func(t *testing.T, f *modeFixture) {
			typed := f.typedTranscript(t)
			f.appendTranscript(t, transcriptTurn(typed.Add(time.Minute).Format(time.RFC3339Nano), "scheduled", "wake"))
		}},
		{"a task notification is the latest turn", func(t *testing.T, f *modeFixture) {
			typed := f.typedTranscript(t)
			f.appendTranscript(t, transcriptTurn(typed.Add(time.Minute).Format(time.RFC3339Nano), "task_notification", "done"))
		}},
		{"a message from another session is the latest turn", func(t *testing.T, f *modeFixture) {
			typed := f.typedTranscript(t)
			f.appendTranscript(t, transcriptTurn(typed.Add(time.Minute).Format(time.RFC3339Nano), "peer", "hello"))
		}},
		{"the transcript is missing", func(t *testing.T, f *modeFixture) {}},
		{"the transcript is a symlink", func(t *testing.T, f *modeFixture) {
			p := f.writeTranscript(t, "")
			real := filepath.Join(t.TempDir(), "real.jsonl")
			typed := time.Now().UTC().Add(-10 * time.Minute)
			content := transcriptTurn(typed.Add(-time.Hour).Format(time.RFC3339Nano), "human", "a") +
				transcriptTurn(typed.Format(time.RFC3339Nano), "human", "b")
			if err := os.WriteFile(real, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, p); err != nil {
				t.Fatal(err)
			}
		}},
		{"the transcript is longer than the read", func(t *testing.T, f *modeFixture) {
			typed := time.Now().UTC().Add(-10 * time.Minute)
			filler := transcriptTurn(typed.Add(-time.Hour).Format(time.RFC3339Nano), "peer", strings.Repeat("x", 64<<10))
			var b strings.Builder
			for int64(b.Len()) <= activity.MaxRead {
				b.WriteString(filler)
			}
			b.WriteString(transcriptTurn(typed.Format(time.RFC3339Nano), "human", "typed"))
			f.writeTranscript(t, b.String())
		}},
		{"the state file can't be read", func(t *testing.T, f *modeFixture) {
			f.typedTranscript(t)
			if err := os.MkdirAll(workspace.SessionStateDir(f.root), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.statePath(), []byte("garbage"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			tc.setup(t, f)
			f.inSession(t)
			f.assertAgentTurn(t)
		})
	}
}

// A Codex session has no labels to read.
func TestModeSetInSessionCodexIsPersonTurnRequired(t *testing.T) {
	f := newModeFixture(t, "interactive")
	f.typedTranscript(t)
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:    modeTestSession,
		DispatchID:   modeTestDispatch,
		InstanceName: "inst-mode",
		InstancePath: filepath.Join(f.root, "inst-mode"),
		Agent:        "codex",
		Created:      modeTestWrittenAt,
		Origin:       workspace.MappingOriginDispatch,
		DispatchMode: "interactive",
	})
	c, err := resolveDispatchedSession(f.root, modeSetCommand, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if sessionPersonTyped(c, time.Now()) {
		t.Errorf("a codex session's turn read as a person's")
	}
	c.Agent = "claude"
	if !sessionPersonTyped(c, time.Now()) {
		t.Errorf("the same transcript under claude didn't read as a person's")
	}
}

// A switch to the mode in force reports changed false and keeps the earlier
// setter.
func TestModeSetInSessionNoChange(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.typedTranscript(t)
	f.inSession(t)
	out, err := f.set(t, "interactive", "--json")
	if err != nil {
		t.Fatal(err)
	}
	first := decodeModeDoc(t, out)
	saved := f.stateBytes(t)

	out, err = f.set(t, "interactive", "--json")
	if err != nil {
		t.Fatal(err)
	}
	again := decodeModeDoc(t, out)
	if again.Changed || again.SetBy != first.SetBy || again.Via != first.Via || again.SetAt != first.SetAt {
		t.Errorf("repeat = %+v, want changed false keeping %+v", again, first)
	}
	if !bytes.Equal(saved, f.stateBytes(t)) {
		t.Errorf("a no-change switch rewrote the state file")
	}

	// auto when the session is already auto keeps the dispatch's record.
	g := newModeFixture(t, "auto")
	g.inSession(t)
	out, err = g.set(t, "auto", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if doc := decodeModeDoc(t, out); doc.Changed || doc.SetBy != clidoc.ModeSetByDispatch {
		t.Errorf("document = %+v, want changed false set by dispatch", doc)
	}
}

// --session naming the calling session, by any form niwa stop accepts, acts
// like no --session.
func TestModeSetInSessionNamingItself(t *testing.T) {
	for _, target := range []string{modeTestSession, "inst-mode", modeTestDispatch} {
		t.Run(target, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			f.inSession(t)
			out, err := f.set(t, "interactive", "--session", target, "--json")
			if err != nil {
				t.Fatalf("mode set interactive --session %s: %v (%s)", target, err, out)
			}
			if doc := decodeModeDoc(t, out); doc.SetBy != clidoc.ModeSetByAgent || !doc.Changed {
				t.Errorf("document = %+v, want the agent's switch", doc)
			}
		})
	}
}

// An agent no caller key identifies is refused with unbound-session, whatever
// the session variable names, and writes nothing.
func TestModeSetInSessionUnbound(t *testing.T) {
	f := newModeFixture(t, "auto")
	placeAs(t, attribution.Attribution{Kind: attribution.Agent, Evidence: "caller key identifies no session"})
	t.Setenv(waitSessionEnv(), modeTestSession)
	for _, value := range []string{"interactive", "auto"} {
		out, err := f.set(t, value, "--json")
		assertModeRefused(t, err, out, clidoc.ReasonUnboundSession)
		if !strings.Contains(err.Error(), "ask a person") {
			t.Errorf("refusal %q doesn't tell the agent to ask a person", err.Error())
		}
	}
	if _, err := os.Stat(workspace.SessionStateDir(f.root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused switch created the state store: %v", err)
	}
}

// A held state lock refuses the in-session switch with concurrency and
// writes nothing.
func TestModeSetInSessionBusyLock(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the five-second lock timeout")
	}
	f := newModeFixture(t, "auto")
	f.typedTranscript(t)
	f.inSession(t)
	holdStateLock(t, f.root, modeTestSession)
	for _, value := range []string{"interactive", "auto"} {
		out, err := f.set(t, value, "--json")
		assertModeRefused(t, err, out, "concurrency")
	}
	if f.stateBytes(t) != nil {
		t.Errorf("a busy switch wrote the state file")
	}
}

// appendTranscript adds content to the end of the fixture's transcript.
func (f *modeFixture) appendTranscript(t *testing.T, content string) {
	t.Helper()
	p := sessionattach.TranscriptPath(enginebase.HomeDir(), filepath.Join(f.root, "inst-mode"), modeTestSession)
	fh, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	if _, err := fh.WriteString(content); err != nil {
		t.Fatal(err)
	}
}
