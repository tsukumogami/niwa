package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// Schema is the release file's schema.
const Schema = "niwa.release/v1"

// maxReleaseFile caps the release file the reader reads. One entry is well
// under a kilobyte, so the cap only bounds what a planted file can make niwa
// hold.
const maxReleaseFile = 1 << 20

// The check words a stored entry carries.
const (
	checkChecked   = "checked"
	checkUnchecked = "unchecked"
)

// Causes a release could not be checked for. Each is a closed word; an
// unchecked entry carrying any other reads as no release.
const (
	CauseNotGitHub    = "not-github"
	CauseAccessDenied = "access-denied"
	CauseNotFound     = "not-found"
	CauseForgeError   = "forge-error"
)

func validCause(c string) bool {
	switch c {
	case CauseNotGitHub, CauseAccessDenied, CauseNotFound, CauseForgeError:
		return true
	}
	return false
}

// file is the release file on disk.
type file struct {
	Schema   string            `json:"schema"`
	Instance string            `json:"instance"`
	Created  time.Time         `json:"created"`
	Releases []json.RawMessage `json:"releases"`
}

// entry is one release as stored.
type entry struct {
	Repo        string      `json:"repo"`
	Kind        Kind        `json:"kind"`
	Name        string      `json:"name"`
	Commit      string      `json:"commit"`
	Proof       string      `json:"proof"`
	APIBase     string      `json:"api_base,omitempty"`
	Check       string      `json:"check"`
	Cause       string      `json:"cause,omitempty"`
	ReleasedBy  Attribution `json:"released_by"`
	NiwaVersion string      `json:"niwa_version"`
	ReleasedAt  time.Time   `json:"released_at"`
}

func toEntry(r Release) entry {
	e := entry{
		Repo:        r.Item.Repo,
		Kind:        r.Item.Kind,
		Name:        r.Item.Name,
		Commit:      r.Commit,
		Proof:       r.Proof,
		APIBase:     r.APIBase,
		Check:       checkChecked,
		ReleasedBy:  r.ReleasedBy,
		NiwaVersion: r.NiwaVersion,
		ReleasedAt:  r.ReleasedAt.UTC(),
	}
	if e.ReleasedBy.Evidence == nil {
		e.ReleasedBy.Evidence = []string{}
	}
	if !r.Checked {
		e.Check = checkUnchecked
		e.Cause = r.Cause
	}
	return e
}

// release is e as a Release, and whether e passes every check an entry must:
// one that doesn't is no release.
func (e entry) release() (Release, bool) {
	r := Release{
		Item:        Item{Repo: e.Repo, Kind: e.Kind, Name: e.Name},
		Commit:      e.Commit,
		Proof:       e.Proof,
		APIBase:     e.APIBase,
		ReleasedBy:  e.ReleasedBy,
		NiwaVersion: e.NiwaVersion,
		ReleasedAt:  e.ReleasedAt,
	}
	switch e.Check {
	case checkChecked:
		if e.Cause != "" {
			return Release{}, false
		}
		r.Checked = true
	case checkUnchecked:
		if !validCause(e.Cause) {
			return Release{}, false
		}
		r.Cause = e.Cause
	default:
		return Release{}, false
	}
	if err := ValidateItem(r.Item); err != nil {
		return Release{}, false
	}
	if !IsCommitID(e.Commit) || e.Proof == "" || !printable(e.Proof) || e.ReleasedAt.IsZero() {
		return Release{}, false
	}
	switch e.ReleasedBy.Kind {
	case AttributionPerson, AttributionAgent, AttributionUnknown:
	default:
		return Release{}, false
	}
	return r, true
}

// ValidateItem checks an item's shape: a repository path inside the
// instance with no dot, empty or absolute segment, a known kind and a
// printable name. It says nothing about whether the instance holds the item.
func ValidateItem(it Item) error {
	if it.Repo == "" || strings.HasPrefix(it.Repo, "/") || strings.Contains(it.Repo, "\\") || path.Clean(it.Repo) != it.Repo || !printable(it.Repo) {
		return fmt.Errorf("repository path %q isn't a path inside the instance", it.Repo)
	}
	for _, seg := range strings.Split(it.Repo, "/") {
		if seg == "." || seg == ".." || seg == "" {
			return fmt.Errorf("repository path %q isn't a path inside the instance", it.Repo)
		}
	}
	switch it.Kind {
	case KindBranch, KindDetached:
	default:
		return fmt.Errorf("item kind %q isn't branch or detached", it.Kind)
	}
	if it.Name == "" || !printable(it.Name) {
		return errors.New("the item's name is empty or holds a control character")
	}
	return nil
}

func printable(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

// validInstance reports whether name is a single path element that can name
// a release file.
func validInstance(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) && printable(name)
}

// FilePath is the release file of one instance,
// ~/.niwa/w-<key>/releases/<instance>.json.
func FilePath(home, workspaceRoot, instance string) string {
	return filepath.Join(hostdir.ReleasesDir(home, workspaceRoot), instance+".json")
}

// Load reads the releases the instance named instance holds, bound to its
// creation time created. It never fails: a missing, unreadable, symlinked,
// foreign-owned, wider-than-0600, oversized, malformed, wrong-schema,
// wrong-instance or wrong-creation-time file reads as no release, and an
// entry that fails its own checks voids only itself.
func Load(home, workspaceRoot, instance string, created time.Time) Set {
	if home == "" || !validInstance(instance) || created.IsZero() {
		return Set{}
	}
	f, ok := readFile(FilePath(home, workspaceRoot, instance))
	if !ok || f.Instance != instance || !f.Created.Equal(created) {
		return Set{}
	}
	var out []Release
	for _, raw := range f.Releases {
		var e entry
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&e); err != nil {
			continue
		}
		if r, ok := e.release(); ok {
			out = append(out, r)
		}
	}
	return Set{releases: out}
}

