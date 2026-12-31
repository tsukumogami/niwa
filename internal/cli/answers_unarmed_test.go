package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// secretLookups records the names each command's secrets were resolved for.
func secretLookups(t *testing.T) *[]string {
	t.Helper()
	useHookStubVault(t)
	var names []string
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		names = append(names, req.Names...)
		return prev(ctx, req)
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	return &names
}

// protectInstance puts the fixture's instance on its workspace's list of
// protected instances, in the fixture's own home.
func (f *answerFixture) protectInstance(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", f.home)
	if err := workspace.SaveState(f.inst, &workspace.InstanceState{InstanceName: filepath.Base(f.inst), Created: f.now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	facts := workspace.ProtectFacts(f.inst)
	if _, err := protect.Add(f.home, f.root, facts, protect.Entry{Instance: facts.Folder, Name: facts.Name, Created: facts.Created, By: suitePerson, At: f.now(), Reason: "only copy"}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.CheckProtected(f.root, f.inst); !errors.Is(err, protect.ErrProtected) {
		t.Fatalf("the instance isn't protected: %v", err)
	}
}

// While acting is off, a pass starts no command about a dialog or a stop,
// looks up none of the secrets one lists, and leaves what earlier answers left
// in the kept state. The first pass after a person turned acting on asks about
// the dialog, once, and still not about the stop.
func TestAnUnarmedWatcherAsksNoCommand(t *testing.T) {
	const secrets = `secrets = ["STORE_ACCESS_KEY"]`
	for name, c := range map[string]struct {
		question, table string
		extra           []string
		prepare         func(*answerFixture, *testing.T)
	}{
		"mode with final_say":                     {"mode", "mode", []string{"final_say = true", secrets}, nil},
		"mode with final_say, protected instance": {"mode", "mode", []string{"final_say = true", secrets}, (*answerFixture).protectInstance},
		"mode":           {"mode", "mode", []string{secrets}, nil},
		"leave_standing": {"leave-standing", "leave_standing", []string{secrets}, nil},
		"needs":          {"needs", "needs", []string{secrets}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			lookups := secretLookups(t)
			f := newAnswerFixture(t, "")
			if c.prepare != nil {
				c.prepare(f, t)
			}
			f.writeConfig(t, answersTable(c.table, f.script(t, "word.sh", wordScript), c.extra...)+answerSecretDecls)
			f.setWord(t, "mode", "interactive")
			f.setWord(t, "leave-standing", "leave")
			stop := f.watchStops(t, 1)[0]
			f.disarm(t)
			f.setAutoSince(t, f.now().Add(-24*time.Hour))
			kept := f.state(t)
			kept.ModeAnswer = &observe.ModeNote{Answer: "auto", Command: "earlier", At: f.now().Add(-time.Hour)}
			kept.AnswerHold = &observe.AnswerHold{Reason: "earlier", CallID: answerTestCall, Set: f.now().Add(-time.Hour)}
			if err := observe.WriteUnstickState(f.home, answerTestSession, kept); err != nil {
				t.Fatal(err)
			}

			before := removalpass.ConfiguredCommandStarts.Load()
			for range 2 {
				wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "mode-not-asked"},
					"answers", "question", "command", "detail", "mode_source", "case")
			}
			if n := removalpass.ConfiguredCommandStarts.Load() - before; n != 0 || len(*lookups) != 0 {
				t.Errorf("two passes with acting off started %d commands and looked up %v, want neither", n, *lookups)
			}
			if got := f.asked(t); len(got) != 0 {
				t.Errorf("a command left a trace: %v", got)
			}
			st := f.state(t)
			if !st.AutoSince.Equal(kept.AutoSince) || st.ModeAnswer == nil || st.ModeAnswer.Command != "earlier" || st.AnswerHold == nil || st.AnswerHold.Reason != "earlier" {
				t.Errorf("kept auto time %s, mode answer %+v and hold %+v, want them as they were", st.AutoSince, st.ModeAnswer, st.AnswerHold)
			}
			if len(f.linesFor(t, stop)) == 0 {
				t.Error("the stop has no line")
			}

			armThrowawayHome(t, f.home, f.now())
			f.pass(t)
			if got := f.asked(t); !slices.Equal(got, []string{c.question}) || !slices.Equal(*lookups, []string{"STORE_ACCESS_KEY"}) {
				t.Errorf("the first pass with acting on asked %v and looked up %v, want %s once", got, *lookups, c.question)
			}
		})
	}
}

