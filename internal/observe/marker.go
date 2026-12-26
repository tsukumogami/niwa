package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// Marker is the file dispatch writes for each session the watcher is to
// observe, watched/<session_id>.json. niwa resume writes one for the session it
// brought back (WriteResumedMarker), and the watcher fills in the ones missing
// at its start. The watcher observes only the sessions
// these name, so a person's own sessions are never read.
type Marker struct {
	SessionID     string `json:"session_id"`
	DispatchID    string `json:"dispatch_id"`
	WorkspaceRoot string `json:"workspace_root"`
	Instance      string `json:"instance"`
	// DispatchedAt is when dispatch, or niwa resume, handed the session over.
	DispatchedAt time.Time `json:"dispatched_at"`
	// RecordedID is the id niwa's own records name the session by, when that
	// isn't SessionID: the runner continued the session under a new id, and
	// niwa's records still hold the one before. Recorded reads it.
	RecordedID string `json:"recorded_id,omitempty"`
	// PreviousID is the id this marker's session was watched under before
	// SessionID. The move to the new id sets it, and it is cleared once a line
	// under the new id, naming this one, is on the record. Until then it is
	// also the move's journal: while a marker under PreviousID is still
	// there, the move isn't finished (followIDs).
	PreviousID string `json:"previous_id,omitempty"`
	// IDLeftAt is when this marker last stopped naming an id its session had:
	// when the watcher noticed such a move, or when niwa resume made one. The
	// transcript under that id isn't read any more, and a person may have typed
	// there right before, so the time counts as an entry niwa can't place and
	// holds the session for PersonWindow. It is zero when no such move was
	// seen (two between passes look like one), and in a marker of a niwa that
	// didn't write it.
	IDLeftAt time.Time `json:"id_left_at,omitzero"`
}

// Recorded is the id niwa's records name m's session by: its launch record,
// mapping, wait record, stop note and wake record. SessionID is the one it
// runs under, which the listing, the transcript, the status record and the
// delivery ledger go by.
func (m Marker) Recorded() string {
	if m.RecordedID != "" {
		return m.RecordedID
	}
	return m.SessionID
}

// withRecorded is m with id as the one niwa's records name.
func (m Marker) withRecorded(id string) Marker {
	if id == m.SessionID {
		id = ""
	}
	m.RecordedID = id
	return m
}

// replacing is m, which takes the place of old, another marker of its session,
// at now. It keeps the later IDLeftAt of the two, and gets now for it when old
// names an id m doesn't.
func (m Marker) replacing(old Marker, now time.Time) Marker {
	if old.IDLeftAt.After(m.IDLeftAt) {
		m.IDLeftAt = old.IDLeftAt
	}
	if !m.names(old.SessionID) || !m.names(old.Recorded()) {
		m.IDLeftAt = now
	}
	return m
}

// sameDispatch reports whether m and o were written for one dispatch. The
// dispatch id of a marker filled in later can be a word many share, so the
// instance and the root count too.
func (m Marker) sameDispatch(o Marker) bool {
	return m.DispatchID == o.DispatchID && m.WorkspaceRoot == o.WorkspaceRoot && m.Instance == o.Instance
}

// markerMax bounds a marker read. A real one is a few hundred bytes.
const markerMax = 64 << 10

const markerSuffix = ".json"

// validate refuses a marker whose ids aren't bare names or whose paths
// aren't absolute and clean, so nothing read from one can name a path
// elsewhere.
func (m Marker) validate() error {
	if !runner.BareName(m.SessionID) {
		return errors.New("its session id is not a bare name")
	}
	if !runner.BareName(m.DispatchID) {
		return errors.New("its dispatch id is not a bare name")
	}
	if m.RecordedID != "" && !runner.BareName(m.RecordedID) {
		return errors.New("its recorded id is not a bare name")
	}
	if m.PreviousID != "" && (!runner.BareName(m.PreviousID) || m.PreviousID == m.SessionID) {
		return errors.New("its previous id is not the bare name of another session")
	}
	for _, p := range []struct{ name, value string }{{"workspace root", m.WorkspaceRoot}, {"instance", m.Instance}} {
		if !filepath.IsAbs(p.value) || filepath.Clean(p.value) != p.value {
			return fmt.Errorf("its %s is not an absolute, clean path", p.name)
		}
	}
	if m.DispatchedAt.IsZero() {
		return errors.New("it records no dispatch time")
	}
	return nil
}

