package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// pauseName is the pause file's name in the workspace's host directory.
const pauseName = "watch-pause.json"

// MaxWaiting is how many requests a pause file's waiting map holds. Past it
// the least recently seen are dropped and the file says so.
const MaxWaiting = 1000

// Waiting item kinds: a request with no staged review, and one whose staged
// review a pass would have continued at a new head.
const (
	WaitingNew    = "new"
	WaitingUpdate = "update"
)

// Pause is the pause file, ~/.niwa/w-<key>/watch-pause.json. Its presence is
// the pause: every pass in the workspace, scheduled or run by hand, polls and
// prunes as usual, then records here what it would have staged or continued
// and stages nothing. `niwa watch resume` reads it and removes it.
type Pause struct {
	Since string `json:"paused_since"`
	// Waiting is keyed by WaitingKey(source, identity), so a request seen by
	// several paused passes is one entry.
	Waiting map[string]WaitingItem `json:"waiting"`
	// Truncated is set once the map reached MaxWaiting and dropped an entry.
	Truncated bool `json:"truncated,omitempty"`
}

// WaitingItem is one request a paused pass would have acted on.
type WaitingItem struct {
	Kind     string `json:"kind"`
	Head     string `json:"head,omitempty"`
	LastSeen string `json:"last_seen"`
}

// Seen is one request a paused pass would have staged (WaitingNew) or
// continued (WaitingUpdate) at Head.
type Seen struct {
	Key  string
	Kind string
	Head string
}

// PausePath is the workspace's pause file path.
func PausePath(home, workspaceRoot string) string {
	return filepath.Join(hostdir.WorkspaceDir(home, workspaceRoot), pauseName)
}

// PauseError is a pause file that exists but can't be read as one. A pass
// fails on it rather than treating the workspace as not paused.
type PauseError struct {
	Path string
	Err  error
}

func (e *PauseError) Error() string {
	return fmt.Sprintf("the pause file %s can't be read (%v); run `niwa watch resume` to clear it", e.Path, e.Err)
}

func (e *PauseError) Unwrap() error { return e.Err }

// LoadPause reads the workspace's pause file. A missing file is (nil, nil):
// not paused. Any other failure is a *PauseError naming the path.
func LoadPause(home, workspaceRoot string) (*Pause, error) {
	path := PausePath(home, workspaceRoot)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &PauseError{Path: path, Err: err}
	}
	var p Pause
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, &PauseError{Path: path, Err: err}
	}
	if _, err := time.Parse(time.RFC3339, p.Since); err != nil {
		return nil, &PauseError{Path: path, Err: fmt.Errorf("paused_since %q is not an RFC 3339 time", SanitizeErrorLine(p.Since))}
	}
	if p.Waiting == nil {
		p.Waiting = map[string]WaitingItem{}
	}
	return &p, nil
}

// SavePause writes the pause file atomically, 0600 in the 0700 host
// directory, as the outcome record is written.
func SavePause(home, workspaceRoot string, p Pause) error {
	if p.Waiting == nil {
		p.Waiting = map[string]WaitingItem{}
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the pause file: %w", err)
	}
	return writeHostFile(home, workspaceRoot, pauseName, append(data, '\n'), "the pause file")
}

// ClearPause removes the pause file. A missing file is not an error.
func ClearPause(home, workspaceRoot string) error {
	err := os.Remove(PausePath(home, workspaceRoot))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing the pause file: %w", err)
	}
	return nil
}

// Observe folds one paused pass into p. Every request in seen is recorded or
// refreshed at now; an entry whose key isn't in polled (the poll no longer
// returns it: closed, or the review request was removed) is dropped. Past
// MaxWaiting the least recently seen entries go, and Truncated is set.
func (p *Pause) Observe(seen []Seen, polled map[string]bool, now time.Time) {
	if p.Waiting == nil {
		p.Waiting = map[string]WaitingItem{}
	}
	at := now.UTC().Format(time.RFC3339)
	for k := range p.Waiting {
		if !polled[k] {
			delete(p.Waiting, k)
		}
	}
	for _, s := range seen {
		p.Waiting[s.Key] = WaitingItem{Kind: s.Kind, Head: s.Head, LastSeen: at}
	}
	if len(p.Waiting) <= MaxWaiting {
		return
	}
	keys := make([]string, 0, len(p.Waiting))
	for k := range p.Waiting {
		keys = append(keys, k)
	}
	// Oldest first; ties by key so the drop is deterministic.
	sort.Slice(keys, func(i, j int) bool {
		a, b := p.Waiting[keys[i]].LastSeen, p.Waiting[keys[j]].LastSeen
		if a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys[:len(keys)-MaxWaiting] {
		delete(p.Waiting, k)
	}
	p.Truncated = true
}

// Arrivals is resume's count of what arrived while paused.
type Arrivals struct {
	New     int
	Updates int
}

// Total is every arrival.
func (a Arrivals) Total() int { return a.New + a.Updates }

// stagedHead is the head a staged record was staged at, in the terms a paused
// pass records a waiting request's head: a review's dispatched SHA, or a
// document's commit.
func stagedHead(r StagedRecord) string {
	if r.IsDocument() {
		return r.Commit
	}
	return r.DispatchedSHA
}

// CountArrivals splits p's waiting requests against the staged records as
// they stand now: one with no staged record is new, one whose staged review
// was dispatched at a different head is an update, and one staged at the
// item's head is already handled and not counted.
func CountArrivals(p *Pause, recs []StagedRecord) Arrivals {
	var a Arrivals
	if p == nil {
		return a
	}
	heads := map[string][]string{}
	for _, r := range recs {
		k := WaitingKey(SourceOf(r), RequestIdentity(r))
		heads[k] = append(heads[k], stagedHead(r))
	}
	for k, item := range p.Waiting {
		staged, ok := heads[k]
		switch {
		case !ok:
			a.New++
		case item.Head != "" && slices.Contains(staged, item.Head):
			// Staged at the head the pass saw: nothing new to look at.
		default:
			a.Updates++
		}
	}
	return a
}
