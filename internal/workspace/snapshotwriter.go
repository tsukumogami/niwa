package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/envtext"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/source"
)

// dispatchBriefsDirName is the directory under the config dir where the
// niwa-owned /dispatch skill writes task briefs
// (<workspaceRoot>/.niwa/dispatch-briefs/<slug>.md) immediately before
// invoking `niwa dispatch`. It is niwa-written local state, not upstream
// source content, so the snapshot swap must carry it across the swap the
// same way it carries instance.json. See preserveDispatchBriefs.
const dispatchBriefsDirName = "dispatch-briefs"

// watchHandledFileName and watchStateDirName are niwa watch's durable state
// under the config dir: the handled set and the staged review records
// (handledSetRelPath and stagedRecordsRelDir in internal/watch/state.go, which
// imports this package and so can't be imported from it). The snapshot swap
// carries both; see preserveWatchState.
// TestEnsureConfigSnapshot_PreservesWatchStateAcrossRefresh writes them through
// internal/watch, so the two spellings can't drift apart unnoticed.
const (
	watchHandledFileName = "watch-handled"
	watchStateDirName    = "watch"
)

// driftCheckBackoff is the wait schedule used by headCommitWithRetry.
// Its length determines the number of retries (e.g., len()==3 means
// up to 3 retries on top of the initial attempt for 4 attempts total).
// Tests override this slice to skip real waits.
var driftCheckBackoff = []time.Duration{
	500 * time.Millisecond,
	1 * time.Second,
	2 * time.Second,
}

// FetchClient is the interface EnsureConfigSnapshot consumes for
// GitHub fetches. Production wires this to *github.APIClient; tests
// substitute a fake.
type FetchClient interface {
	HeadCommit(ctx context.Context, owner, repo, ref, etag string) (oid, newETag string, statusCode int, err error)
	FetchTarball(ctx context.Context, owner, repo, ref, etag string) (body io.ReadCloser, newETag string, statusCode int, redirect *github.RenameRedirect, err error)
}

// EnsureConfigSnapshot maintains the snapshot at configDir. It is the
// only sync strategy for config dirs in the workspace-config-sources
// model — the legacy git-pull primitives have been retired.
//
// Three cases the function dispatches on:
//
//  1. Provenance marker present → snapshot exists, drift-check and
//     refresh if upstream commit oid changed.
//  2. `.git/` present, no marker → legacy working tree, perform PRD
//     R28 lazy conversion to a snapshot in place.
//  3. Neither → no-op (local-only workspace, no remote source to track).
//
// The function NEVER mutates the previous snapshot on failure: any
// extraction or fetch error leaves the existing configDir intact and
// returns the error so the caller can decide whether to surface it
// (configDir → hard) or silently skip (overlay → soft per R37).
//
// reporter receives any user-visible notes (one-time conversion
// notice, drift warning when network is unreachable, etc.).
//
// fetcher may be nil — in that case EnsureConfigSnapshot does
// nothing for cases 1 and 2 and returns nil. This lets unit tests
// that don't exercise the fetch path skip wiring a fake client.
func EnsureConfigSnapshot(ctx context.Context, configDir string, fetcher FetchClient, reporter *Reporter) error {
	_, _, err := EnsureConfigSnapshotWithStatus(ctx, configDir, config.TeamConfigMarkerSet(), fetcher, reporter)
	return err
}

// EnsureConfigSnapshotWithStatus is the same as EnsureConfigSnapshot but
// returns whether a legacy working-tree-to-snapshot conversion happened
// during this call (PRD R28) and which rank the snapshot now uses
// (1 = rank-1 layout, 2 = deprecated rank-2 layout, 0 = no rank
// resolution performed e.g. refresh or no source). Callers emit the
// one-time conversion notice (converted) and the rank-2 deprecation
// notice (rank == 2) from the returned values; simpler callers use
// the EnsureConfigSnapshot wrapper.
//
// markers tells the probe pipeline which marker set identifies the
// rank-1 location and the rank-2 root file when src.Subpath is empty.
// Pass config.TeamConfigMarkerSet() for the workspace's team config,
// config.OverlayMarkerSet() for the auto-discovered overlay.
//
// The whole call runs under configDir's snapshot lock (config.AcquireSnapshotLock),
// not just the swap: the restore of an interrupted swap and the in-place
// provenance update would race another process's swap too. A configDir whose
// parent doesn't exist has nothing to maintain and returns without locking,
// so no parent directory is created for it. Neither does a configDir that is
// absent with no <configDir>.prev beside it: there is no snapshot to refresh
// and no interrupted swap to restore, so the call returns without creating
// <configDir>.lock, and a parent directory the user can't write to stays
// usable, as it was before the lock existed.
func EnsureConfigSnapshotWithStatus(ctx context.Context, configDir string, markers config.MarkerSet, fetcher FetchClient, reporter *Reporter) (converted bool, rank int, err error) {
	return ensureConfigSnapshot(ctx, configDir, markers, otherLayer, fetcher, reporter)
}

// EnsureGlobalConfigSnapshot maintains the snapshot of the personal global
// config, the repo `[global_config]` registers (`niwa config set global`). It
// behaves as EnsureConfigSnapshotWithStatus with an empty MarkerSet, the whole
// repo taken verbatim, except that a drift check answered 404 gets a warning
// that names the global config layer and where it is set, since that source
// looks gone rather than unreachable. It returns whether a legacy working tree
// was converted to a snapshot during the call.
func EnsureGlobalConfigSnapshot(ctx context.Context, configDir string, fetcher FetchClient, reporter *Reporter) (converted bool, err error) {
	converted, _, err = ensureConfigSnapshot(ctx, configDir, config.MarkerSet{}, globalLayer, fetcher, reporter)
	return converted, err
}

