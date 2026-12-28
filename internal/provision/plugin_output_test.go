package provision

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/secret"
)

// A failed plugin command that prints a made-up token it inherited, with the
// context a command gives it.
func TestPluginCommandErrorHoldsNoInheritedToken(t *testing.T) {
	const token = "made-up-inherited-token"
	t.Setenv("MADE_UP_TOKEN", token)
	script := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"got $MADE_UP_TOKEN\"\nexit 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := LookClaude
	LookClaude = func() (string, error) { return script, nil }
	t.Cleanup(func() { LookClaude = orig })
	red := secret.NewRedactor()
	red.Register([]byte(token))
	for name, ctx := range map[string]context.Context{
		"no redactor": context.Background(), "a redactor with it": secret.WithRedactor(context.Background(), red),
	} {
		err := RunClaudePluginCmd(ctx, t.TempDir(), "install", "x")
		if err == nil {
			t.Fatal("the command succeeded")
		}
		if strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "got ***") {
			t.Errorf("with %s the error is %q", name, err)
		}
	}
}

// Whether Claude Code refused a source is read from what it printed, not from
// what niwa shows of it.
func TestDeclaredSourceConflictReadsWhatClaudePrinted(t *testing.T) {
	const words = "differs from the one declared"
	t.Setenv("MADE_UP_TOKEN", words)
	script := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"the source $MADE_UP_TOKEN\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := LookClaude
	LookClaude = func() (string, error) { return script, nil }
	t.Cleanup(func() { LookClaude = orig })
	for name, ctx := range map[string]context.Context{
		"a command": context.Background(), "a library's caller": childoutput.Apart(context.Background()),
	} {
		err := RunClaudePluginCmd(ctx, t.TempDir(), "marketplace", "add", "x")
		if err == nil || strings.Contains(err.Error(), words) {
			t.Fatalf("%s: the error is %v", name, err)
		}
		if !IsDeclaredSourceConflict(err) {
			t.Errorf("%s: %q isn't taken for a conflict", name, err)
		}
	}
}
