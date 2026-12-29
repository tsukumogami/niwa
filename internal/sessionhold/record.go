package sessionhold

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// maxRecordBytes bounds the read of one process record. Real ones are under a
// kilobyte.
const maxRecordBytes = 64 << 10

// maxProgramRunes bounds a program's name.
const maxProgramRunes = 64

// startSlack is how much earlier than its process's start a record has to
// have been written to be a leftover for sure. Where the start is worked out
// from the machine's boot time, it is only good to the second.
const startSlack = time.Second

// record is one process record that counts: a live process's, or one whose
// process can't be asked about.
type record struct {
	// pid is 0 for a file whose name isn't a process id.
	pid int
	// file is the record's file name, as it is on disk.
	file string
	// session is the session the record names, or "".
	session string
	// instance is the instance the process of an unusable record that names
	// no session works in, or "" when that can't be told.
	instance string
	// usable: the record was read and is the live process pid's own. The
	// fields below it are only set then.
	usable     bool
	background bool
	entrypoint string
	start      uint64
	ppid       int
}

// readRecord reads the file name in the folder of records. ok is false for one
// that says nothing about any session: not a record, or left by a process that
// has ended.
func readRecord(c Config, name string) (r record, ok bool) {
	stem, isJSON := strings.CutSuffix(name, ".json")
	if !isJSON {
		return record{}, false
	}
	path := filepath.Join(c.SessionsDir, name)
	pid := pidOf(stem)
	r, ok = judge(path, pid)
	if ok && !r.usable && r.session == "" {
		// It may have been read while it was being written.
		r, ok = judge(path, pid)
	}
	r.file = name
	if ok && !r.usable && r.session == "" && pid != 0 && c.WorkingDir != nil && c.InstanceOf != nil {
		if dir, err := c.WorkingDir(pid); err == nil && dir != "" {
			r.instance = c.InstanceOf(dir)
		}
	}
	return r, ok
}

// pidOf is the process id stem is, or 0. Claude Code writes the number plainly,
// so 007 and +7 aren't one.
func pidOf(stem string) int {
	n, err := strconv.Atoi(stem)
	if err != nil || n <= 0 || n > math.MaxInt32 || strconv.Itoa(n) != stem {
		return 0
	}
	return n
}

// judge reads the record at path, which is the process pid's, or nobody's when
// pid is 0. ok is false when it says nothing about any session. A process that
// has ended counts as live until its parent has collected it, which errs toward
// a hold.
func judge(path string, pid int) (r record, ok bool) {
	r = record{pid: pid}
	var info callerplace.ProcInfo
	alive := false
	if pid != 0 {
		var err error
		if info, err = readProc(pid); errors.Is(err, callerplace.ErrNoProcess) {
			return record{}, false
		}
		alive = err == nil
	}
	f, err := readFile(path, maxRecordBytes)
	if errors.Is(err, os.ErrNotExist) {
		return record{}, false
	}
	if err != nil {
		return r, true
	}
	var doc struct {
		Session    json.RawMessage `json:"sessionId"`
		Kind       json.RawMessage `json:"kind"`
		Entrypoint json.RawMessage `json:"entrypoint"`
		ProcStart  json.RawMessage `json:"procStart"`
	}
	if json.Unmarshal(f.data, &doc) != nil {
		return r, true
	}
	if id := text(doc.Session); jobstate.ValidSessionID(id) {
		r.session = id
	}
	if !alive {
		return r, true
	}
	switch callerplace.CompareProcStart(text(doc.ProcStart), info.Start) {
	case callerplace.StartSame:
	case callerplace.StartOther:
		// Another process had this number. The record is that one's, unless
		// it was written after this one started.
		started, known := callerplace.ProcStartWall(info.Start)
		if known && f.written.Before(started.Add(-startSlack)) {
			return record{}, false
		}
		return r, true
	default:
		return r, true
	}
	kind := text(doc.Kind)
	if kind == "" || r.session == "" {
		return r, true
	}
	r.usable = true
	r.background = kind == "bg"
	r.entrypoint = text(doc.Entrypoint)
	r.start = info.Start
	r.ppid = info.PPid
	return r, true
}

// text is raw as a JSON string, or "" when it isn't one.
func text(raw json.RawMessage) string {
	var s *string
	if json.Unmarshal(raw, &s) != nil || s == nil {
		return ""
	}
	return *s
}

// entrypointRe matches an entry point that may be shown.
var entrypointRe = regexp.MustCompile(`^[A-Za-z0-9.-]{1,64}$`)

// asHolder is what may be shown of r's process.
func (r *record) asHolder() *Holder {
	h := &Holder{PID: r.pid}
	switch r.entrypoint {
	case "":
	case "cli":
		h.Kind = KindTerminal
	default:
		h.Kind = KindProgram
	}
	if entrypointRe.MatchString(r.entrypoint) {
		h.Entrypoint = r.entrypoint
	}
	if at, ok := callerplace.ProcStartWall(r.start); ok {
		h.Since = at
	}
	// A parent that started after its child is a later process under the
	// parent's old number.
	if r.ppid > 0 {
		if parent, err := readProc(r.ppid); err == nil && parent.Start <= r.start {
			h.Program = scrub.ScrubEvidence(parent.Comm, maxProgramRunes)
		}
	}
	return h
}

// file is one file's content and when it was last written.
type file struct {
	data    []byte
	written time.Time
}

// readFile reads path, which has to be a regular file of this user's, no
// larger than max. It is opened without following a symlink and without
// waiting on a pipe.
func readFile(path string, max int64) (file, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return file{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return file{}, err
	}
	if !info.Mode().IsRegular() {
		return file{}, errors.New("not a regular file")
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != getuid() {
		return file{}, errors.New("not owned by the current user")
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return file{}, err
	}
	if int64(len(data)) > max {
		return file{}, errors.New("too large")
	}
	return file{data: data, written: info.ModTime()}, nil
}
