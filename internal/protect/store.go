package protect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// Schema is the list file's schema.
const Schema = "niwa.protect/v1"

const (
	// maxFile caps the file. An entry is under two kilobytes.
	maxFile = 1 << 20
	// maxReason is the longest reason, in bytes.
	maxReason = 512
	// maxWithdrawn is how many withdrawals the file keeps, the newest.
	maxWithdrawn = 100
	// lockWait bounds how long a writer waits for another.
	lockWait = 20 * time.Second
)

// file is the list on disk.
type file struct {
	Schema    string       `json:"schema"`
	Root      string       `json:"root"`
	Entries   []Entry      `json:"entries"`
	Withdrawn []Withdrawal `json:"withdrawn,omitempty"`
	TakenOver []takenOver  `json:"taken_over,omitempty"`
}

// takenOver records an older list whose entries this one has. The hash is that of
// its bytes, so a list that changed since counts again.
type takenOver struct {
	Key    string                  `json:"key"`
	SHA256 string                  `json:"sha256"`
	By     attribution.Attribution `json:"by"`
	At     time.Time               `json:"at"`
}

// Read reads the list of the workspace at root, and finds the older lists that
// may be its own. ownedKeys gives the key directories of the other workspaces
// that are registered and still there; it's called only when a list can't be
// read, since only then does the root in the file not say whose it is.
func Read(home, root string, ownedKeys func() map[string]bool) List {
	if home == "" {
		return List{Path: "~/.niwa", Err: errors.New("the home directory can't be resolved")}
	}
	key := hostdir.WorkspaceKey(root)
	l := List{Path: path(home, key)}
	own, _, err := load(l.Path)
	switch {
	case err == nil:
		l.found = true
		l.Entries = own.Entries
	case !errors.Is(err, fs.ErrNotExist):
		l.Err = err
		return l
	}
	keys, err := os.ReadDir(filepath.Join(home, ".niwa"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			l.Err = fmt.Errorf("niwa can't look for older lists: %w", err)
		}
		return l
	}
	seen := map[string]bool{}
	for _, t := range own.TakenOver {
		seen[t.Key+" "+t.SHA256] = true
	}
	var owned map[string]bool
	for _, k := range keys {
		if k.Name() == key || !strings.HasPrefix(k.Name(), "w-") {
			continue
		}
		p := path(home, k.Name())
		f, sum, err := load(p)
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		case err != nil:
			if owned == nil {
				owned = ownedKeys()
			}
			if !owned[k.Name()] {
				l.Older = append(l.Older, Older{Path: p, Err: err})
			}
		case len(f.Entries) > 0 && !seen[k.Name()+" "+sum] && rootGone(f.Root, k.Name()):
			l.Older = append(l.Older, Older{Path: p, Root: f.Root, Entries: f.Entries})
		}
	}
	return l
}

// rootGone reports whether root is no longer the workspace whose key is key: it
// isn't there, holds no .niwa, or now leads somewhere else.
func rootGone(root, key string) bool {
	info, err := os.Stat(filepath.Join(root, ".niwa"))
	return err != nil || !info.IsDir() || hostdir.WorkspaceKey(root) != key
}

// damage is why the list in a file can't be used, with what a person does about
// it. contents is true when the file could be read and what it holds is wrong.
type damage struct {
	error
	fix      string
	contents bool
}

func (d *damage) Unwrap() error { return d.error }

// repair says what a person does about a list that can't be read because of err.
// orElse is the other way out when the file's contents are wrong.
func repair(err error, orElse string) string {
	const section = `"Repairing the list" in docs/guides/protected-instances.md`
	var d *damage
	if !errors.As(err, &d) {
		return "A person can repair that; see " + section
	}
	fix := d.fix
	if d.contents {
		fix += orElse
	}
	return "A person can repair it (see " + section + "): " + fix
}

const (
	fixFile     = "niwa expects a regular file there, not a link, that belongs to you and has mode 0600"
	fixContents = "correct that in the file"
	fixSchema   = "run the niwa version that wrote it, or a later one"
)

// openDamage is the damage of the list at p, which couldn't be opened because of
// err.
func openDamage(p string, err error) error {
	info, statErr := os.Lstat(p)
	switch {
	case statErr != nil:
		return &damage{error: err, fix: "give yourself access to the folder " + filepath.Dir(p)}
	case !info.Mode().IsRegular() || !hostdir.OwnedByUser(info):
		return &damage{error: err, fix: fixFile}
	case errors.Is(err, fs.ErrPermission):
		return &damage{error: err, fix: "chmod 600 " + shellWord(p)}
	}
	return err
}

