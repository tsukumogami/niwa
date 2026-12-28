package removalpass_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The turn's text as niwa hands it over can carry a note of its own in front.
func TestRetaskWithTheWorktreeNoteHoldsNothing(t *testing.T) {
	k := newWoken(t)
	text := "Your last turns ran in the worktree /work/inst/.niwa/worktrees/niwa-1. Go on there.\n\n" + k.text
	k.lines[1].text, k.sent[0].SHA256 = text, sum(text)
	if held := k.holds(t); len(held) != 0 {
		t.Errorf("held by %+v, want nothing", held)
	}
}

// Text outside ASCII is compared as the bytes niwa handed over, however the
// transcript writes them: as they are, or as escapes.
func TestRetaskWithNonASCIITextHoldsNothing(t *testing.T) {
	text := "Prüfe die Größe für 東京 und \U0001F680 “genau” – bitte.\nDann push."
	for name, plain := range map[string]bool{"as it is": true, "escaped": false} {
		t.Run(name, func(t *testing.T) {
			k := newWoken(t)
			k.lines[1].text, k.sent[0].SHA256 = text, sum(text)
			k.facts(t)
			if !plain {
				path := k.w.TranscriptPath(k.w.Stopped)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var out strings.Builder
				for _, r := range string(data) {
					switch {
					case r < 0x80:
						out.WriteRune(r)
					case r < 0x10000:
						fmt.Fprintf(&out, `\u%04x`, r)
					default:
						r -= 0x10000
						fmt.Fprintf(&out, `\u%04x\u%04x`, 0xd800+r>>10, 0xdc00+r&0x3ff)
					}
				}
				writeFile(t, path, out.String())
			}
			if f := k.read(t, t.Context())[0]; f.Apart == nil {
				t.Error("the turn still holds the instance")
			}
		})
	}
}

// Each case differs from an agent's retask that holds nothing in one fact, and
// holds the instance as before.
func TestRetaskThatStillHolds(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, k *woken){
		"a person ran retask": func(t *testing.T, k *woken) {
			k.sent[0].By = map[string]string{"kind": "person", "evidence": "a terminal"}
		},
		"the caller couldn't be placed": func(t *testing.T, k *woken) {
			k.sent[0].By = map[string]string{"kind": "unknown", "evidence": "no terminal"}
		},
		"the caller is an agent nothing identified": func(t *testing.T, k *woken) {
			delete(k.sent[0].By, "session")
		},
		"a person typed later": func(t *testing.T, k *woken) {
			k.lines = append(k.lines, line{k.at.Add(10 * time.Minute), "one more thing"})
		},
		"a person typed in the claim window": func(t *testing.T, k *woken) {
			k.lines = append(k.lines, line{k.at.Add(time.Minute), "one more thing"})
		},
		"only a person's turn is in the claim window": func(t *testing.T, k *woken) {
			k.lines[1] = line{k.at.Add(time.Minute), "one more thing"}
		},
		"the same text twice in the claim window": func(t *testing.T, k *woken) {
			k.lines = append(k.lines, line{k.at.Add(time.Minute), k.text})
		},
		"the text differs": func(t *testing.T, k *woken) { k.lines[1].text += " " },
		"there is no record": func(t *testing.T, k *woken) {
			k.sent = nil
		},
		"the record is damaged": func(t *testing.T, k *woken) { k.sent[0].SHA256 = "x" },
		"the record has another time": func(t *testing.T, k *woken) {
			k.sent[0].At = k.at.Truncate(time.Second)
		},
		"the session asked a question": func(t *testing.T, k *woken) {
			k.job["needsAsk"] = map[string]any{"question": "which one?"}
		},
		"the job's folder has no state": func(t *testing.T, k *woken) {
			k.job = nil
			if err := os.Remove(k.w.JobPath(k.w.Stopped)); err != nil {
				t.Fatal(err)
			}
		},
		"the session goes on under another id": func(t *testing.T, k *woken) {
			k.job["resumeSessionId"] = "99999999-0000-4000-8000-000000000009"
		},
		"another id that doesn't tie back": func(t *testing.T, k *woken) {
			k.job["resumeSessionId"] = "99999999-0000-4000-8000-000000000009"
			k.job["cwd"] = "/somewhere/else"
		},
		"the job state can't be read": func(t *testing.T, k *woken) { k.job["sessionId"] = 7 },
	} {
		t.Run(name, func(t *testing.T) {
			k := newWoken(t)
			change(t, k)
			if held := k.holds(t); len(held) == 0 {
				t.Error("nothing holds the instance")
			}
		})
	}

	t.Run("a resume niwa didn't start", func(t *testing.T) {
		k := newWoken(t)
		later := k.at.Add(10 * time.Minute)
		k.hook(t, later)
		k.lines = append(k.lines, line{later.Add(2 * time.Second), "go on"})
		if held := k.holds(t); len(held) == 0 {
			t.Error("nothing holds the instance")
		}
	})
	t.Run("the session state is damaged", func(t *testing.T) {
		k := newWoken(t)
		k.facts(t)
		path, err := workspace.SessionStatePath(k.w.Root, k.w.Stopped.ID)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, "{")
		if f := k.read(t, t.Context())[0]; f.Apart != nil {
			t.Errorf("apart %+v, want the hold as it was", f.Apart)
		}
	})
}

