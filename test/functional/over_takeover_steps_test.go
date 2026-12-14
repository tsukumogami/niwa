package functional

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/cucumber/godog"
)

// The over-command guide's takeover example, run against a real koto. The
// scenarios read the guide itself, never a copy, so the guide's command is
// what they run. They are tagged @koto-integration, which the default run
// leaves out (see TestFeatures); make test-functional-koto-integration runs
// them with a real koto, and they fail rather than skip without one.

// overGuidePath is the guide, relative to this package's directory.
const overGuidePath = "../../docs/guides/over-command.md"

// kotoBinaryEnv names the real koto binary the scenarios run. It is the only
// place they look: an empty value fails them with a message naming koto.
const kotoBinaryEnv = "NIWA_TEST_KOTO"

// takeoverScenario is what the takeover scenarios remember between steps.
type takeoverScenario struct {
	// kotoBin is the real koto binary; binDir holds a "koto" link to it,
	// first on the PATH every koto call and the example run with.
	kotoBin string
	binDir  string
	// home is KOTO_HOME, inside the scenario's sandbox.
	home string
	// template is the workflow template the sessions run.
	template string

	// The example's last run.
	exit   int
	stdout string
	ran    bool
}

func registerOverTakeoverSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a real koto binary is available$`, aRealKotoBinaryIsAvailable)
	ctx.Step(`^agent session "([^"]*)" runs koto workflow "([^"]*)" in repo "([^"]*)" of instance "([^"]*)"$`, agentSessionRunsKotoWorkflow)
	ctx.Step(`^agent session "([^"]*)" rebinds koto workflow "([^"]*)" to repo "([^"]*)" of instance "([^"]*)"$`, agentSessionRebindsKotoWorkflow)
	ctx.Step(`^agent session "([^"]*)" supersedes koto workflow "([^"]*)" with "([^"]*)" from repo "([^"]*)" of instance "([^"]*)"$`, agentSessionSupersedesKotoWorkflow)
	ctx.Step(`^repo "([^"]*)" of instance "([^"]*)" has an unpushed commit$`, repoOfInstanceHasAnUnpushedCommit)
	ctx.Step(`^I run the guide's takeover example for instance "([^"]*)" with session "([^"]*)"$`, iRunTheGuidesTakeoverExample)
	ctx.Step(`^the takeover example exits (\d+)$`, theTakeoverExampleExits)
	ctx.Step(`^the takeover example exits other than 0$`, theTakeoverExampleExitsOtherThanZero)
	ctx.Step(`^the takeover example's reason is "([^"]*)"$`, theTakeoverExampleReasonIs)
	ctx.Step(`^the takeover example's reason contains "([^"]*)"$`, theTakeoverExampleReasonContains)
}

func takeoverState(ctx context.Context) (*testState, *takeoverScenario, error) {
	s := getState(ctx)
	if s == nil {
		return nil, nil, errors.New("no test state")
	}
	if s.takeover == nil {
		return nil, nil, errors.New(`no koto set up: the scenario needs "a real koto binary is available" first`)
	}
	return s, s.takeover, nil
}

// takeoverTemplate is a two-state workflow, enough for a session that is
// running and can be moved.
const takeoverTemplate = `---
name: takeover
version: "1.0"
initial_state: work
states:
  work:
    transitions:
      - target: done
  done:
    terminal: true
---
## work
Do the work.
## done
Done.
`

