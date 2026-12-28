package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/mirror"
)

// A capped share is enforced through the launch settings document, and an
// agent with no settings flag (Codex) gets none. The instance state lists the
// servers niwa generated, but the worker also loads the servers its own
// configuration defines (the developer's config.toml under CODEX_HOME, and
// any other layer the agent reads), which niwa never approved and the state
// doesn't list. So a capped dispatch of such an agent asks the agent itself
// which servers the worker would load, and refuses when any enabled one is
// outside the share.
//
// The listing is the agent's own merge rather than a decode of one file:
// the agent reads more than one layer, and dispatch_env can change the
// variable that says where the developer's layer lives, so only the agent
// started with the worker's environment, directory and grant gives the set
// the worker sees. Whatever goes wrong with it (no binary, a config that
// doesn't load, a timeout, output that doesn't parse) refuses the dispatch.

// mcpProbeTimeout bounds the listing. It reads configuration and starts no
// server, so it normally finishes in well under a second. A variable so a
// test can shorten it.
var mcpProbeTimeout = 30 * time.Second

const (
	// mcpProbeWaitDelay bounds the wait for the listing's output once the
	// listing has been stopped and its process group with it. Only a process
	// that left the group can still hold the output then.
	mcpProbeWaitDelay = 2 * time.Second

	// maxMCPProbeOutputBytes caps the listing's output, which is held in
	// memory only.
	maxMCPProbeOutputBytes = 4 << 20
)

// probedMCPServer is the one part of a listed server niwa reads. Every other
// field the agent prints (the command, its arguments, env values, headers)
// can carry a credential, so it is never decoded, kept, logged or quoted.
type probedMCPServer struct {
	Name    string `json:"name"`
	Enabled *bool  `json:"enabled"`
}

// errMCPProbeOutputTooLarge is the listing printing more than
// maxMCPProbeOutputBytes.
var errMCPProbeOutputTooLarge = errors.New("output too large")

// cappedBuffer keeps at most max bytes and fails the write that would pass
// it, which ends the copy from the child's stdout.
type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.max {
		return 0, errMCPProbeOutputTooLarge
	}
	return b.buf.Write(p)
}

// dispatchListMCPServers returns the enabled tool servers a worker of spec
// started in dir with env would load. It is a package variable so dispatch
// tests run without the agent installed.
var dispatchListMCPServers = listAgentMCPServers

// listAgentMCPServers runs the agent's listing (spec.MCPListArgs after the
// workdir grant) in dir with env, and returns the names of the enabled
// servers. An error never quotes the listing's output or its stderr: the
// output can carry server commands and env values, and the agent's error
// stream quotes lines of the configuration it failed to load.
//
// When ctx is done or the listing's time is up, a listing still running is
// stopped with its whole process group, and this returns once the group is
// gone, or has been sent SIGKILL and waited for as long as
// mirror.StopProcessGroup waits. A helper left by a listing that ended by
// itself isn't signalled.
func listAgentMCPServers(ctx context.Context, spec agentplan.LaunchSpec, dir string, env []string) ([]string, error) {
	if len(spec.MCPListArgs) == 0 {
		return nil, fmt.Errorf("%s declares no way to list the tool servers its configuration defines", spec.Binary)
	}
	// The same lookup the launch makes, so the binary asked is the one that
	// would run.
	bin, err := exec.LookPath(spec.Binary)
	if err != nil {
		return nil, fmt.Errorf("%s binary not found in PATH", spec.Binary)
	}
	args := append(formatWorkdirGrant(spec, dir), spec.MCPListArgs...)

	ctx, cancel := context.WithTimeout(ctx, mcpProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	// A nil Stdin reads from the null device, and Setsid leaves the listing
	// with no controlling terminal, so it can't prompt anyone. A nil Stderr
	// discards the error stream, which quotes configuration lines.
	cmd.Stdin = nil
	cmd.Stderr = nil
	out := &cappedBuffer{max: maxMCPProbeOutputBytes}
	cmd.Stdout = out
	// Setsid also makes the listing's pid its process group id.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return mirror.StopProcessGroup(cmd.Process.Pid) }
	cmd.WaitDelay = mcpProbeWaitDelay

	runErr := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("%s %s did not finish within %s", spec.Binary, strings.Join(spec.MCPListArgs, " "), mcpProbeTimeout)
	case errors.Is(runErr, errMCPProbeOutputTooLarge):
		return nil, fmt.Errorf("%s %s printed more than %d bytes", spec.Binary, strings.Join(spec.MCPListArgs, " "), maxMCPProbeOutputBytes)
	case runErr != nil:
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return nil, fmt.Errorf("%s %s exited with status %d, so its configuration didn't load", spec.Binary, strings.Join(spec.MCPListArgs, " "), exitErr.ExitCode())
		}
		return nil, fmt.Errorf("%s %s could not run", spec.Binary, strings.Join(spec.MCPListArgs, " "))
	}

	var listed []probedMCPServer
	if err := json.Unmarshal(out.buf.Bytes(), &listed); err != nil {
		return nil, fmt.Errorf("%s %s printed something other than a JSON list of servers", spec.Binary, strings.Join(spec.MCPListArgs, " "))
	}
	names := make([]string, 0, len(listed))
	for i, s := range listed {
		if s.Name == "" || s.Enabled == nil {
			return nil, fmt.Errorf("%s %s listed a server (entry %d) with no name or no enabled field", spec.Binary, strings.Join(spec.MCPListArgs, " "), i+1)
		}
		if *s.Enabled {
			names = append(names, s.Name)
		}
	}
	return names, nil
}

