package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// aCleanNiwaEnvironment is a no-op. The Before hook already sets up a fresh
// sandbox; this step exists so feature files read naturally.
func aCleanNiwaEnvironment(ctx context.Context) (context.Context, error) {
	return ctx, nil
}

// aWorkspaceExists creates a workspace directory with a minimal
// .niwa/workspace.toml at <workspaceRoot>/<name>. It does not register the
// workspace in the global config — use aRegisteredWorkspaceExists for that.
func aWorkspaceExists(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	wsDir := filepath.Join(s.workspaceRoot, name)
	niwaDir := filepath.Join(wsDir, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		return ctx, fmt.Errorf("creating workspace dir: %w", err)
	}
	cfg := fmt.Sprintf("[workspace]\nname = \"%s\"\n", name)
	if err := os.WriteFile(filepath.Join(niwaDir, "workspace.toml"), []byte(cfg), 0o644); err != nil {
		return ctx, fmt.Errorf("writing workspace.toml: %w", err)
	}
	return ctx, nil
}

// iSetEnv stores a per-scenario env var that will be applied to subsequent
// command invocations.
func iSetEnv(ctx context.Context, key, value string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	s.envOverrides[key] = value
	return ctx, nil
}

// iSetEnvToTempPath sets an env var to a freshly-created path under the
// scenario's scoped TMPDIR. Used when the test needs a valid
// NIWA_RESPONSE_FILE path but doesn't care about its exact value. The
// file is created inside the per-scenario sandbox so it's automatically
// cleaned up by the next Before hook.
func iSetEnvToTempPath(ctx context.Context, key string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	f, err := os.CreateTemp(s.tmpDir, "response-*")
	if err != nil {
		return ctx, fmt.Errorf("creating temp file: %w", err)
	}
	path := f.Name()
	_ = f.Close()
	_ = os.Truncate(path, 0)
	s.envOverrides[key] = path
	return ctx, nil
}