// WriteMarker writes m into watchedDir as <session_id>.json, replacing an
// earlier marker for the same session. The file is written beside its final
// name and renamed into place, so a reader never sees half a marker, and is
// created 0600. watchedDir must already exist; hostdir.EnsureObserverTree
// makes it.
func WriteMarker(watchedDir string, m Marker) error {
	if err := m.validate(); err != nil {
		return fmt.Errorf("not writing the marker for session %q: %w", m.SessionID, err)
	}
	m.DispatchedAt, m.IDLeftAt = m.DispatchedAt.UTC(), m.IDLeftAt.UTC()
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(watchedDir, "."+m.SessionID+".tmp-*")
	if err != nil {
		return fmt.Errorf("writing the marker for session %s: %w", m.SessionID, err)
	}
	tmpPath := tmp.Name()
	_, werr := tmp.Write(append(data, '\n'))
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmpPath, filepath.Join(watchedDir, m.SessionID+markerSuffix))
	}
	if werr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("writing the marker for session %s: %w", m.SessionID, werr)
	}
	return nil
}

// WriteResumedMarker writes m, the marker of a session niwa resume brought
// back, whose records named it recordedID before. A session that still has a
// marker gets no second one: the one it has stays under the id it is under,
// where the watcher finds the new id by itself (followIDs), and takes the rest
// from m. Its new time tells a pass that has read the old one that the session
// is back (removeReadMarker), and its dispatch id is the one niwa's records can
// be followed by, where a filled-in marker may have none.
//
// A marker written here that doesn't name recordedID has left that id, and its
// IDLeftAt is the resume's time.
//
// Where a pass moves the marker to the new id between the read and the write
// here, the old id gets its marker back and the session has two for a moment.
// The next pass finds both to be one dispatch's and joins them (move).
func WriteResumedMarker(watchedDir string, m Marker, recordedID string) error {
	// A marker that can't be used is no marker of this session's.
	there, _ := ReadMarkers(watchedDir)
	found := false
	for _, old := range there {
		if old.DispatchID != m.DispatchID && !old.names(m.SessionID) && !old.names(recordedID) {
			continue
		}
		found = true
		next := m
		next.SessionID, next.RecordedID, next.PreviousID, next.IDLeftAt = old.SessionID, old.RecordedID, old.PreviousID, old.IDLeftAt
		if !next.names(recordedID) {
			next.IDLeftAt = m.DispatchedAt
		}
		if err := WriteMarker(watchedDir, next); err != nil {
			return err
		}
	}
	if found {
		return nil
	}
	if !m.names(recordedID) {
		m.IDLeftAt = m.DispatchedAt
	}
	return WriteMarker(watchedDir, m)
}

// names reports whether id is one m's session goes by: the one it runs under
// or the one niwa's records had for it.
func (m Marker) names(id string) bool {
	return id == m.SessionID || id == m.Recorded()
}

// forgetPreviousID writes the marker of read's session again without the id it
// was moved from. It takes the rest from the marker as it is now, since niwa
// resume may have written it after the pass read it.
func forgetPreviousID(watchedDir string, read Marker) error {
	m, err := readMarker(filepath.Join(watchedDir, read.SessionID+markerSuffix), read.SessionID)
	if err != nil {
		m = read
	}
	m.PreviousID = ""
	return WriteMarker(watchedDir, m)
}

