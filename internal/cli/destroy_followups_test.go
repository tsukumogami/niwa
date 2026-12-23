package cli

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/tsukumogami/niwa/internal/github"
)

// The refusal's --force line pastes the instance's name as it is, with --
// before a name starting with a dash, or prints no command (#1613).
func TestForceDestroyWaiver_PastesTheNameOrNoCommand(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"tsuku-3", "niwa destroy --force tsuku-3"},
		{"inst;x", "niwa destroy --force 'inst;x'"},
		{"-x", "niwa destroy --force -- -x"},
		{"a\u200bb", ""},
	} {
		got := forceDestroyWaiver(c.name)
		if c.want != "" {
			if !strings.Contains(got, c.want) {
				t.Errorf("name %q: want %q in %q", c.name, c.want, got)
			}
			continue
		}
		if !strings.Contains(got, "no command is printed") || strings.Contains(got, "niwa destroy --force a") {
			t.Errorf("name %q: want no command, got %q", c.name, got)
		}
	}
}

// destroy reads a name after -- as its instance, not a flag, so the hints'
// `niwa destroy -- <name>` does what it says. A new flag set holding
// destroy's flags parses the line, and destroy's own argument check takes
// what is left. cobra's Find and ParseFlags aren't used: both merge the
// root's persistent flags into destroy's flag set for good, which other tests
// list. The flags AddFlagSet shares are destroy's own, so each is put back to
// its default and marked unset afterwards.
func TestDestroyTakesANameAfterDoubleDash(t *testing.T) {
	t.Cleanup(func() {
		destroyCmd.Flags().VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	})
	fs := pflag.NewFlagSet("destroy", pflag.ContinueOnError)
	fs.AddFlagSet(destroyCmd.Flags())
	if err := fs.Parse([]string{"--", "--force"}); err != nil {
		t.Fatal(err)
	}
	args := fs.Args()
	if len(args) != 1 || args[0] != "--force" {
		t.Fatalf("args after -- = %q, want [--force]", args)
	}
	if err := destroyCmd.ValidateArgs(args); err != nil {
		t.Fatalf("destroy refused the name after --: %v", err)
	}
	if destroyForce || fs.Changed("force") {
		t.Fatal("the name after -- set destroy's --force")
	}
}

// The read-error warning of a hook teardown cleans the session id it names,
// which came from a record (#1613).
func TestTeardownHookSession_ReadErrorWarningIsClean(t *testing.T) {
	var stderr bytes.Buffer
	teardownHookSession(&stderr, t.TempDir(), "ab\x1b[2Kcd", hookEventWorktreeRemove)
	out := stderr.String()
	if !strings.Contains(out, "can't be read") {
		t.Fatalf("no read-error warning in %q", out)
	}
	if strings.ContainsRune(out, '\x1b') {
		t.Errorf("warning %q carries an escape byte", out)
	}
}

// A kept launch instance's path reaches the terminal cleaned, in the setup
// error and in the refused-launch line (#1613).
func TestWatchKeptInstance_PathIsClean(t *testing.T) {
	kept := filepath.Join(t.TempDir(), "inst\x1b[2K")
	setup := (&launchSetupFailedError{err: errors.New("no claude"), kept: kept}).Error()
	var buf bytes.Buffer
	recordRefusedLaunch(&buf, t.TempDir(), github.PRRef{Owner: "acme", Repo: "app", Number: 7},
		&launchRefusedError{err: errors.New("refused"), head: "abc123", kept: kept})
	for which, text := range map[string]string{"setup": setup, "refused": buf.String()} {
		if strings.ContainsRune(text, '\x1b') {
			t.Errorf("%s line %q carries an escape byte", which, text)
		}
	}
}
