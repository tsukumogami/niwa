package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// launchFailuresRelPath is the workspace-relative record of review launches
// Claude Code refused, beside the handled set.
const launchFailuresRelPath = ".niwa/watch-launch-failures.json"

// Backoff for a PR whose launch keeps being refused at the same head. The
// first refusal is retried by the next pass. From the second on, a pass waits
// LaunchRetryBase after the last attempt, doubling with each further refusal,
// up to LaunchRetryMax. A refused attempt provisions and removes an instance
// each time, and keeps one when the removal rule finds something in it to
// keep, so retrying on every pass of a five-minute schedule would churn or
// pile them up; the cap still retries a few times a day, so a refusal fixed
// later is picked up without a push.
const (
	LaunchRetryBase = 15 * time.Minute
	LaunchRetryMax  = 6 * time.Hour
)

// LaunchFailure is one PR's refused launches at one head.
type LaunchFailure struct {
	// Head is the PR head the refused launches were staged at. A pass that
	// finds the PR at another head starts again.
	Head string `json:"head"`
	// Attempts counts the refused launches at Head.
	Attempts int       `json:"attempts"`
	FirstAt  time.Time `json:"first_at"`
	LastAt   time.Time `json:"last_at"`
	// Error is the last refusal's first line, sanitized.
	Error string `json:"error,omitempty"`
	// KeptInstances are the instances the removal rule kept after a refused
	// launch, oldest first, so the pass can name them for a person to remove.
	KeptInstances []string `json:"kept_instances,omitempty"`
}

// NextRetry is the earliest time a pass may launch the PR again at f.Head:
// the last attempt itself after one refusal, so the next pass retries, and
// LaunchRetryBase doubled per refusal past the second, capped at
// LaunchRetryMax, after that.
func (f LaunchFailure) NextRetry() time.Time {
	if f.Attempts <= 1 {
		return f.LastAt
	}
	wait := LaunchRetryBase
	for i := 2; i < f.Attempts && wait < LaunchRetryMax; i++ {
		wait *= 2
	}
	if wait > LaunchRetryMax {
		wait = LaunchRetryMax
	}
	return f.LastAt.Add(wait)
}

// Waiting reports whether a pass at now must leave the item alone at head:
// the refusals were recorded at that same head and their backoff hasn't run
// out. A record at another head never holds a pass.
func (f LaunchFailure) Waiting(head string, now time.Time) bool {
	return f.Head == head && now.Before(f.NextRetry())
}

// LaunchFailureLog is one workspace-relative refused-launch record: a map of
// LaunchFailure by item identity, in a file of its own. Reviews and
// documents each keep one, so each source prunes its own items without
// reading the other's keys.
type LaunchFailureLog struct {
	relPath string
}

// ReviewLaunchFailures is the review source's record, keyed by PR identity
// (HandledIdentity). The package-level functions below read and write it.
var ReviewLaunchFailures = LaunchFailureLog{relPath: launchFailuresRelPath}

// DocumentLaunchFailures is the document source's record of stagings that
// failed after an instance was provisioned, keyed by document key (DocKey),
// each failure's head the accepted commit.
var DocumentLaunchFailures = LaunchFailureLog{relPath: ".niwa/watch-document-failures.json"}

// LoadLaunchFailures reads the review source's record (ReviewLaunchFailures).
func LoadLaunchFailures(workspaceRoot string) (map[string]LaunchFailure, error) {
	return ReviewLaunchFailures.Load(workspaceRoot)
}

// RecordLaunchFailure records a refused review launch in ReviewLaunchFailures.
func RecordLaunchFailure(workspaceRoot, id, head, errLine, kept string, now time.Time) (LaunchFailure, error) {
	return ReviewLaunchFailures.Record(workspaceRoot, id, head, errLine, kept, now)
}

// ClearLaunchFailure drops a PR's record from ReviewLaunchFailures.
func ClearLaunchFailure(workspaceRoot, id string) error {
	return ReviewLaunchFailures.Clear(workspaceRoot, id)
}

// PruneLaunchFailures keeps only the requested PRs in ReviewLaunchFailures.
func PruneLaunchFailures(workspaceRoot string, requested map[string]bool) error {
	return ReviewLaunchFailures.Prune(workspaceRoot, requested)
}

// Load reads the record, keyed by item identity. A missing record is an
// empty map. A record that can't be parsed is read as empty too: it only
// delays retries, and a broken one must not stop every later pass from
// staging.
func (l LaunchFailureLog) Load(workspaceRoot string) (map[string]LaunchFailure, error) {
	m := map[string]LaunchFailure{}
	data, err := os.ReadFile(filepath.Join(workspaceRoot, l.relPath))
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the refused-launch record: %w", err)
	}
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return map[string]LaunchFailure{}, nil
	}
	return m, nil
}

// Record records a refused launch of the item id at head. A failure already
// recorded at the same head counts one more attempt; one at another head is
// replaced. kept, when not empty, is the instance the removal rule kept. It
// returns the record as written.
func (l LaunchFailureLog) Record(workspaceRoot, id, head, errLine, kept string, now time.Time) (LaunchFailure, error) {
	m, err := l.Load(workspaceRoot)
	if err != nil {
		return LaunchFailure{}, err
	}
	now = now.UTC()
	f, ok := m[id]
	if !ok || f.Head != head {
		f = LaunchFailure{Head: head, FirstAt: now}
	}
	f.Attempts++
	f.LastAt = now
	f.Error = SanitizeErrorLine(errLine)
	if kept != "" {
		f.KeptInstances = append(f.KeptInstances, kept)
	}
	m[id] = f
	return f, l.write(workspaceRoot, m)
}

// Clear drops the item id's record, as a successful stage does. It writes
// nothing when there is no record.
func (l LaunchFailureLog) Clear(workspaceRoot, id string) error {
	m, err := l.Load(workspaceRoot)
	if err != nil {
		return err
	}
	if _, ok := m[id]; !ok {
		return nil
	}
	delete(m, id)
	return l.write(workspaceRoot, m)
}

// Prune keeps only the records of items in keep, so an item the source no
// longer has in play leaves nothing behind. It writes nothing when nothing is
// dropped.
func (l LaunchFailureLog) Prune(workspaceRoot string, keep map[string]bool) error {
	m, err := l.Load(workspaceRoot)
	if err != nil {
		return err
	}
	dropped := false
	for id := range m {
		if !keep[id] {
			delete(m, id)
			dropped = true
		}
	}
	if !dropped {
		return nil
	}
	return l.write(workspaceRoot, m)
}

// write rewrites the record atomically (temp file + rename), removing it
// once it holds nothing.
func (l LaunchFailureLog) write(workspaceRoot string, m map[string]LaunchFailure) error {
	path := filepath.Join(workspaceRoot, l.relPath)
	if len(m) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing the refused-launch record: %w", err)
		}
		return nil
	}
	// encoding/json writes map keys sorted, so the file is deterministic.
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the refused-launch record: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating .niwa dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "watch-launch-failures-*.tmp")
	if err != nil {
		return fmt.Errorf("writing the refused-launch record: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the refused-launch record: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the refused-launch record: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("writing the refused-launch record: %w", err)
	}
	return nil
}
