package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// ghSays answers every command as a gh that failed with these words.
type ghSays struct {
	scheduler.Runner
	words string
}

func (g ghSays) Run(context.Context, scheduler.Command) (scheduler.Result, error) {
	return scheduler.Result{ExitCode: 1, Stderr: []byte(g.words)}, nil
}

func TestTheTokenChecksWordsGoThroughTheRedactor(t *testing.T) {
	const password = "made-up-password"
	e := newScheduleTestEnv(t)
	e.environ = append(e.environ, "MADE_UP_PASSWORD="+password)
	scheduleRunner = ghSays{words: "refused " + password + "\n"}
	err := checkScheduleToken(context.Background(), "gh")
	if err == nil || !strings.Contains(err.Error(), "(gh auth token: refused ***)") {
		t.Errorf("checkScheduleToken = %v", err)
	}

	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("MADE_UP_PASSWORD", password)
	gh := filepath.Join(t.TempDir(), "gh")
	writeExec(t, gh, "#!/bin/sh\necho \"refused $MADE_UP_PASSWORD\" >&2\nexit 1\n")
	_, err = preflightToken(context.Background(), gh)
	if err == nil || !strings.Contains(err.Error(), "failed: refused ***;") {
		t.Errorf("preflightToken = %v", err)
	}
}