// buildEnv returns the environment for invoking the niwa binary. It overrides
// HOME, XDG_CONFIG_HOME, and TMPDIR to the sandbox so config, state, and
// temp files don't leak across scenarios or into the real user environment.
// XDG_STATE_HOME is dropped, so the secret store lands under the sandboxed
// HOME. Per-scenario overrides win last.
//
// ANTHROPIC_API_KEY is dropped rather than overridden. It is not a path, so
// there is nothing sandboxed to point it at, but niwa branches on it: an
// ANTHROPIC_API_KEY forces Claude Code into API-key auth, and remote control on
// dispatch refuses to inject when it is set, because Claude Code Remote needs a
// claude.ai login. Left inherited, a scenario that exercises remote control
// passes on CI and fails on the machine of any developer who has the key
// exported. niwa itself is not quiet about it -- it prints a warning naming the
// variable -- but the assertion that fails reports only the missing setting and
// never shows stderr, so the failure reads as niwa being broken rather than as
// the environment deciding. A scenario that genuinely needs the real key
// re-appends it after this call; see runClaudeP.
func (s *testState) buildEnv() []string {
	// pathDirs are prepended to $PATH for the niwa subprocess, highest
	// priority first: a per-scenario pathPrefix (e.g. a fake `claude`) wins
	// over the always-present sharedBinDir (hermetic stubs like a fake
	// `infisical`), and both win over the inherited PATH. When any prefix is
	// present the inherited PATH is stripped and rebuilt so the ordering holds.
	var pathDirs []string
	if s.pathPrefix != "" {
		pathDirs = append(pathDirs, s.pathPrefix)
	}
	if s.sharedBinDir != "" {
		pathDirs = append(pathDirs, s.sharedBinDir)
	}
	overridePath := len(pathDirs) > 0

	base := os.Environ()
	filtered := base[:0]
	for _, kv := range base {
		if strings.HasPrefix(kv, "HOME=") ||
			strings.HasPrefix(kv, "XDG_CONFIG_HOME=") ||
			strings.HasPrefix(kv, "XDG_STATE_HOME=") ||
			strings.HasPrefix(kv, "TMPDIR=") ||
			strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") ||
			// A dispatch reads these three for its lineage attributes: the
			// Claude settings home, the developer's own resource attributes
			// and the calling session. Inherited, they would put the real
			// ones into every scenario's launch.
			strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") ||
			strings.HasPrefix(kv, "OTEL_RESOURCE_ATTRIBUTES=") ||
			strings.HasPrefix(kv, "CLAUDE_CODE_SESSION_ID=") ||
			// The other variables a Claude Code session sets in its
			// commands: with them and no session id, dispatch reads the
			// suite as a stripped agent session.
			strings.HasPrefix(kv, "CLAUDECODE=") ||
			strings.HasPrefix(kv, "CODEX_THREAD_ID=") ||
			strings.HasPrefix(kv, "CLAUDE_CODE_ENTRYPOINT=") ||
			strings.HasPrefix(kv, "CLAUDE_JOB_DIR=") ||
			// The key a dispatched session's dispatch minted for it.
			strings.HasPrefix(kv, "NIWA_CALLER_KEY=") ||
			// A dispatched session and a reap's on-reap command carry these;
			// niwa retire refuses to run under either, so a suite run from
			// inside a dispatched session would refuse every retire.
			strings.HasPrefix(kv, "NIWA_DISPATCH_ID=") ||
			strings.HasPrefix(kv, "NIWA_REAP_KEY=") ||
			// The worktree hooks anchor on this. A suite run from inside a
			// Claude Code session would otherwise point every hook scenario
			// at the developer's own project.
			strings.HasPrefix(kv, "CLAUDE_PROJECT_DIR=") ||
			// A dispatch drops an inherited compaction window anyway; a
			// scenario that wants one exported sets it for one command.
			strings.HasPrefix(kv, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=") ||
			// ssh finds the operator's agent through this, not through HOME,
			// so a scenario whose clone reaches ssh would otherwise wait on an
			// agent that asks the operator to confirm each use.
			strings.HasPrefix(kv, "SSH_AUTH_SOCK=") ||
			(overridePath && strings.HasPrefix(kv, "PATH=")) {
			continue
		}
		filtered = append(filtered, kv)
	}
	env := append(filtered,
		"HOME="+s.homeDir,
		"XDG_CONFIG_HOME="+filepath.Join(s.homeDir, ".config"),
		// The secret store lives here, so no scenario reads or writes the
		// operator's store; a scenario may point it elsewhere with iSetEnv.
		"XDG_STATE_HOME="+sandboxStateHome(s),
		"TMPDIR="+s.tmpDir,
		// A dispatch's ancestry walk stops at the suite, so a run started
		// inside an agent session doesn't read every scenario as that
		// session. Only the niwa_functional build honors it.
		ancestryStopEnv(),
		// CI gives the suite no controlling terminal, and the launch record
		// says when a caller had none. A scenario about that caller
		// runs through iRunWithNoControllingTerminal, which drops this.
		callerTerminalVar+"=1",
		callerRecordsHomeVar+"="+s.homeDir,
	)
	if overridePath {
		inherited := os.Getenv("PATH")
		if s.inheritedPath != "" {
			inherited = s.inheritedPath
		}
		parts := append(append([]string{}, pathDirs...), inherited)
		env = append(env, "PATH="+strings.Join(parts, string(os.PathListSeparator)))
	}
	for k, v := range s.envOverrides {
		env = append(env, k+"="+v)
	}
	noteStrayGh(env)
	return env
}

// ancestryStopEnv is the variable, with its value, that ends a niwa command's
// ancestry walk at the suite.
func ancestryStopEnv() string {
	return "NIWA_TEST_ANCESTRY_STOP_PID=" + strconv.Itoa(os.Getpid())
}

// writeFakeInfisical installs a stub `infisical` executable in dir. niwa only
// ever invokes `infisical export ... --format json` in scenarios that predate
// the onboard wizard; the stub emits an empty JSON object so credential
// resolution finds no keys (vault.ErrKeyNotFound) and apply proceeds offline.
// This keeps the functional suite from contacting the real Infisical service
// or depending on a developer login when a scenario's config declares an
// infisical vault provider.
//
// Extended for the onboard wizard's team-phase CLI delegations (R19), the
// stub also serves:
//
//   - `login status --json` -- emits the shape confirmed in
//     NOTE-onboard-rest-verification.md. Controlled by INFISICAL_STUB_LOGIN_STATUS
//     ("authenticated" [default] or anything else for "no session") and
//     INFISICAL_STUB_LOGIN_ORG (org id, default "test-org"). The default
//     session carries no verification state, so niwa's export-failure
//     classifier never treats it as vouched for: a failed export under it
//     classifies unreachable (or unauthenticated for a 401/403), never as
//     a refusal the server answered. "none" (or any unknown value) lists no
//     session, which classifies a failed export as a lapsed login. The
//     other values: "verified" (one authenticated session the CLI verified,
//     on INFISICAL_STUB_LOGIN_DOMAIN, default the cloud domain, which makes
//     a 401/403 a real refusal), "json" (prints INFISICAL_STUB_LOGIN_STATUS_JSON
//     as given), "non-json", "hang" (sleeps 60 s, far past any test bound)
//     and "hang-fork" (forks a child that keeps stdout open, appends its PID
//     to INFISICAL_STUB_CHILD_PID_FILE, and waits on it).
//     INFISICAL_STUB_PROBE_TOKEN adds a "token" field to the authenticated
//     and verified sessions, as the real CLI's output has; nothing else the
//     stub prints or logs ever carries it.
//   - `secrets folders create` -- exits 0 by default; INFISICAL_STUB_PLAN_GATE=1
//     or INFISICAL_STUB_FOLDER_CREATE_FAIL=1 forces a non-zero exit with a
//     recognisable stderr message, so a scenario can seed a plan-gate or a
//     plain store-write failure independently.
//   - `secrets set` -- persists its stdin body under
//     INFISICAL_STUB_STORE_DIR (default "$TMPDIR/infisical-stub-store"),
//     keyed by projectId/env/path/key (parsed from argv) so a later `export`
//     of the same (project, env, path) round-trips it back -- the wizard-end
//     verification (R11) reads back exactly what the individual pipeline
//     just stored via this same delegation, both against this one stub.
//     Also captures the last invocation's raw argv/body under
//     last-set-args/last-set-body for scenarios that only need to assert on
//     the call shape. Exits 0 unless INFISICAL_STUB_PLAN_GATE=1 or
//     INFISICAL_STUB_SECRETS_SET_FAIL=1 is set (checked before the body is
//     persisted, so an induced failure leaves no stored entry).
//   - `export --projectId --env --path --format json` -- returns the
//     persisted entries for that (project, env, path) as a flat JSON object,
//     or `{}` when none were ever stored there. INFISICAL_STUB_EXPORT_FAIL
//     names a fixed failure instead: export prints that failure's stderr text
//     and exits 1. The names and texts match the stub outputs the vault golden
//     fixtures in internal/vault/resolve were recorded against:
//     no-valid-session, could-not-find-login, session-expired, response-401,
//     response-403, response-404, response-500, connection-refused. Two
//     more hang for 60 s: "hang", and "hang-fork", which forks a child that
//     keeps stdout open and appends its PID to INFISICAL_STUB_CHILD_PID_FILE.
//     INFISICAL_STUB_EXPORT_FAIL_PATH limits the failure to exports of that
//     --path; exports of other folders behave normally.
//
// INFISICAL_STUB_INVOCATION_LOG, when set, names a file the stub appends one
// line to per invocation: the argv, space-joined, with the value after
// --token masked. Stdin is never logged, so no stored value reaches the log.
// Scenarios count export and `login status` calls from it.
//
// All INFISICAL_STUB_* variables are ordinary env vars: since the stub
// inherits the niwa subprocess's environment unchanged (cmd.Env = nil per the
// commander's subprocess-hygiene invariant), a scenario configures the stub
// the same way it configures anything else -- iSetEnv, consumed by
// buildEnv() into the niwa subprocess's env, which passes it straight
// through to this script.
func writeFakeInfisical(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir shared-bin: %w", err)
	}
	script := `#!/bin/sh
storeDir="${INFISICAL_STUB_STORE_DIR:-$TMPDIR/infisical-stub-store}"

if [ -n "$INFISICAL_STUB_INVOCATION_LOG" ]; then
  logLine=""
  maskNext=0
  for arg in "$@"; do
    if [ "$maskNext" = "1" ]; then arg="***"; maskNext=0; fi
    case "$arg" in
      --token) maskNext=1 ;;
      --token=*) arg="--token=***" ;;
    esac
    logLine="$logLine${logLine:+ }$arg"
  done
  printf '%s\n' "$logLine" >> "$INFISICAL_STUB_INVOCATION_LOG"
fi

# parse_pej scans the remaining argv for --projectId/--env/--path and
# sets projectId/envName/secretPath. Shared by export and secrets-set
# so both compute the same storage key from the same flag names.
parse_pej() {
  projectId=""
  envName=""
  secretPath=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --projectId) projectId="$2"; shift 2 ;;
      --env) envName="$2"; shift 2 ;;
      --path) secretPath="$2"; shift 2 ;;
      *) shift ;;
    esac
  done
}

# json_escape_stdin reads stdin and emits it as a JSON string body
# (without the surrounding quotes): backslashes and quotes escaped,
# newlines joined with a literal \n so a multi-line TOML credential
# body round-trips as one JSON string value.
json_escape_stdin() {
  awk '
    { line = $0; gsub(/\\/, "\\\\", line); gsub(/"/, "\\\"", line);
      if (NR > 1) printf "\\n";
      printf "%s", line }
  '
}

case "$1" in
  export)
    shift
    parse_pej "$@"
    failHere="$INFISICAL_STUB_EXPORT_FAIL"
    if [ -n "$INFISICAL_STUB_EXPORT_FAIL_PATH" ] && [ "$secretPath" != "$INFISICAL_STUB_EXPORT_FAIL_PATH" ]; then
      failHere=""
    fi
    if [ -n "$failHere" ]; then
      responseLead="error: CallGetRawSecretsV3: Unsuccessful response. Please make sure your secret path, workspace and environment name are all correct"
      case "$INFISICAL_STUB_EXPORT_FAIL" in
        no-valid-session)
          echo "error: No valid login session found, cannot perform this action. Please run [infisical login] manually" >&2 ;;
        could-not-find-login)
          echo "error: we couldn't find your logged in details, try running [infisical login] then try again" >&2 ;;
        session-expired)
          echo "error: Your login session has expired, please run [infisical login] and try again" >&2 ;;
        response-401)
          printf '%s\nResponse Code: 401\nMessage: Token missing or invalid\n' "$responseLead" >&2 ;;
        response-403)
          printf '%s\nResponse Code: 403\nMessage: You do not have permission to read secrets in this environment\n' "$responseLead" >&2 ;;
        response-404)
          printf '%s\nResponse Code: 404\nMessage: Folder with path '"'"'/golden'"'"' in environment with slug '"'"'dev'"'"' not found\n' "$responseLead" >&2 ;;
        response-500)
          printf '%s\nResponse Code: 500\nMessage: Something went wrong\n' "$responseLead" >&2 ;;
        connection-refused)
          echo 'error: CallGetRawSecretsV3: Unable to complete api request [err=Get "https://app.infisical.com/api/v3/secrets/raw": dial tcp 127.0.0.1:443: connect: connection refused]' >&2 ;;
        hang)
          sleep 60 ;;
        hang-fork)
          sleep 60 &
          echo $! >> "$INFISICAL_STUB_CHILD_PID_FILE"
          wait ;;
        *)
          echo "infisical stub: unknown INFISICAL_STUB_EXPORT_FAIL value $INFISICAL_STUB_EXPORT_FAIL" >&2 ;;
      esac
      exit 1
    fi
    entryDir="$storeDir/secrets/$projectId/$envName$secretPath"
    if [ -d "$entryDir" ] && [ -n "$(ls -A "$entryDir" 2>/dev/null)" ]; then
      printf '{'
      first=1
      for f in "$entryDir"/*; do
        key=$(basename "$f")
        if [ "$first" = "1" ]; then first=0; else printf ','; fi
        printf '"%s":"' "$key"
        json_escape_stdin < "$f"
        printf '"'
      done
      printf '}\n'
    else
      echo '{}'
    fi
    exit 0
    ;;
  login)
    if [ "$2" = "status" ]; then
      status="${INFISICAL_STUB_LOGIN_STATUS:-authenticated}"
      org="${INFISICAL_STUB_LOGIN_ORG:-test-org}"
      # The token is spliced in unescaped: scenarios pass a plain marker.
      tokenField=""
      if [ -n "$INFISICAL_STUB_PROBE_TOKEN" ]; then
        tokenField=',"token":"'"$INFISICAL_STUB_PROBE_TOKEN"'"'
      fi
      case "$status" in
        authenticated)
          printf '{"sessions":[{"principalType":"user","status":"authenticated","organization":"%s"%s}]}\n' "$org" "$tokenField" ;;
        verified)
          printf '{"sessions":[{"principalType":"user","status":"authenticated","organization":"%s","domain":"%s","verification":{"state":"verified"}%s}]}\n' "$org" "${INFISICAL_STUB_LOGIN_DOMAIN:-https://app.infisical.com}" "$tokenField" ;;
        json)
          printf '%s\n' "$INFISICAL_STUB_LOGIN_STATUS_JSON" ;;
        non-json)
          echo "infisical stub: this is not JSON" ;;
        hang)
          sleep 60 ;;
        hang-fork)
          sleep 60 &
          echo $! >> "$INFISICAL_STUB_CHILD_PID_FILE"
          wait ;;
        *)
          printf '{"sessions":[]}\n' ;;
      esac
      exit 0
    fi
    exit 0
    ;;
  secrets)
    case "$2" in
      folders)
        if [ "$3" = "create" ]; then
          if [ "$INFISICAL_STUB_PLAN_GATE" = "1" ]; then
            echo "error: plan does not allow additional folders" >&2
            exit 1
          fi
          if [ "$INFISICAL_STUB_FOLDER_CREATE_FAIL" = "1" ]; then
            echo "error: folder create failed" >&2
            exit 1
          fi
        fi
        exit 0
        ;;
      set)
        mkdir -p "$storeDir"
        keyArg="$3"
        key="${keyArg%%=*}"
        shift 3
        parse_pej "$@"
        printf '%s\n' "$keyArg" "$@" > "$storeDir/last-set-args"
        body="$storeDir/last-set-body"
        cat > "$body"
        if [ "$INFISICAL_STUB_PLAN_GATE" = "1" ]; then
          echo "error: plan does not allow secret writes" >&2
          exit 1
        fi
        if [ "$INFISICAL_STUB_SECRETS_SET_FAIL" = "1" ]; then
          echo "error: write failed" >&2
          exit 1
        fi
        entryDir="$storeDir/secrets/$projectId/$envName$secretPath"
        mkdir -p "$entryDir"
        cp "$body" "$entryDir/$key"
        exit 0
        ;;
    esac
    exit 0
    ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "infisical"), []byte(script), 0o755); err != nil {
		return fmt.Errorf("writing fake infisical script: %w", err)
	}
	return nil
}

// runNiwa executes the test binary with the given args from cwd and records
// stdout/stderr/exit code in state. Replaces the literal "niwa" token at the
// start of `command` with the test binary path so scenarios read naturally.
func runNiwa(s *testState, cwd, command string) error {
	args := strings.Fields(command)
	if len(args) > 0 && args[0] == "niwa" {
		args[0] = s.binPath
	}
	return runRecorded(s, cwd, args)
}

// runNiwaElements is runNiwa for niwa arguments given as elements, for an
// argument (an empty one, say) a whitespace-split command line can't carry.
func runNiwaElements(s *testState, cwd string, args []string) error {
	return runRecorded(s, cwd, append([]string{s.binPath}, args...))
}

// runRecorded runs argv from cwd and records its output and exit code. A
// niwa destroy or reset runs with a controlling terminal, as a person runs
// it (see runRecordedAtATerminal); a step about who may run them runs them
// with none through runRecordedNoTerminal.
func runRecorded(s *testState, cwd string, args []string) error {
	if len(args) > 1 && args[0] == s.binPath && (args[1] == "destroy" || args[1] == "reset") {
		return runRecordedAtATerminal(s, cwd, args)
	}
	return runRecordedNoTerminal(s, cwd, args)
}

// runRecordedNoTerminal is runRecorded with the suite's own process state:
// no controlling terminal on a CI runner.
func runRecordedNoTerminal(s *testState, cwd string, args []string) error {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = cwd
	cmd.Env = s.buildEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	s.lastRunDuration = time.Since(start)
	s.stdout = stdout.String()
	s.stderr = stderr.String()
	s.shellPwd = ""
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			s.exitCode = exitErr.ExitCode()
			return nil
		}
		return fmt.Errorf("command execution failed: %w", err)
	}
	s.exitCode = 0
	return nil
}

func iRun(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, runNiwa(s, s.homeDir, command)
}

// iRunFromWorkspaceRoot runs the command from s.workspaceRoot (the
// sandboxed /tmp/niwa-test-workspaces directory) so init's
// CheckInitConflicts cwd walk does not find an ancestor niwa instance
// outside the sandbox. {repo:<name>} placeholders are substituted
// against repoURLs the same way aConfigRepoExistsWithBody substitutes
// them in TOML bodies. Used by the init-bootstrap failure scenarios
// where the niwa init must reach the materialize step.
func iRunFromWorkspaceRoot(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	for repoName, repoURL := range s.repoURLs {
		command = strings.ReplaceAll(command, "{repo:"+repoName+"}", repoURL)
	}
	return ctx, runNiwa(s, s.workspaceRoot, command)
}

// iRunFromWorkspaceWithNoTerminal is iRunFromWorkspace for a niwa command
// run with no controlling terminal, as a script on a CI runner runs it: a
// niwa destroy is not given the terminal runRecorded gives it.
func iRunFromWorkspaceWithNoTerminal(ctx context.Context, command, workspace string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	args := strings.Fields(command)
	if len(args) > 0 && args[0] == "niwa" {
		args[0] = s.binPath
	}
	return ctx, runRecordedNoTerminal(s, filepath.Join(s.workspaceRoot, workspace, ".niwa"), args)
}

func iRunFromWorkspace(ctx context.Context, command, workspace string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	cwd := filepath.Join(s.workspaceRoot, workspace, ".niwa")
	return ctx, runNiwa(s, cwd, command)
}

// iSourceWrapperAndRunFromWorkspace is the end-to-end shell-integration step.
// It writes a bash script that sources the wrapper, runs the command, then
// emits a sentinel line with the final pwd. This is the only way to verify
// that `builtin cd` actually fired in the wrapped shell — unit tests on the
// template string cannot catch a broken wrapper.
func iSourceWrapperAndRunFromWorkspace(ctx context.Context, command, workspace string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	cwd := filepath.Join(s.workspaceRoot, workspace, ".niwa")
	return ctx, runWrappedShell(s, cwd, command)
}

func iSourceWrapperAndRun(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, runWrappedShell(s, s.homeDir, command)
}

// iSourceNoisyWrapperAndRunFromWorkspace is the regression test for the
// feature's primary motivation: under the old stdout-capture protocol, any
// subprocess that wrote to stdout broke navigation. We simulate that by
// placing a "niwa" shell script on PATH that emits stdout noise before
// exec'ing the real binary. Inside the wrapper function, `command niwa
// "$@"` picks up this script. With the temp-file protocol, the landing
// path arrives via NIWA_RESPONSE_FILE, so stdout noise is harmless.
func iSourceNoisyWrapperAndRunFromWorkspace(ctx context.Context, command, workspace string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	// The noisy script writes the kind of output that used to corrupt
	// navigation: git clone progress, verbose log lines.
	noisyDir := filepath.Join(s.homeDir, "noisy-bin")
	if err := os.MkdirAll(noisyDir, 0o755); err != nil {
		return ctx, fmt.Errorf("mkdir noisy-bin: %w", err)
	}
	script := fmt.Sprintf(`#!/bin/sh
echo "Cloning into 'fake-repo'..."
echo "remote: Enumerating objects: 1234, done."
exec %q "$@"
`, s.binPath)
	noisyPath := filepath.Join(noisyDir, "niwa")
	if err := os.WriteFile(noisyPath, []byte(script), 0o755); err != nil {
		return ctx, fmt.Errorf("writing noisy niwa script: %w", err)
	}
	cwd := filepath.Join(s.workspaceRoot, workspace, ".niwa")
	return ctx, runWrappedShellWithPATH(s, cwd, command, noisyDir)
}

// runWrappedShell invokes bash, sources the niwa wrapper, runs the given
// command, then prints `__NIWA_SHELL_PWD=<pwd>` so we can read the final
// directory out-of-band from the command's own output. Any error from the
// command propagates through the shell's exit code.
func runWrappedShell(s *testState, cwd, command string) error {
	// The test binary lives outside $PATH, but the wrapper calls bare `niwa`
	// (which resolves to the wrapper function on the first hop and `command
	// niwa "$@"` on the second — that inner call needs `niwa` on PATH).
	// Symlink our test binary into a scenario-local bin dir and prepend it.
	linkDir := filepath.Join(s.homeDir, "bin-link")
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		return fmt.Errorf("mkdir bin-link: %w", err)
	}
	link := filepath.Join(linkDir, "niwa")
	_ = os.Remove(link)
	if err := os.Symlink(s.binPath, link); err != nil {
		return fmt.Errorf("symlinking test binary: %w", err)
	}
	return runWrappedShellWithPATH(s, cwd, command, linkDir)
}

