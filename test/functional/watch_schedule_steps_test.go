package functional

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/cucumber/godog"
)

// Steps for `niwa watch schedule`: a scheduler host faked on PATH, where
// `systemctl --user` doesn't answer (so install picks cron), `crontab` reads
// and writes a file under the scenario's HOME, `gh auth token` prints a token
// and `claude daemon status` says no daemon is running, so the first pass
// waits and install arms the block. `claude --version` prints a version the
// sandbox check accepts.
//
// `env` is the real one, reached through a script. install starts its first run
// under `env -i`, as cron would, and that drops the variable that keeps niwa
// from seeing what the suite itself was started from (ancestryStopEnv). Without
// it the result depends on whether that was an agent session, so the script
// puts that one variable back and leaves the rest as empty as cron's.

func registerWatchScheduleSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a fake cron-only scheduler host is on PATH$`, aFakeCronOnlySchedulerHost)
	ctx.Step(`^the fake scheduler host's claude gives no readable version$`, theFakeSchedulerHostsClaudeGivesNoReadableVersion)
	ctx.Step(`^the fake crontab contains "([^"]*)"$`, theFakeCrontabContains)
	ctx.Step(`^the fake crontab does not contain "([^"]*)"$`, theFakeCrontabDoesNotContain)
	ctx.Step(`^the fake crontab holds "([^"]*)"$`, theFakeCrontabHolds)
}

func fakeCrontabPath(s *testState) string {
	return filepath.Join(s.homeDir, ".fake-crontab")
}

func aFakeCronOnlySchedulerHost(ctx context.Context) (context.Context, error) {
	if runtime.GOOS != "linux" {
		// The systemd and cron drivers are Linux's; macOS refuses install.
		// Strict mode would fail a pending step, so the scenario skips.
		return ctx, skipBecause("the cron scheduler driver runs only on linux")
	}
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	bin := filepath.Join(s.tmpDir, "sched-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return ctx, err
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return ctx, err
	}
	// Its full path, so the stand-in never finds itself.
	realEnv, err := exec.LookPath("env")
	if err != nil {
		return ctx, err
	}
	if realEnv, err = filepath.Abs(realEnv); err != nil {
		return ctx, err
	}
	tab := fakeCrontabPath(s)
	scripts := map[string]string{
		"systemctl": "#!/bin/sh\necho 'Failed to connect to bus: No medium found' >&2\nexit 1\n",
		"crontab": fmt.Sprintf(`#!/bin/sh
case "$1" in
  -l) if [ -f '%[1]s' ]; then cat '%[1]s'; else echo "no crontab for tester" >&2; exit 1; fi ;;
  -) cat > '%[1]s' ;;
  *) echo "fake crontab: $*" >&2; exit 2 ;;
esac
`, tab),
		"env": fmt.Sprintf(`#!/bin/sh
if [ "$1" = -i ]; then
  shift
  exec %[1]s -i %[2]s "$@"
fi
exec %[1]s "$@"
`, shellQuote(realEnv), ancestryStopEnv()),
		"gh":     "#!/bin/sh\nif [ \"$1 $2\" = 'auth token' ]; then echo gho_faketoken; exit 0; fi\nexit 1\n",
		"claude": fakeSchedulerClaude("2.1.332 (Claude Code)"),
	}
	for name, body := range scripts {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			return ctx, err
		}
		if err := os.Chmod(path, 0o755); err != nil {
			return ctx, err
		}
	}
	// A copy, not a link: install refuses a niwa others can write, and the
	// built test binary's mode follows the builder's umask.
	data, err := os.ReadFile(s.binPath)
	if err != nil {
		return ctx, err
	}
	niwa := filepath.Join(bin, "niwa")
	if err := os.WriteFile(niwa, data, 0o755); err != nil {
		return ctx, err
	}
	if err := os.Chmod(niwa, 0o755); err != nil {
		return ctx, err
	}
	// XDG_STATE_HOME is captured and checked: it must exist.
	if err := os.MkdirAll(sandboxStateHome(s), 0o700); err != nil {
		return ctx, err
	}
	s.pathPrefix = bin
	return ctx, nil
}

// fakeSchedulerClaude is the host's claude: no daemon, no sessions, and
// version as the answer to --version.
func fakeSchedulerClaude(version string) string {
	return fmt.Sprintf(`#!/bin/sh
case "$1" in
  daemon) echo 'no daemon is running'; exit 1 ;;
  --version) echo %s ;;
  *) echo '[]' ;;
esac
`, shellQuote(version))
}

func theFakeSchedulerHostsClaudeGivesNoReadableVersion(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	return os.WriteFile(filepath.Join(s.tmpDir, "sched-bin", "claude"), []byte(fakeSchedulerClaude("unknown")), 0o755)
}

func readFakeCrontab(ctx context.Context) (string, error) {
	s := getState(ctx)
	if s == nil {
		return "", fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(fakeCrontabPath(s))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

func theFakeCrontabContains(ctx context.Context, want string) error {
	got, err := readFakeCrontab(ctx)
	if err != nil {
		return err
	}
	if !strings.Contains(got, want) {
		return fmt.Errorf("the crontab doesn't contain %q:\n%s", want, got)
	}
	return nil
}

func theFakeCrontabDoesNotContain(ctx context.Context, want string) error {
	got, err := readFakeCrontab(ctx)
	if err != nil {
		return err
	}
	if strings.Contains(got, want) {
		return fmt.Errorf("the crontab still contains %q:\n%s", want, got)
	}
	return nil
}

// theFakeCrontabHolds writes the crontab's starting content; \n in the
// argument is a newline.
func theFakeCrontabHolds(ctx context.Context, content string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	return os.WriteFile(fakeCrontabPath(s), []byte(strings.ReplaceAll(content, `\n`, "\n")), 0o600)
}
