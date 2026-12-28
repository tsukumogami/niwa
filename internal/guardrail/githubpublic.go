// Package guardrail holds cross-cutting safety checks that run during
// apply but are not themselves part of the resolver, materializer, or
// config parser. Each guardrail lives in its own narrowly-scoped entry
// point so wiring them into apply.go is explicit: a new guardrail is a
// new call site, not a new bit on a shared struct.
package guardrail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/envtext"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/tomlread"
)

// githubHTTPSRemote matches a GitHub HTTPS clone URL. The hostname is
// anchored to github.com only (no GHE, no case variants of other
// domains); the (?i) flag makes the match case-insensitive so that
// GitHub.com and GITHUB.COM both count. Optional `user@` credentials,
// optional `.git` suffix, and an optional trailing slash are all
// accepted because they're all valid clone URL shapes that `git clone`
// itself tolerates.
var githubHTTPSRemote = regexp.MustCompile(
	`(?i)^https?://([\w.-]+@)?github\.com/[\w.-]+/[\w.-]+(\.git)?/?$`,
)

// githubSSHRemote matches a GitHub SSH clone URL of the form
// `git@github.com:org/repo(.git)?`. Case-insensitive on the hostname
// only; `git@` is the canonical user for GitHub SSH clones, so we don't
// generalize the user portion.
var githubSSHRemote = regexp.MustCompile(
	`(?i)^git@github\.com:[\w.-]+/[\w.-]+(\.git)?$`,
)

// remoteLineFields returns the first two whitespace-separated fields
// from a `git remote -v` line. Each such line has the shape:
//
//	<name> <url> (fetch)
//	<name> <url> (push)
//
// name and url are returned; the (fetch)/(push) trailer is ignored. If
// the line has fewer than two fields it returns two empty strings.
func remoteLineFields(line string) (string, string) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", ""
	}
	return fields[0], fields[1]
}

// gitHubRemote reports whether remote is an address on github.com, and
// returns it for a message: of a URL, the scheme, host and path. The host
// counts in any mix of upper and lower case, and git@ without a host counts
// as github.com.
//
// An old config checkout is converted to a snapshot on its next refresh, and
// from then on the marker written there decides. So every address that
// conversion reads as github.com (parseRemoteURLToSource in
// internal/workspace, which this package can't import) counts here too; a test
// there holds the two together. The two patterns above count besides, whatever
// the conversion makes of an address.
//
// GHE hosts like github.mycorp.com, gitlab.com and bitbucket.org don't count:
// the v1 guardrail is GitHub-only (PRD deferred scope).
func gitHubRemote(remote string) (address string, ok bool) {
	if githubSSHRemote.MatchString(remote) {
		return remote, true
	}
	if rest, found := strings.CutPrefix(remote, "git@"); found {
		host, path, _ := strings.Cut(rest, ":")
		return remote, (host == "" || strings.EqualFold(host, "github.com")) && namesRepository(path)
	}
	if strings.HasPrefix(remote, "file://") {
		return "", false
	}
	u, err := url.Parse(remote)
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", false
	}
	address = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
	return address, githubHTTPSRemote.MatchString(remote) || namesRepository(strings.TrimPrefix(u.Path, "/"))
}

// namesRepository reports whether path starts with an owner and a repository.
func namesRepository(path string) bool {
	owner, repo, _ := strings.Cut(strings.TrimSuffix(path, ".git"), "/")
	return owner != "" && repo != ""
}

// EnumerateGitHubRemotes returns the sorted, deduplicated list of
// public-GitHub clone URLs configured for the workspace at dir, as
// gitHubRemote returns them.
//
// Per PRD R31, the new-model signal is the snapshot provenance marker
// at <dir>/.niwa-snapshot.toml; when present, the marker's host +
// owner/repo replaces the legacy `git remote -v` enumeration. When the
// marker is absent, the function falls back to the legacy git path
// for backward compatibility with workspaces that haven't migrated to
// the snapshot model yet.
//
// The second return value is true iff a usable signal was found
// (marker OR git output with at least one parseable remote). haveGit=false
// means callers should skip the guardrail with a warning per
// today's "no git remotes detected; public-repo guardrail skipped"
// behavior.
//
// markerErr is non-nil when the marker is there but can't be used. It names
// the file and says why, and quotes no value from it. The other two results
// then come from the git remotes, which say nothing about where a snapshot
// came from: a caller with plaintext values at stake must not rely on them.
func EnumerateGitHubRemotes(ctx context.Context, dir string) (matches []string, haveGit bool, markerErr error) {
	// New-model path: read the snapshot provenance marker.
	matches, err := enumerateFromMarker(dir)
	if err == nil {
		return matches, true, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		markerErr = err
	}
	// Legacy fallback: git remote -v.
	matches, haveGit = enumerateFromGitRemote(ctx, dir)
	return matches, haveGit, markerErr
}

