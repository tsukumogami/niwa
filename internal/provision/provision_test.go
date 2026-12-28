package provision

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestNewApplier_NeverSignalsTerminal pins the provisioning constructor: the
// hook, dispatch, watch and resume paths do not tell setup scripts a terminal
// is there, whatever the process's own descriptors are.
func TestNewApplier_NeverSignalsTerminal(t *testing.T) {
	a := newApplier(nil, workspace.NewReporter(io.Discard))
	if a.SetupTerminal {
		t.Error("newApplier set SetupTerminal; provisioning paths must leave it false")
	}
	if a.Reporter == nil {
		t.Fatal("newApplier left Reporter nil")
	}
}

// A plugin installer that fails gives an error with its own words in it, without a
// registered secret. Under Apart the error names the step and the exit status, the words are in the
// failure's output without a registered secret, and a source conflict is still
// told from them.
func TestRunClaudePluginCmd_OutputApart(t *testing.T) {
	const said = "it's already declared elsewhere, token "
	script := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \""+said+"planted-secret-value\"\nexit 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := LookClaude
	LookClaude = func() (string, error) { return script, nil }
	t.Cleanup(func() { LookClaude = orig })
	origPhrases := declaredSourceConflictPhrases
	declaredSourceConflictPhrases = []string{"already declared elsewhere"}
	t.Cleanup(func() { declaredSourceConflictPhrases = origPhrases })

	red := secret.NewRedactor()
	red.Register([]byte("planted-secret-value"))
	ctx := secret.WithRedactor(context.Background(), red)

	today := RunClaudePluginCmd(ctx, t.TempDir(), "install", "x")
	if want := "exit status 5: " + said + "***"; today == nil || today.Error() != want {
		t.Errorf("without the mark the error is %q, want %q", today, want)
	}
	apart := RunClaudePluginCmd(childoutput.Apart(ctx), t.TempDir(), "install", "x")
	if want := "plugins: claude exited with status 5"; apart == nil || apart.Error() != want {
		t.Fatalf("with the mark the error is %q, want %q", apart, want)
	}
	var f *childoutput.Failure
	if !errors.As(apart, &f) {
		t.Fatalf("with the mark the error is %v", apart)
	}
	if !strings.Contains(f.Output(), "already declared") || strings.Contains(f.Output(), "planted-secret-value") {
		t.Errorf("the failure is %v with output %q", f, f.Output())
	}
	if !IsDeclaredSourceConflict(today) || !IsDeclaredSourceConflict(apart) {
		t.Error("the conflict is told from one of the two errors only")
	}
}

func TestPrewarmShowsAMarketplaceWithoutItsLogin(t *testing.T) {
	before := RunClaudePluginCmd
	t.Cleanup(func() { RunClaudePluginCmd = before })
	RunClaudePluginCmd = func(context.Context, string, ...string) error { return errors.New("no route") }
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	const settings = `{"extraKnownMarketplaces": {
		"one": {"source": {"source": "github", "repo": "made-up-user:made-up-pw@host.invalid/one"}},
		"two": {"source": {"source": "github", "repo": "made-up-user:made-up-pw@host.invalid/two", "ref": "v1"}}}}`
	if err := os.WriteFile(filepath.Join(root, ".claude", "settings.json"), []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := workspace.NewReporter(&out)
	PrewarmDeclaredPluginsWith(context.Background(), root, r, false)
	r.FlushDeferred()
	text := out.String()
	for _, want := range []string{"(host.invalid/one): no route", "pre-warming host.invalid/two#v1 failed: no route"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q doesn't hold %q", text, want)
		}
	}
	if strings.Contains(text, "made-up") {
		t.Errorf("%q holds a part of the login", text)
	}
}
