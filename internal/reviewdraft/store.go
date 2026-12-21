package reviewdraft

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// StoreSchema is the schema of a captured draft in the host store.
const StoreSchema = "niwa.review-capture/v1"

// maxStored caps the stored file the reader reads. A draft is at most 1 MiB
// where it is captured, and JSON can write one of its bytes as six.
const maxStored = 8 << 20

// Captured is one captured draft: the target and commit niwa took from its
// own staged record, the account that last looked at it, and the text.
// Verdict is what would be sent, COMMENT until a person changes it;
// SuggestedVerdict is what the session wrote. The digest isn't stored: it is
// always computed from these fields, so the two can't disagree.
type Captured struct {
	Schema           string    `json:"schema"`
	Handle           string    `json:"handle"`
	Owner            string    `json:"owner"`
	Repository       string    `json:"repository"`
	Number           int       `json:"number"`
	Commit           string    `json:"commit"`
	Account          string    `json:"account"`
	Verdict          string    `json:"verdict"`
	SuggestedVerdict string    `json:"suggested_verdict"`
	Body             string    `json:"body"`
	Comments         []Comment `json:"comments"`
	CapturedAt       time.Time `json:"captured_at"`
	// Source is the instance file the text came from, as the open handle
	// described it, so a later change to that file shows without reading it.
	Source Source `json:"source"`
}

// Source identifies the instance file a draft was captured from.
type Source struct {
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// SourceOf is the Source of a file fstat described.
func SourceOf(fi os.FileInfo) Source {
	return Source{Size: fi.Size(), ModTime: fi.ModTime().UTC()}
}

// Same reports whether two sources describe the same file contents, as far
// as size and modification time tell.
func (s Source) Same(o Source) bool { return s.Size == o.Size && s.ModTime.Equal(o.ModTime) }

// Approval is what c's digest covers.
func (c Captured) Approval() Approval {
	return Approval{
		Owner: c.Owner, Repository: c.Repository, Number: c.Number, Commit: c.Commit,
		Account: c.Account, Verdict: c.Verdict, Body: c.Body, Comments: c.Comments,
	}
}

// DraftDocument is c's text as a niwa.review-draft/v1 document, the form an
// edit reads back: the commit it was captured for, the suggested verdict as
// the draft's verdict, the body and the comments. The verdict that would be
// sent isn't in it, since an edit of the text never changes that.
func (c Captured) DraftDocument() ([]byte, error) {
	comments := c.Comments
	if comments == nil {
		comments = []Comment{}
	}
	doc := struct {
		Schema         string    `json:"schema"`
		ReviewedCommit string    `json:"reviewed_commit"`
		Verdict        string    `json:"verdict"`
		Body           string    `json:"body"`
		Comments       []Comment `json:"comments"`
	}{DraftSchema, c.Commit, c.SuggestedVerdict, c.Body, comments}
	// HTML escaping off, so a person editing the text reads < and > as
	// themselves.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// valid checks everything a captured draft must hold, on the way in and on
// the way out.
func (c Captured) valid() error {
	switch {
	case c.Schema != StoreSchema:
		return fmt.Errorf("its schema isn't %s", StoreSchema)
	case !validHandle(c.Handle):
		return errors.New("its handle isn't one niwa writes")
	case c.Owner == "" || c.Repository == "" || c.Number < 1:
		return errors.New("it names no pull request")
	case !ValidCommit(c.Commit):
		return errors.New("its commit isn't a full commit id")
	case c.Account == "":
		return errors.New("it names no account")
	case !ValidVerdict(c.Verdict) || !ValidVerdict(c.SuggestedVerdict):
		return errors.New("its verdict isn't one GitHub takes")
	case c.CapturedAt.IsZero():
		return errors.New("it has no capture time")
	}
	return checkContent(c.Body, c.Comments)
}

// validHandle reports whether h can name a file in the store: the
// characters internal/watch allows in a staged record's handle.
func validHandle(h string) bool {
	if h == "" || len(h) > 128 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// FilePath is the captured draft of one review,
// ~/.niwa/w-<key>/review-drafts/<handle>.json.
func FilePath(home, workspaceRoot, handle string) string {
	return filepath.Join(hostdir.ReviewDraftsDir(home, workspaceRoot), handle+".json")
}

// ErrUnreadable is wrapped by every Load error: a captured draft is there but
// isn't one niwa wrote, or can't be read.
var ErrUnreadable = errors.New("the captured draft can't be read")

func unreadable(format string, args ...any) error {
	return fmt.Errorf("%w: %w", ErrUnreadable, fmt.Errorf(format, args...))
}

// Load reads the draft captured for handle. No file is present false and no
// error. A file that is there but isn't niwa's own (a symlink, another
// owner, a mode other than 0600, more than one link, too large, malformed,
// another schema or handle, a value that fails its checks) is an error
// wrapping ErrUnreadable.
func Load(home, workspaceRoot, handle string) (c Captured, present bool, err error) {
	if home == "" || !validHandle(handle) {
		return Captured{}, false, unreadable("no store file can be named for this review")
	}
	fd, err := syscall.Open(FilePath(home, workspaceRoot, handle), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return Captured{}, false, nil
	}
	if err != nil {
		return Captured{}, true, unreadable("%w", err)
	}
	fh := os.NewFile(uintptr(fd), handle+".json")
	defer fh.Close()
	info, err := fh.Stat()
	switch {
	case err != nil:
		return Captured{}, true, unreadable("%w", err)
	case !info.Mode().IsRegular():
		return Captured{}, true, unreadable("it isn't a regular file")
	case info.Mode().Perm() != 0o600:
		return Captured{}, true, unreadable("its mode is %o, not 600", info.Mode().Perm())
	case !hostdir.OwnedByUser(info):
		return Captured{}, true, unreadable("another user owns it")
	case !hostdir.SingleLink(info):
		return Captured{}, true, unreadable("it has more than one hard link")
	case info.Size() > maxStored:
		return Captured{}, true, unreadable("it is larger than %d bytes", maxStored)
	}
	data, err := io.ReadAll(io.LimitReader(fh, maxStored+1))
	if err != nil || len(data) > maxStored {
		return Captured{}, true, unreadable("reading it failed")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Captured{}, true, unreadable("it doesn't parse")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Captured{}, true, unreadable("there is more after its document")
	}
	if err := c.valid(); err != nil {
		return Captured{}, true, unreadable("%w", err)
	}
	if c.Handle != handle {
		return Captured{}, true, unreadable("it names another review")
	}
	return c, true, nil
}

// Save writes c, replacing any draft captured for the same handle. The write
// goes through a temp file, fsync and rename, mode 0600, in a 0700 directory
// the user owns. A value Load would refuse isn't written.
func Save(home, workspaceRoot string, c Captured) error {
	if home == "" {
		return errors.New("no home directory to keep the captured draft under")
	}
	c.Schema = StoreSchema
	if c.Comments == nil {
		c.Comments = []Comment{}
	}
	if err := c.valid(); err != nil {
		return fmt.Errorf("not writing the captured draft: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > maxStored {
		return fmt.Errorf("not writing the captured draft: it is larger than %d bytes", maxStored)
	}
	dir := hostdir.ReviewDraftsDir(home, workspaceRoot)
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
	return atomicWrite(dir, c.Handle+".json", data)
}

func atomicWrite(dir, name string, data []byte) error {
	// os.CreateTemp makes the file 0600 whatever the umask leaves.
	tmp, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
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