// load reads the list at p, with the hash of its bytes.
// Only niwa's own file passes: a regular one, not reached through a link, the
// user's, with no access for others. Everything in it has to be as niwa writes
// it, because an entry skipped is an instance no longer protected.
func load(p string) (file, string, error) {
	fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		err := &fs.PathError{Op: "open", Path: p, Err: err}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return file{}, "", err
		}
		return file{}, "", openDamage(p, err)
	}
	fh := os.NewFile(uintptr(fd), p)
	defer fh.Close()
	info, err := fh.Stat()
	switch {
	case err != nil:
		return file{}, "", err
	case !info.Mode().IsRegular():
		return file{}, "", &damage{error: errors.New("it isn't a regular file"), fix: fixFile}
	case !hostdir.OwnedByUser(info):
		return file{}, "", &damage{error: errors.New("it belongs to another user"), fix: fixFile}
	case info.Mode().Perm()&0o077 != 0:
		return file{}, "", &damage{
			error: fmt.Errorf("its mode is %04o, and others than its owner may not have access", info.Mode().Perm()),
			fix:   "chmod 600 " + shellWord(p),
		}
	}
	data, err := io.ReadAll(io.LimitReader(fh, maxFile+1))
	if err != nil {
		return file{}, "", err
	}
	f, err := parse(data)
	if errors.Is(err, errSchema) {
		return file{}, "", &damage{error: err, fix: fixSchema}
	}
	if err != nil {
		return file{}, "", &damage{error: err, fix: fixContents, contents: true}
	}
	sum := sha256.Sum256(data)
	return f, hex.EncodeToString(sum[:]), nil
}

// errSchema is matched by the error for a list another niwa version wrote.
var errSchema = errors.New("another schema")

// schemaError is errSchema with the schema found.
type schemaError string

func (e schemaError) Error() string {
	return fmt.Sprintf("its schema is %q, and this niwa reads %q", string(e), Schema)
}
func (e schemaError) Is(target error) bool { return target == errSchema }

func parse(data []byte) (file, error) {
	var f file
	if len(data) > maxFile {
		return f, fmt.Errorf("it's larger than %d bytes", maxFile)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return f, fmt.Errorf("line %d: %w", 1+bytes.Count(data[:min(int(syntax.Offset), len(data))], []byte("\n")), err)
		}
		return f, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return f, errors.New("it holds more than the list")
	}
	if f.Schema != Schema {
		return f, schemaError(f.Schema)
	}
	// Of a field that is there twice only the last would count, and the entries
	// of the other would be lost.
	if key := repeatedKey(json.NewDecoder(bytes.NewReader(data))); key != "" {
		return f, fmt.Errorf("it has the field %q twice in one place", key)
	}
	if f.Entries == nil {
		return f, errors.New("it has no entries field with a list in it")
	}
	if !filepath.IsAbs(f.Root) || !printable(f.Root) {
		return f, errors.New("it doesn't name the workspace folder it was written for")
	}
	for i, e := range f.Entries {
		if err := e.check(); err != nil {
			return f, fmt.Errorf("entry %d: %w", i+1, err)
		}
	}
	return f, nil
}

// repeatedKey is a key that one object in the next value of d, which is valid,
// holds more than once, or "". Case doesn't count, as it doesn't when niwa reads
// the file.
func repeatedKey(d *json.Decoder) string {
	tok, err := d.Token()
	open, nested := tok.(json.Delim)
	if err != nil || !nested {
		return ""
	}
	seen := map[string]bool{}
	for d.More() {
		if open == '{' {
			tok, _ := d.Token()
			key, _ := tok.(string)
			if seen[strings.ToLower(key)] {
				return key
			}
			seen[strings.ToLower(key)] = true
		}
		if key := repeatedKey(d); key != "" {
			return key
		}
	}
	_, _ = d.Token()
	return ""
}

