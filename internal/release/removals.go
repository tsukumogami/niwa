package release

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// RemovalSchema is a removal record's schema.
const RemovalSchema = "niwa.removal/v1"

// Retention is how long a removal record is kept after the removal it
// records. Records are pruned by their own removed_at, never by file time.
const Retention = 30 * 24 * time.Hour

// maxRemovalFile caps the removal record the reader reads.
const maxRemovalFile = 16 << 20

// Waived is one item a forced removal let go without a release: a check of
// the removal rule that would have kept the instance, or a finding of the
// unpushed-work scan, which the person overrode with --force or
// --discard-unpushed. Check is the rule's check name, Evidence the text it
// kept the instance with, and Paths the paths it names relative to the
// instance.
type Waived struct {
	Check    string   `json:"check"`
	Evidence string   `json:"evidence"`
	Paths    []string `json:"paths,omitempty"`
}

// LetGo is one commit only a clone's logs held that the removal rule let go,
// and the rule's reason. Repo is the repository's path relative to the
// instance.
type LetGo struct {
	Repo    string `json:"repo"`
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
	Reason  string `json:"reason"`
}

// Removal is the record of one removal that let released or waived items, or
// leftover commits, go. It outlives the instance it names.
type Removal struct {
	Instance      string
	Created       time.Time
	WorkspaceRoot string
	RemovedAt     time.Time
	Released      []Release
	Waived        []Waived
	LetGo         []LetGo
}

// removalFile is a removal record on disk.
type removalFile struct {
	Schema        string    `json:"schema"`
	Instance      string    `json:"instance"`
	Created       time.Time `json:"created"`
	WorkspaceRoot string    `json:"workspace_root"`
	RemovedAt     time.Time `json:"removed_at"`
	Released      []entry   `json:"released"`
	Waived        []Waived  `json:"waived,omitempty"`
	LetGo         []LetGo   `json:"let_go,omitempty"`
}

// WriteRemoval writes r as a new record under ~/.niwa/w-<key>/removals/,
// named for the instance, its creation time, the removal time and a random
// part, so two removals of instances that shared a name stay two records. It
// syncs the file and then the directory before it returns, so a removal that
// deletes the instance after it can't lose the record to a crash. A removal
// whose record write fails must keep the instance. It returns the record's
// file name, which DropRemoval takes when a later step keeps the instance
// after all.
func WriteRemoval(home, workspaceRoot string, r Removal) (string, error) {
	if home == "" {
		return "", errors.New("the home directory can't be resolved")
	}
	if !validInstance(r.Instance) {
		return "", fmt.Errorf("instance name %q can't name a removal record", r.Instance)
	}
	if r.RemovedAt.IsZero() {
		return "", errors.New("the removal has no time")
	}
	if len(r.Released) == 0 && len(r.Waived) == 0 && len(r.LetGo) == 0 {
		return "", errors.New("a removal record lists at least one released or waived item, or a commit let go")
	}
	f := removalFile{
		Schema:        RemovalSchema,
		Instance:      r.Instance,
		Created:       r.Created.UTC(),
		WorkspaceRoot: r.WorkspaceRoot,
		RemovedAt:     r.RemovedAt.UTC(),
		Waived:        r.Waived,
		LetGo:         r.LetGo,
	}
	f.Released = []entry{}
	for _, rel := range r.Released {
		f.Released = append(f.Released, toEntry(rel))
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')

	dir := hostdir.RemovalsDir(home, workspaceRoot)
	if err := ensureStoreDir(home, workspaceRoot, dir); err != nil {
		return "", err
	}
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%d-%d-%s.json", r.Instance, r.Created.UTC().Unix(), r.RemovedAt.UTC().UnixNano(), hex.EncodeToString(rnd[:]))
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return "", fmt.Errorf("a removal record named %s already exists", name)
	}
	if err := atomicWrite(dir, name, data); err != nil {
		return "", err
	}
	return name, nil
}

// DropRemoval deletes the removal record WriteRemoval wrote under name, for
// a removal that wrote its record and then kept the instance after all, so
// the log shows no removal that didn't happen. It then syncs the directory.
// A missing record is no error; a name that isn't a record's plain file
// name is refused.
func DropRemoval(home, workspaceRoot, name string) error {
	if home == "" {
		return errors.New("the home directory can't be resolved")
	}
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
		return fmt.Errorf("%q doesn't name a removal record", name)
	}
	dir := hostdir.RemovalsDir(home, workspaceRoot)
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return syncDir(dir)
}

// Removals lists the removal records in the workspace's store, newest
// removal first, only instance's when instance isn't empty. Before it
// lists, it deletes every record whose own removed_at is more than Retention
// before now. A record it can't read as niwa's own is skipped and never
// deleted. A missing store is no records.
func Removals(home, workspaceRoot string, now time.Time, instance string) ([]Removal, error) {
	if home == "" {
		return nil, errors.New("the home directory can't be resolved")
	}
	dir := hostdir.RemovalsDir(home, workspaceRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Removal
	for _, de := range entries {
		name := de.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") || !de.Type().IsRegular() {
			continue
		}
		p := filepath.Join(dir, name)
		rf, ok := readRemoval(p)
		if !ok {
			continue
		}
		if now.Sub(rf.RemovedAt) > Retention {
			_ = os.Remove(p)
			continue
		}
		if instance != "" && rf.Instance != instance {
			continue
		}
		rec := Removal{Instance: rf.Instance, Created: rf.Created, WorkspaceRoot: rf.WorkspaceRoot, RemovedAt: rf.RemovedAt, Waived: rf.Waived, LetGo: rf.LetGo}
		for _, e := range rf.Released {
			if r, ok := e.release(); ok {
				rec.Released = append(rec.Released, r)
			}
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].RemovedAt.After(out[j].RemovedAt) })
	return out, nil
}

// readRemoval reads a removal record as only niwa's own passes: a regular
// file, never followed through a symlink, owned by the user, mode 0600,
// under the size cap, decoding strictly with the right schema and a removal
// time.
func readRemoval(p string) (removalFile, bool) {
	fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return removalFile{}, false
	}
	fh := os.NewFile(uintptr(fd), p)
	defer fh.Close()
	info, err := fh.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !hostdir.OwnedByUser(info) || info.Size() > maxRemovalFile {
		return removalFile{}, false
	}
	data, err := io.ReadAll(io.LimitReader(fh, maxRemovalFile+1))
	if err != nil || len(data) > maxRemovalFile {
		return removalFile{}, false
	}
	var rf removalFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rf); err != nil || rf.Schema != RemovalSchema || rf.RemovedAt.IsZero() || !validInstance(rf.Instance) {
		return removalFile{}, false
	}
	return rf, true
}
