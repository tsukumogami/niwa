package removalpass

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ResolveHookSecrets is the resolution a removal command's secrets list goes
// through. Tests replace it to point the resolver at stand-in providers.
var ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
	return workspace.ResolveHookSecrets(ctx, req)
}

// hookSecretsRequest is the request for names in the workspace at
// workspaceRoot whose config is cfg, bounded by bound: the personal config
// directory and the registered config source, found the way apply finds them.
func hookSecretsRequest(workspaceRoot string, cfg *config.WorkspaceConfig, names []string, bound time.Duration) workspace.HookSecretsRequest {
	req := workspace.HookSecretsRequest{
		Names:         names,
		Config:        cfg,
		WorkspaceRoot: workspaceRoot,
		Timeout:       bound,
	}
	if gc, err := config.LoadGlobalConfig(); err == nil {
		if dir, err := config.GlobalConfigDir(); err == nil {
			req.GlobalConfigDir = dir
		}
		if url, err := RegisteredConfigSourceURL(workspaceRoot, cfg, gc); err == nil {
			req.ConfigSourceURL = url
		}
	}
	return req
}

// hookSecretsBound is how long resolving a command's secrets may take: the
// resolver's own bound, or less when the time left for the run is shorter.
// It never takes more than half of what is left, so the command keeps time
// to run.
func hookSecretsBound(left time.Duration) time.Duration {
	bound := workspace.DefaultHookSecretsTimeout
	if half := left / 2; half < bound {
		bound = half
	}
	return max(bound, time.Millisecond)
}

// stepSecrets is one removal step's resolved secrets. They are resolved once,
// on the first run that needs them, and every later run in the step reuses
// them, so a reap of many sessions asks each provider once.
type stepSecrets struct {
	done    bool
	secrets *workspace.HookSecrets
}

// get resolves names once and returns the result. what names the table for
// the warning line ("on-reap", "before_remove"); warn prints that line, once,
// when a name didn't resolve. The line names keys and why, never a value.
func (s *stepSecrets) get(ctx context.Context, workspaceRoot string, cfg *config.WorkspaceConfig, names []string, left time.Duration, what string, warn func(string)) *workspace.HookSecrets {
	if len(names) == 0 || cfg == nil {
		return nil
	}
	if s.done {
		return s.secrets
	}
	if left <= 0 {
		// No time to resolve: the run that asked is skipped for the same
		// reason, and a later run asks again.
		return nil
	}
	s.done = true
	s.secrets = ResolveHookSecrets(ctx, hookSecretsRequest(workspaceRoot, cfg, names, hookSecretsBound(left)))
	if s.secrets != nil && len(s.secrets.Missing) > 0 {
		line := fmt.Sprintf("niwa: warning: %s: no value for %s from the workspace's secrets", what, strings.Join(s.secrets.Missing, ", "))
		if s.secrets.Problem != "" {
			line += " (" + ScrubOnReapText(s.secrets.Problem, 400) + ")"
		}
		line += "; the command runs without them"
		warn(line)
	}
	return s.secrets
}

// redactor returns the secrets' Redact, or nil with no secrets.
func secretsRedactor(h *workspace.HookSecrets) func(string) string {
	if h == nil || h.Resolved() == 0 {
		return nil
	}
	return h.Redact
}

// withSecrets is env with each resolved secret appended, skipping a name env
// already sets. Values go only into the process environment built here.
func withSecrets(env []string, h *workspace.HookSecrets, names []string) []string {
	if h == nil {
		return env
	}
	set := make(map[string]bool, len(env))
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			set[kv[:i]] = true
		}
	}
	for _, kv := range h.Env(names) {
		name := kv[:strings.IndexByte(kv, '=')]
		if set[name] {
			continue
		}
		set[name] = true
		env = append(env, kv)
	}
	return env
}
