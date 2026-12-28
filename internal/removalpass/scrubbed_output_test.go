package removalpass

import (
	"bytes"
	"context"
	"os/user"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
)

const (
	inherited = "made-up-inherited-token"
	// saysToken prints a made-up token that the command got by its env list, in
	// two writes.
	saysToken = `printf 'said made-up-'; sleep 0.1; echo inherited-token`
)

// What each configured command prints is shown without a token of the
// variables the command was given.
func TestConfiguredCommandOutputHoldsNoInheritedToken(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", inherited)
	root := t.TempDir()
	names := []string{"MADE_UP_TOKEN"}
	check := func(name, text string) {
		t.Helper()
		if !strings.Contains(text, "said ***") || strings.Contains(text, "inherited-token") {
			t.Errorf("%s: %q", name, text)
		}
	}

	gate := NewRemovalGate(root, "reap", &bytes.Buffer{})
	gate.cfg = config.SessionBeforeRemoveConfig{Env: names}
	allowed, reason := gate.exec(saysToken+"; exit 1", 20*time.Second, root, nil, false)
	if allowed {
		t.Error("before_remove: allowed")
	}
	check("before_remove", reason)

	over := &OverSeam{WorkspaceRoot: root, Cfg: config.SessionOverConfig{Env: names}}
	check("over", over.exec(context.Background(), saysToken, 20*time.Second, root, nil).Reason)

	var out bytes.Buffer
	step := NewOnReapStep(root, &out)
	step.cfg = config.SessionOnReapConfig{Env: names}
	outcome, reason := step.exec(saysToken+"; ("+saysToken+") >&2; exit 1", 20*time.Second, "", RemovedSession{SessionID: "session-one"})
	if outcome != OnReapFailed {
		t.Errorf("on_reap: outcome %v", outcome)
	}
	check("on_reap's output", out.String())
	check("on_reap's reason", reason)

	if _, err := user.Current(); err != nil {
		t.Fatalf("no user: %v", err)
	}
	var v observe.AnswerVerdict
	answers := &AnswerGate{budget: time.Minute}
	command := config.SessionAnswerCommand{Command: "(" + saysToken + ") >&2; exit 1", Path: "/usr/bin:/bin", Env: names}
	if _, ok := answers.exec(&v, observe.Marker{WorkspaceRoot: root, SessionID: "session-one"}, observe.QuestionMode, command, func(r answerRequest) any { return r }); ok {
		t.Error("answers: the command succeeded")
	}
	check("answers", v.Detail)
}