// runWrappedShellWithPATH is the shared shell-invocation worker. pathPrefix
// is prepended to $PATH before the wrapper is sourced; runWrappedShell uses
// a symlink directory, while the noisy-wrapper scenario passes a directory
// containing a script that adds stdout noise before exec'ing the real niwa.
func runWrappedShellWithPATH(s *testState, cwd, command, pathPrefix string) error {
	s.shellStartPwd = cwd
	// Source the wrapper via the real binary's absolute path — this ensures
	// `shell-init` output isn't polluted by any niwa stand-in on PATH (e.g.,
	// the noisy-wrapper scenario). AFTER the wrapper function is loaded,
	// prepend pathPrefix so subsequent bare `niwa` calls through the wrapper
	// hit whatever pathPrefix provides.
	script := fmt.Sprintf(`set +e
eval "$(%q shell-init bash)"
export PATH=%q:"$PATH"
cd %q
%s
__rc=$?
printf '__NIWA_SHELL_PWD=%%s\n' "$(pwd)" >&2
exit $__rc
`, s.binPath, pathPrefix, cwd, command)

	cmd := exec.Command("bash", "-c", script)
	cmd.Env = s.buildEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	s.stdout = stdout.String()
	// Strip the sentinel from stderr before exposing it to step assertions.
	stderrStr := stderr.String()
	if idx := strings.Index(stderrStr, "__NIWA_SHELL_PWD="); idx >= 0 {
		tail := stderrStr[idx+len("__NIWA_SHELL_PWD="):]
		nl := strings.IndexByte(tail, '\n')
		if nl < 0 {
			nl = len(tail)
		}
		s.shellPwd = strings.TrimSpace(tail[:nl])
		s.stderr = stderrStr[:idx] + stderrStr[idx+len("__NIWA_SHELL_PWD=")+nl:]
	} else {
		s.stderr = stderrStr
		s.shellPwd = ""
	}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			s.exitCode = exitErr.ExitCode()
			return nil
		}
		return fmt.Errorf("wrapped shell failed: %w\nstderr: %s", err, s.stderr)
	}
	s.exitCode = 0
	return nil
}

