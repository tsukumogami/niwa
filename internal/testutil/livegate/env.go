package livegate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/sandboxbin"
)

// Env is a started process's whole environment: a closed set of names and
// values the run chose.
type Env map[string]string

// List renders the environment as sorted KEY=value pairs, for exec.Cmd.Env.
func (e Env) List() []string {
	out := make([]string, 0, len(e))
	for k, v := range e {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// copiedVars are the only variables taken from the test process's own
// environment. Each is copied only when set.
var copiedVars = []string{"LANG", "LC_ALL", "TERM", "USER", "LOGNAME"}

// systemPath follows the run's bin directory on every started process's PATH.
const systemPath = "/usr/bin:/bin:/usr/sbin:/sbin"

// EnvOptions are the test-owned values the allowlist carries besides the
// temp-root paths.
type EnvOptions struct {
	// BaseURL is the model stand-in's URL, set as ANTHROPIC_BASE_URL.
	BaseURL string
	// Token is the run's fake credential, set as ANTHROPIC_AUTH_TOKEN.
	Token string
	// Proxy is the recorder's URL, set as HTTP_PROXY and HTTPS_PROXY.
	Proxy string
	// Live holds NIWA_WATCH_LIVE_* variables the gate's own stubs read.
	// Any other name is refused.
	Live map[string]string
	// Credential, in the real-model mode only, names the one variable passed
	// through from the snapshot by name: ANTHROPIC_API_KEY or
	// CLAUDE_CODE_OAUTH_TOKEN. It can't be combined with BaseURL or Token.
	Credential string
}

// BuildEnv returns the closed allowlist for a process started under root:
// every path-valued variable inside the root, a PATH that BuildPath made, the
// stand-in's URL and fake token, the recorder as proxy, and LANG, LC_ALL,
// TERM, USER and LOGNAME copied from snapshot (the test process's environment
// as KEY=value pairs). In the real-model mode opts.Credential's variable is
// copied from snapshot too, and no stand-in URL or fake token is set. Nothing
// else from snapshot is passed, and no error carries a value from it.
func BuildEnv(root Root, snapshot []string, opts EnvOptions) (Env, error) {
	env := Env{
		"HOME":               root.Home(),
		"TMPDIR":             root.Tmp(),
		"CLAUDE_CONFIG_DIR":  root.Config(),
		"CLAUDE_CODE_TMPDIR": root.ClaudeTmp(),
		"XDG_CONFIG_HOME":    filepath.Join(root.XDG(), "config"),
		"XDG_CACHE_HOME":     filepath.Join(root.XDG(), "cache"),
		"XDG_DATA_HOME":      filepath.Join(root.XDG(), "data"),
		"XDG_STATE_HOME":     filepath.Join(root.XDG(), "state"),
		"XDG_RUNTIME_DIR":    filepath.Join(root.XDG(), "run"),
		"PATH":               root.Bin() + ":" + systemPath,

		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"NO_PROXY": "127.0.0.1,localhost,::1",
	}
	if opts.BaseURL != "" {
		env["ANTHROPIC_BASE_URL"] = opts.BaseURL
	}
	if opts.Token != "" {
		env["ANTHROPIC_AUTH_TOKEN"] = opts.Token
	}
	if opts.Proxy != "" {
		env["HTTP_PROXY"] = opts.Proxy
		env["HTTPS_PROXY"] = opts.Proxy
	}
	if opts.Credential != "" && (opts.BaseURL != "" || opts.Token != "") {
		return nil, fmt.Errorf("live gate environment: the real-model credential can't be combined with the stand-in's URL or token")
	}
	for k, v := range opts.Live {
		if !strings.HasPrefix(k, "NIWA_WATCH_LIVE_") {
			return nil, fmt.Errorf("live gate environment: %s is not a NIWA_WATCH_LIVE_* variable", k)
		}
		env[k] = v
	}
	from := map[string]string{}
	for _, kv := range snapshot {
		if k, v, ok := strings.Cut(kv, "="); ok {
			from[k] = v
		}
	}
	for _, k := range copiedVars {
		if v, ok := from[k]; ok {
			env[k] = v
		}
	}
	if opts.Credential != "" {
		allowed := false
		for _, c := range RealModelCredentials {
			allowed = allowed || opts.Credential == c
		}
		if !allowed {
			return nil, fmt.Errorf("live gate environment: %s isn't a credential the real-model mode passes", opts.Credential)
		}
		if from[opts.Credential] == "" {
			return nil, fmt.Errorf("inconclusive: live gate environment: %s is empty or unset", opts.Credential)
		}
		env[opts.Credential] = from[opts.Credential]
	}
	for _, d := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"} {
		if err := os.MkdirAll(env[d], 0o700); err != nil {
			return nil, fmt.Errorf("live gate environment: %w", err)
		}
	}
	return env, nil
}

// sandboxBinaries are the Linux OS sandbox's binaries, which BuildPath links
// whenever the test process's PATH has them.
var sandboxBinaries = []string{"bwrap", "socat"}

// BuildPath fills root's bin directory with links to the named binaries,
// found with exec.LookPath on the test process's PATH, so a started process
// reaches those and nothing else from their directories. Call it before the
// process environment is reduced.
//
// It also links bwrap and socat when the test process's PATH has them,
// resolved as niwa's sandbox resolves them (sandboxbin.Resolve), so a session
// the gate starts runs the bwrap `niwa setup-sandbox` covered rather than
// whichever one the system directories after the bin directory hold, such as
// a distro /usr/bin/bwrap the AppArmor profile doesn't cover. A host without
// them gets no link; the session's own sandbox check reports that.
func BuildPath(root Root, names ...string) error {
	linked := map[string]bool{}
	for _, name := range names {
		linked[name] = true
		p, err := exec.LookPath(name)
		if err != nil {
			return fmt.Errorf("finding %s for the run's PATH: %w", name, err)
		}
		if p, err = filepath.Abs(p); err != nil {
			return fmt.Errorf("finding %s for the run's PATH: %w", name, err)
		}
		if err := os.Symlink(p, filepath.Join(root.Bin(), name)); err != nil {
			return fmt.Errorf("linking %s into the run's PATH: %w", name, err)
		}
	}
	for _, name := range sandboxBinaries {
		if linked[name] {
			continue
		}
		p, err := sandboxbin.Resolve(name, exec.LookPath)
		if err != nil {
			continue // not on this host
		}
		if err := os.Symlink(p, filepath.Join(root.Bin(), name)); err != nil {
			return fmt.Errorf("linking %s into the run's PATH: %w", name, err)
		}
	}
	return nil
}

// Snapshot returns the test process's environment. It is the one call to
// os.Environ() in the live gates; everything a started process gets is built
// from it by BuildEnv's allowlist.
func Snapshot() []string {
	return os.Environ()
}

// ReduceProcessEnv replaces the test process's environment with env and
// returns the step that puts snapshot back. Production paths that copy the
// process environment, or read HOME and CLAUDE_CONFIG_DIR at call time, then
// see only the run's values.
func ReduceProcessEnv(env Env, snapshot []string) (restore func() error, err error) {
	restore = func() error { return setProcessEnv(snapshot) }
	os.Clearenv()
	for k, v := range env {
		if err := os.Setenv(k, v); err != nil {
			_ = restore()
			return nil, fmt.Errorf("reducing the process environment: %w", err)
		}
	}
	return restore, nil
}

func setProcessEnv(pairs []string) error {
	os.Clearenv()
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if err := os.Setenv(k, v); err != nil {
			return fmt.Errorf("restoring the process environment: %w", err)
		}
	}
	return nil
}
