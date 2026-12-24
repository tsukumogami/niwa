package functional

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/ghstub"
)

// ghStubDir holds the suite's gh, which TestMain puts on PATH ahead of the
// developer's. It sits beside the scenarios' sandboxes, not in one, so a
// scenario that compares its sandbox's files never sees it. A scenario's own
// gh, in its pathPrefix, still comes first.
var ghStubDir string

// ghCalls returns every command the stand-in logged, all but `gh auth token`,
// which it answers like a gh nobody is signed in to, and every stray gh
// noteStrayGh found.
var ghCalls func() string

// ghCallsSeen is what ghCalls returned when newGhCalls last read it.
var ghCallsSeen string

// ghAdvice ends both failures, the scenario's and the run's.
const ghAdvice = "A scenario that needs a gh writes its own in its pathPrefix, and a PATH a step builds itself starts with ghStubDir; see gh_stub_test.go."

// noteStrayGh logs the gh that env's PATH finds first when its file is outside
// the suite's sandbox: neither the stand-in nor one a scenario wrote. It looks
// through symlinks, since a scenario can link a directory's programs into its
// sandbox. buildEnv calls it, and so do the steps that give a program a PATH
// buildEnv didn't make, so a PATH that puts a machine's gh first fails the
// scenario whether or not anything starts it.
func noteStrayGh(env []string) {
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		gh := filepath.Join(dir, "gh")
		info, err := os.Stat(gh)
		if !filepath.IsAbs(dir) || err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		real, err := filepath.EvalSymlinks(gh)
		if err == nil && strings.HasPrefix(real, processSandboxRoot+string(os.PathSeparator)) {
			return
		}
		f, err := os.OpenFile(filepath.Join(ghStubDir, ghstub.Log), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			panic(fmt.Sprintf("logging a stray gh, %s: %v", gh, err))
		}
		defer f.Close()
		if _, err := fmt.Fprintf(f, "%s is first on PATH, ahead of the stand-in\n", gh); err != nil {
			panic(fmt.Sprintf("logging a stray gh, %s: %v", gh, err))
		}
		return
	}
}

// newGhCalls returns an error naming what was logged since it was last
// called. The After hook returns it, so the scenario that ran a command or
// had a stray gh fails by name. A process that outlives its scenario can be
// charged to a later one; the line's HOME says whose it was. TestMain fails
// the run on the whole log either way.
func newGhCalls() error {
	calls := ghCalls()
	added := strings.TrimPrefix(calls, ghCallsSeen)
	ghCallsSeen = calls
	if added == "" {
		return nil
	}
	return fmt.Errorf("the scenario reached a gh the suite didn't expect:\n%s%s", added, ghAdvice)
}

// ghStubChild is set only in the test binaries the tests below start.
const ghStubChild = "NIWA_TEST_FUNCTIONAL_GH_STUB_CHILD"

// TestScenariosNeverSeeTheDevelopersGh: started by a developer who is signed
// in, the suite passes none of their variables on, and gh is the stand-in,
// both in the environment a scenario runs niwa in and in the suite's own,
// which some steps pass on as it is.
func TestScenariosNeverSeeTheDevelopersGh(t *testing.T) {
	if os.Getenv(ghStubChild) != "" {
		for from, env := range map[string][]string{
			"a scenario's environment":    (&testState{homeDir: t.TempDir(), tmpDir: t.TempDir(), sharedBinDir: t.TempDir()}).buildEnv(),
			"the suite's own environment": os.Environ(),
		} {
			for _, kv := range env {
				name, _, _ := strings.Cut(kv, "=")
				for _, v := range ghstub.Variables {
					if name == v {
						t.Errorf("%s passes on the calling shell's %s", from, name)
					}
				}
			}
			cmd := exec.Command("/bin/sh", "-c", "command -v gh; gh auth token")
			cmd.Env = env
			out, err := cmd.Output()
			if want := filepath.Join(ghStubDir, "gh") + "\n"; string(out) != want || err == nil {
				t.Errorf("in %s, gh's path and its token are %q (error %v), want %q and a failure", from, out, err, want)
			}
		}
		return
	}
	out, reached, err := ghstub.RunAsDeveloper(t, ghStubChild)
	if reached != "" {
		t.Errorf("the suite started the developer's gh:\n%s", reached)
	}
	if err != nil {
		t.Errorf("the suite, started again: %v\n%s", err, out)
	}
}

