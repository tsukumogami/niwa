package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/envtext"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/source"
)

// EnsureOverlaySnapshot maintains a snapshot at dir for the overlay
// identified by urlSlug. wasFreshClone is true when we attempted a
// first-time materialization (no marker, no .git/), so callers can
// distinguish "overlay repo doesn't exist — silent skip" (wasFreshClone)
// from "previously-cloned overlay failed to refresh — hard error"
// (existing snapshot, fetch failed).
//
// urlSlug accepts the same shapes as init's --from: org/repo,
// host/owner/repo, full HTTPS URL, or SSH URL. Internally normalized
// via source.Parse so the snapshot writer can dispatch on host.
//
// fetcher may be nil for non-GitHub overlays (the fallback uses git).
// GitHub overlays without a fetcher result in a no-op + nil — the
// caller's existing-snapshot retains until a fetch client is wired.
//
// dir's snapshot lock is taken once, before deciding between refresh and
// fresh materialization, so another process can't change the answer between
// the decision and the work. The locked internals are called directly; the
// exported wrappers would take the lock a second time and wait on it.
func EnsureOverlaySnapshot(ctx context.Context, urlSlug, dir string, fetcher FetchClient, reporter *Reporter) (wasFreshClone bool, rank int, err error) {
	defer func() { err = envtext.Fault(ctx, err) }()
	src, parseErr := parseOverlaySlug(urlSlug)
	if parseErr != nil {
		if shown := childoutput.ShownURL(ctx, shownurl.Source(urlSlug)); shown != urlSlug {
			return true, 0, fmt.Errorf("overlay: %q names no repository", shown)
		}
		return true, 0, fmt.Errorf("overlay: parse %q: %w", urlSlug, parseErr)
	}

	markers := config.OverlayMarkerSet()

	// The snapshot writer creates dir itself via the atomic swap; the
	// parent has to exist for the swap and for the lock beside dir.
	if mkErr := os.MkdirAll(filepath.Dir(dir), 0o755); mkErr != nil {
		return true, 0, fmt.Errorf("overlay: ensure parent: %w", mkErr)
	}
	release, lockErr := config.AcquireSnapshotLock(dir)
	if lockErr != nil {
		// Not a fresh clone: callers skip a failed fresh clone silently as
		// "the overlay repo doesn't exist", and a lock that can't be taken
		// says nothing of the kind.
		return false, 0, fmt.Errorf("overlay: %w", lockErr)
	}
	defer release()

	if provenanceMarkerExists(dir) || dotGitExists(dir) {
		// Existing snapshot or legacy working tree: refresh / R28 lazy
		// conversion via the standard pipeline.
		_, refreshRank, refreshErr := ensureConfigSnapshotLocked(ctx, dir, markers, otherLayer, fetcher, reporter)
		return false, refreshRank, refreshErr
	}

	// Fresh materialization. Pass urlSlug verbatim as the marker's
	// source_url so the URL-change gate in apply matches what the
	// registry stores.
	freshRank, materializeErr := materializeAndSwap(ctx, dir, src, urlSlug, markers, fetcher, reporter)
	return true, freshRank, materializeErr
}

// ParseSourceURL accepts the historical clone-input shapes (org/repo
// shorthand, full HTTPS URL, SSH URL, file:// for local fakes) and
// converts them into a source.Source. Used by init's --from path and
// the overlay snapshot writer.
func ParseSourceURL(slug string) (source.Source, error) {
	return parseOverlaySlug(slug)
}