// snapshotLayer says which config layer a snapshot belongs to. Only the drift
// warning reads it: the global layer's 404 points at the `[global_config]` key
// that set it, and every other layer keeps the generic text.
type snapshotLayer int

const (
	otherLayer snapshotLayer = iota
	globalLayer
)

// ensureConfigSnapshot is EnsureConfigSnapshotWithStatus with the snapshot's
// layer passed down to the drift warning.
func ensureConfigSnapshot(ctx context.Context, configDir string, markers config.MarkerSet, layer snapshotLayer, fetcher FetchClient, reporter *Reporter) (converted bool, rank int, err error) {
	defer func() { err = envtext.Fault(ctx, err) }()
	if configDir == "" {
		return false, 0, errors.New("EnsureConfigSnapshot: configDir is empty")
	}
	if _, statErr := os.Stat(filepath.Dir(configDir)); statErr != nil {
		return false, 0, nil
	}
	if !pathExists(configDir) && !pathExists(configDir+config.PrevSuffix) {
		return false, 0, nil
	}
	release, err := config.AcquireSnapshotLock(configDir)
	if err != nil {
		return false, 0, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}
	defer release()
	return ensureConfigSnapshotLocked(ctx, configDir, markers, layer, fetcher, reporter)
}

// ensureConfigSnapshotLocked is EnsureConfigSnapshotWithStatus for a caller
// that already holds configDir's snapshot lock. It must not take the lock
// again: flock contends per open file description, so a second acquisition in
// the same process would wait on itself.
func ensureConfigSnapshotLocked(ctx context.Context, configDir string, markers config.MarkerSet, layer snapshotLayer, fetcher FetchClient, reporter *Reporter) (converted bool, rank int, err error) {
	if err := restoreInterruptedSwap(configDir, reporter); err != nil {
		return false, 0, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}
	if err := teamConfigAside(configDir, markers); err != nil {
		return false, 0, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}

	hasMarker := provenanceMarkerExists(configDir)
	hasGit := dotGitExists(configDir)

	switch {
	case hasMarker:
		// Case 1: snapshot. Drift-check + refresh. The inner function
		// decides whether nil fetcher is acceptable based on whether
		// the marker's source is GitHub (needs fetcher) or anything
		// else (uses git-clone fallback).
		refreshRank, refreshErr := refreshSnapshot(ctx, configDir, markers, layer, fetcher, reporter)
		return false, refreshRank, refreshErr
	case hasGit:
		// Case 2: legacy working tree. R28 lazy conversion. Same
		// fetcher-may-be-nil semantics as case 1.
		return lazyConvertWorkingTree(ctx, configDir, markers, fetcher, reporter)
	default:
		// Case 3: nothing to maintain.
		return false, 0, nil
	}
}

// teamConfigAside returns config.ConfigAsideError for a workspace's own
// configuration folder, so a refresh stops before it writes or removes
// anything there. The other layers' folders (the overlay's, the personal
// global config's) hold no workspace.toml, and their refresh goes on.
func teamConfigAside(configDir string, markers config.MarkerSet) error {
	if markers != config.TeamConfigMarkerSet() {
		return nil
	}
	return config.ConfigAsideError(configDir)
}

// pathExists reports whether p names a file system entry, without following
// a final symlink. Any error other than "does not exist" counts as present,
// so a path that can't be checked still goes through the snapshot lock.
func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return !os.IsNotExist(err)
}

func provenanceMarkerExists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ProvenanceFile))
	return err == nil
}

func dotGitExists(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	return info.IsDir()
}