// readFile reads and decodes a release file the way only niwa's own file
// passes: a regular file, never followed through a symlink, owned by the
// user, mode exactly 0600, under the size cap, decoding strictly with the
// right schema.
func readFile(p string) (file, bool) {
	fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return file{}, false
	}
	fh := os.NewFile(uintptr(fd), p)
	defer fh.Close()
	info, err := fh.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !hostdir.OwnedByUser(info) || info.Size() > maxReleaseFile {
		return file{}, false
	}
	data, err := io.ReadAll(io.LimitReader(fh, maxReleaseFile+1))
	if err != nil || len(data) > maxReleaseFile {
		return file{}, false
	}
	var f file
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil || f.Schema != Schema {
		return file{}, false
	}
	return f, true
}

// Put writes r into the instance's release file, replacing any release of
// the same item. The file is bound to instance and created; a file there
// that isn't niwa's own, or that is bound to an earlier instance of the same
// name, is replaced by one holding r alone. The write goes through a temp
// file, fsync and rename, in a 0700 directory the user owns.
func Put(home, workspaceRoot, instance string, created time.Time, r Release) error {
	if home == "" {
		return errors.New("the home directory can't be resolved")
	}
	if !validInstance(instance) {
		return fmt.Errorf("instance name %q can't name a release file", instance)
	}
	if created.IsZero() {
		return errors.New("the instance records no creation time")
	}
	if err := ValidateItem(r.Item); err != nil {
		return err
	}
	if !IsCommitID(r.Commit) {
		return fmt.Errorf("commit %q isn't a full commit id", r.Commit)
	}
	if !r.Checked && !validCause(r.Cause) {
		return fmt.Errorf("an unchecked release needs a cause, not %q", r.Cause)
	}
	if r.ReleasedBy.Kind == "" {
		r.ReleasedBy.Kind = AttributionUnknown
	}

	kept := Load(home, workspaceRoot, instance, created).All()
	var releases []json.RawMessage
	for _, k := range kept {
		if k.Item == r.Item {
			continue
		}
		b, err := json.Marshal(toEntry(k))
		if err != nil {
			return err
		}
		releases = append(releases, b)
	}
	b, err := json.Marshal(toEntry(r))
	if err != nil {
		return err
	}
	releases = append(releases, b)
	return writeFile(home, workspaceRoot, instance, file{
		Schema:   Schema,
		Instance: instance,
		Created:  created.UTC(),
		Releases: releases,
	})
}

// Withdraw drops the release of it from the instance's release file and
// reports whether there was one. Only a file Load would read as niwa's own,
// bound to instance and created, is changed: every other release keeps its
// stored bytes, the rewrite goes through the same temp file, fsync and
// rename Put uses, and the file is removed once no release is left in it.
// No release of it, or a file that isn't niwa's own, writes nothing and
// returns false.
func Withdraw(home, workspaceRoot, instance string, created time.Time, it Item) (bool, error) {
	if home == "" || !validInstance(instance) || created.IsZero() {
		return false, nil
	}
	p := FilePath(home, workspaceRoot, instance)
	f, ok := readFile(p)
	if !ok || f.Instance != instance || !f.Created.Equal(created) {
		return false, nil
	}
	found := false
	left := 0
	var kept []json.RawMessage
	for _, raw := range f.Releases {
		var e entry
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&e) == nil {
			if r, valid := e.release(); valid {
				if r.Item == it {
					found = true
					continue
				}
				left++
			}
		}
		kept = append(kept, raw)
	}
	if !found {
		return false, nil
	}
	if left == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true, err
		}
		return true, syncDir(filepath.Dir(p))
	}
	f.Releases = kept
	return true, writeFile(home, workspaceRoot, instance, f)
}

func writeFile(home, workspaceRoot, instance string, f file) error {
	dir := hostdir.ReleasesDir(home, workspaceRoot)
	if err := ensureStoreDir(home, workspaceRoot, dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(dir, instance+".json", data)
}

// ensureStoreDir makes ~/.niwa, the workspace key directory and dir, each a
// 0700 directory the user owns; a symlink at any of the last two is refused.
func ensureStoreDir(home, workspaceRoot, dir string) error {
	keyDir := hostdir.WorkspaceDir(home, workspaceRoot)
	if err := os.MkdirAll(filepath.Dir(keyDir), 0o700); err != nil {
		return err
	}
	if err := hostdir.EnsurePrivateDir(keyDir); err != nil {
		return err
	}
	return hostdir.EnsurePrivateDir(dir)
}

// atomicWrite writes data to dir/name through a 0600 temp file in dir that
// is synced and renamed into place, then syncs dir, so a crash leaves either
// the old file or the new one.
func atomicWrite(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		return err
	}
	ok = true
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Remove deletes the instance's release file. A missing file is no error.
// The destroy path (workspace.DestroyPlan.Remove) calls it once the
// instance directory is gone. A file another removal path leaves behind
// releases nothing in a later instance of the same name, since Load binds
// every file to the instance's creation time.
func Remove(home, workspaceRoot, instance string) error {
	if home == "" || !validInstance(instance) {
		return nil
	}
	err := os.Remove(FilePath(home, workspaceRoot, instance))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
