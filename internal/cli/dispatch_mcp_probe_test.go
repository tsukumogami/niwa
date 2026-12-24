package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
)

// probeSpec is Codex's launch spec, so the runner is exercised with the
// grant and listing arguments a real dispatch passes.
func probeSpec(t *testing.T) agentplan.LaunchSpec {
	t.Helper()
	spec, ok := agentplan.For(agent.AgentCodex).LaunchSpec()
	if !ok || len(spec.MCPListArgs) == 0 {
		t.Fatalf("codex declares no listing arguments")
	}
	return spec
}

// fakeProbeAgent puts an agent named binary on PATH whose body is the given
// shell script, and returns the directory it lives in.
func fakeProbeAgent(t *testing.T, binary, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, binary), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// The runner returns the enabled servers only, and runs the agent in the
// worker's directory with the worker's environment and the workdir grant.
func TestListAgentMCPServers_EnabledNamesWithWorkerArgs(t *testing.T) {
	spec := probeSpec(t)
	seen := filepath.Join(t.TempDir(), "seen")
	fakeProbeAgent(t, spec.Binary, `pwd > "`+seen+`.dir"
printf '%s\n' "$@" > "`+seen+`.args"
printf '%s' "$PROBE_MARK" > "`+seen+`.env"
echo '[{"name":"a","enabled":true,"command":"x"},{"name":"b","enabled":false},{"name":"c","enabled":true}]'
`)
	dir := t.TempDir()
	names, err := listAgentMCPServers(context.Background(), spec, dir, append(os.Environ(), "PROBE_MARK=worker-env"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names, []string{"a", "c"}) {
		t.Errorf("names = %q, want the enabled a and c", names)
	}
	gotDir, _ := os.ReadFile(seen + ".dir")
	wantDir, _ := filepath.EvalSymlinks(dir)
	if strings.TrimSpace(string(gotDir)) != wantDir {
		t.Errorf("ran in %q, want the worker's directory %q", gotDir, wantDir)
	}
	args, _ := os.ReadFile(seen + ".args")
	want := strings.Join(append(formatWorkdirGrant(spec, dir), spec.MCPListArgs...), "\n") + "\n"
	if string(args) != want {
		t.Errorf("args = %q, want the grant then the listing arguments %q", args, want)
	}
	if env, _ := os.ReadFile(seen + ".env"); string(env) != "worker-env" {
		t.Errorf("the listing saw PROBE_MARK=%q, want the worker's environment", env)
	}
}

// The listing can't read input or reach a terminal, so it can't prompt.
func TestListAgentMCPServers_NoInputNoTerminal(t *testing.T) {
	spec := probeSpec(t)
	fakeProbeAgent(t, spec.Binary, `if read line; then echo '[{"name":"stdin","enabled":true}]'; exit 0; fi
if (: </dev/tty) 2>/dev/null; then echo '[{"name":"tty","enabled":true}]'; exit 0; fi
echo '[]'
`)
	names, err := listAgentMCPServers(context.Background(), spec, t.TempDir(), os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 0 {
		t.Errorf("the listing read input or opened a terminal: %q", names)
	}
}

// Every failure is an error, and no error quotes what the listing printed on
// either stream: the output can carry server commands and env values, and
// the error stream quotes configuration lines.
func TestListAgentMCPServers_FailuresQuoteNothing(t *testing.T) {
	spec := probeSpec(t)
	const secret = "sk-probe-secret-value"
	cases := map[string]string{
		"non-zero exit":   "echo '" + secret + "' >&2\necho '[{\"name\":\"" + secret + "\",\"enabled\":true}]'\nexit 3\n",
		"not JSON":        "echo 'command = \"" + secret + "\"'\n",
		"no enabled":      "echo '[{\"name\":\"a\",\"env\":{\"K\":\"" + secret + "\"}}]'\n",
		"no name":         "echo '[{\"enabled\":true,\"command\":\"" + secret + "\"}]'\n",
		"not a list":      "echo '{\"name\":\"" + secret + "\"}'\n",
		"too much output": "head -c " + "5000000" + " /dev/zero | tr '\\0' 'a'\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			fakeProbeAgent(t, spec.Binary, body)
			names, err := listAgentMCPServers(context.Background(), spec, t.TempDir(), os.Environ())
			if err == nil {
				t.Fatalf("no error; names %q", names)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error %q quotes what the listing printed", err)
			}
		})
	}
}