// A question field that says null is no question.
func TestRetaskWithANullQuestionHoldsNothing(t *testing.T) {
	k := newWoken(t)
	k.job["needsAsk"] = nil
	if held := k.holds(t); len(held) != 0 {
		t.Errorf("held by %+v, want nothing", held)
	}
}

// The newest retask's turn no longer hides an older one in the 72 hours that
// may be a person's.
func TestRetaskShowsAnOlderDoubt(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		held int
	}{
		"the older one is an agent's too": {"first follow-up", 0},
		"a person's words took its place": {"never mind that", 1},
	} {
		t.Run(name, func(t *testing.T) {
			k := newWoken(t)
			first := k.at.Add(-20 * time.Hour)
			k.retask(t, first)
			k.hook(t, first.Add(2*time.Second))
			k.lines = []line{k.lines[0], {first.Add(time.Minute), c.text}, k.lines[1]}
			k.sent = append([]sentTurn{{At: first, By: agentCaller(k.w.Running.ID), SHA256: sum("first follow-up")}}, k.sent...)
			if held := k.holds(t); len(held) != c.held {
				t.Errorf("held by %+v, want %d", held, c.held)
			}
		})
	}
}

// longAgo reads the worker's facts with more than the ordinary read takes
// between what a person typed ago before now and the retask's turn: prompts
// another session sent.
func (k *woken) longAgo(t *testing.T, ago time.Duration) []removal.SessionFacts {
	t.Helper()
	k.facts(t)
	typed := k.now.Add(-ago)
	const part = 512 << 10
	var body strings.Builder
	body.WriteString(transcriptLine(t, k.lines[0]))
	body.WriteString(transcriptLine(t, line{typed, "wait for me"}))
	for i := range activity.MaxRead/part + 2 {
		l := transcriptLine(t, line{typed.Add(time.Duration(i+1) * time.Second), strings.Repeat("x", part)})
		body.WriteString(strings.ReplaceAll(l, `"human"`, `"peer"`))
	}
	body.WriteString(transcriptLine(t, k.lines[1]))
	writeFile(t, k.w.TranscriptPath(k.w.Stopped), body.String())
	return k.read(t, t.Context())
}

// Before a turn is let go the transcript is read back over the whole 72 hours,
// past what the ordinary read takes.
func TestRetaskReadsBackOverTheWindow(t *testing.T) {
	t.Run("a person typed before the ordinary read", func(t *testing.T) {
		k := newWoken(t)
		if held := removal.SessionKeeps(k.longAgo(t, 30*time.Hour), k.now); len(held) != 1 {
			t.Errorf("held by %+v, want one keep", held)
		}
	})
	t.Run("a person typed before the 72 hours", func(t *testing.T) {
		k := newWoken(t)
		if held := removal.SessionKeeps(k.longAgo(t, 80*time.Hour), k.now); len(held) != 0 {
			t.Errorf("held by %+v, want nothing", held)
		}
	})
	t.Run("no time left to read", func(t *testing.T) {
		k := newWoken(t)
		removalpass.SetRetaskReadLimit(t, 0)
		if held := k.holds(t); len(held) != 1 {
			t.Errorf("held by %+v, want one keep", held)
		}
	})
}

// The units of one pass share the time to read, and an unchanged transcript is
// read once.
func TestRetaskReadsShareOneLimit(t *testing.T) {
	k := newWoken(t)
	k.facts(t)
	ctx := removalpass.WithRetaskReads(t.Context())
	if f := k.read(t, ctx)[0]; f.Apart == nil {
		t.Fatal("the first read lets nothing go")
	}
	removalpass.SpendRetaskReads(ctx)
	if f := k.read(t, ctx)[0]; f.Apart == nil {
		t.Error("an unchanged transcript was read again")
	}
	k.lines = append(k.lines, line{k.now.Add(-time.Minute), "wait"})
	if f := k.facts(t)[0]; f.Apart != nil {
		t.Errorf("apart %+v after a person typed", f.Apart)
	}
	if f := k.read(t, ctx)[0]; f.Apart != nil {
		t.Errorf("a changed transcript was read with no time left: %+v", f.Apart)
	}
}

// The agent's session records are looked up only when a stored record could
// account for a turn that holds the session.
func TestRetaskLooksUpNoRecordsWithNothingToJudge(t *testing.T) {
	for name, c := range map[string]struct {
		change func(k *woken)
		looks  bool
	}{
		"an agent's retask":   {func(*woken) {}, true},
		"no record":           {func(k *woken) { k.sent = nil }, false},
		"a person's record":   {func(k *woken) { k.sent[0].By = map[string]string{"kind": "person", "evidence": "a terminal"} }, false},
		"an old record":       {func(k *woken) { k.sent[0].At = k.now.Add(-100 * time.Hour) }, false},
		"no turn in 72 hours": {func(k *woken) { k.now = k.now.Add(80 * time.Hour) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			k := newWoken(t)
			c.change(k)
			lookups := removalpass.CountRecordLookups(t)
			k.facts(t)
			if (*lookups > 0) != c.looks {
				t.Errorf("%d lookups, want any: %v", *lookups, c.looks)
			}
		})
	}
}