func (e Entry) check() error {
	if e.Instance == "" || e.Instance == "." || e.Instance == ".." || strings.ContainsAny(e.Instance, `/\`) || !printable(e.Instance) || !printable(e.Name) {
		return errors.New("it doesn't name an instance")
	}
	if err := e.By.Check(validSession); err != nil {
		return err
	}
	if e.At.IsZero() {
		return errors.New("it has no time")
	}
	return CheckReason(e.Reason)
}

// validSession accepts the characters session ids are made of. It only has to
// keep a session id safe to print and to compare.
func validSession(id string) bool {
	return id != "" && len(id) <= 128 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == ""
}

// CheckReason says why reason can't be an entry's, or returns nil.
func CheckReason(reason string) error {
	switch {
	case strings.TrimSpace(reason) == "":
		return errors.New("the reason is empty")
	case len(reason) > maxReason:
		return fmt.Errorf("the reason is longer than %d bytes", maxReason)
	case !printable(reason):
		return errors.New("the reason holds a line break or another character that isn't printable")
	}
	return nil
}

func printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return r != ' ' && !unicode.IsPrint(r) })
}

// Add puts e on the list of the workspace at root. An entry of the same maker for
// exactly the instance f (IsFor) stays as it is, and so does a person's: then Add
// changes nothing and returns the one that's there. Beside any other entry that
// matches f, e is added.
func Add(home, root string, f Facts, e Entry) (existing *Entry, err error) {
	err = update(home, root, func(l *file) error {
		for i, have := range l.Entries {
			if have.IsFor(f) && (have.PersonOnly() || have.By.Kind == e.By.Kind && have.By.Session == e.By.Session) {
				existing = &l.Entries[i]
				return errUnchanged
			}
		}
		l.Entries = append(l.Entries, e)
		return nil
	})
	return existing, err
}

// Withdraw takes off every entry that matches and that may allows, and records w,
// whose Entry it fills in, for each. It returns the entries taken off, and those
// that matched and stayed.
func Withdraw(home, root string, matches, may func(Entry) bool, w Withdrawal) (off, stayed []Entry, err error) {
	err = update(home, root, func(l *file) error {
		keep := []Entry{} // the file holds an empty list as [], never null
		for _, e := range l.Entries {
			switch {
			case !matches(e):
				keep = append(keep, e)
			case !may(e):
				keep = append(keep, e)
				stayed = append(stayed, e)
			default:
				off = append(off, e)
				w.Entry = e
				l.Withdrawn = append(l.Withdrawn, w)
			}
		}
		if len(off) == 0 {
			return errUnchanged
		}
		l.Entries = keep
		if n := len(l.Withdrawn) - maxWithdrawn; n > 0 {
			l.Withdrawn = l.Withdrawn[n:]
		}
		return nil
	})
	return off, stayed, err
}

// TakeOver copies the entries of the older list at from, one Read found, into the
// list of the workspace at root, unchanged, and records that it did, and which
// lists that one had taken over, so none of them counts again. The older file stays
// as it is: its root may only be on a disk that isn't mounted. It returns the
// entries copied.
func TakeOver(home, root, from string, by attribution.Attribution, now time.Time) ([]Entry, error) {
	key := filepath.Base(filepath.Dir(from))
	if filepath.Clean(from) != path(home, key) || !strings.HasPrefix(key, "w-") || key == hostdir.WorkspaceKey(root) {
		return nil, fmt.Errorf("%s isn't another workspace's list of protected instances", from)
	}
	old, sum, err := load(filepath.Clean(from))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w. %s", from, err, List{Err: err}.Repair())
	}
	if !rootGone(old.Root, key) {
		return nil, fmt.Errorf("the workspace %s that list was written for is still there, so its list stays its own", old.Root)
	}
	var copied []Entry
	err = update(home, root, func(l *file) error {
		copied = nil
		for _, e := range old.Entries {
			if !l.holds(e) {
				copied = append(copied, e)
			}
		}
		l.Entries = append(l.Entries, copied...)
		l.TakenOver = append(l.TakenOver, old.TakenOver...)
		l.TakenOver = append(l.TakenOver, takenOver{Key: key, SHA256: sum, By: by, At: now})
		return nil
	})
	return copied, err
}

func (f *file) holds(e Entry) bool {
	for _, have := range f.Entries {
		if have.Instance == e.Instance && have.By == e.By && have.At.Equal(e.At) && have.Reason == e.Reason {
			return true
		}
	}
	return false
}

// errUnchanged is a change that turned out to be none: update writes nothing.
var errUnchanged = errors.New("unchanged")

// update changes the list of the workspace at root under the list's own lock, so
// two writers can't lose each other's entries. A list that can't be read isn't
// changed. Without file locks nothing is written.
func update(home, root string, change func(*file) error) error {
	if home == "" {
		return errors.New("the home directory can't be resolved")
	}
	key := hostdir.WorkspaceKey(root)
	lock := filepath.Join(home, ".niwa", "locks", "p-"+strings.TrimPrefix(key, "w-")+".lock")
	release, err := filelock.WaitFileLock(context.Background(), lock, fmt.Sprintf("niwa (pid %d)", os.Getpid()), lockWait)
	if err != nil {
		return fmt.Errorf("the list of protected instances can't be locked: %w", err)
	}
	defer release()

	p := path(home, key)
	f, _, err := load(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the list of protected instances at %s can't be read, so niwa didn't change it: %w. %s", p, err, List{Err: err}.Repair())
	}
	f.Schema, f.Root = Schema, filelock.CanonicalPath(root)
	if f.Entries == nil {
		f.Entries = []Entry{}
	}
	if err := change(&f); err != nil {
		if errors.Is(err, errUnchanged) {
			return nil
		}
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	// What niwa couldn't read again would keep every instance from then on.
	if _, err := parse(data); err != nil {
		return fmt.Errorf("niwa won't write a list it couldn't read: %w", err)
	}
	if err := hostdir.EnsurePrivateDir(filepath.Dir(p)); err != nil {
		return err
	}
	return write(p, data)
}

// syncFile is a variable so a test can make a write fail.
var syncFile = (*os.File).Sync

// write puts data at p through a temporary file beside it, so a write that fails
// or is cut off leaves the list as it was.
func write(p string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+fileName+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = syncFile(tmp)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(p)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// RemoveFile removes the list of a workspace that was destroyed whole. The
// caller has made sure that nothing on it protects an instance.
func RemoveFile(home, key string) error {
	err := os.Remove(path(home, key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
