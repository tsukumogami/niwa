// Package reviewhead keeps the review-head record: for each review instance,
// the pull-request heads niwa watch fetched into the instance's clone. The
// removal rule reads it to tell the pull request's own commits, which never
// keep a review instance, from a commit a reviewer made on top of them,
// which does.
//
// The record lives in niwa's host store, ~/.niwa/w-<key>/review-heads/
// <instance>.json, outside the instance and outside the workspace root, so
// the session under review can't change it through the instance. It is bound
// to the instance's name and creation time, as a release file is, so an
// instance made again under the same name never inherits it. A process that
// can write ~/.niwa/ could still forge a head; the release store carries the
// same exposure, and a workspace that runs agents denies them writes there.
package reviewhead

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
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// Schema is the record's schema.
const Schema = "niwa.review-heads/v1"

// maxFile caps the record the reader reads. A head is under a hundred bytes,
// so the cap only bounds what a planted file can make niwa hold.
const maxFile = 1 << 20

// Head is one pull-request head niwa fetched into a review repository.
type Head struct {
	// Repo is the repository's path relative to the instance,
	// slash-separated.
	Repo string `json:"repo"`
	// Commit is the pull-request head commit niwa fetched.
	Commit string `json:"commit"`
}

type file struct {
	Schema   string    `json:"schema"`
	Instance string    `json:"instance"`
	Created  time.Time `json:"created"`
	Heads    []Head    `json:"heads"`
}

var commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// valid reports whether h names a commit by its full id and a repository by
// a clean relative path inside the instance.
func (h Head) valid() bool {
	if !commitPattern.MatchString(h.Commit) || h.Repo == "" || !printable(h.Repo) {
		return false
	}
	if strings.Contains(h.Repo, `\`) || path.IsAbs(h.Repo) || path.Clean(h.Repo) != h.Repo {
		return false
	}
	return h.Repo != ".." && !strings.HasPrefix(h.Repo, "../")
}

func printable(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func validInstance(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) && printable(name)
}

// FilePath is the record of one instance,
// ~/.niwa/w-<key>/review-heads/<instance>.json.
func FilePath(home, workspaceRoot, instance string) string {
	return filepath.Join(hostdir.ReviewHeadsDir(home, workspaceRoot), instance+".json")
}

// ErrUnreadable is wrapped by every Load error: a record is there but isn't
// one niwa wrote, or can't be read. The removal rule keeps on it.
var ErrUnreadable = errors.New("the review-head record can't be read")

// Load reads the heads recorded for the instance named instance, bound to its
// creation time created. No file, or a file bound to an earlier instance of
// the same name, is no record: nil and no error. A file that is there but
// isn't niwa's own (a symlink, another owner, a mode other than 0600, too
// large, malformed, another schema or instance, a head that fails its
// checks) is an error wrapping ErrUnreadable, and so is a zero created time
// or a home niwa can't name.
func Load(home, workspaceRoot, instance string, created time.Time) ([]Head, error) {
	if home == "" || !validInstance(instance) || created.IsZero() {
		return nil, fmt.Errorf("%w: the instance has no name or creation time to bind it to", ErrUnreadable)
	}
	f, present, err := readFile(FilePath(home, workspaceRoot, instance))
	if err != nil {
		return nil, err
	}
	if !present || !f.Created.Equal(created) {
		return nil, nil
	}
	if f.Instance != instance {
		return nil, fmt.Errorf("%w: it names another instance", ErrUnreadable)
	}
	for _, h := range f.Heads {
		if !h.valid() {
			return nil, fmt.Errorf("%w: a head doesn't name a repository and a commit", ErrUnreadable)
		}
	}
	return f.Heads, nil
}

// readFile reads and decodes a record the way only niwa's own file passes: a
// regular file, never followed through a symlink, owned by the user, mode
// exactly 0600, under the size cap, decoding strictly with the right schema.
// A missing file reports present false and no error.
func readFile(p string) (file, bool, error) {
	fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return file{}, false, nil
	}
	if err != nil {
		return file{}, true, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	fh := os.NewFile(uintptr(fd), p)
	defer fh.Close()
	info, err := fh.Stat()
	switch {
	case err != nil:
		return file{}, true, fmt.Errorf("%w: %v", ErrUnreadable, err)
	case !info.Mode().IsRegular():
		return file{}, true, fmt.Errorf("%w: it isn't a regular file", ErrUnreadable)
	case info.Mode().Perm() != 0o600:
		return file{}, true, fmt.Errorf("%w: its mode is %o, not 600", ErrUnreadable, info.Mode().Perm())
	case !hostdir.OwnedByUser(info):
		return file{}, true, fmt.Errorf("%w: another user owns it", ErrUnreadable)
	case info.Size() > maxFile:
		return file{}, true, fmt.Errorf("%w: it is larger than %d bytes", ErrUnreadable, maxFile)
	}
	data, err := io.ReadAll(io.LimitReader(fh, maxFile+1))
	if err != nil || len(data) > maxFile {
		return file{}, true, fmt.Errorf("%w: reading it failed", ErrUnreadable)
	}
	var f file
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return file{}, true, fmt.Errorf("%w: it doesn't parse: %v", ErrUnreadable, err)
	}
	if f.Schema != Schema {
		return file{}, true, fmt.Errorf("%w: its schema isn't %s", ErrUnreadable, Schema)
	}
	return f, true, nil
}

// Add records h for the instance, keeping every head already recorded, so a
// force-pushed pull request's earlier head still holds the commits fetched
// at it. A file that isn't niwa's own, or one bound to an earlier instance of
// the same name, is replaced by one holding h alone. The write goes through a
// temp file, fsync and rename, in a 0700 directory the user owns. Callers
// write before they fetch, and don't fetch when Add fails.
func Add(home, workspaceRoot, instance string, created time.Time, h Head) error {
	if home == "" {
		return errors.New("no home directory to write the review-head record under")
	}
	if !validInstance(instance) {
		return fmt.Errorf("instance name %q can't name a review-head record", instance)
	}
	if created.IsZero() {
		return errors.New("the instance has no creation time to bind its review-head record to")
	}
	if !h.valid() {
		return fmt.Errorf("review head %q in %q isn't a repository and a commit", h.Commit, h.Repo)
	}
	f := file{Schema: Schema, Instance: instance, Created: created.UTC()}
	if old, present, err := readFile(FilePath(home, workspaceRoot, instance)); err == nil && present &&
		old.Instance == instance && old.Created.Equal(created) {
		for _, oh := range old.Heads {
			if oh.valid() {
				f.Heads = append(f.Heads, oh)
			}
		}
	}
	if !slices.Contains(f.Heads, h) {
		f.Heads = append(f.Heads, h)
	}
	dir := hostdir.ReviewHeadsDir(home, workspaceRoot)
	keyDir := hostdir.WorkspaceDir(home, workspaceRoot)
	if err := os.MkdirAll(filepath.Dir(keyDir), 0o700); err != nil {
		return err
	}
	if err := hostdir.EnsurePrivateDir(keyDir); err != nil {
		return err
	}
	if err := hostdir.EnsurePrivateDir(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(dir, instance+".json", append(data, '\n'))
}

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
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Remove deletes the instance's record. A missing file is no error. The
// destroy path calls it once the instance directory is gone, and create
// calls it before a new instance of the same name exists; a file another
// path leaves behind never applies to a later instance, since Load binds it
// to the instance's creation time.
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