// enumerateFromMarker returns the public-GitHub URL synthesized from the
// snapshot provenance marker. The error is fs.ErrNotExist when there is no
// marker; any other error means it is there but can't be used.
func enumerateFromMarker(dir string) ([]string, error) {
	path := filepath.Join(dir, ".niwa-snapshot.toml")
	data, err := tomlread.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var marker struct {
		Host  string `toml:"host"`
		Owner string `toml:"owner"`
		Repo  string `toml:"repo"`
	}
	if _, err := tomlread.Decode(path, data, &marker); err != nil {
		return nil, err
	}
	// niwa never writes a marker without both.
	switch {
	case marker.Owner == "" && marker.Repo == "":
		return nil, fmt.Errorf("%s: names no owner and no repository", path)
	case marker.Owner == "":
		return nil, fmt.Errorf("%s: names no owner", path)
	case marker.Repo == "":
		return nil, fmt.Errorf("%s: names no repository", path)
	}
	host := marker.Host
	if host == "" {
		host = "github.com"
	}
	if !strings.EqualFold(host, "github.com") {
		// Marker present but non-GitHub host: the guardrail does not
		// fire on non-github.com sources per PRD scope. Returning a
		// nil error signals haveGit=true so the caller doesn't emit the
		// "no remotes detected" warning.
		return []string{}, nil
	}
	url := "https://github.com/" + marker.Owner + "/" + marker.Repo + ".git"
	return []string{url}, nil
}

// enumerateFromGitRemote returns the github.com addresses among dir's git
// remotes, and whether it has any remote at all. Besides the remotes git
// lists it reads origin by itself, whole and with the command the conversion
// of an old checkout uses (readGitOrigin in internal/workspace): git can
// resolve an origin it doesn't list.
func enumerateFromGitRemote(ctx context.Context, dir string) (matches []string, haveGit bool) {
	var remotes []string
	if listed := gitRemoteOutput(ctx, dir, "-v"); listed != "" {
		for _, line := range strings.Split(listed, "\n") {
			_, remote := remoteLineFields(line)
			remotes = append(remotes, remote)
		}
	}
	if origin := gitRemoteOutput(ctx, dir, "get-url", "origin"); origin != "" {
		remotes = append(remotes, origin)
	}

	seen := map[string]struct{}{}
	for _, remote := range remotes {
		address, ok := gitHubRemote(remote)
		if !ok {
			continue
		}
		if _, dup := seen[address]; dup {
			continue
		}
		seen[address] = struct{}{}
		matches = append(matches, address)
	}
	sort.Strings(matches)
	return matches, len(remotes) > 0
}