// TestUnexpectedGhCommandFailsTheSuite: a gh command other than `gh auth
// token` fails the scenario that ran it, not the one after it, and the run,
// even when whatever ran it ignored the result. The child runs both scenarios
// through the suite's own hooks.
func TestUnexpectedGhCommandFailsTheSuite(t *testing.T) {
	if os.Getenv(ghStubChild) != "" {
		var out strings.Builder
		suite := godog.TestSuite{
			ScenarioInitializer: func(ctx *godog.ScenarioContext) {
				initializeScenario(ctx, "no niwa runs here")
				ctx.Step(`^a program runs gh (.*) and ignores the result$`, func(ctx context.Context, args string) {
					cmd := exec.Command("/bin/sh", "-c", "gh "+args)
					cmd.Env = getState(ctx).buildEnv()
					_ = cmd.Run()
				})
			},
			Options: &godog.Options{
				Format: "pretty", NoColors: true, Strict: true, Output: &out,
				FeatureContents: []godog.Feature{{Name: "gh.feature", Contents: []byte(`Feature: gh
  Scenario: lists pull requests
    When a program runs gh pr list and ignores the result
  Scenario: asks for a token
    When a program runs gh auth token and ignores the result
`)}},
			},
		}
		suite.Run()
		for _, want := range []string{"2 scenarios (1 passed, 1 failed)", "Scenario: lists pull requests", "gh pr list (cwd ", ghAdvice} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("the scenarios' output has no %q:\n%s", want, out.String())
			}
		}
		return
	}
	out, reached, err := ghstub.RunAsDeveloper(t, ghStubChild)
	if reached != "" {
		t.Errorf("the suite started the developer's gh:\n%s", reached)
	}
	if err == nil {
		t.Fatalf("the run passed:\n%s", out)
	}
	for _, want := range []string{"--- PASS: " + t.Name(), "FAIL: the suite reached a gh it didn't expect", "gh pr list (cwd "} {
		if !strings.Contains(out, want) {
			t.Errorf("the run's output has no %q:\n%s", want, out)
		}
	}
}

// TestStrayGhOnPathFailsTheSuite: a scenario whose own PATH puts a machine's
// gh ahead of the stand-in, by its directory or by a link in the sandbox,
// fails and fails the run, though nothing starts that gh. One the scenario
// wrote in its sandbox is its own business.
func TestStrayGhOnPathFailsTheSuite(t *testing.T) {
	if os.Getenv(ghStubChild) != "" {
		plant := func(dir string) string {
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			return dir
		}
		inSandbox := func() string {
			dir, err := os.MkdirTemp(processSandboxRoot, "gh-*")
			if err != nil {
				t.Fatal(err)
			}
			return dir
		}
		machine := plant(t.TempDir())
		linked := inSandbox()
		if err := os.Symlink(filepath.Join(machine, "gh"), filepath.Join(linked, "gh")); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name, first string
			stray       bool
		}{
			{"a machine's directory", machine, true},
			{"a link to a machine's gh", linked, true},
			{"the scenario's own gh", plant(inSandbox()), false},
			{"a directory with no gh", inSandbox(), false},
		} {
			s := &testState{homeDir: t.TempDir(), tmpDir: t.TempDir(), envOverrides: map[string]string{
				"PATH": c.first + string(os.PathListSeparator) + os.Getenv("PATH"),
			}}
			s.buildEnv()
			if err := newGhCalls(); (err != nil) != c.stray {
				t.Errorf("%s first on PATH: the scenario's error is %v, want one: %v", c.name, err, c.stray)
			}
		}
		return
	}
	out, reached, err := ghstub.RunAsDeveloper(t, ghStubChild)
	if reached != "" {
		t.Errorf("the suite started the developer's gh:\n%s", reached)
	}
	if err == nil {
		t.Fatalf("the run passed:\n%s", out)
	}
	for _, want := range []string{"--- PASS: " + t.Name(), "FAIL: the suite reached a gh it didn't expect", "is first on PATH, ahead of the stand-in"} {
		if !strings.Contains(out, want) {
			t.Errorf("the run's output has no %q:\n%s", want, out)
		}
	}
}