// aWorkspaceExistsWithBody writes a workspace directory whose
// .niwa/workspace.toml contains the supplied TOML body verbatim. Used by
// scenarios that need to exercise specific config shapes (e.g., the
// deprecated [content] key vs the canonical [claude.content]). The
// Gherkin form uses a docstring:
//
//	Given a workspace "myws" exists with body:
//	  """
//	  [workspace]
//	  name = "myws"
//	  [content.workspace]
//	  source = "ws.md"
//	  """
func aWorkspaceExistsWithBody(ctx context.Context, name string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	wsDir := filepath.Join(s.workspaceRoot, name)
	niwaDir := filepath.Join(wsDir, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		return ctx, fmt.Errorf("creating workspace dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(niwaDir, "workspace.toml"), []byte(body.Content), 0o644); err != nil {
		return ctx, fmt.Errorf("writing workspace.toml: %w", err)
	}
	return ctx, nil
}

// shellInitContains asserts that `niwa shell-init <shell>` output contains
// the given text. Used to prove that the tsuku recipe's install_shell_init
// bake (which captures this output) includes the wrapper function and the
// cobra completion function -- both required for dynamic completion to
// work OOTB after `tsuku install`.
func shellInitContains(ctx context.Context, shell, text string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	cmd := exec.CommandContext(ctx, s.binPath, "shell-init", shell)
	cmd.Env = s.buildEnv()
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("running shell-init %s: %w", shell, err)
	}
	if !strings.Contains(string(out), text) {
		return fmt.Errorf("shell-init %s output does not contain %q\nactual output:\n%s",
			shell, text, string(out))
	}
	return nil
}

// iSourceShellInitAndRunCompletion simulates the install.sh runtime: writes
// an env file that evals `niwa shell-init auto` (same content install.sh
// produces), spawns a fresh login bash that sources it, and runs
// `niwa __complete <args> <prefix>` inside that shell. Output is captured
// into stdout/stderr/exit for downstream assertions. This proves the
// install.sh delivery chain (rc -> env -> eval -> wrapper + completion
// registered -> __complete dispatches).
func iSourceShellInitAndRunCompletion(ctx context.Context, command, prefix string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}

	// Place the binary on PATH the same way install.sh does ($HOME/.niwa/bin).
	binDir := filepath.Join(s.homeDir, ".niwa", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return ctx, fmt.Errorf("mkdir bin: %w", err)
	}
	installedBin := filepath.Join(binDir, "niwa")
	_ = os.Remove(installedBin)
	if err := os.Symlink(s.binPath, installedBin); err != nil {
		return ctx, fmt.Errorf("symlinking niwa: %w", err)
	}

	// Build the args for __complete.
	tokens := strings.Fields(command)
	args := append([]string{"__complete"}, tokens...)
	args = append(args, prefix)
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = fmt.Sprintf("%q", a)
	}

	// The env file mirrors install.sh's ENV_FILE content.
	envFile := filepath.Join(s.homeDir, ".niwa", "env")
	envContent := fmt.Sprintf(`# niwa shell configuration
export PATH=%q:"$PATH"
if command -v niwa >/dev/null 2>&1; then
  eval "$(niwa shell-init auto 2>/dev/null)"
fi
`, binDir)
	if err := os.WriteFile(envFile, []byte(envContent), 0o644); err != nil {
		return ctx, fmt.Errorf("writing env file: %w", err)
	}

	// Source the env file in a fresh bash, then run __complete.
	script := fmt.Sprintf(`set +e
. %q
niwa %s
__rc=$?
exit $__rc
`, envFile, strings.Join(quoted, " "))

	cmd := exec.CommandContext(ctx, "bash", "-c", script)
	cmd.Env = s.buildEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	s.stdout = stdout.String()
	s.stderr = stderr.String()
	s.shellPwd = ""
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			s.exitCode = exitErr.ExitCode()
			return ctx, nil
		}
		return ctx, fmt.Errorf("install-sourced completion failed: %w\nstderr: %s", err, s.stderr)
	}
	s.exitCode = 0
	return ctx, nil
}

// aRegisteredWorkspaceExists creates the workspace directory AND adds a
// matching entry to the scenario's sandboxed global config at
// $HOME/.config/niwa/config.toml. Completion tests rely on the registry
// being present because completeWorkspaceNames reads it via
// config.ListRegisteredWorkspaces.
func aRegisteredWorkspaceExists(ctx context.Context, name string) (context.Context, error) {
	ctx, err := aWorkspaceExists(ctx, name)
	if err != nil {
		return ctx, err
	}
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	cfgDir := filepath.Join(s.homeDir, ".config", "niwa")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		return ctx, fmt.Errorf("creating config dir: %w", err)
	}
	cfgPath := filepath.Join(cfgDir, "config.toml")
	wsRoot := filepath.Join(s.workspaceRoot, name)
	entry := fmt.Sprintf("\n[registry.%q]\nsource = %q\nroot = %q\n",
		name, filepath.Join(wsRoot, ".niwa", "workspace.toml"), wsRoot)
	f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return ctx, fmt.Errorf("opening global config: %w", err)
	}
	defer f.Close()
	if _, err := f.WriteString(entry); err != nil {
		return ctx, fmt.Errorf("appending registry entry: %w", err)
	}
	return ctx, nil
}