// refreshSnapshot is the case-1 path: read marker, drift-check via
// HeadCommit, and re-fetch if changed.
//
// Refresh does NOT re-probe: the previously-resolved subpath flows
// verbatim into src.Subpath, so materializeAndSwap takes the
// explicit-subpath bypass. If the source repo's layout changes (e.g.,
// maintainer migrates from rank-2 to rank-1), the user must use
// `niwa apply --force` (Issue 7) to re-discover.
//
// Returns the rank reflected by the refreshed snapshot (derived from
// the provenance subpath: empty → 2, non-empty → 1) so callers can
// emit the one-time deprecation notice.
func refreshSnapshot(ctx context.Context, configDir string, markers config.MarkerSet, layer snapshotLayer, fetcher FetchClient, reporter *Reporter) (int, error) {
	prov, err := ReadProvenance(configDir)
	if err != nil {
		return 0, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}

	ctx, _ = childoutput.HideURL(ctx, prov.SourceURL)
	shown := childoutput.ShownURL(ctx, shownurl.Source(prov.SourceURL))

	src := source.Source{
		Host:    prov.Host,
		Owner:   prov.Owner,
		Repo:    prov.Repo,
		Subpath: prov.Subpath,
		Ref:     prov.Ref,
	}

	// The provenance marker schema has no explicit rank field. Subpath
	// presence is the canonical signal: rank-1 materialization records
	// ".niwa" (resolved subpath), rank-2 records "". Future additions
	// of a rank field would supersede this derivation.
	priorRank := 1
	if prov.Subpath == "" {
		priorRank = 2
	}

	if !src.IsGitHub() {
		// Non-GitHub source: no per-host cheap drift check in v1, so we
		// always re-materialize from a shallow clone. The old snapshot
		// stays put if the clone fails.
		_, err := materializeAndSwap(ctx, configDir, src, prov.SourceURL, markers, fetcher, reporter)
		return priorRank, err
	}

	if fetcher == nil {
		// GitHub source but no fetcher available (test fixture or
		// network-unreachable apply). Keep the cached snapshot and
		// don't error.
		return priorRank, nil
	}

	oid, status, err := headCommitWithRetry(ctx, fetcher, src, reporter)
	if err != nil {
		// Network error or similar: per PRD R21, continue with cached
		// snapshot and warn.
		if reporter != nil {
			if layer == globalLayer && status == http.StatusNotFound {
				reporter.Warn("%s", globalSourceGoneWarning(prov, time.Now()))
			} else {
				reporter.Warn("could not refresh config snapshot for %s: %v; using cached snapshot fetched at %s",
					shown, err, prov.FetchedAt.Format(time.RFC3339))
			}
		}
		return priorRank, nil
	}
	if status == 304 || (oid != "" && oid == prov.ResolvedCommit) {
		// No drift. Update fetched_at so the marker reflects the
		// successful drift check.
		prov.FetchedAt = time.Now().UTC()
		if writeErr := WriteProvenance(configDir, prov); writeErr != nil {
			return 0, fmt.Errorf("EnsureConfigSnapshot: refresh marker: %w", writeErr)
		}
		return priorRank, nil
	}

	// Drift detected: fetch fresh, materialize, swap.
	_, err = materializeAndSwap(ctx, configDir, src, prov.SourceURL, markers, fetcher, reporter)
	return priorRank, err
}

// globalSourceGoneWarning is the drift warning for a global config snapshot
// whose source answered 404: the layer, the source, the cached snapshot's time
// and age, and the config file and key that set it, with the commands that
// repoint or remove it. The owner, repo and config path come from the
// provenance marker and the environment and reach a terminal or hook context,
// so they're passed through mirror.CleanText: printable ASCII, every other
// byte escaped, at most 256 bytes.
func globalSourceGoneWarning(prov Provenance, now time.Time) string {
	path := "your niwa config file"
	if p, err := config.GlobalConfigPath(); err == nil {
		path = mirror.CleanText(p)
	}
	age := now.Sub(prov.FetchedAt)
	if age < 0 {
		age = 0
	}
	hours := int64(age / time.Hour)
	return fmt.Sprintf("the global config source %s returned 404 on the drift check, so it looks gone rather than unreachable. "+
		"Using the cached global config snapshot fetched at %s (%dd%dh ago). "+
		"It's set by [global_config] repo in %s: repoint it with \"niwa config set global <repo>\" or remove it with \"niwa config unset global\".",
		mirror.CleanText(shownurl.Repo(prov.Owner, prov.Repo)),
		prov.FetchedAt.Format(time.RFC3339), hours/24, hours%24, path)
}

// isTransientDriftError classifies a HeadCommit error as transient
// (worth retrying) or permanent. Transient covers transport failures
// (status == 0), the GitHub 5xx subset known to recover quickly, and
// 429 rate-limit responses (which clear after the documented backoff
// window and show up in normal use under burst conditions). Other
// non-2xx responses (401/403/404/500/etc.) are treated as permanent
// and surface to the caller on the first attempt.
func isTransientDriftError(err error, status int) bool {
	if err == nil {
		return false
	}
	switch status {
	case 0, 429, 502, 503, 504:
		return true
	}
	return false
}

// headCommitWithRetry wraps fetcher.HeadCommit with a short retry loop
// over driftCheckBackoff. Permanent failures and successes return on
// the first attempt; transient failures retry up to len(driftCheckBackoff)
// times, emitting a replaceable Reporter.Status note between attempts so
// the user sees why apply is briefly stalled. The final error returned
// matches the most recent attempt and feeds the existing warn-and-cache
// fallback unchanged. An empty src.Ref is treated as "HEAD", matching
// the GitHub API default.
func headCommitWithRetry(ctx context.Context, fetcher FetchClient, src source.Source, reporter *Reporter) (oid string, status int, err error) {
	ref := src.Ref
	if ref == "" {
		ref = "HEAD"
	}
	attempts := len(driftCheckBackoff) + 1
	for i := 0; i < attempts; i++ {
		oid, _, status, err = fetcher.HeadCommit(ctx, src.Owner, src.Repo, ref, "")
		if !isTransientDriftError(err, status) || i == attempts-1 {
			return oid, status, err
		}
		if reporter != nil {
			reporter.Status(fmt.Sprintf("retrying drift check for %s (retry %d of %d)...",
				shownurl.Repo(src.Owner, src.Repo), i+1, attempts-1))
		}
		select {
		case <-time.After(driftCheckBackoff[i]):
		case <-ctx.Done():
			return oid, status, ctx.Err()
		}
	}
	return oid, status, err
}

