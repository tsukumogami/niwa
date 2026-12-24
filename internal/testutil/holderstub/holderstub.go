// Package holderstub is a stand-in for a program that has a Claude Code
// session open: a real process that writes its own process record the way
// Claude Code does, then waits. It needs no Claude Code and no API key.
//
// The process is a shell that becomes cat, so it keeps its process id and its
// start time. It ends when End is called, or by itself when the test that
// started it dies.
package holderstub

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
)

// script writes the record of the shell that runs it, then becomes cat. The
// start is the one Claude Code writes: field 22 of /proc/<pid>/stat where
// there is one, and what ps prints in UTC elsewhere. The record is written
// under a name nobody reads and moved into place.
const script = `set -eu
dir=$1 session=$2 kind=$3 entrypoint=$4
if [ -r "/proc/$$/stat" ]; then
	stat=$(cat "/proc/$$/stat")
	set -- ${stat##*) }
	start=${20}
else
	set -- $(TZ=UTC LC_ALL=C ps -o lstart= -p $$)
	start=$*
fi
rec="{\"pid\":$$,\"sessionId\":\"$session\",\"procStart\":\"$start\""
[ -z "$kind" ] || rec="$rec,\"kind\":\"$kind\""
[ -z "$entrypoint" ] || rec="$rec,\"entrypoint\":\"$entrypoint\""
printf '%s}\n' "$rec" >"$dir/$$.new"
mv "$dir/$$.new" "$dir/$$.json"
echo ready
exec cat >/dev/null
`

// tokenRe matches what a record's fields may hold here. The script writes
// them into JSON as they are.
var tokenRe = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)

// Holder is the stand-in to start.
type Holder struct {
	// SessionsDir is Claude Code's folder of process records.
	SessionsDir string
	// Session, Kind and Entrypoint are the record's fields. An empty Kind or
	// Entrypoint leaves the field out.
	Session, Kind, Entrypoint string
	// Dir is the folder the process works in; empty is the caller's own.
	Dir string
}

// Process is a stand-in that is running.
type Process struct {
	PID int
	// Record is the path of its process record. The record stays when the
	// process ends, as Claude Code's does when it is killed.
	Record string

	cmd   *exec.Cmd
	stdin io.Closer
}

// Start starts h and returns once its record is in place.
func Start(h Holder) (*Process, error) {
	for _, s := range []string{h.Session, h.Kind, h.Entrypoint} {
		if !tokenRe.MatchString(s) {
			return nil, fmt.Errorf("%q can't be written into a record", s)
		}
	}
	if h.SessionsDir == "" {
		return nil, errors.New("no sessions folder")
	}
	dir, err := filepath.Abs(h.SessionsDir)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("sh", "-c", script, "holder", dir, h.Session, h.Kind, h.Entrypoint)
	cmd.Dir = h.Dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{
		PID:    cmd.Process.Pid,
		Record: filepath.Join(dir, strconv.Itoa(cmd.Process.Pid)+".json"),
		cmd:    cmd,
		stdin:  stdin,
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		p.End()
		return nil, fmt.Errorf("the stand-in wrote no record: %v", err)
	}
	return p, nil
}

// End ends the process by its own process id and waits until it is gone.
func (p *Process) End() {
	_ = p.cmd.Process.Kill()
	_ = p.stdin.Close()
	_ = p.cmd.Wait()
}
