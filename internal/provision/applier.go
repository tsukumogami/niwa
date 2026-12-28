package provision

import (
	"context"
	"os"
	"strings"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ConfigureDeveloperHome points an applier at the developer's own home
// directory, which is what lets its procedure-routed deliveries write outside
// the instance -- today, the per-directory trust entry a Codex session needs
// before it can write anything at all.
//
// The Applier leaves the field empty by default and skips those deliveries
// while it is: the unit suites build Appliers by the dozen against temp
// directories, and a default that resolved the real home would have every one
// of them edit it. Every CLI surface that constructs an Applier calls this, so
// a real `niwa create` or `niwa apply` delivers what a session needs.
//
// A home that cannot be resolved leaves the field empty rather than failing the
// command. That is the same posture the writer itself takes toward a config it
// cannot read: a machine with no resolvable home still gets its repositories
// cloned and its files materialized.
func ConfigureDeveloperHome(applier *workspace.Applier) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	applier.DeveloperHome = home
}

// ConfigurePluginInstall wires the plugin opt-out and the pre-warm seam
// onto an Applier. Every CLI surface that constructs an Applier (apply, create,
// reset, ...) must call this helper, so both behave the same regardless of
// which command surfaced the rank-2 notice.
//
// flagOptOut is the per-invocation --no-install-plugins value; the persistent
// auto_install_plugins = false global-config setting is OR'd in here so callers
// don't have to load GlobalConfig twice. The opt-out gates two things at once:
// the embedded niwa plugin's install, and the pre-warming of the workspace's
// declared marketplaces.
//
// What is NOT wired here is the embedded plugin's installer. It used to arrive
// as a function field, because internal/plugin imported internal/workspace and
// the cli was the only place that could see both; internal/plugin is a leaf
// now, so the pipeline calls it directly and there is nothing to inject.
func ConfigurePluginInstall(applier *workspace.Applier, flagOptOut bool) {
	skipFromGlobal := false
	if globalCfg, gErr := config.LoadGlobalConfig(); gErr == nil {
		skipFromGlobal = globalCfg.SkipPluginInstall()
	}
	applier.SkipPluginInstall = flagOptOut || skipFromGlobal
	applier.PrewarmDeclaredPlugins = func(ctx context.Context, instanceRoot string, r *workspace.Reporter, skip bool) {
		if !childoutput.IsApart(ctx) {
			// These installs don't end with the caller's context, and
			// know what it resolved.
			ctx = secret.WithRedactor(context.Background(), secret.RedactorFrom(ctx))
		}
		PrewarmDeclaredPluginsWith(ctx, instanceRoot, r, skip)
	}
}

// GitHubToken returns a GitHub API token from the environment or by
// calling `gh auth token`. It checks GITHUB_TOKEN and GH_TOKEN env vars first,
// then falls back to the gh CLI. Returns empty string if no token is available.
func GitHubToken() string { return gitHubToken(context.Background()) }

// gitHubToken is GitHubToken with gh started under ctx, whose end doesn't stop
// it.
func gitHubToken(ctx context.Context) string {
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		return token
	}
	if token := os.Getenv("GH_TOKEN"); token != "" {
		return token
	}

	out, err := childproc.Command(context.WithoutCancel(ctx), "gh", "auth", "token").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