// lazyConvertWorkingTree is the case-2 path: discover the source URL
// from `git remote get-url origin`, fetch a fresh snapshot, and
// atomically replace the working tree.
//
// Returns converted=true when the conversion actually happened. The
// caller is responsible for emitting the PRD R28 one-time `note:`
// (this function does not call reporter.Log directly because emission
// must be gated on DisclosedNotices to fire once per workspace, not
// once per apply).
func lazyConvertWorkingTree(ctx context.Context, configDir string, markers config.MarkerSet, fetcher FetchClient, reporter *Reporter) (converted bool, rank int, err error) {
	originURL, originErr := readGitOrigin(ctx, configDir)
	if originErr != nil {
		// No origin remote means this is a local-only workspace that
		// happens to be tracked in git. Don't attempt conversion.
		return false, 0, nil
	}

	src, parseErr := parseRemoteURLToSource(originURL)
	if parseErr != nil {
		// Couldn't parse the origin into a Source we know how to
		// fetch. Leave the working tree alone — there's no other sync
		// path now; user can fix the remote and rerun apply.
		return false, 0, nil
	}

	if !src.IsGitHub() && fetcher == nil {
		// Non-GitHub source can run the fallback even without a fetcher,
		// but if we have neither a GitHub source nor a fetcher there's
		// nothing usable. Bail without converting.
		return false, 0, nil
	}
	if src.IsGitHub() && fetcher == nil {
		// Need a fetch client for the GitHub path. Leave the working
		// tree alone; user can rerun apply after wiring GH_TOKEN.
		return false, 0, nil
	}

	// Pass originURL verbatim as the marker's source_url so the
	// URL-change gate matches what the registry stores. src.String()
	// would re-render synthesized owner/repo (e.g. for file:// hosts)
	// in a non-roundtripping form.
	resolvedRank, swapErr := materializeAndSwap(ctx, configDir, src, originURL, markers, fetcher, reporter)
	if swapErr != nil {
		// Conversion failed; leave the working tree alone so the next
		// apply can retry. No other safety net to fall through to now
		// that SyncConfigDir is gone.
		return false, 0, nil
	}

	return true, resolvedRank, nil
}

// MaterializeFromSource stages a fresh snapshot at configDir from src
// and promotes it atomically. Used by init (first-time clone via
// `--from`) and `niwa config set global` (first-time personal overlay
// clone) where no marker or working tree exists yet.
//
// sourceURL is the canonical user-facing string the caller wants in
// the provenance marker (and that the registry will store). Pass the
// user's original `--from` value or registry slug verbatim — Source
// methods like String() don't round-trip for raw URL inputs (file://,
// https://, git@). Empty sourceURL falls back to src.String() for
// callers who only have a typed source (e.g. drift refresh after the
// marker is already in sync).
//
// fetcher may be nil for non-GitHub sources (the fallback path only
// needs `git`). GitHub sources require a non-nil fetcher.
//
// It creates configDir's parent if needed and holds configDir's snapshot lock
// for the whole materialization.
func MaterializeFromSource(ctx context.Context, src source.Source, sourceURL, configDir string, markers config.MarkerSet, fetcher FetchClient, reporter *Reporter) (rank int, err error) {
	if configDir == "" {
		return 0, errors.New("EnsureConfigSnapshot: configDir is empty")
	}
	if sourceURL == "" {
		sourceURL = src.String()
	}
	if err := os.MkdirAll(filepath.Dir(configDir), 0o755); err != nil {
		return 0, fmt.Errorf("EnsureConfigSnapshot: creating parent of %s: %w", configDir, err)
	}
	release, err := config.AcquireSnapshotLock(configDir)
	if err != nil {
		return 0, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}
	defer release()
	return materializeAndSwap(ctx, configDir, src, sourceURL, markers, fetcher, reporter)
}

