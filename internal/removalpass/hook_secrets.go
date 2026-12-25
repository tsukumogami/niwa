package removalpass

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	// The personal config wins over the workspace's, so it is looked for even
	// when niwa's own configuration file can't be loaded.
	req.GlobalConfigDir, req.GlobalConfigErr = personalConfigDir(workspaceRoot)
	if gc, err := config.LoadGlobalConfig(); err == nil {
		if url, err := RegisteredConfigSourceURL(workspaceRoot, cfg, gc); err == nil {
			req.ConfigSourceURL = url
		}
	}
	return req
}

// personalConfigDir is the personal config directory the workspace at
// workspaceRoot uses, "" for one made with --skip-global. A workspace with no
// state file never chose that. When its state can't be read, niwa can't tell,
// and that is the error.
func personalConfigDir(workspaceRoot string) (string, error) {
	state, err := workspace.LoadState(workspaceRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("reading the workspace's state: %w", config.PathLast(err))
	}
	skip := err == nil && state.SkipGlobal
	dir, err := config.GlobalConfigDir()
	if err != nil && !skip {
		return "", err
	}
	return workspace.PersonalConfigDir(dir, skip), nil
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
	// required says the command isn't started without every listed value. The
	// caller then reports what is missing itself (missingReason), and get
	// prints only what went wrong, if anything did, and no line saying the
	// command runs without it.
	required bool
	done     bool
	secrets  *workspace.HookSecrets
}

// get resolves names once and returns the result. what names the table for
// the warning lines ("on-reap", "before_remove"); warn prints them, once: one
// for each vault project whose stored values were used in its place, and one
// when a name didn't resolve. That one names the keys and why; when they are
// required it says only what niwa ran into, if anything, since missingReason
// has the rest. No line holds a value.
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
	if s.secrets == nil {
		return nil
	}
	for _, stale := range s.secrets.Stale {
		warn(fmt.Sprintf("niwa: warning: %s: %s", what, ScrubOnReapText(stale, maxStaleNoticeBytes)))
	}
	if len(s.secrets.Missing) > 0 && s.required && s.secrets.Problem != "" {
		// The kept line's reason holds fixed words only, so what niwa ran
		// into, such as the file it couldn't read, gets a line of its own.
		warn(fmt.Sprintf("niwa: warning: %s: %s", what, ScrubOnReapText(s.secrets.Problem, 400)))
	}
	if len(s.secrets.Missing) > 0 && !s.required {
		why := s.secrets.MissingCauses()
		if s.secrets.Problem != "" {
			why += "; " + ScrubOnReapText(s.secrets.Problem, 400)
		}
		warn(fmt.Sprintf("niwa: warning: %s: no value for %s from the workspace's secrets (%s); the command runs without them",
			what, strings.Join(s.secrets.Missing, ", "), why))
	}
	return s.secrets
}

// maxStaleNoticeBytes bounds one line about stored values. It holds the
// longest line the notice's own field limits allow in practice.
const maxStaleNoticeBytes = 1200

// missingReason is why [session.before_remove], which needs every listed
// value, isn't started, or empty when it has them all or none was resolved
// yet. Every part is niwa's own words or a listed name, which config load
// checked against the name pattern.
func (s *stepSecrets) missingReason() string {
	if !s.done || s.secrets == nil || len(s.secrets.Missing) == 0 {
		return ""
	}
	return fmt.Sprintf("[session.before_remove] was not started: its secrets list names keys with no value: %s. "+
		"Either store a value (`niwa apply` does once the vault gives one) or take the key off that list",
		s.secrets.DescribeMissing())
}

// secretsRedactor returns the secrets' Redact, or nil when none were resolved
// for. Redact knows values no name got, so it matters with none resolved too.
func secretsRedactor(h *workspace.HookSecrets) func(string) string {
	if h == nil {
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
