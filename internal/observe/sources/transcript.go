// Package sources holds the session watcher's readers of the files a runner
// keeps about a session. Each reads only, never follows a symlink, reads only
// regular files the user owns, and keeps only the few values the classifier
// uses, never message text.
package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// TurnEnd is what a transcript's tail says about how the session's last turn
// ended.
type TurnEnd string

const (
	// TurnEndUnread is the zero value: nobody read the transcript.
	TurnEndUnread TurnEnd = ""
	// TurnEndClean: the last main-chain turn line is the runner's reply,
	// ended by the model on its own (stop_reason end_turn), not an error the
	// runner wrote in the reply's place.
	TurnEndClean TurnEnd = "clean"
	// TurnEndNotClean: the tail was read and its last turn didn't end
	// cleanly, or the tail holds no turn line at all.
	TurnEndNotClean TurnEnd = "not-clean"
	// TurnEndUnreadable: the transcript couldn't be read.
	TurnEndUnreadable TurnEnd = "unreadable"
)

// TailBytes is how much of a transcript's end the reader reads. A turn's
// closing lines are a few kilobytes; the runner's bookkeeping after them is
// smaller still.
const TailBytes = 64 << 10

// turnLine is the part of a transcript line the reader decodes: the line's
// kind and whether it belongs to a subagent, and for the runner's reply its
// stop reason and the flag the runner sets on an error it wrote as a reply.
// Content is never decoded.
type turnLine struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	APIError    bool   `json:"isApiErrorMessage"`
	Message     struct {
		StopReason string `json:"stop_reason"`
	} `json:"message"`
}

// ReadTurnEnd reads the last TailBytes of the transcript at path and says how
// its last main-chain turn ended. It refuses a path at or below any of
// refuse (the instance the session ran in), so the watcher never opens a file
// inside an instance. The file must be a regular file the user owns, opened
// without following a symlink or blocking; anything else is unreadable.
//
// The last line whose type is "user" or "assistant" and that isn't a
// subagent's decides: an assistant line with stop_reason end_turn and no API
// error flag is a clean end, and anything else is not. The runner's own
// bookkeeping lines after the turn (summaries, costs, hook results) have
// other types and are passed over. A line cut by the start of the tail, and a
// line that doesn't decode, are passed over too.
func ReadTurnEnd(path string, refuse ...string) (TurnEnd, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return TurnEndUnreadable, errors.New("the transcript path is not absolute and clean")
	}
	for _, r := range refuse {
		if r != "" && within(path, filepath.Clean(r)) {
			return TurnEndUnreadable, errors.New("the transcript path is inside the instance")
		}
	}
	tail, err := readTail(path, TailBytes)
	if err != nil {
		return TurnEndUnreadable, err
	}
	return turnEnd(tail), nil
}

// turnEnd judges a tail: see ReadTurnEnd.
func turnEnd(tail []byte) TurnEnd {
	lines := bytes.Split(tail, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var l turnLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if l.IsSidechain || (l.Type != "user" && l.Type != "assistant") {
			continue
		}
		if l.Type == "assistant" && l.Message.StopReason == "end_turn" && !l.APIError {
			return TurnEndClean
		}
		return TurnEndNotClean
	}
	return TurnEndNotClean
}

// readTail returns the last max bytes of path, starting at a line boundary:
// when the read starts mid-file, the partial line before the first newline is
// dropped.
func readTail(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening the transcript (only a regular file is read, never through a symlink): %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspecting the transcript: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the transcript is not a regular file")
	}
	if !hostdir.OwnedByUser(info) {
		return nil, errors.New("the transcript is not owned by the current user")
	}
	start := info.Size() - max
	if start < 0 {
		start = 0
	}
	data, err := io.ReadAll(io.LimitReader(io.NewSectionReader(f, start, max), max))
	if err != nil {
		return nil, fmt.Errorf("reading the transcript: %w", err)
	}
	if start > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return nil, nil
		}
		data = data[i+1:]
	}
	return data, nil
}

// within reports whether path is base or below it.
func within(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+string(filepath.Separator))
}