// materializeAndSwap stages a fresh snapshot at <configDir>.next/,
// writes the provenance marker, and atomically swaps it into place.
// Used by the refresh path, the lazy-conversion path, and the public
// MaterializeFromSource entry point.
//
// The caller holds configDir's snapshot lock. The staging and .prev paths
// are shared by every refresh of configDir, and the session mappings copied
// into staging must not change before the swap, so nothing here is safe to
// run unlocked. Nothing here takes any lock either (see config's leaf rule).
//
// Four entry conditions, two dispatch axes (host x subpath):
//
//  1. GitHub + empty src.Subpath: tarball fetch, probe headers
//     against markers, then extract resolved subpath. rank reflects
//     probe result (1 or 2).
//  2. GitHub + explicit src.Subpath: tarball fetch, extract verbatim
//     under src.Subpath. rank=1 by convention (explicit subpaths
//     never trigger rank-2 deprecation notice).
//  3. Non-GitHub + empty src.Subpath: shallow clone, probe filesystem
//     against markers, then copy resolved subpath. rank reflects
//     probe result (1 or 2).
//  4. Non-GitHub + explicit src.Subpath: shallow clone, copy
//     src.Subpath verbatim. rank=1 by convention.
//
// markers selects the marker set the probe pass uses (cases 1 and
// 3). Pass config.TeamConfigMarkerSet() for the workspace's team
// config; config.OverlayMarkerSet() for the auto-discovered overlay.
// Ignored in cases 2 and 4.
//
// Returns rank int: 1 for rank-1 layout, 2 for rank-2 (deprecated
// whole-repo) layout. The caller emits the rank-2 deprecation
// notice via the workspace disclosure helper (Issue 5). 0 only on
// error.
func materializeAndSwap(ctx context.Context, configDir string, src source.Source, sourceURL string, markers config.MarkerSet, fetcher FetchClient, reporter *Reporter) (rank int, err error) {
	parent := filepath.Dir(configDir)
	staging := configDir + ".next"
	// The provenance marker records the URL as it is; a message gets shown.
	ctx, _ = childoutput.HideURL(ctx, sourceURL)
	shown := childoutput.ShownURL(ctx, shownurl.Source(sourceURL))

	// Restore first: the carry-over below reads local state from configDir,
	// and a configDir an interrupted swap left as .prev would carry nothing.
	if err := restoreInterruptedSwap(configDir, reporter); err != nil {
		return 0, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}
	if err := teamConfigAside(configDir, markers); err != nil {
		return 0, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}

	// Idempotent cleanup of stale staging.
	if err := safeRemoveAll(staging); err != nil {
		return 0, fmt.Errorf("EnsureConfigSnapshot: preflight cleanup: %w", err)
	}

	if err := os.MkdirAll(staging, 0o755); err != nil {
		return 0, fmt.Errorf("EnsureConfigSnapshot: create staging: %w", err)
	}

	var (
		oid             string
		mechanism       string
		redirectNotice  *github.RenameRedirect
		resolvedSubpath string
	)

	if src.IsGitHub() {
		if fetcher == nil {
			_ = safeRemoveAll(staging)
			return 0, fmt.Errorf("EnsureConfigSnapshot: GitHub source %s requires a fetch client", shown)
		}
		resolvedOID, redirect, probedSubpath, probedRank, ghErr := materializeFromGitHub(ctx, src, shown, staging, markers, fetcher)
		if ghErr != nil {
			_ = safeRemoveAll(staging)
			return 0, ghErr
		}
		oid = resolvedOID
		redirectNotice = redirect
		mechanism = FetchMechanismGitHubTarball
		resolvedSubpath = probedSubpath
		rank = probedRank
	} else {
		resolvedOID, probedSubpath, probedRank, fbErr := materializeFromFallback(ctx, src, staging, markers)
		if fbErr != nil {
			_ = safeRemoveAll(staging)
			return 0, fmt.Errorf("EnsureConfigSnapshot: %w", fbErr)
		}
		oid = resolvedOID
		mechanism = FetchMechanismGitClone
		resolvedSubpath = probedSubpath
		rank = probedRank
	}

	// Surface rename redirect via reporter for one-time visibility.
	if redirectNotice != nil && reporter != nil {
		note := fmt.Sprintf("note: source repo renamed from %s to %s; update your registry to avoid future redirects",
			shownurl.Repo(redirectNotice.OldOwner, redirectNotice.OldRepo), shownurl.Repo(redirectNotice.NewOwner, redirectNotice.NewRepo))
		if envtext.Set("NIWA_GITHUB_API_URL", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS") != "" {
			// A name can be a part of that variable's value.
			note = envtext.Text(ctx, note, "note: the configuration's source repo was renamed; update your registry to avoid future redirects")
		}
		reporter.Log("%s", note)
	}

	// Record what the source supplied before anything local is written into
	// staging, so the next swap can tell the source's paths from everyone
	// else's. See carryLocalPaths.
	if err := writeSnapshotManifest(staging); err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}

	prov := Provenance{
		SourceURL:      sourceURL,
		Host:           src.Host,
		Owner:          src.Owner,
		Repo:           src.Repo,
		Subpath:        resolvedSubpath,
		Ref:            src.Ref,
		ResolvedCommit: oid,
		FetchedAt:      time.Now().UTC(),
		FetchMechanism: mechanism,
	}
	if oid == "" {
		// Marker requires resolved_commit; substitute a placeholder so
		// the write succeeds. Drift detection will refresh on the next
		// apply when oid resolution succeeds.
		prov.ResolvedCommit = "unknown"
	}
	if err := WriteProvenance(staging, prov); err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: write marker: %w", err)
	}

	// Make sure the parent dir exists for the swap.
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return rank, fmt.Errorf("EnsureConfigSnapshot: ensure parent: %w", err)
	}

	// Preserve instance.json across the swap. The atomic swap rotates
	// the entire configDir, which would clobber niwa-managed per-instance
	// state if it weren't copied into staging first. This is the
	// intentional design (per the 2026-04-23 amendment to DESIGN
	// Decision 2): state lives in .niwa/ alongside config-source content,
	// and the snapshot writer carries it through the swap. Issue #74
	// (needs-design) tracks the longer-term refactor where niwa pulls
	// only files it knows about from upstream — at which point the
	// state-vs-source distinction at this seam becomes structurally
	// obvious — but v1 ships the simple carry-over.
	if err := preserveInstanceState(configDir, staging); err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: preserve instance state: %w", err)
	}

	// Preserve dispatch-briefs/ across the swap for the same reason
	// instance.json is preserved: it is niwa-written local state living under
	// the config dir, not upstream source content, so the whole-directory
	// rotation would otherwise destroy it. This is the reported single-repo
	// defect: the /dispatch skill writes a brief here, then `niwa dispatch`
	// runs this refresh on the same config dir before the worker can read it.
	if err := preserveDispatchBriefs(configDir, staging); err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: preserve dispatch briefs: %w", err)
	}

	// Preserve sessions/ for the same reason as the two above: the session
	// mapping store is niwa-written local state under the config dir. Losing it
	// costs more than losing a brief, because a mapping is the only record of
	// which instance a dispatched session became -- so the swap would take the
	// resume handle with it and leave the reaper's mapped sweep with no join.
	if err := preserveSessionMappings(configDir, staging); err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: preserve session mappings: %w", err)
	}

	// Preserve niwa watch's handled set and staged review records. Without
	// them the next watch pass treats every open pull request as never
	// reviewed and stages a second review of one it already reviewed at the
	// same head.
	if err := preserveWatchState(configDir, staging); err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: preserve watch state: %w", err)
	}

	// Carry everything else upstream did not supply. The four steps above
	// name the state niwa itself writes; this one covers what anyone else
	// keeps under the config dir, such as notes and scripts a session at the
	// workspace root keeps next to dispatch-briefs/. Without it the swap
	// deletes them whenever the source has moved, at any apply scope.
	carry, err := carryLocalPaths(configDir, staging)
	if err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: keep local paths under %s: %w", configDir, err)
	}
	if reporter != nil {
		if !carry.HaveManifest && len(carry.Carried) > 0 {
			reporter.Warn("kept %d path(s) under %s that the config source does not supply: %s; delete any the source removed on purpose",
				len(carry.Carried), configDir, strings.Join(carry.Carried, ", "))
		}
		if len(carry.Skipped) > 0 {
			reporter.Warn("dropped %d entr(ies) under %s that are not files, directories or symlinks and cannot be copied: %s",
				len(carry.Skipped), configDir, strings.Join(carry.Skipped, ", "))
		}
	}

	if err := SwapSnapshotAtomic(configDir, staging, reporter); err != nil {
		_ = safeRemoveAll(staging)
		return rank, fmt.Errorf("EnsureConfigSnapshot: %w", err)
	}
	return rank, nil
}