// Only a line that would have said would-act changes while acting is off. One
// that leaves the session or can't tell keeps its reason, and would-act stays
// where the workspace has no command to ask.
func TestModeNotAskedStandsOnlyInWouldActsPlace(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*testing.T, *answerFixture)
		want   map[string]any
	}{
		"nothing else keeps it": {func(*testing.T, *answerFixture) {}, map[string]any{"decision": "leave", "reason": "mode-not-asked"}},
		"interactive by niwa's record": {func(_ *testing.T, f *answerFixture) { f.facts.Mode.Value = observe.ModeInteractive },
			map[string]any{"decision": "leave", "reason": "interactive"}},
		"no mode niwa can read": {func(_ *testing.T, f *answerFixture) { f.facts.Mode.OK = false },
			map[string]any{"decision": "cant-tell", "reason": "mode-unreadable"}},
		"a person was there": {func(_ *testing.T, f *answerFixture) { f.facts.LastPersonActivity.Value = f.now() },
			map[string]any{"decision": "leave", "reason": "person-active"}},
		"no command": {func(t *testing.T, f *answerFixture) { f.writeConfig(t, "") },
			map[string]any{"decision": "would-act", "reason": "nobody-there"}},
		"only a question_owner command": {func(t *testing.T, f *answerFixture) { f.writeConfig(t, answersTable("question_owner", "true")) },
			map[string]any{"decision": "would-act", "reason": "nobody-there"}},
		"a configuration niwa can't read": {func(t *testing.T, f *answerFixture) { f.writeConfig(t, "not toml [[\n") },
			map[string]any{"decision": "cant-tell", "reason": "answers-config-unreadable"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAnswerFixture(t, "")
			f.disarm(t)
			f.writeConfig(t, modeFinalSay(f.script(t, "word.sh", wordScript)))
			c.change(t, f)
			l := f.pass(t)
			wantLine(t, l, c.want, "question", "command")
			if d, _ := l["detail"].(string); (d != "") != (c.want["reason"] == "answers-config-unreadable") {
				t.Errorf("detail %q", d)
			}
		})
	}
}

// A wake owed when acting is turned off stays owed and nothing is asked about
// it. The first pass once acting is on again asks, and the wake goes out.
func TestAnOwedWakeIsNotAskedAboutWhileActingIsOff(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.writeConfig(t, modeFinalSay(f.script(t, "word.sh", wordScript)))
	f.setWord(t, "mode", "auto")
	f.setExtra(t, "mode", oldSince)
	f.stopUnwoken(t)
	f.asked(t)
	since := f.state(t).AutoSince

	f.disarm(t)
	f.tick(t, 30*time.Minute) // settles the act that stopped it
	for range 2 {
		if said := f.tick(t, 30*time.Minute); !slices.Equal(said, []string{"leave mode-not-asked"}) {
			t.Errorf("a pass with acting off said %v", said)
		}
	}
	st := f.state(t)
	if got := f.asked(t); len(got) != 0 || f.woken || len(f.tries) != 0 {
		t.Errorf("with acting off: asked %v, woken %v, %d tries", got, f.woken, len(f.tries))
	}
	if st.PendingWake == nil || since.IsZero() || !st.AutoSince.Equal(since) {
		t.Fatalf("owed %+v, auto since %s, want the wake owed and %s", st.PendingWake, st.AutoSince, since)
	}

	armThrowawayHome(t, f.home, f.now())
	f.tick(t, time.Minute)
	if got := f.asked(t); len(got) == 0 || !f.woken || f.state(t).PendingWake != nil {
		t.Errorf("the first pass with acting on asked %v, woken %v, owed %+v", got, f.woken, f.state(t).PendingWake)
	}
}

// The question-owner command is asked about an idle worker while acting is off
// too, and only its own secrets are looked up for it, not the mode command's.
func TestQuestionOwnerLooksUpNoOtherCommandsSecrets(t *testing.T) {
	lookups := secretLookups(t)
	f := newAnswerFixture(t, "")
	f.disarm(t)
	w := f.idleWithParentGone(t)
	owner := f.script(t, "owner.sh", answerJSON(ownerEcho+`,"answer":"orphaned","identities":["`+orphanParentS+`/q-1"]`))
	mode := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, answersTable("question_owner", owner, `secrets = ["STORE_SECRET_KEY"]`)+
		answersTable("mode", mode, "final_say = true", `secrets = ["STORE_ACCESS_KEY"]`)+answerSecretDecls)
	for range 9 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.advance(2 * time.Minute)
	}
	var words []string
	for _, l := range f.decisionLines(t) {
		words = append(words, fmt.Sprint(l["decision"], "/", l["reason"]))
	}
	if !slices.Contains(words, "would-act/orphaned") {
		t.Errorf("lines %v, want the question-owner answer used", words)
	}
	if len(*lookups) == 0 || slices.Contains(*lookups, "STORE_ACCESS_KEY") || len(f.asked(t)) != 0 {
		t.Errorf("looked up %v, want the question-owner command's secret alone", *lookups)
	}
}