// outsideShare returns the names the record's share doesn't hold, in order.
func outsideShare(names []string, rec authority.Record) []string {
	in := map[string]bool{}
	for _, n := range rec.MCPServers {
		in[n] = true
	}
	var out []string
	for _, n := range names {
		if !in[n] {
			out = append(out, n)
		}
	}
	return out
}

// mcpProbeFailedError refuses a capped dispatch whose worker's tool servers
// couldn't be listed. It names the cap and why the listing failed, never
// anything the listing printed.
func mcpProbeFailedError(ag agent.Agent, probeErr error, rec authority.Record) error {
	return fmt.Errorf("niwa: error: this dispatch's share caps its tool servers (%s from %s), and the %s launch has no settings document to disable a server in, so niwa asks %s which servers the worker's own configuration defines; that failed (%v), so the capped dispatch is refused",
		authority.MCPServersText(rec), rec.MCPServersSource, ag, ag, probeErr)
}

// agentConfigWithheldError refuses a capped dispatch when the worker's own
// agent configuration defines enabled servers the share doesn't hold. It
// names each server and says where it came from, so the developer knows
// which configuration to look in.
func agentConfigWithheldError(ag agent.Agent, withheld []string, rec authority.Record) error {
	quoted := make([]string, len(withheld))
	for i, name := range withheld {
		quoted[i] = launchplan.QuoteDroppedName(name)
	}
	return fmt.Errorf("niwa: error: this dispatch's share caps its tool servers (%s from %s), but the worker's own %s configuration enables %s, which the share doesn't hold, and the %s launch has no settings document to disable them (set enabled = false on them there, for Codex in config.toml under CODEX_HOME or ~/.codex); the capped dispatch is refused",
		authority.MCPServersText(rec), rec.MCPServersSource, ag, strings.Join(quoted, ", "), ag)
}

// checkNoSettingsMCPCap holds a capped dispatch of an agent with no settings
// flag to its share. The instance's approved servers come first, since the
// state lists them and their refusal names the share's cap alone; then the
// agent is asked which servers the worker would load, and every enabled one
// must be in the share.
func checkNoSettingsMCPCap(ctx context.Context, spec agentplan.LaunchSpec, ag agent.Agent, dir string, env, approved []string, rec authority.Record) error {
	if _, withheld := shareMCPApproval(approved, rec); len(withheld) > 0 {
		return noSettingsWithheldError(ag, withheld, rec)
	}
	names, err := dispatchListMCPServers(ctx, spec, dir, env)
	if err != nil {
		return mcpProbeFailedError(ag, err, rec)
	}
	if outside := outsideShare(names, rec); len(outside) > 0 {
		return agentConfigWithheldError(ag, outside, rec)
	}
	return nil
}
