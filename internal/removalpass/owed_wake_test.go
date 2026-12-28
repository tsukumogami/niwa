package removalpass_test

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// The session watcher stopped a session in the middle of a tool call and its
// wake was refused, so its state file holds the wake that is still owed. The
// session isn't finished, and its instance stays.
func TestAnOwedWakeKeepsTheInstance(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	now := time.Now().UTC().Truncate(time.Second)
	prompted, stopped := now.Add(-100*time.Hour), now.Add(-90*time.Hour)
	writeFile(t, w.TranscriptPath(w.Stopped), marshal(t, map[string]any{
		"type": "user", "isSidechain": false, "uuid": "prompt-1", "timestamp": prompted.Format(time.RFC3339Nano),
		"turnOrigin": "human", "promptSource": "typed", "origin": map[string]string{"kind": "human"},
		"message": map[string]any{"role": "user", "content": "do the task"},
	})+"\n"+marshal(t, map[string]any{
		"type": "assistant", "isSidechain": false, "uuid": "call-1", "timestamp": stopped.Add(-time.Minute).Format(time.RFC3339Nano),
		"message": map[string]any{
			"id": "msg-1", "role": "assistant", "model": "a-model", "stop_reason": "tool_use",
			"content": []map[string]any{{"type": "tool_use", "id": "tool-1", "name": "Bash", "input": map[string]string{"command": "true"}}},
		},
	})+"\n")
	if err := hostdir.EnsureObserverTree(w.Home); err != nil {
		t.Fatal(err)
	}
	if err := observe.WriteUnstickState(w.Home, w.Stopped.ID, observe.UnstickState{
		PendingWake: &observe.PendingWake{StoppedAt: stopped, TurnID: "call-1"},
		Updated:     stopped,
	}); err != nil {
		t.Fatal(err)
	}
	jobs, err := removal.ResolveJobsRoot(os.LookupEnv, w.Home)
	if err != nil {
		t.Fatal(err)
	}

	facts, read := removalpass.UnitSessionFacts(context.Background(), w.Root, w.Stopped.Dir, jobs, now, io.Discard)
	if !read {
		t.Fatal("the sessions' facts weren't read")
	}
	for _, k := range removal.SessionKeeps(facts, now) {
		if k.Class == removal.KeepHeld && strings.Contains(k.Evidence, w.Stopped.ID) && strings.Contains(k.Evidence, "still owes it a wake") {
			return
		}
	}
	t.Errorf("niwa still owes the session a wake, and nothing keeps its instance for it: %+v", removal.SessionKeeps(facts, now))
}