// restoreInterruptedSwap puts configDir back from configDir.prev when a swap
// died between its two renames, and says so: through reporter when there is
// one, on stderr otherwise.
func restoreInterruptedSwap(configDir string, reporter *Reporter) error {
	restored, err := config.RestoreInterruptedSwap(configDir)
	if err != nil || !restored {
		return err
	}
	if reporter != nil {
		reporter.Warn("%s", config.RestoredSwapNotice(configDir))
	} else {
		config.ReportRestoredSwap(os.Stderr, configDir)
	}
	return nil
}

// preserveInstanceState copies <configDir>/instance.json into staging
// when it exists, so the atomic swap doesn't clobber per-instance
// state. No-op when the file isn't present (fresh init, brand-new
// workspace). The closed set of niwa-local state files this helper
// carries currently has one member (StateFile). New niwa-local files
// added in the future extend this list explicitly, not via a naming
// pattern.
func preserveInstanceState(configDir, staging string) error {
	src := filepath.Join(configDir, StateFile)
	data, err := os.ReadFile(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read %s: %w", src, err)
	}
	dst := filepath.Join(staging, StateFile)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", dst, err)
	}
	return nil
}

// preserveDispatchBriefs copies <configDir>/dispatch-briefs/ into staging
// when it exists, so the atomic swap doesn't clobber the task briefs the
// /dispatch skill drops there. It is the directory-tree counterpart to
// preserveInstanceState: dispatch-briefs/ is niwa-written local state under
// the config dir, not upstream source content, so it must ride across the
// swap that otherwise replaces the whole config dir with fetched content.
//
// No-op when the directory is absent (a workspace that never dispatched).
// The copy reuses copySubtree, which skips non-regular entries and enforces
// the same path-safety guards the fallback snapshot copy uses, so a brief
// with a hostile name or a planted symlink cannot escape staging on
// promotion. New niwa-local paths extend the carry-over set explicitly
// (see also preserveInstanceState); Issue #74 tracks the longer-term
// manifest-driven fetch that makes the source-vs-local-state distinction
// structural.
func preserveDispatchBriefs(configDir, staging string) error {
	src := filepath.Join(configDir, dispatchBriefsDirName)
	info, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", src, err)
	}
	if !info.IsDir() {
		// A non-directory at this path is not a brief store; leave it to the
		// swap rather than guessing. This mirrors preserveInstanceState's
		// narrow, explicit carry-over.
		return nil
	}
	dst := filepath.Join(staging, dispatchBriefsDirName)
	if err := copySubtree(src, dst); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return nil
}

// preserveSessionMappings copies <configDir>/sessions/ into staging when it
// exists, so the atomic swap doesn't clobber the session mapping store. It is
// the third member of the carry-over set and follows preserveDispatchBriefs
// exactly, down to leaving a non-directory at the path alone.
//
// What it protects is the only durable record of a dispatched session: which
// instance it became, which agent launched it, and whether keep-alive was
// armed. `niwa dispatch` prints the handle once and writes the mapping here;
// after that the mapping is what `niwa list` and the reaper's mapped sweep
// read. A refresh that dropped it would leave a running worker with no way
// back into it and an instance the reaper can no longer join to a session.
//
// The trigger is not rare. For a non-GitHub config source the swap fires on
// every reconcile; for a GitHub one it fires whenever upstream has moved, so a
// teammate pushing to the shared config repo is enough.
//
// No-op when the directory is absent, which is every workspace that has never
// dispatched and never run an ephemeral session.
func preserveSessionMappings(configDir, staging string) error {
	src := filepath.Join(configDir, sessionsDirName)
	info, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", src, err)
	}
	if !info.IsDir() {
		return nil
	}
	dst := filepath.Join(staging, sessionsDirName)
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return fmt.Errorf("mkdir %s: %w", dst, err)
	}
	if err := copySubtree(src, dst); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	// The store's own writer creates this directory 0700 and its files 0600,
	// while copySubtree creates directories 0755 and MkdirAll is subject to the
	// umask. A carry-over must not quietly widen what the store asked for, so
	// the mode is set explicitly. The files keep their own modes through the
	// copy.
	if err := os.Chmod(dst, info.Mode().Perm()); err != nil {
		return fmt.Errorf("chmod %s: %w", dst, err)
	}
	return nil
}