// aWorkspaceInstanceExists creates a workspace instance directory at
// <workspaceRoot>/<workspaceName>/<instanceName>/ with a valid
// .niwa/instance.json state file. Optionally creates repo subdirs of the
// form <group>/<repo> under the instance. `reposSpec` is a comma-separated
// list like "group-a/api,group-a/web,group-b/sdk". Empty reposSpec skips
// repo creation.
func aWorkspaceInstanceExistsWithRepos(ctx context.Context, workspaceName, instanceName, reposSpec string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	instanceRoot := filepath.Join(s.workspaceRoot, workspaceName, instanceName)
	if err := os.MkdirAll(filepath.Join(instanceRoot, ".niwa"), 0o755); err != nil {
		return ctx, fmt.Errorf("creating instance dir: %w", err)
	}
	// Minimal instance.json. instance_number is derived heuristically from
	// the tail of the instance name (e.g., "alpha" -> 1, "alpha-2" -> 2).
	instanceNumber := 1
	if idx := strings.LastIndexByte(instanceName, '-'); idx >= 0 {
		if n, err := strconv.Atoi(instanceName[idx+1:]); err == nil {
			instanceNumber = n
		}
	}
	stateJSON := fmt.Sprintf(`{"schema_version":1,"config_name":null,"instance_name":%q,"instance_number":%d,"root":%q,"created":"2024-01-01T00:00:00Z","last_applied":"2024-01-01T00:00:00Z","managed_files":[],"repos":{}}`,
		instanceName, instanceNumber, instanceRoot)
	if err := os.WriteFile(filepath.Join(instanceRoot, ".niwa", "instance.json"), []byte(stateJSON), 0o644); err != nil {
		return ctx, fmt.Errorf("writing instance.json: %w", err)
	}
	if reposSpec == "" {
		return ctx, nil
	}
	for _, spec := range strings.Split(reposSpec, ",") {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		repoDir := filepath.Join(instanceRoot, filepath.FromSlash(spec))
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			return ctx, fmt.Errorf("creating repo dir %q: %w", spec, err)
		}
	}
	return ctx, nil
}

// iRunCompletion runs `niwa __complete <tokens...> <prefix>` and captures
// output into stdout/stderr/exitCode. Wrapping __complete in its own step
// avoids argument-quoting headaches in Gherkin: the prefix is passed as a
// separate quoted table cell so empty strings ("") round-trip correctly.
func iRunCompletion(ctx context.Context, command, prefix string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	tokens := strings.Fields(command)
	args := append([]string{"__complete"}, tokens...)
	args = append(args, prefix)

	cmd := exec.CommandContext(ctx, s.binPath, args...)
	cmd.Dir = s.homeDir
	cmd.Env = s.buildEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	s.stdout = stdout.String()
	s.stderr = stderr.String()
	s.shellPwd = ""
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			s.exitCode = exitErr.ExitCode()
			return ctx, nil
		}
		return ctx, fmt.Errorf("completion command failed: %w", err)
	}
	s.exitCode = 0
	return ctx, nil
}

// iRunCompletionFromInstance is iRunCompletion but with cwd set to a
// specific workspace instance so closures that discover the current
// instance have a realistic context.
func iRunCompletionFromInstance(ctx context.Context, command, prefix, workspaceName, instanceName string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	cwd := filepath.Join(s.workspaceRoot, workspaceName, instanceName)
	tokens := strings.Fields(command)
	args := append([]string{"__complete"}, tokens...)
	args = append(args, prefix)

	cmd := exec.CommandContext(ctx, s.binPath, args...)
	cmd.Dir = cwd
	cmd.Env = s.buildEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	s.stdout = stdout.String()
	s.stderr = stderr.String()
	s.shellPwd = ""
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			s.exitCode = exitErr.ExitCode()
			return ctx, nil
		}
		return ctx, fmt.Errorf("completion command failed: %w", err)
	}
	s.exitCode = 0
	return ctx, nil
}

// completionSuggestions parses cobra's __complete stdout, returning candidate
// names with TAB-separated descriptions stripped. Drops the ":<directive>"
// trailer and the "Completion ended with directive:" line that cobra
// unconditionally emits.
func completionSuggestions(stdout string) []string {
	var out []string
	for _, line := range strings.Split(stdout, "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "Completion ended with directive:") {
			continue
		}
		if idx := strings.IndexByte(line, '\t'); idx >= 0 {
			line = line[:idx]
		}
		out = append(out, line)
	}
	return out
}

// theCompletionOutputContains asserts that one of the parsed candidate names
// equals the expected text.
func theCompletionOutputContains(ctx context.Context, text string) error {
	s := getState(ctx)
	for _, line := range completionSuggestions(s.stdout) {
		if line == text {
			return nil
		}
	}
	return fmt.Errorf("expected completion candidate %q, got candidates:\n%v\nraw stdout:\n%s",
		text, completionSuggestions(s.stdout), s.stdout)
}

// theCompletionOutputDoesNotContain asserts that none of the parsed
// candidate names equals the forbidden text.
func theCompletionOutputDoesNotContain(ctx context.Context, text string) error {
	s := getState(ctx)
	for _, line := range completionSuggestions(s.stdout) {
		if line == text {
			return fmt.Errorf("expected completion not to include %q, got candidates:\n%v",
				text, completionSuggestions(s.stdout))
		}
	}
	return nil
}

// theCompletionDescriptionMatches asserts that the candidate `name` appears
// in the output with the given TAB-separated description. Useful for
// verifying the `repo in <N>` and `workspace` decorations.
func theCompletionDescriptionMatches(ctx context.Context, name, description string) error {
	s := getState(ctx)
	want := name + "\t" + description
	for _, line := range strings.Split(s.stdout, "\n") {
		if line == want {
			return nil
		}
	}
	return fmt.Errorf("expected decorated candidate %q, stdout:\n%s", want, s.stdout)
}

// --- Assertions ---

func theExitCodeIs(ctx context.Context, expected int) error {
	s := getState(ctx)
	if s.exitCode != expected {
		return fmt.Errorf("expected exit code %d, got %d\nstdout: %s\nstderr: %s",
			expected, s.exitCode, s.stdout, s.stderr)
	}
	return nil
}

func theExitCodeIsNot(ctx context.Context, notExpected int) error {
	s := getState(ctx)
	if s.exitCode == notExpected {
		return fmt.Errorf("expected exit code to not be %d\nstdout: %s\nstderr: %s",
			notExpected, s.stdout, s.stderr)
	}
	return nil
}

// iAppendToFileInInstance appends a line to a file relative to an instance
// root. Used to inject sentinel markers into workspace-context.md so
// @claude-integration scenarios can verify rules-file loading by asking about
// content that demonstrably exists nowhere else (not in cwd, not in training
// data).
func iAppendToFileInInstance(ctx context.Context, content, relPath, instance string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	full := filepath.Join(s.workspaceRoot, instance, relPath)
	f, err := os.OpenFile(full, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return ctx, fmt.Errorf("opening %s: %w", full, err)
	}
	defer f.Close()
	if _, err := fmt.Fprintln(f, content); err != nil {
		return ctx, fmt.Errorf("writing to %s: %w", full, err)
	}
	return ctx, nil
}

