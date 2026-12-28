package sources

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// Claude Code keeps the transcript of each subagent a session starts in a
// file of its own, <project folder>/<session id>/subagents/agent-<agent id>.jsonl,
// beside the session's <session id>.jsonl. A session standing on a subagent's
// permission prompt shows the call only there.

const (
	// subagentStartSlack is how long before the process start a file or a
	// call may be dated and still count: the start is known to about a
	// second.
	subagentStartSlack = 2 * time.Second

	// maxSubagentFiles is the most transcripts one read opens. Each is read
	// up to PendingMaxBytes, so the bound keeps a read short. Finished
	// subagents count, since only their files say that they are finished.
	maxSubagentFiles = 128

	subagentPrefix = "agent-"
	subagentSuffix = ".jsonl"
)

// ErrTooManySubagents is returned by ReadSubagentCalls when more than
// maxSubagentFiles transcripts would have to be opened.
var ErrTooManySubagents = errors.New("the session has too many subagent transcripts to read")

// ReadSubagentCalls returns the calls the subagents of the session whose
// transcript is at transcript have open, with no Input: only which call it
// is, by id and tool name, and when it was written.
//
// started is when the session's process started. A subagent an earlier stop
// cut off can leave a call with no result for good, so a file last changed
// before the start isn't opened, and a call written before it is dropped.
// Whatever can't be dated counts: with a zero started every file and every
// call does, and so does a call whose line has no time that reads.
//
// working names the agents the job state shows at work. Their files are
// opened however old they are, and one with no file is an error.
//
// Any error means the subagents' open calls can't be told, never that there
// are none: a file that can't be read, one with no turn in a form this reader
// knows, and a session folder, subagents folder or file that is a link, which
// is never followed. A session with no such folder has no subagents.
func ReadSubagentCalls(transcript string, started time.Time, working []string) ([]PendingCall, error) {
	if !filepath.IsAbs(transcript) || filepath.Clean(transcript) != transcript || !strings.HasSuffix(transcript, subagentSuffix) {
		return nil, errors.New("the transcript path is not absolute and clean")
	}
	dir := filepath.Join(strings.TrimSuffix(transcript, subagentSuffix), "subagents")
	names, err := subagentFiles(dir)
	if err != nil {
		return nil, err
	}
	for _, id := range working {
		if !slices.Contains(names, subagentPrefix+id+subagentSuffix) {
			return nil, errors.New("a subagent at work has no transcript")
		}
	}
	since := time.Time{}
	if !started.IsZero() {
		since = started.Add(-subagentStartSlack)
	}
	var open []PendingCall
	opened := 0
	for _, name := range names {
		id := strings.TrimSuffix(strings.TrimPrefix(name, subagentPrefix), subagentSuffix)
		path := filepath.Join(dir, name)
		if !slices.Contains(working, id) {
			info, err := os.Lstat(path)
			if err != nil {
				return nil, errors.New("a subagent's transcript can't be inspected")
			}
			if info.Mode().IsRegular() && info.ModTime().Before(since) {
				continue
			}
		}
		if opened++; opened > maxSubagentFiles {
			return nil, ErrTooManySubagents
		}
		calls, err := readSubagentFile(path)
		if err != nil {
			return nil, err
		}
		for _, c := range calls {
			if !c.Written.IsZero() && c.Written.Before(since) {
				continue
			}
			c.Input = nil
			open = append(open, c)
		}
	}
	return open, nil
}

// subagentFiles lists the transcripts in dir, a session's subagents folder,
// in name order; none when the folder doesn't exist. Other entries, folders
// among them, are passed over: a subagent at work whose transcript is kept
// elsewhere is caught by ReadSubagentCalls's working.
func subagentFiles(dir string) ([]string, error) {
	// The session's own folder is checked too: opening dir refuses a link
	// only as the path's last part.
	info, err := os.Lstat(filepath.Dir(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.IsDir() {
		return nil, errors.New("the session's folder is not a directory niwa can read")
	}
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("the session's subagents folder can't be opened (a link is never followed)")
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil || !hostdir.OwnedByUser(info) {
		return nil, errors.New("the session's subagents folder is not owned by the current user")
	}
	all, err := d.Readdirnames(-1)
	if err != nil {
		return nil, errors.New("the session's subagents folder can't be listed")
	}
	var names []string
	for _, n := range all {
		if strings.HasPrefix(n, subagentPrefix) && strings.HasSuffix(n, subagentSuffix) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names, nil
}

// readSubagentFile is ReadPendingCalls for a subagent's own transcript.
func readSubagentFile(path string) ([]PendingCall, error) {
	const what = "a subagent's transcript"
	f, info, err := openOwned(path, what)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	calls, err := pendingOf(f, info.Size(), subagentChain)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return calls, nil
}