// preserveWatchState copies niwa watch's state into staging: the handled set
// <configDir>/watch-handled and the staged review records under
// <configDir>/watch/. It is the fourth member of the carry-over set.
//
// The generic carry (carryLocalPaths) would also keep both, but by the rules
// it has for files someone else put there: the first refresh of a snapshot
// without a manifest names them in a warning that invites deleting them, and
// once a manifest exists a source that starts supplying either name stops
// every refresh as a conflict. Both names are reserved instead, and the local
// copy wins over a source file of the same name, as for dispatch-briefs/.
//
// Each piece keeps its mode and is left alone when absent or of the wrong
// kind, as preserveSessionMappings does.
func preserveWatchState(configDir, staging string) error {
	src := filepath.Join(configDir, watchHandledFileName)
	if info, err := os.Lstat(src); err == nil && info.Mode().IsRegular() {
		dst := filepath.Join(staging, watchHandledFileName)
		if err := os.RemoveAll(dst); err != nil {
			return fmt.Errorf("clear %s: %w", dst, err)
		}
		if err := copyRegularFile(src, dst, info.Mode().Perm()); err != nil {
			return fmt.Errorf("copy %s: %w", src, err)
		}
		// The create above is subject to the umask; the copy keeps the mode
		// the handled set's writer chose.
		if err := os.Chmod(dst, info.Mode().Perm()); err != nil {
			return fmt.Errorf("chmod %s: %w", dst, err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", src, err)
	}

	src = filepath.Join(configDir, watchStateDirName)
	info, err := os.Lstat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", src, err)
	}
	if !info.IsDir() {
		return nil
	}
	dst := filepath.Join(staging, watchStateDirName)
	if dstInfo, err := os.Lstat(dst); err == nil && !dstInfo.IsDir() {
		if err := os.Remove(dst); err != nil {
			return fmt.Errorf("clear %s: %w", dst, err)
		}
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return fmt.Errorf("mkdir %s: %w", dst, err)
	}
	if err := copySubtree(src, dst); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := os.Chmod(dst, info.Mode().Perm()); err != nil {
		return fmt.Errorf("chmod %s: %w", dst, err)
	}
	return nil
}

// materializeFromGitHub handles the tarball fetch + extract portion
// of materializeAndSwap for GitHub sources. When src.Subpath is empty
// the function runs the probe pipeline (ProbeAndExtractSubpath) to
// resolve rank-1 vs rank-2 layout against the supplied marker set.
// When src.Subpath is non-empty the explicit-subpath bypass uses
// ExtractSubpath directly and returns the input subpath verbatim
// with rank=1 (explicit subpaths never fire the rank-2 deprecation
// notice — see materializeAndSwap doc case 2).
//
// shownURL is the source URL for the messages (shownurl.Source).
//
// Returns the resolved commit oid (best-effort), any rename-redirect
// observed, the resolved subpath (relative to repo root), and the
// resulting rank.
func materializeFromGitHub(ctx context.Context, src source.Source, shownURL, staging string, markers config.MarkerSet, fetcher FetchClient) (string, *github.RenameRedirect, string, int, error) {
	ref := src.Ref
	if ref == "" {
		ref = "HEAD"
	}

	body, _, status, redirect, err := fetcher.FetchTarball(ctx, src.Owner, src.Repo, ref, "")
	if err != nil {
		return "", nil, "", 0, fmt.Errorf("EnsureConfigSnapshot: fetch %s: %w", shownURL, err)
	}
	if body != nil {
		defer body.Close()
	}
	if status == 304 {
		// Shouldn't happen on an etag-less request; treat as a no-op
		// by leaving the staging dir empty. Caller will fail on empty
		// WriteProvenance if it reaches that point, but the swap
		// won't promote.
		return "", nil, "", 0, fmt.Errorf("EnsureConfigSnapshot: fetch %s returned 304 unexpectedly", shownURL)
	}
	if status != 200 {
		// Construct a typed *github.StatusError so callers can reach the
		// status code via errors.As. Wrap with %w through the same
		// "EnsureConfigSnapshot: fetch <url>" framing the err-bearing
		// branch (line 490) already uses.
		return "", nil, "", 0, fmt.Errorf("EnsureConfigSnapshot: fetch %s: %w", shownURL,
			&github.StatusError{
				StatusCode: status,
				URL:        shownURL,
				Message:    fmt.Sprintf("github: FetchTarball returned %d", status),
			})
	}

	var (
		resolvedSubpath string
		rank            int
	)
	switch {
	case src.Subpath != "":
		// Explicit-subpath bypass: skip probe, extract verbatim.
		if err := github.ExtractSubpath(body, src.Subpath, staging); err != nil {
			return "", nil, "", 0, fmt.Errorf("EnsureConfigSnapshot: extract: %w", err)
		}
		resolvedSubpath = src.Subpath
		rank = 1
	case !markers.HasRank1() && !markers.HasRank2():
		// No-probe whole-repo mode: an empty MarkerSet signals that the
		// caller wants the legacy behaviour where the entire source repo
		// is extracted verbatim. Used by the personal global config
		// overlay path (the user's [global_config] repo, which has its
		// own file convention — `niwa.toml` — outside this PRD's
		// discovery model).
		if err := github.ExtractSubpath(body, "", staging); err != nil {
			return "", nil, "", 0, fmt.Errorf("EnsureConfigSnapshot: extract: %w", err)
		}
		resolvedSubpath = ""
		rank = 0
	default:
		// Discovery mode: probe the tarball, decide rank, then extract.
		sp, r, _, probeErr := github.ProbeAndExtractSubpath(body, markers, config.RankDecider, staging)
		if probeErr != nil {
			return "", nil, "", 0, fmt.Errorf("EnsureConfigSnapshot: probe: %w", probeErr)
		}
		resolvedSubpath = sp
		rank = r
	}

	// Resolve commit oid for the marker. Best effort: if the HeadCommit
	// call fails we still want to swap with what we have.
	oid := ""
	if commitOID, _, _, headErr := fetcher.HeadCommit(ctx, src.Owner, src.Repo, ref, ""); headErr == nil {
		oid = commitOID
	}

	return oid, redirect, resolvedSubpath, rank, nil
}

// materializeFromFallback handles the non-GitHub branch. Three
// modes, mirroring materializeFromGitHub:
//
//   - explicit src.Subpath: skip probe, FetchSubpathViaGitClone
//     verbatim
//   - empty src.Subpath + empty markers: no-probe whole-repo clone
//     (legacy behaviour, used by the personal global config overlay
//     path that has its own niwa.toml file convention)
//   - empty src.Subpath + non-empty markers: ProbeAndFetchSubpath
//     (probe-aware clone + selective copy)
//
// Returns oid, resolved subpath, rank.
func materializeFromFallback(ctx context.Context, src source.Source, staging string, markers config.MarkerSet) (string, string, int, error) {
	switch {
	case src.Subpath != "":
		oid, err := FetchSubpathViaGitClone(ctx, src, staging)
		if err != nil {
			return "", "", 0, err
		}
		return oid, src.Subpath, 1, nil
	case !markers.HasRank1() && !markers.HasRank2():
		// No-probe whole-repo: an empty MarkerSet means the caller
		// wants the entire source repo cloned verbatim. Synthesize an
		// explicit subpath of "" via FetchSubpathViaGitClone — same as
		// the pre-probe-pipeline behaviour.
		oid, err := FetchSubpathViaGitClone(ctx, src, staging)
		if err != nil {
			return "", "", 0, err
		}
		return oid, "", 0, nil
	default:
		sp, rank, _, oid, err := ProbeAndFetchSubpath(ctx, src, markers, config.RankDecider, staging)
		if err != nil {
			return "", "", 0, err
		}
		return oid, sp, rank, nil
	}
}

func readGitOrigin(ctx context.Context, dir string) (string, error) {
	out, err := childproc.Command(context.WithoutCancel(ctx), "git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", fmt.Errorf("git remote get-url: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// parseRemoteURLToSource recognizes https://, git@, and other git
// URL shapes and produces a Source with empty Subpath/Ref. Used by
// the lazy-conversion path to derive the new-model identity from a
// legacy working tree's origin URL.
func parseRemoteURLToSource(remote string) (source.Source, error) {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return source.Source{}, errors.New("empty remote")
	}

	// file:// URL: defer to ParseSourceURL which understands the scheme
	// and synthesizes Owner/Repo from the path. Used by lazy conversion
	// of legacy working trees that were cloned from a local bare repo
	// (test fixtures, intentional offline workflows).
	if strings.HasPrefix(remote, "file://") {
		return ParseSourceURL(remote)
	}

	// SSH form: git@host:owner/repo[.git]
	if strings.HasPrefix(remote, "git@") {
		colon := strings.IndexByte(remote, ':')
		if colon < 0 {
			return source.Source{}, fmt.Errorf("malformed SSH remote %q", shownurl.Or(remote, "origin"))
		}
		host := strings.TrimPrefix(remote[:colon], "git@")
		path := strings.TrimSuffix(remote[colon+1:], ".git")
		parts := strings.SplitN(path, "/", 2)
		if len(parts) != 2 {
			return source.Source{}, fmt.Errorf("malformed SSH path %q", shownurl.Or(path, "origin"))
		}
		s := source.Source{Owner: parts[0], Repo: parts[1]}
		if host != "github.com" {
			s.Host = host
		}
		return s, nil
	}

	// HTTPS / http / git:// form.
	u, err := url.Parse(remote)
	if err != nil {
		// err repeats the URL.
		return source.Source{}, fmt.Errorf("parse remote URL %q: not a URL git reads", shownurl.Or(remote, "origin"))
	}
	if u.Host == "" {
		return source.Source{}, fmt.Errorf("remote URL %q has no host", shownurl.Or(remote, "origin"))
	}
	path := strings.TrimPrefix(u.Path, "/")
	path = strings.TrimSuffix(path, ".git")
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		return source.Source{}, fmt.Errorf("remote URL %q has no owner/repo", shownurl.Or(remote, "origin"))
	}
	s := source.Source{Owner: parts[0], Repo: parts[1]}
	if u.Host != "github.com" {
		s.Host = u.Host
	}
	return s, nil
}