// aRealKotoBinaryIsAvailable finds the real koto, checks that it is koto and
// knows the verbs the scenarios use, and sets up the scenario's koto store.
// A missing koto fails the scenario with a message naming it.
func aRealKotoBinaryIsAvailable(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, errors.New("no test state")
	}
	// Only the variable names koto, never the suite's PATH: CI keeps koto
	// off that PATH (TestCI_AuthorityRunsWithoutKoto), and a koto that
	// happened to be there must not stand in for the one the run asked for.
	bin := os.Getenv(kotoBinaryEnv)
	if bin == "" {
		return ctx, fmt.Errorf("the @koto-integration scenarios need a real koto binary, and %s is empty: run make test-functional-koto-integration with koto on your PATH, or pass KOTO=/path/to/koto", kotoBinaryEnv)
	}
	abs, err := filepath.Abs(bin)
	if err != nil {
		return ctx, fmt.Errorf("resolving the koto binary %q: %w", bin, err)
	}
	if info, err := os.Stat(abs); err != nil || info.IsDir() {
		return ctx, fmt.Errorf("the koto binary %s (from %s) can't be run: %v", abs, kotoBinaryEnv, err)
	}
	k := &takeoverScenario{
		kotoBin:  abs,
		binDir:   filepath.Join(s.sandbox, "koto-bin"),
		home:     filepath.Join(s.sandbox, "koto-home"),
		template: filepath.Join(s.sandbox, "koto-template", "takeover.md"),
	}
	for _, d := range []string{k.binDir, k.home, filepath.Dir(k.template)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return ctx, err
		}
	}
	if err := os.Symlink(abs, filepath.Join(k.binDir, "koto")); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(k.template, []byte(takeoverTemplate), 0o644); err != nil {
		return ctx, err
	}
	s.takeover = k

	out, err := k.koto(s, "", nil, "version")
	if err != nil || !strings.HasPrefix(out, "koto ") || strings.Contains(out, "stub") {
		return ctx, fmt.Errorf("%s isn't a real koto: koto version printed %q (%v)", abs, out, err)
	}
	help, err := k.koto(s, "", nil, "session", "rebind", "--help")
	if err != nil || !strings.Contains(help, "--whole") {
		return ctx, fmt.Errorf("koto at %s has no `koto session rebind --whole`; the scenarios need a newer koto (%v)", abs, err)
	}
	help, err = k.koto(s, "", nil, "init", "--help")
	if err != nil || !strings.Contains(help, "--supersede") {
		return ctx, fmt.Errorf("koto at %s has no `koto init --supersede`; the scenarios need a newer koto (%v)", abs, err)
	}
	return ctx, nil
}

// path is the PATH koto and the example run with: the real koto first, then
// the suite's own PATH, which has no koto in CI and whose koto here loses.
func (k *takeoverScenario) path() string {
	return k.binDir + string(os.PathListSeparator) + os.Getenv("PATH")
}