// theFileInHomeContains asserts that the named file in the sandbox HOME exists
// and contains the given substring. Used to verify shell-init install lands the
// source line in the expected rc file.
func theFileInHomeContains(ctx context.Context, name, want string) error {
	s := getState(ctx)
	path := filepath.Join(s.homeDir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if !strings.Contains(string(data), want) {
		return fmt.Errorf("expected %s to contain %q, got:\n%s", name, want, string(data))
	}
	return nil
}

func theOutputContains(ctx context.Context, text string) error {
	s := getState(ctx)
	if !strings.Contains(s.stdout, text) {
		return fmt.Errorf("expected stdout to contain %q, got:\n%s", text, s.stdout)
	}
	return nil
}

func theOutputDoesNotContain(ctx context.Context, text string) error {
	s := getState(ctx)
	if strings.Contains(s.stdout, text) {
		return fmt.Errorf("expected stdout not to contain %q, got:\n%s", text, s.stdout)
	}
	return nil
}

func theOutputEquals(ctx context.Context, text string) error {
	s := getState(ctx)
	got := strings.TrimRight(s.stdout, "\n")
	if got != text {
		return fmt.Errorf("expected stdout to equal %q, got %q", text, got)
	}
	return nil
}

func theOutputIsEmpty(ctx context.Context) error {
	s := getState(ctx)
	if len(s.stdout) != 0 {
		return fmt.Errorf("expected stdout to be empty, got:\n%s", s.stdout)
	}
	return nil
}

func theErrorOutputContains(ctx context.Context, text string) error {
	s := getState(ctx)
	if !strings.Contains(s.stderr, text) {
		return fmt.Errorf("expected stderr to contain %q, got:\n%s", text, s.stderr)
	}
	return nil
}

func theErrorOutputDoesNotContain(ctx context.Context, text string) error {
	s := getState(ctx)
	if strings.Contains(s.stderr, text) {
		return fmt.Errorf("expected stderr not to contain %q, got:\n%s", text, s.stderr)
	}
	return nil
}

// theErrorOutputDoesNotContainAnsiEscapeSequence asserts that the last
// command's stderr contains no ANSI escape sequences (byte 0x1b / ESC).
// Use this to verify that --no-progress output is plain text with no
// terminal control codes.
func theErrorOutputDoesNotContainAnsiEscapeSequence(ctx context.Context) error {
	s := getState(ctx)
	if strings.Contains(s.stderr, "\x1b") {
		return fmt.Errorf("expected stderr to contain no ANSI escape sequences (0x1b), got:\n%s", s.stderr)
	}
	return nil
}

// theResponseFileContainsWorkspace reads NIWA_RESPONSE_FILE from envOverrides
// and asserts its content is the absolute path to the named workspace (with
// a trailing newline — that's the format writeLandingPath produces).
func theResponseFileContainsWorkspace(ctx context.Context, workspace string) error {
	s := getState(ctx)
	path, ok := s.envOverrides["NIWA_RESPONSE_FILE"]
	if !ok {
		return fmt.Errorf("NIWA_RESPONSE_FILE not set in this scenario")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading response file %s: %w", path, err)
	}
	want := filepath.Join(s.workspaceRoot, workspace) + "\n"
	if string(data) != want {
		return fmt.Errorf("response file content mismatch:\n  want: %q\n  got:  %q", want, string(data))
	}
	return nil
}

// theInstanceOfWorkspaceExists asserts that an instance directory created by
// aWorkspaceInstanceExistsWithRepos is present on disk at
// <workspaceRoot>/<workspaceName>/<instanceName>/.
//
// Distinct from theInstanceExists, which uses the flatter
// <workspaceRoot>/<name>/ layout produced by `niwa init` + `niwa create`
// fixtures in critical-path.feature. The destroy.feature scenarios use
// the nested layout, so they need this variant.
func theInstanceOfWorkspaceExists(ctx context.Context, instance, workspace string) error {
	s := getState(ctx)
	dir := filepath.Join(s.workspaceRoot, workspace, instance)
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("instance %q of workspace %q does not exist at %s: %w", instance, workspace, dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected %s to be a directory", dir)
	}
	return nil
}

func theInstanceOfWorkspaceDoesNotExist(ctx context.Context, instance, workspace string) error {
	s := getState(ctx)
	dir := filepath.Join(s.workspaceRoot, workspace, instance)
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("instance directory %q exists but should not", dir)
	}
	return nil
}

// theResponseFileContainsWorkspaceParent asserts the response file content
// equals the absolute path to the parent of the named workspace (with a
// trailing newline). Used for destroy scenarios where the workspace itself
// is removed and the user lands one level up.
func theResponseFileContainsWorkspaceParent(ctx context.Context, workspace string) error {
	s := getState(ctx)
	path, ok := s.envOverrides["NIWA_RESPONSE_FILE"]
	if !ok {
		return fmt.Errorf("NIWA_RESPONSE_FILE not set in this scenario")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading response file %s: %w", path, err)
	}
	want := filepath.Dir(filepath.Join(s.workspaceRoot, workspace)) + "\n"
	if string(data) != want {
		return fmt.Errorf("response file content mismatch:\n  want: %q\n  got:  %q", want, string(data))
	}
	return nil
}

// theWorkspaceDirDoesNotExist asserts the named workspace's on-disk directory
// has been removed.
func theWorkspaceDirDoesNotExist(ctx context.Context, workspace string) error {
	s := getState(ctx)
	dir := filepath.Join(s.workspaceRoot, workspace)
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("expected workspace dir %s to be removed, but it still exists", dir)
	}
	return nil
}

// theResponseFileIsEmpty asserts NIWA_RESPONSE_FILE was set in the
// scenario and the file is present but empty (no landing path written).
// This is the correct assertion when a scenario sets the response file
// path via iSetEnvToTempPath (which creates an empty file) and the
// command is expected to NOT write a landing path. The wrapper's
// `[ -n "$dir" ]` guard then correctly skips the cd.
func theResponseFileIsEmpty(ctx context.Context) error {
	s := getState(ctx)
	path, ok := s.envOverrides["NIWA_RESPONSE_FILE"]
	if !ok {
		return fmt.Errorf("NIWA_RESPONSE_FILE not set in this scenario")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading response file %s: %w", path, err)
	}
	if len(data) != 0 {
		return fmt.Errorf("expected response file %s to be empty, got: %q", path, string(data))
	}
	return nil
}

func theResponseFileDoesNotExist(ctx context.Context) error {
	s := getState(ctx)
	path, ok := s.envOverrides["NIWA_RESPONSE_FILE"]
	if !ok {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		data, _ := os.ReadFile(path)
		return fmt.Errorf("expected response file %s to not exist, but it contains: %q", path, string(data))
	}
	return nil
}

func theWrappedShellEndedInWorkspace(ctx context.Context, workspace string) error {
	s := getState(ctx)
	want := filepath.Join(s.workspaceRoot, workspace)
	if s.shellPwd != want {
		return fmt.Errorf("wrapped shell ended in %q, want %q", s.shellPwd, want)
	}
	return nil
}

func theWrappedShellDidNotChangeDirectory(ctx context.Context) error {
	s := getState(ctx)
	if s.shellPwd == "" {
		return fmt.Errorf("no wrapped shell recorded — did the scenario run a wrapped command?")
	}
	// Compare against the cwd the wrapped shell started in. /tmp symlinks
	// to /private/tmp on macOS — resolve both sides before comparing.
	got, _ := filepath.EvalSymlinks(s.shellPwd)
	want, _ := filepath.EvalSymlinks(s.shellStartPwd)
	if got == "" {
		got = s.shellPwd
	}
	if want == "" {
		want = s.shellStartPwd
	}
	if got != want {
		return fmt.Errorf("wrapped shell changed directory to %q; expected to stay in %q", s.shellPwd, s.shellStartPwd)
	}
	return nil
}

// --- Local git server steps ---

// aLocalGitServerIsSetUp is a no-op — the localGitServer is initialized in
// the Before hook. This step exists so scenarios read naturally.
func aLocalGitServerIsSetUp(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil || s.gitServer == nil {
		return ctx, fmt.Errorf("no git server in test state")
	}
	return ctx, nil
}