// gitRemoteOutput returns what `git remote` with args prints for dir, trimmed,
// or "" when it fails. Git's own stderr ("fatal: not a git repository") is
// dropped: the guardrail has its own one-line warning for that case.
func gitRemoteOutput(ctx context.Context, dir string, args ...string) string {
	cmd := childproc.Command(context.WithoutCancel(ctx), "git", append([]string{"-C", dir, "remote"}, args...)...)
	cmd.Stderr = io.Discard
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// isPlaintextSecret reports whether v holds a plaintext secret value
// that the guardrail should flag. It returns false for:
//
//   - An already-resolved secret (IsSecret() == true): the resolver has
//     replaced the vault URI with secret material, so the config is in
//     its intended end state.
//   - An unresolved vault URI (Plain starts with "vault://"): the
//     guardrail runs pre-resolve, so a vault-ref config slot looks like
//     {Plain: "vault://...", Secret: zero}. That is the CORRECT way to
//     reference a secret — flagging it would block the very migration
//     path the guardrail's error message recommends.
//   - An empty slot: nothing to flag.
//
// Only a non-empty, non-vault-URI Plain with no resolved Secret is an
// offending plaintext secret.
func isPlaintextSecret(v config.MaybeSecret) bool {
	if v.IsSecret() {
		return false
	}
	if strings.HasPrefix(v.Plain, "vault://") {
		return false
	}
	return v.Plain != ""
}

// offendingKeys returns the sorted list of plaintext secret-table keys
// in cfg. An entry is "offending" when:
//
//   - it lives in a *.secrets table (never in *.vars — the whole point
//     of the vars/secrets split is that vars values aren't secret-class);
//   - its MaybeSecret has a non-empty Plain that is neither a resolved
//     secret (IsSecret() == true) nor an unresolved vault:// URI. See
//     isPlaintextSecret for the classification details.
//
// The keys returned are env var names only; no values are included in
// the output. This is deliberate (PRD R22: diagnostics never contain
// secret bytes).
//
// All four [env.secrets] and [claude.env.secrets] locations in the
// schema are walked: workspace-level, per-repo overrides, and the
// instance override. Description sub-tables (.required, .recommended,
// .optional) are never walked — those are metadata, not values.
func offendingKeys(cfg *config.WorkspaceConfig) []string {
	if cfg == nil {
		return nil
	}
	keys := map[string]struct{}{}

	walk := func(t config.EnvVarsTable) {
		for k, v := range t.Values {
			if !isPlaintextSecret(v) {
				continue
			}
			keys[k] = struct{}{}
		}
	}

	walk(cfg.Env.Secrets)
	walk(cfg.Claude.Env.Secrets)

	for _, repo := range cfg.Repos {
		walk(repo.Env.Secrets)
		if repo.Claude != nil {
			walk(repo.Claude.Env.Secrets)
		}
	}

	walk(cfg.Instance.Env.Secrets)
	if cfg.Instance.Claude != nil {
		walk(cfg.Instance.Claude.Env.Secrets)
	}

	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for k := range keys {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CheckGitHubPublicRemoteSecrets enforces PRD R14/R30: a workspace
// config repo with a public GitHub remote must not carry plaintext
// values in its *.secrets tables. The function enumerates every git
// remote in configDir, keeps those on github.com (see gitHubRemote), and
// if any is left AND cfg carries plaintext secrets:
//
//   - When allowPlaintextSecrets is true: emits a loud stderr warning
//     naming the offending remotes and keys, then returns nil so apply
//     proceeds. The flag is one-shot by contract — no state is written,
//     so the next apply re-runs the check.
//   - When allowPlaintextSecrets is false: returns a structured error
//     naming the offending remotes and keys. The error message points
//     at vault://refs as the migration path and at
//     --allow-plaintext-secrets as the escape hatch.
//
// A snapshot marker that is there but can't be used leaves open whether the
// config comes from a public repository, so plaintext secrets then block as
// they do for a public one, whatever the git remotes say. With no plaintext
// secrets, or no marker, the git remotes decide.
//
// takesAllowFlag says whether the running command is known to take
// --allow-plaintext-secrets. The message about an unusable marker names the
// flag only then. The one about a public remote offers it then, and otherwise
// names the commands that take it.
//
// If configDir is not a git working tree (or has no remotes at all),
// the guardrail cannot meaningfully run and emits a single-line stderr
// warning, returning nil. This is the documented offline/unclonable
// path; it is NOT silent, so users who expected the check can see it
// was skipped.
//
// Non-GitHub remotes (GHE, GitLab, Bitbucket) are not flagged — v1
// scope is strictly github.com. The address test deliberately rejects
// github.mycorp.com; future guardrails can extend the match set without
// changing this entry point's signature.
//
// No secret values are ever emitted by this function (PRD R22). Error
// and warning text includes remote URLs and env-var KEY names only.
func CheckGitHubPublicRemoteSecrets(
	ctx context.Context,
	configDir string,
	cfg *config.WorkspaceConfig,
	allowPlaintextSecrets bool,
	stderr io.Writer,
	takesAllowFlag bool,
) error {
	remotes, haveGit, markerErr := EnumerateGitHubRemotes(ctx, configDir)
	if markerErr != nil {
		if keys := offendingKeys(cfg); len(keys) > 0 {
			return checkUnknownSource(markerErr, keys, allowPlaintextSecrets, stderr, takesAllowFlag)
		}
	}
	if !haveGit {
		fmt.Fprintln(stderr,
			"warning: no git remotes detected; public-repo guardrail skipped")
		return nil
	}
	if len(remotes) == 0 {
		return nil
	}

	keys := offendingKeys(cfg)
	if len(keys) == 0 {
		return nil
	}

	for i, remote := range remotes {
		childoutput.HideURL(ctx, remote)
		remotes[i] = childoutput.ShownURL(ctx, shownurl.Or(remote, "a remote on github.com"))
		if name := envtext.Set("GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS"); name != "" {
			// git may have made the address out of that variable's value.
			remotes[i] = envtext.Text(ctx, remotes[i], "(not shown, since "+name+" is set)")
		}
	}

	if allowPlaintextSecrets {
		fmt.Fprintf(stderr,
			"warning: proceeding with plaintext secrets despite public-GitHub "+
				"remote(s) %s. Offending keys: %s. "+
				"--allow-plaintext-secrets is one-shot — next `niwa apply` "+
				"will re-check.\n",
			strings.Join(remotes, ", "),
			strings.Join(keys, ", "),
		)
		return nil
	}

	var b strings.Builder
	b.WriteString("plaintext secrets in a public-remote config repo are blocked.\n")
	if takesAllowFlag {
		b.WriteString("niwa refuses to apply because ALL of the following are true:\n")
	} else {
		b.WriteString("niwa stops because ALL of the following are true:\n")
	}
	fmt.Fprintf(&b, "  - the workspace config repo has a public-GitHub remote: %s\n",
		strings.Join(remotes, ", "))
	b.WriteString("  - [env.secrets] (or [claude.env.secrets]) contains plaintext values:\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "      - %s\n", k)
	}
	b.WriteString("\n")
	b.WriteString("Move these values into a vault-backed reference (e.g., `vault://<key>`)\n")
	if takesAllowFlag {
		b.WriteString("and re-run `niwa apply`. If you intentionally need to keep plaintext\n")
		b.WriteString("for one exceptional run, pass `--allow-plaintext-secrets` (one-shot;\n")
		b.WriteString("not remembered across invocations). See niwa status --audit-secrets\n")
	} else {
		b.WriteString("and run the command again. Only `niwa apply` and `niwa create` take\n")
		b.WriteString("`--allow-plaintext-secrets`, for one run. See niwa status --audit-secrets\n")
	}
	b.WriteString("to enumerate all plaintext values in the workspace.")
	return fmt.Errorf("%s", b.String())
}

// checkUnknownSource is the check's answer for plaintext secrets beside a
// marker that can't be used: an error, or one warning when they are allowed.
// markerErr names the marker file and the reason.
func checkUnknownSource(markerErr error, keys []string, allowPlaintextSecrets bool, stderr io.Writer, takesAllowFlag bool) error {
	if allowPlaintextSecrets {
		fmt.Fprintf(stderr,
			"warning: proceeding with plaintext secrets although the snapshot marker can't be used: %v. "+
				"Offending keys: %s. --allow-plaintext-secrets is for this run only.\n",
			markerErr, strings.Join(keys, ", "))
		return nil
	}

	var b strings.Builder
	b.WriteString("plaintext secrets are blocked: niwa can't tell whether the workspace config comes from a public repository.\n")
	fmt.Fprintf(&b, "  - the snapshot marker can't be used: %v\n", markerErr)
	b.WriteString("    niwa can't repair that file itself yet.\n")
	b.WriteString("  - [env.secrets] (or [claude.env.secrets]) contains plaintext values:\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "      - %s\n", k)
	}
	b.WriteString("\n")
	b.WriteString("Move these values into a vault-backed reference (e.g., `vault://<key>`)\n")
	b.WriteString("and run the command again.")
	if takesAllowFlag {
		b.WriteString(" To go on once with the plaintext values,\n")
		b.WriteString("pass `--allow-plaintext-secrets`. It is not remembered.")
	}
	return errors.New(b.String())
}
