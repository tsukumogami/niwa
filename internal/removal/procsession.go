package removal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// SessionEnvVar is the environment variable Claude Code sets to its session's
// id for every process it starts, hooks included, and that those processes'
// own children inherit.
const SessionEnvVar = "CLAUDE_CODE_SESSION_ID"

// Ownership is what an attribution read concluded about one listed process.
type Ownership uint8

const (
	// NotOwned means niwa can't prove the process belongs to the session:
	// its environment can't be read, it runs as another user, or it names
	// no session or a different one.
	NotOwned Ownership = iota
	// OwnedBySession means the process runs as niwa's own user and its
	// environment names one of the sessions asked about.
	OwnedBySession
	// ProcessGone means the listed process has exited, or its pid now
	// belongs to a later process, so there is nothing of it left to judge.
	ProcessGone
)

// processIdentity is what the attribution read takes from one process: every
// user id the kernel reports for it and the environment it was started with.
type processIdentity struct {
	uids []uint32
	env  []string
}

// SessionOwnsProcess reads whether the listed process p belongs to one of the
// Claude Code sessions ids, by the session id in its environment. Ownership
// is proved, never inferred: the process must still be the one listed (same
// pid and start time, read before and after its environment), run as niwa's
// own user by every id the kernel reports, and carry exactly one value of
// SessionEnvVar, which must be one of ids. Its name, working directory and
// parent are never read for this. Anything short of that is NotOwned, with
// the reason; a process that exited is ProcessGone.
//
// The environment read is the one the process started with
// (/proc/<pid>/environ on Linux, KERN_PROCARGS2 on macOS), which is what a
// hook inherits from the session that started it.
func SessionOwnsProcess(p Process, ids []string) (Ownership, string) {
	if len(ids) == 0 {
		return NotOwned, "there is no session id to match it to"
	}
	if o, why, done := sameProcess(p); done {
		return o, why
	}
	ident, err := readProcessIdentity(p.PID)
	if errors.Is(err, ErrNoProcess) {
		return ProcessGone, ""
	}
	if err != nil {
		return NotOwned, "its environment can't be read: " + err.Error()
	}
	// A pid reused between the two reads would hand over a later process's
	// environment, so the process is read again after it.
	if o, why, done := sameProcess(p); done {
		return o, why
	}
	return judgeOwnership(ident, ids, uint32(os.Getuid()))
}

// sameProcess checks that p's pid still belongs to the process listed. done
// is true when the answer is already decided: the process is gone, or its
// start time can't be read.
func sameProcess(p Process) (Ownership, string, bool) {
	start, err := processStart(p.PID)
	switch {
	case errors.Is(err, ErrNoProcess):
		return ProcessGone, "", true
	case err != nil:
		return NotOwned, "its start time can't be read: " + err.Error(), true
	case !start.Equal(p.Start):
		return ProcessGone, "", true
	}
	return NotOwned, "", false
}

// judgeOwnership decides ownership from what the read found: every user id
// must be uid, and the environment must hold SessionEnvVar exactly once,
// naming one of ids.
func judgeOwnership(ident processIdentity, ids []string, uid uint32) (Ownership, string) {
	if len(ident.uids) == 0 {
		return NotOwned, "the user it runs as can't be read"
	}
	for _, u := range ident.uids {
		if u != uid {
			return NotOwned, fmt.Sprintf("it runs as user %d, not as niwa's user %d", u, uid)
		}
	}
	var values []string
	prefix := SessionEnvVar + "="
	for _, kv := range ident.env {
		if v, ok := strings.CutPrefix(kv, prefix); ok {
			values = append(values, v)
		}
	}
	switch len(values) {
	case 0:
		if len(ident.env) == 0 {
			// macOS hands back no environment at all for its own programs
			// (/bin/sleep, /bin/sh), whatever they were started with.
			return NotOwned, "its environment reads empty, as macOS shows its own programs', so niwa can't tell which session started it"
		}
		return NotOwned, "its environment holds no Claude Code session id"
	case 1:
	default:
		return NotOwned, "its environment holds more than one Claude Code session id"
	}
	for _, id := range ids {
		if id != "" && values[0] == id {
			return OwnedBySession, ""
		}
	}
	return NotOwned, "its environment names another Claude Code session"
}

// processState is what one look at the kernel's process table says of a pid:
// when the process holding it started (zero when the table gives no start
// time) and whether that process is exiting or a zombie.
type processState struct {
	start  time.Time
	ending bool
}

// endedSince reports whether the process that held pid and started at first is
// gone, from a fresh look at the process table. It is for a read of the process
// that failed: the failure alone never says the process ended, since a live
// one's read can fail too. It is gone when the table no longer lists the pid,
// when the process holding it is exiting or a zombie, or when that process
// started at another time, so the pid was reused. A look that fails, or a
// running process with no start time to compare, says nothing, and the caller
// keeps its error.
func endedSince(pid int, first time.Time, look func(pid int) (processState, error)) bool {
	now, err := look(pid)
	if err != nil {
		return errors.Is(err, ErrNoProcess)
	}
	if now.ending {
		return true
	}
	return !first.IsZero() && !now.start.IsZero() && !now.start.Equal(first)
}

// parseProcArgs2 reads the environment out of a KERN_PROCARGS2 buffer: a
// native-endian 32-bit argument count, the executable path, NUL padding, the
// arguments, then the environment strings, each NUL-terminated, up to an
// empty string or the end of the buffer.
func parseProcArgs2(buf []byte) ([]string, error) {
	if len(buf) < 4 {
		return nil, errors.New("the process arguments are too short")
	}
	argc := int(int32(binary.NativeEndian.Uint32(buf[:4])))
	if argc < 0 {
		return nil, errors.New("the process arguments do not parse")
	}
	rest := buf[4:]
	// The executable path.
	i := bytes.IndexByte(rest, 0)
	if i < 0 {
		return nil, errors.New("the process arguments do not parse")
	}
	rest = rest[i:]
	// The padding after it.
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	for n := 0; n < argc; n++ {
		i := bytes.IndexByte(rest, 0)
		if i < 0 {
			return nil, errors.New("the process arguments do not parse")
		}
		rest = rest[i+1:]
	}
	var env []string
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, 0)
		if i == 0 {
			break
		}
		if i < 0 {
			return nil, errors.New("the process environment does not parse")
		}
		env = append(env, string(rest[:i]))
		rest = rest[i+1:]
	}
	return env, nil
}