// A listing that hangs is cut off at the timeout.
func TestListAgentMCPServers_Timeout(t *testing.T) {
	spec := probeSpec(t)
	fakeProbeAgent(t, spec.Binary, "sleep 30\n")
	prev := mcpProbeTimeout
	mcpProbeTimeout = 200 * time.Millisecond
	t.Cleanup(func() { mcpProbeTimeout = prev })
	start := time.Now()
	_, err := listAgentMCPServers(context.Background(), spec, t.TempDir(), os.Environ())
	if err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("the timed-out listing took %s to give up", elapsed)
	}
}

// No binary, or an agent that declares no listing, is an error.
func TestListAgentMCPServers_CantAsk(t *testing.T) {
	spec := probeSpec(t)
	t.Setenv("PATH", t.TempDir())
	if _, err := listAgentMCPServers(context.Background(), spec, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "not found in PATH") {
		t.Errorf("err = %v, want the missing binary", err)
	}
	spec.MCPListArgs = nil
	if _, err := listAgentMCPServers(context.Background(), spec, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "declares no way to list") {
		t.Errorf("err = %v, want the missing declaration", err)
	}
}

// A capped Codex dispatch is refused when codex isn't on PATH, and when its
// configuration doesn't load.
func TestDispatchMCPShare_CodexProbeFailureRefused(t *testing.T) {
	cases := map[string]func(t *testing.T){
		"no codex": func(t *testing.T) {
			// PATH as the test binary started, less every directory holding
			// a codex, so the rest of the dispatch finds what it needs, and with
			// the suite's gh still ahead of any other.
			dirs := []string{ghStubDir}
			for _, d := range filepath.SplitList(preStubPath) {
				if _, err := os.Stat(filepath.Join(d, "codex")); err != nil {
					dirs = append(dirs, d)
				}
			}
			t.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
		},
		"config doesn't load": func(t *testing.T) {
			fakeCodexListing(t, "")
			fakeProbeAgent(t, "codex", "echo 'bad config line' >&2\nexit 1\n")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			resetParentFrom(t)
			plainTerminalEnv(t)
			_, f := authorityWorkspace(t, twoServerWorkspace, "")
			useCodex(t)
			approveBoth(t)
			setup(t)
			prev := dispatchListMCPServers
			dispatchListMCPServers = listAgentMCPServers
			t.Cleanup(func() { dispatchListMCPServers = prev })
			var pass []string
			captureLaunchPassthrough(f, &pass)
			dispatchMCPServers = []string{"s1", "s2"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			requireCodexCapRefusal(t, f, nil, stderr, err)
			if err != nil && name == "no codex" && !strings.Contains(err.Error(), "codex binary not found in PATH") {
				t.Errorf("refusal %q does not say codex isn't on PATH", err)
			}
			if err != nil && strings.Contains(err.Error(), "bad config line") {
				t.Errorf("refusal %q quotes codex's error stream", err)
			}
		})
	}
}

// Run against a real codex, when one is installed, the listing writes no
// configuration: the trust grant it carries is per invocation, so neither
// the config.toml under CODEX_HOME nor the instance's project configuration
// changes, and no new configuration file appears in either place.
func TestListAgentMCPServers_RealCodexWritesNoConfig(t *testing.T) {
	t.Setenv("PATH", ghStubDir+string(os.PathListSeparator)+preStubPath)
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex is not installed")
	}
	spec := probeSpec(t)
	home := t.TempDir()
	instance := t.TempDir()
	if err := os.MkdirAll(filepath.Join(instance, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	homeConfig := filepath.Join(home, "config.toml")
	projectConfig := filepath.Join(instance, ".codex", "config.toml")
	writeFile := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(homeConfig, "[mcp_servers.from_home]\ncommand = \"true\"\n\n[mcp_servers.home_off]\ncommand = \"true\"\nenabled = false\n")
	writeFile(projectConfig, "[mcp_servers.from_project]\ncommand = \"true\"\n")
	configFiles := func() map[string][]byte {
		t.Helper()
		out := map[string][]byte{}
		for _, root := range []string{home, instance} {
			_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".toml") {
					b, _ := os.ReadFile(path)
					out[path] = b
				}
				return nil
			})
		}
		return out
	}
	before := configFiles()

	env := append(os.Environ(), "CODEX_HOME="+home, "HOME="+t.TempDir())
	names, err := listAgentMCPServers(context.Background(), spec, instance, env)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names, []string{"from_home", "from_project"}) && !reflect.DeepEqual(names, []string{"from_project", "from_home"}) {
		t.Errorf("names = %q, want both layers' enabled servers", names)
	}
	after := configFiles()
	if len(after) != len(before) {
		t.Errorf("configuration files before %d, after %d", len(before), len(after))
	}
	for path, b := range before {
		if !bytes.Equal(after[path], b) {
			t.Errorf("the listing changed %s", path)
		}
	}
}