// parseOverlaySlug is the implementation; ParseSourceURL is the
// public alias that documents non-overlay callers.
func parseOverlaySlug(slug string) (source.Source, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return source.Source{}, fmt.Errorf("empty slug")
	}

	// file:// raw URL: store verbatim in Host so the fallback path
	// can clone it without trying to synthesize https://. Synthesize
	// Owner/Repo from the trailing path components so the provenance
	// marker carries a stable identity (the marker schema requires
	// non-empty owner and repo).
	if strings.HasPrefix(slug, "file://") {
		owner, repo := splitLocalPath(strings.TrimPrefix(slug, "file://"))
		return source.Source{Host: slug, Owner: owner, Repo: repo}, nil
	}

	// Bare local path with no scheme: same treatment as file://.
	if strings.HasPrefix(slug, "/") && !strings.Contains(slug, ":") {
		owner, repo := splitLocalPath(slug)
		return source.Source{Host: "file://" + slug, Owner: owner, Repo: repo}, nil
	}

	// org/repo shorthand passes through to source.Parse directly.
	if !strings.Contains(slug, "://") && !strings.HasPrefix(slug, "git@") {
		return source.Parse(slug)
	}

	// SSH form: git@host:owner/repo[.git]
	if strings.HasPrefix(slug, "git@") {
		colon := strings.IndexByte(slug, ':')
		if colon < 0 {
			return source.Source{}, fmt.Errorf("malformed SSH URL %q", shownurl.Source(slug))
		}
		host := strings.TrimPrefix(slug[:colon], "git@")
		ownerRepo := strings.TrimSuffix(slug[colon+1:], ".git")
		parts := strings.SplitN(ownerRepo, "/", 2)
		if len(parts) != 2 {
			return source.Source{}, fmt.Errorf("malformed SSH path %q", shownurl.Source(ownerRepo))
		}
		s := source.Source{Owner: parts[0], Repo: parts[1]}
		if host != "github.com" {
			s.Host = host
		}
		return s, nil
	}

	// HTTPS / http / git:// form. Strip the scheme + host + .git
	// suffix and feed the owner/repo (plus optional host) to source.Parse.
	withoutScheme := slug
	for _, scheme := range []string{"https://", "http://", "git://"} {
		if strings.HasPrefix(withoutScheme, scheme) {
			withoutScheme = strings.TrimPrefix(withoutScheme, scheme)
			break
		}
	}
	withoutScheme = strings.TrimSuffix(withoutScheme, ".git")
	parts := strings.SplitN(withoutScheme, "/", 3)
	if len(parts) < 3 {
		return source.Source{}, fmt.Errorf("URL %q missing owner/repo", shownurl.Source(slug))
	}
	host, owner, repo := parts[0], parts[1], parts[2]
	s := source.Source{Owner: owner, Repo: repo}
	if host != "github.com" {
		s.Host = host
	}
	return s, nil
}

// splitLocalPath returns synthetic (owner, repo) values for a local
// filesystem path, used when the source is a bare URL or path with
// no inherent owner/repo. The trailing path component (sans .git)
// becomes the repo; its parent becomes the owner. Single-segment
// paths get owner="local". Always returns non-empty values so the
// provenance marker schema is satisfied.
func splitLocalPath(p string) (owner, repo string) {
	p = strings.TrimRight(p, "/")
	repo = strings.TrimSuffix(filepath.Base(p), ".git")
	if repo == "" || repo == "/" || repo == "." {
		repo = "local"
	}
	parent := filepath.Base(filepath.Dir(p))
	if parent == "" || parent == "/" || parent == "." {
		owner = "local"
	} else {
		owner = parent
	}
	return owner, repo
}

// HeadSHA returns the current HEAD commit SHA recorded for the
// snapshot at dir. Reads the provenance marker; falls back to
// `git -C dir rev-parse HEAD` when the dir is still a legacy working
// tree (covers the apply window between Issue 4 and the Issue 5 lazy
// migration). The end of ctx doesn't stop git.
func HeadSHA(ctx context.Context, dir string) (string, error) {
	if provenanceMarkerExists(dir) {
		prov, err := ReadProvenance(dir)
		if err != nil {
			return "", fmt.Errorf("reading provenance: %w", err)
		}
		return prov.ResolvedCommit, nil
	}
	out, err := childproc.Command(context.WithoutCancel(ctx), "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("reading HEAD SHA: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// SyncOverlay brings the overlay provisioning would use for a new instance of
// the workspace at workspaceRoot up to date, picking it as runPipeline's
// overlay step does. A workspace with no recorded overlay may have one at the
// address its source's name gives. When nothing can be cloned from there, the
// workspace has no overlay, and that isn't an error.
func SyncOverlay(ctx context.Context, workspaceRoot, configSourceURL string, fetcher FetchClient, reporter *Reporter) error {
	state, err := LoadState(workspaceRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if state == nil {
		state = &InstanceState{}
	}
	if state.NoOverlay {
		return nil
	}
	url := state.OverlayURL
	if url == "" {
		convention, ok := config.DeriveOverlayURL(configSourceURL)
		if configSourceURL == "" || !ok {
			return nil
		}
		url = convention
	}
	dir, err := config.OverlayDir(url)
	if err != nil {
		if state.OverlayURL == "" {
			return nil
		}
		return err
	}
	fresh, _, err := EnsureOverlaySnapshot(ctx, url, dir, fetcher, reporter)
	if err != nil && fresh && state.OverlayURL == "" {
		return nil
	}
	return err
}
