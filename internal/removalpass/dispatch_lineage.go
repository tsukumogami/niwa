package removalpass

import (
	"encoding/json"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

// CallerRecordsHome is the home directory the caller's record root is under.
// It comes from the user database, not from $HOME: the caller sets its own
// environment, and a $HOME it chose would make any directory it owns the
// record root. Tests replace it.
var CallerRecordsHome = func() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.HomeDir
}

// CallerRecordsRoot is the directory the agent keeps its session records in,
// under CallerRecordsHome, or "" when the agent declares none or the home
// can't be found. The agent's relocation variable (HomeEnv) isn't read, for
// the same reason $HOME isn't.
func CallerRecordsRoot(r agentplan.SessionRecords) string {
	home := CallerRecordsHome()
	if home == "" || !filepath.IsAbs(home) || len(r.HomePath) == 0 {
		return ""
	}
	return filepath.Join(append([]string{home}, r.HomePath...)...)
}

// MaxCallerRecordBytes caps the caller's session record read. A session's
// own record is a small JSON object.
const MaxCallerRecordBytes = 1 << 20

// CallerRecordOwnerUID is the uid the caller's session record must belong
// to. Tests replace it to check that a record someone else owns is not read.
var CallerRecordOwnerUID = os.Getuid

// ReadSessionRecordDoc decodes the record held by dir, laid out as r
// declares, or reports false when it can't be read safely. The directory may
// come from the environment, so only an absolute path to a real directory is
// read, the record is opened without following a symlink or blocking on a
// fifo, and it must be a regular file the current user owns, no larger than
// MaxCallerRecordBytes.
func ReadSessionRecordDoc(dir string, r agentplan.SessionRecords) (map[string]any, bool) {
	if r.FileName == "" || !filepath.IsAbs(dir) {
		return nil, false
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, false
	}
	f, err := os.OpenFile(filepath.Join(dir, r.FileName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != CallerRecordOwnerUID() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxCallerRecordBytes+1))
	if err != nil || len(data) > MaxCallerRecordBytes {
		return nil, false
	}
	if r.FirstLineOnly {
		if i := strings.IndexByte(string(data), '\n'); i >= 0 {
			data = data[:i]
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, false
	}
	return doc, true
}