// aConfigRepoExistsWithBody creates a bare repo with a committed workspace.toml
// and stores its file:// URL in state keyed by name. Before creating the repo,
// it substitutes {repo:<name>} placeholders in the body with the stored URL for
// that repo, allowing feature files to reference dynamic file:// URLs.
func aConfigRepoExistsWithBody(ctx context.Context, name string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	content := body.Content
	for repoName, repoURL := range s.repoURLs {
		content = strings.ReplaceAll(content, "{repo:"+repoName+"}", repoURL)
	}
	url, err := s.gitServer.ConfigRepo(name, content)
	if err != nil {
		return ctx, fmt.Errorf("creating config repo %q: %w", name, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// aConfigRepoWithSourceFileAndBody creates a config repo carrying both the
// workspace.toml (from the docstring) and an additional source file the config
// can distribute (e.g. an mcp.json referenced by [instance.files]/[root.files]).
// The source file gets a small, recognizable MCP-config body so a materialized
// copy can be asserted on by content.
func aConfigRepoWithSourceFileAndBody(ctx context.Context, name, srcFile string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	content := body.Content
	for repoName, repoURL := range s.repoURLs {
		content = strings.ReplaceAll(content, "{repo:"+repoName+"}", repoURL)
	}
	files := map[string]string{
		"workspace.toml": content,
		srcFile:          `{"mcpServers":{"demo":{"command":"demo"}}}`,
	}
	url, err := s.gitServer.ConfigRepoFiles(name, files)
	if err != nil {
		return ctx, fmt.Errorf("creating config repo %q with source file %q: %w", name, srcFile, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// anOverlayRepoExistsWithBody creates a bare repo with a committed
// workspace-overlay.toml and stores its file:// URL in state keyed by name.
func anOverlayRepoExistsWithBody(ctx context.Context, name string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, err := s.gitServer.OverlayRepo(name, body.Content)
	if err != nil {
		return ctx, fmt.Errorf("creating overlay repo %q: %w", name, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// aPersonalOverlayExistsWithBody writes the given TOML content to
// $XDG_CONFIG_HOME/niwa/global/niwa.toml so niwa treats it as the personal
// global overlay for the scenario. The file is written inside the sandboxed
// homeDir, so it is isolated between scenarios.
func aPersonalOverlayExistsWithBody(ctx context.Context, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.homeDir, ".config", "niwa", "global")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ctx, fmt.Errorf("creating personal overlay dir: %w", err)
	}
	path := filepath.Join(dir, "niwa.toml")
	if err := os.WriteFile(path, []byte(body.Content), 0o644); err != nil {
		return ctx, fmt.Errorf("writing personal overlay: %w", err)
	}
	return ctx, nil
}

// aSourceRepoExists creates a bare repo and stores its file:// URL in state.
func aSourceRepoExists(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, err := s.gitServer.Repo(name)
	if err != nil {
		return ctx, fmt.Errorf("creating source repo %q: %w", name, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// aSourceRepoExistsWithACommit is aSourceRepoExists for a repo that needs a
// commit: one a scenario runs `niwa worktree create` against. git 2.42 and
// later infer --orphan when `git worktree add -b` meets a repository with no
// commits, and older git (Apple's, on macOS) fails with "not a valid object
// name: 'HEAD'", so an empty fixture only passes where git is new enough.
func aSourceRepoExistsWithACommit(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, err := s.gitServer.SourceRepo(name)
	if err != nil {
		return ctx, fmt.Errorf("creating source repo %q: %w", name, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// iRunNiwaInitFromConfigRepo runs niwa init --from <url> from workspaceRoot so
// that the workspace root (and subsequent instance directories) land under the
// sandboxed workspaces directory rather than homeDir.
func iRunNiwaInitFromConfigRepo(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, ok := s.repoURLs[name]
	if !ok {
		return ctx, fmt.Errorf("no URL stored for config repo %q", name)
	}
	return ctx, runNiwa(s, s.workspaceRoot, "niwa init --from "+url)
}

// iRunNiwaInitFromConfigRepoWithOverlay runs niwa init --from <url> --overlay
// <overlay-url> from workspaceRoot.
func iRunNiwaInitFromConfigRepoWithOverlay(ctx context.Context, name, overlayName string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, ok := s.repoURLs[name]
	if !ok {
		return ctx, fmt.Errorf("no URL stored for config repo %q", name)
	}
	overlayURL, ok := s.repoURLs[overlayName]
	if !ok {
		return ctx, fmt.Errorf("no URL stored for overlay repo %q", overlayName)
	}
	return ctx, runNiwa(s, s.workspaceRoot, "niwa init --from "+url+" --overlay "+overlayURL)
}

// theInstanceExists asserts that <workspaceRoot>/<name> is a directory.
func theInstanceExists(ctx context.Context, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.workspaceRoot, name)
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("instance %q does not exist at %s: %w", name, dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected %s to be a directory", dir)
	}
	return nil
}

// theInstanceDoesNotExist asserts that <workspaceRoot>/<name> is absent.
func theInstanceDoesNotExist(ctx context.Context, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.workspaceRoot, name)
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("instance directory %q exists but should not", dir)
	}
	return nil
}

// theRepoExistsInInstance asserts that <workspaceRoot>/<instance>/<group>/<repo> is a directory.
func theRepoExistsInInstance(ctx context.Context, groupRepo, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.workspaceRoot, instance, filepath.FromSlash(groupRepo))
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("repo %q in instance %q does not exist at %s: %w", groupRepo, instance, dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected %s to be a directory", dir)
	}
	return nil
}

// aSourceRepoWithTheSetupScript makes a source repo whose one setup script,
// scripts/setup/10-setup.sh, is body.
func aSourceRepoWithTheSetupScript(ctx context.Context, name string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, err := s.gitServer.SourceRepoWithExecutables(name,
		map[string]string{"README.md": "fixture\n"},
		map[string]string{"scripts/setup/10-setup.sh": body.Content + "\n"})
	if err != nil {
		return ctx, fmt.Errorf("creating source repo %q: %w", name, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// theLastCommitInRepoIs asserts the subject of a clone's last commit.
func theLastCommitInRepoIs(ctx context.Context, groupRepo, instance, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	out, err := gitIn(filepath.Join(s.workspaceRoot, instance, filepath.FromSlash(groupRepo)), "log", "-1", "--format=%s")
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(out); got != want {
		return fmt.Errorf("the last commit in %s of %s is %q, want %q", groupRepo, instance, got, want)
	}
	return nil
}

// iWriteFileToRepoInInstance writes content to a file at the given relative
// path inside a managed repo directory. The repo is identified as
// "<group>/<repo>" (forward-slash separated); the file is created relative to
// the repo root. Use this to plant files (e.g. .env.example) after
// `niwa create` has cloned the repo, without needing them committed upstream.
func iWriteFileToRepoInInstance(ctx context.Context, content, relFilePath, groupRepo, instanceName string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	repoDir := filepath.Join(s.workspaceRoot, instanceName, filepath.FromSlash(groupRepo))
	dst := filepath.Join(repoDir, filepath.FromSlash(relFilePath))
	if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
		return ctx, fmt.Errorf("writing %s: %w", dst, err)
	}
	return ctx, nil
}

// iWriteFileBodyToRepoInInstance is the multi-line variant of
// iWriteFileToRepoInInstance: it writes a Gherkin docstring body verbatim to a
// file inside a managed repo directory. Use this when the file content spans
// multiple lines (e.g. a .env.example with several keys, or an inline
// annotation that must sit on its own line), which the single-line
// double-quoted form cannot express.
func iWriteFileBodyToRepoInInstance(ctx context.Context, relFilePath, groupRepo, instanceName string, body *godog.DocString) (context.Context, error) {
	return iWriteFileToRepoInInstance(ctx, body.Content, relFilePath, groupRepo, instanceName)
}

// iWriteExecutableFileToRepoInInstance is the executable-mode variant of
// iWriteFileBodyToRepoInInstance, and it creates intermediate directories.
// Setup scripts need both: the setup runner correctly skips anything without
// the executable bit, and the scripts live in a subdirectory the cloned repo
// does not have.
func iWriteExecutableFileToRepoInInstance(ctx context.Context, relFilePath, groupRepo, instanceName string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	repoDir := filepath.Join(s.workspaceRoot, instanceName, filepath.FromSlash(groupRepo))
	dst := filepath.Join(repoDir, filepath.FromSlash(relFilePath))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return ctx, fmt.Errorf("creating %s: %w", filepath.Dir(dst), err)
	}
	if err := os.WriteFile(dst, []byte(body.Content), 0o755); err != nil {
		return ctx, fmt.Errorf("writing %s: %w", dst, err)
	}
	return ctx, nil
}

// noNiwaTempFilesRemain scans the scenario's scoped TMPDIR for wrapper
// leftovers. TMPDIR is set to s.tmpDir in buildEnv, so the wrapper's
// `mktemp` creates files there; its `rm -f` should clean them up. Any
// remaining entry in s.tmpDir after the wrapped command ran indicates a
// missing or failed cleanup in the wrapper.
// aForeignDirectoryExistsAtInstancePath creates an empty directory at
// workspaceRoot/name without a .niwa/instance.json, simulating a leftover or
// foreign directory that blocks the numbered instance slot.
func aForeignDirectoryExistsAtInstancePath(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.workspaceRoot, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ctx, fmt.Errorf("creating foreign directory %s: %w", dir, err)
	}
	return ctx, nil
}

// anInterruptedCreateLeftDirectory builds what a create killed partway leaves
// under the root: the directory with the instance .gitignore create writes
// first, a group directory, and no .niwa/instance.json.
func anInterruptedCreateLeftDirectory(ctx context.Context, name string) (context.Context, error) {
	ctx, err := aForeignDirectoryExistsAtInstancePath(ctx, filepath.Join(name, "tools"))
	if err != nil {
		return ctx, err
	}
	// "*.local*" is instanceGitignorePattern in internal/workspace/gitignore.go,
	// the line the refusal's interrupted-create hint looks for; keep them equal.
	gitignore := filepath.Join(getState(ctx).workspaceRoot, name, ".gitignore")
	if err := os.WriteFile(gitignore, []byte("*.local*\n"), 0o644); err != nil {
		return ctx, fmt.Errorf("writing %s: %w", gitignore, err)
	}
	return ctx, nil
}

func noNiwaTempFilesRemain(ctx context.Context) error {
	s := getState(ctx)
	entries, err := os.ReadDir(s.tmpDir)
	if err != nil {
		return fmt.Errorf("scanning %s: %w", s.tmpDir, err)
	}
	if len(entries) == 0 {
		return nil
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return fmt.Errorf("expected %s to be empty after wrapped run; found %d leftover(s): %v", s.tmpDir, len(entries), names)
}

// --- File assertion steps ---

// theFileExistsInInstance verifies that a file exists at relPath within the
// named instance directory.
func theFileExistsInInstance(ctx context.Context, relPath, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, instance, relPath)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return fmt.Errorf("expected file %q to exist in instance %q", relPath, instance)
	} else if err != nil {
		return fmt.Errorf("stat %q: %w", path, err)
	}
	return nil
}

// theFileInInstanceContains verifies that the file at relPath within the named
// instance contains text.
func theFileInInstanceContains(ctx context.Context, relPath, instance, text string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, instance, relPath)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %q in instance %q: %w", relPath, instance, err)
	}
	if !strings.Contains(string(data), text) {
		return fmt.Errorf("file %q does not contain %q\ncontent:\n%s", path, text, string(data))
	}
	return nil
}

// theFileDoesNotExistInInstance verifies that a file does not exist at relPath
// within the named instance directory.
func theFileDoesNotExistInInstance(ctx context.Context, relPath, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, instance, relPath)
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("expected file %q to not exist in instance %q, but it does", relPath, instance)
	}
	return nil
}

// theFileInInstanceDoesNotContain verifies the file at relPath does not contain text.
func theFileInInstanceDoesNotContain(ctx context.Context, relPath, instance, text string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, instance, relPath)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil // absent file trivially does not contain the text
	}
	if err != nil {
		return fmt.Errorf("reading %q in instance %q: %w", relPath, instance, err)
	}
	if strings.Contains(string(data), text) {
		return fmt.Errorf("file %q should not contain %q\ncontent:\n%s", path, text, string(data))
	}
	return nil
}

// --- Claude integration steps ---

// claudeIsAvailable skips the scenario with a reason (it is in the exemptions
// table) under CI, where it never runs, and on a machine with no claude CLI.
// make test-functional-claude-integration turns either skip into a failure.
//
// It doesn't check that the CLI can authenticate: a developer signed in to
// claude needs no API key, and a CLI with neither a login nor a key gives no
// answer, which fails the scenario's first output check.
func claudeIsAvailable(ctx context.Context) (context.Context, error) {
	if runningInCI() {
		return ctx, skipBecause("the live Claude scenario is hand-run, never in CI")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		return ctx, skipBecause("claude is not on PATH")
	}
	return ctx, nil
}

// runningInCI reports whether the suite is executing under a CI system.
// GitHub Actions sets GITHUB_ACTIONS; CI is the broader convention most
// runners honor.
func runningInCI() bool {
	return os.Getenv("GITHUB_ACTIONS") != "" || os.Getenv("CI") != ""
}

// iRunClaudePFromInstanceRoot runs claude -p with the given prompt from the
// named instance's workspace root and records output into state.
func iRunClaudePFromInstanceRoot(ctx context.Context, instance string, prompt *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	cwd := filepath.Join(s.workspaceRoot, instance)
	return ctx, runClaudeP(s, cwd, strings.TrimSpace(prompt.Content))
}

// iRunClaudePFromRepoInInstance runs claude -p with the given prompt from
// groupRepo (e.g. "tools/myapp") inside the named instance.
func iRunClaudePFromRepoInInstance(ctx context.Context, groupRepo, instance string, prompt *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	cwd := filepath.Join(s.workspaceRoot, instance, groupRepo)
	return ctx, runClaudeP(s, cwd, strings.TrimSpace(prompt.Content))
}

// runClaudeP executes claude -p <prompt> in cwd with a sandboxed environment.
// stdout is stored lowercased so callers can assert "yes"/"no" without caring
// about capitalisation. The scenario's "claude is available" gate has already
// skipped it when claude is missing, so a lookup failure here is an error.
func runClaudeP(s *testState, cwd, prompt string) error {
	claudeBin, err := exec.LookPath("claude")
	if err != nil {
		return fmt.Errorf("claude is not on PATH: %w", err)
	}
	var env []string
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		// A key is provided: run in the sandboxed environment and
		// authenticate the claude CLI through the key.
		env = append(s.buildEnv(), "ANTHROPIC_API_KEY="+key)
	} else {
		// No key: use the developer's real environment so
		// claude authenticates through their existing login session, which the
		// sandboxed HOME/XDG_CONFIG_HOME would otherwise hide. Only the claude
		// invocation runs unsandboxed; niwa state was already materialized
		// under the sandbox HOME in earlier steps.
		env = os.Environ()
	}
	cmd := exec.Command(claudeBin, "-p", prompt)
	cmd.Dir = cwd
	cmd.Env = env
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	s.stdout = strings.ToLower(stdout.String())
	s.stderr = stderr.String()
	s.shellPwd = ""
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			s.exitCode = exitErr.ExitCode()
			return nil
		}
		return fmt.Errorf("claude -p failed: %w\nstderr: %s", runErr, s.stderr)
	}
	s.exitCode = 0
	return nil
}

// lookupJSONKey parses the JSON file at path and walks a dotted key path
// ("permissions.defaultMode"). It returns the value and whether every segment
// was present. A file that is missing or doesn't parse is an error, so a "no
// key" assertion can't pass on an unreadable document. So is an intermediate
// segment that is present but isn't an object: "permissions": "bypassPermissions" is a
// malformed document, not one without a mode. The path splits on ".", so a key
// that itself contains a dot can't be addressed.
func lookupJSONKey(path, dottedKey string) (value any, found bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", path, err)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, false, fmt.Errorf("parsing %s as JSON: %w\n%s", path, err, data)
	}
	cur := doc
	walked := ""
	for _, seg := range strings.Split(dottedKey, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			where := "the document root"
			if walked != "" {
				where = fmt.Sprintf("%q", walked)
			}
			return nil, false, fmt.Errorf("%s: %s is %v, not an object, so %q can't be looked up", path, where, cur, dottedKey)
		}
		cur, ok = obj[seg]
		if !ok {
			return nil, false, nil
		}
		walked = strings.TrimPrefix(walked+"."+seg, ".")
	}
	return cur, true, nil
}