// koto runs the real koto from dir (the workspace root when empty) with a
// clean environment: the scenario's HOME and KOTO_HOME, and nothing of the
// suite's own koto or Claude Code variables, plus extra. It returns standard
// output and standard error together.
func (k *takeoverScenario) koto(s *testState, dir string, extra []string, args ...string) (string, error) {
	if dir == "" {
		dir = s.workspaceRoot
	}
	cmd := exec.Command(k.kotoBin, args...)
	cmd.Dir = dir
	cmd.Env = append([]string{
		"PATH=" + k.path(),
		"HOME=" + s.homeDir,
		"TMPDIR=" + s.tmpDir,
		"KOTO_HOME=" + k.home,
	}, extra...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// checkout is the repository at repo inside the named instance.
func takeoverCheckout(s *testState, repo, instance string) (string, error) {
	dir := filepath.Join(s.workspaceRoot, instance, filepath.FromSlash(repo))
	if info, err := os.Stat(filepath.Join(dir, ".git")); err != nil || !info.IsDir() {
		return "", fmt.Errorf("instance %s has no checkout at %s", instance, repo)
	}
	return dir, nil
}

// openAnchor opens koto's anchor for a Claude session from dir, as the
// session's start hook does, and returns the anchor's name.
func (k *takeoverScenario) openAnchor(s *testState, dir, session string) (string, error) {
	out, err := k.koto(s, dir, nil, "session", "anchor", "open", "--harness-session", session, "--source", "startup")
	if err != nil {
		return "", fmt.Errorf("koto session anchor open: %v\n%s", err, out)
	}
	return "anchor-" + session, nil
}

// sessionEnv is what a koto call made by the agent session carries: its
// anchor, and its Claude session id, which koto uses for the publish
// location.
func sessionEnv(anchor, session string) []string {
	return []string{"KOTO_ANCHOR=" + anchor, "CLAUDE_CODE_SESSION_ID=" + session}
}

func agentSessionRunsKotoWorkflow(ctx context.Context, session, workflow, repo, instance string) (context.Context, error) {
	s, k, err := takeoverState(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := takeoverCheckout(s, repo, instance)
	if err != nil {
		return ctx, err
	}
	anchor, err := k.openAnchor(s, dir, session)
	if err != nil {
		return ctx, err
	}
	if out, err := k.koto(s, dir, sessionEnv(anchor, session), "init", workflow, "--template", k.template); err != nil {
		return ctx, fmt.Errorf("koto init %s: %v\n%s", workflow, err, out)
	}
	return ctx, nil
}

// agentSessionRebindsKotoWorkflow is the successor taking a run over: from
// its own checkout, with its own anchor, a whole-binding rebind.
func agentSessionRebindsKotoWorkflow(ctx context.Context, session, workflow, repo, instance string) (context.Context, error) {
	s, k, err := takeoverState(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := takeoverCheckout(s, repo, instance)
	if err != nil {
		return ctx, err
	}
	anchor, err := k.openAnchor(s, dir, session)
	if err != nil {
		return ctx, err
	}
	out, err := k.koto(s, dir, sessionEnv(anchor, session), "session", "rebind", workflow, "--whole")
	if err != nil {
		return ctx, fmt.Errorf("koto session rebind %s --whole: %v\n%s", workflow, err, out)
	}
	if !strings.Contains(out, `"rebound":true`) {
		return ctx, fmt.Errorf("koto session rebind %s --whole moved nothing:\n%s", workflow, out)
	}
	return ctx, nil
}

// agentSessionSupersedesKotoWorkflow is the successor taking a run over by
// fencing it and starting its own session that continues it.
func agentSessionSupersedesKotoWorkflow(ctx context.Context, session, workflow, successor, repo, instance string) (context.Context, error) {
	s, k, err := takeoverState(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := takeoverCheckout(s, repo, instance)
	if err != nil {
		return ctx, err
	}
	anchor, err := k.openAnchor(s, dir, session)
	if err != nil {
		return ctx, err
	}
	out, err := k.koto(s, dir, sessionEnv(anchor, session), "init", successor, "--template", k.template, "--continues", workflow, "--supersede")
	if err != nil {
		return ctx, fmt.Errorf("koto init %s --continues %s --supersede: %v\n%s", successor, workflow, err, out)
	}
	return ctx, nil
}

func repoOfInstanceHasAnUnpushedCommit(ctx context.Context, repo, instance string) (context.Context, error) {
	s, _, err := takeoverState(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := takeoverCheckout(s, repo, instance)
	if err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(dir, "unpushed.txt"), []byte("work nobody pushed\n"), 0o644); err != nil {
		return ctx, err
	}
	if out, err := fixtureGitCommit(dir, "add", "unpushed.txt"); err != nil {
		return ctx, fmt.Errorf("git add: %w\n%s", err, out)
	}
	if out, err := fixtureGitCommit(dir, "commit", "--quiet", "-m", "unpushed work"); err != nil {
		return ctx, fmt.Errorf("git commit: %w\n%s", err, out)
	}
	return ctx, nil
}

// overGuideBlocks returns the guide's fenced blocks of the given language.
func overGuideBlocks(lang string) ([]string, error) {
	data, err := os.ReadFile(overGuidePath)
	if err != nil {
		return nil, fmt.Errorf("reading the over-command guide: %w", err)
	}
	var blocks, cur []string
	in := false
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case !in && strings.TrimSpace(line) == "```"+lang:
			in, cur = true, nil
		case in && strings.TrimSpace(line) == "```":
			in = false
			blocks = append(blocks, strings.Join(cur, "\n")+"\n")
		case in:
			cur = append(cur, line)
		}
	}
	return blocks, nil
}

// overGuideExample returns the guide's takeover example: its one sh block
// that starts with a #!/bin/sh line, and the one [session.over] table that
// runs it.
func overGuideExample() (script string, over overGuideConfig, err error) {
	shBlocks, err := overGuideBlocks("sh")
	if err != nil {
		return "", over, err
	}
	var scripts []string
	for _, b := range shBlocks {
		if strings.HasPrefix(b, "#!/bin/sh\n") && strings.Contains(b, "niwa-takeover") {
			scripts = append(scripts, b)
		}
	}
	if len(scripts) != 1 {
		return "", over, fmt.Errorf("the over-command guide has %d sh blocks holding the takeover example, want exactly 1", len(scripts))
	}
	tomlBlocks, err := overGuideBlocks("toml")
	if err != nil {
		return "", over, err
	}
	var tables []overGuideConfig
	for _, b := range tomlBlocks {
		if !strings.Contains(b, "[session.over]") {
			continue
		}
		var doc struct {
			Session struct {
				Over overGuideConfig `toml:"over"`
			} `toml:"session"`
		}
		if _, err := toml.Decode(b, &doc); err != nil {
			return "", over, fmt.Errorf("the guide's [session.over] example doesn't parse: %w", err)
		}
		tables = append(tables, doc.Session.Over)
	}
	if len(tables) != 1 {
		return "", over, fmt.Errorf("the over-command guide has %d [session.over] examples, want exactly 1", len(tables))
	}
	return scripts[0], tables[0], nil
}

// overGuideConfig is the guide's [session.over] table.
type overGuideConfig struct {
	Command string   `toml:"command"`
	Timeout string   `toml:"timeout"`
	Env     []string `toml:"env"`
}

// overGuideScriptPath is where the guide's configuration expects the
// script: the file its command names, under HOME.
const overGuideScriptPath = ".local/libexec/niwa-takeover"

// iRunTheGuidesTakeoverExample installs the guide's script where its
// [session.over] command names it and runs that command the way niwa's over
// seam does: /bin/sh -c from the workspace root, in its own process group,
// with stdin empty, standard error dropped and only PATH, HOME,
// NIWA_REMOVE_PATH, NIWA_SESSION_IDS and the table's env names set.
func iRunTheGuidesTakeoverExample(ctx context.Context, instance, session string) (context.Context, error) {
	s, k, err := takeoverState(ctx)
	if err != nil {
		return ctx, err
	}
	script, over, err := overGuideExample()
	if err != nil {
		return ctx, err
	}
	if !strings.Contains(over.Command, overGuideScriptPath) {
		return ctx, fmt.Errorf("the guide's [session.over] command %q doesn't name $HOME/%s", over.Command, overGuideScriptPath)
	}
	dest := filepath.Join(s.homeDir, filepath.FromSlash(overGuideScriptPath))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(dest, []byte(script), 0o755); err != nil {
		return ctx, err
	}
	timeout := 20 * time.Second
	if over.Timeout != "" {
		if timeout, err = time.ParseDuration(over.Timeout); err != nil {
			return ctx, fmt.Errorf("the guide's timeout %q: %w", over.Timeout, err)
		}
	}
	instancePath := filepath.Join(s.workspaceRoot, instance)
	if _, err := os.Stat(instancePath); err != nil {
		return ctx, fmt.Errorf("instance %s: %w", instance, err)
	}

	// What niwa's own environment would hold for the names the table
	// passes through.
	niwaEnv := map[string]string{"KOTO_HOME": k.home}
	env := []string{
		"PATH=" + k.path(),
		"HOME=" + s.homeDir,
		"NIWA_REMOVE_PATH=" + instancePath,
		"NIWA_SESSION_IDS=" + session,
	}
	for _, name := range over.Env {
		if v, ok := niwaEnv[name]; ok {
			env = append(env, name+"="+v)
		}
	}

	cmd := exec.Command("/bin/sh", "-c", over.Command)
	cmd.Dir = s.workspaceRoot
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return ctx, fmt.Errorf("starting the guide's over command: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(timeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return ctx, fmt.Errorf("the guide's takeover example ran past its %s timeout; output:\n%s", timeout, out.String())
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	k.ran, k.stdout, k.exit = true, out.String(), 0
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		k.exit = exitErr.ExitCode()
	default:
		return ctx, fmt.Errorf("waiting for the guide's over command: %w", err)
	}
	return ctx, nil
}

// reason is the example's reason line, as niwa reads it: the last
// non-empty line of standard output.
func (k *takeoverScenario) reason() string {
	lines := strings.Split(k.stdout, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

func takeoverRun(ctx context.Context) (*takeoverScenario, error) {
	_, k, err := takeoverState(ctx)
	if err != nil {
		return nil, err
	}
	if !k.ran {
		return nil, errors.New("the takeover example hasn't run")
	}
	return k, nil
}

func theTakeoverExampleExits(ctx context.Context, want int) error {
	k, err := takeoverRun(ctx)
	if err != nil {
		return err
	}
	if k.exit != want {
		return fmt.Errorf("the takeover example exited %d, want %d; output:\n%s", k.exit, want, k.stdout)
	}
	return nil
}

func theTakeoverExampleExitsOtherThanZero(ctx context.Context) error {
	k, err := takeoverRun(ctx)
	if err != nil {
		return err
	}
	if k.exit == 0 {
		return fmt.Errorf("the takeover example exited 0, want anything else; output:\n%s", k.stdout)
	}
	return nil
}

func theTakeoverExampleReasonIs(ctx context.Context, want string) error {
	k, err := takeoverRun(ctx)
	if err != nil {
		return err
	}
	if got := k.reason(); got != want {
		return fmt.Errorf("the takeover example's reason is %q, want %q (exit %d)", got, want, k.exit)
	}
	return nil
}

func theTakeoverExampleReasonContains(ctx context.Context, want string) error {
	k, err := takeoverRun(ctx)
	if err != nil {
		return err
	}
	if got := k.reason(); !strings.Contains(got, want) {
		return fmt.Errorf("the takeover example's reason is %q, want it to contain %q (exit %d)", got, want, k.exit)
	}
	return nil
}

// kotoIntegrationTag marks the scenarios that run a real koto. TestFeatures
// leaves them out unless NIWA_TEST_TAGS names the tag.
const kotoIntegrationTag = "@koto-integration"