// removeReadMarker removes the marker of read's session from watchedDir, unless
// it isn't the one read any more: niwa resume writes the session's marker again
// when it brings the session back, and a pass that read the one before knows
// nothing of that. One that can't be read is left too, as every pass leaves
// such a marker. gone reports whether the session has no marker now.
//
// A marker written between the check here and the removal right after it is
// still lost, and the session is then unwatched until a watcher next starts.
func removeReadMarker(watchedDir string, read Marker) (gone bool, err error) {
	path := filepath.Join(watchedDir, read.SessionID+markerSuffix)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	now, err := readMarker(path, read.SessionID)
	if err != nil {
		return false, fmt.Errorf("not removing the marker for session %s: %w", read.SessionID, err)
	}
	if !now.DispatchedAt.Equal(read.DispatchedAt) {
		return false, nil
	}
	if err := RemoveMarker(watchedDir, read.SessionID); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveMarker removes the marker for sessionID from watchedDir. A marker
// already gone is no error. The id must be a bare name, so the removal can't
// reach outside watchedDir.
func RemoveMarker(watchedDir, sessionID string) error {
	if !runner.BareName(sessionID) {
		return fmt.Errorf("not removing the marker for session %q: its id is not a bare name", sessionID)
	}
	if err := os.Remove(filepath.Join(watchedDir, sessionID+markerSuffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the marker for session %s: %w", sessionID, err)
	}
	return nil
}

// ReadMarkers reads every marker in watchedDir, sorted by session id. A
// missing directory holds none. Each marker that can't be used (not a regular
// file of the user's, too large, not a marker, or naming another session than
// its file name) is skipped and returned as an error, so one bad file never
// stops the watcher from observing the rest. Names starting with a dot, which
// WriteMarker uses while it writes, and names not ending in .json are not
// markers and are passed over.
func ReadMarkers(watchedDir string) ([]Marker, []error) {
	entries, err := os.ReadDir(watchedDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []error{fmt.Errorf("listing the watched sessions in %s: %w", watchedDir, err)}
	}
	var markers []Marker
	var bad []error
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, markerSuffix) {
			continue
		}
		m, err := readMarker(filepath.Join(watchedDir, name), strings.TrimSuffix(name, markerSuffix))
		if err != nil {
			bad = append(bad, fmt.Errorf("skipping the marker %q: %w", name, err))
			continue
		}
		markers = append(markers, m)
	}
	sort.Slice(markers, func(i, j int) bool { return markers[i].SessionID < markers[j].SessionID })
	return markers, bad
}

// readMarker reads one marker file without following a symlink or blocking on
// a FIFO, and checks it names the session its file is named for.
func readMarker(path, stem string) (Marker, error) {
	data, err := readPrivateFile(path, markerMax)
	if err != nil {
		return Marker{}, err
	}
	var m Marker
	if err := json.Unmarshal(data, &m); err != nil {
		return Marker{}, errors.New("it is not a marker")
	}
	if err := m.validate(); err != nil {
		return Marker{}, err
	}
	if m.SessionID != stem {
		return Marker{}, errors.New("it names another session than its file name")
	}
	return m, nil
}

// readPrivateFile reads path, which must be a regular file the user owns, no
// larger than max, opened without following a symlink and without blocking.
func readPrivateFile(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening it (only a regular file is read, never through a symlink): %w", err)
	}
	defer f.Close()
	if _, err := checkPrivateFile(f); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, fmt.Errorf("reading it: %w", err)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("it is larger than %d bytes", max)
	}
	return data, nil
}

// checkPrivateFile refuses an open file unless it is a regular file the user
// owns that no one else can read or write.
func checkPrivateFile(f *os.File) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspecting it: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("it is not a regular file (mode %s)", info.Mode().Type())
	}
	if !hostdir.OwnedByUser(info) {
		return nil, errors.New("it is not owned by the current user")
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("it has mode %04o, which others can reach; want 0600", perm)
	}
	return info, nil
}
