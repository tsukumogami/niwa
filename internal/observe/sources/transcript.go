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
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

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
	// TurnEndRateLimit: the last turn line is the error the runner writes in
	// a reply's place when a usage limit stops the session (error
	// rate_limit).
	TurnEndRateLimit TurnEnd = "rate-limit"
	// TurnEndRequestError: the last turn line is the error the runner writes
	// when a request failed (error server_error, invalid_request or
	// authentication_failed).
	TurnEndRequestError TurnEnd = "request-error"
	// TurnEndUnknownError: the last turn line is a runner error whose kind
	// the reader doesn't know.
	TurnEndUnknownError TurnEnd = "unknown-error"
)

// errorKinds maps the error kinds the runner writes on its error lines to
// the turn ends they mean: the kinds the runner's transcripts carried when
// this reader was written. Any other kind is TurnEndUnknownError, so a new
// one is recorded as can't tell rather than guessed at.
var errorKinds = map[string]TurnEnd{
	"rate_limit":            TurnEndRateLimit,
	"server_error":          TurnEndRequestError,
	"invalid_request":       TurnEndRequestError,
	"authentication_failed": TurnEndRequestError,
}

// TailBytes is how much of a transcript's end the reader reads. A turn's
// closing lines are a few kilobytes; the runner's bookkeeping after them is
// smaller still.
const TailBytes = 64 << 10

// turnLine is the part of a transcript line the reader decodes: the line's
// kind and whether it belongs to a subagent, and for the runner's reply its
// stop reason and the flag the runner sets on an error it wrote as a reply.
// Content is never decoded. The two places an error line can carry its usage
// limit, and its timestamp, are kept raw and decoded apart (turnErrorOf), so a
// shape this reader doesn't know loses those facts and never the line.
type turnLine struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	APIError    bool   `json:"isApiErrorMessage"`
	Error       string `json:"error"`
	Message     struct {
		StopReason string `json:"stop_reason"`
	} `json:"message"`
	Timestamp      json.RawMessage `json:"timestamp"`
	APIErrorParams json.RawMessage `json:"apiErrorParams"`
	QuotaLimits    json.RawMessage `json:"quotaLimits"`
}

// TurnError is what the error line a turn ended on says about the error: its
// kind and, for a usage limit, which limit it was and when it resets. It is
// zero for a turn that didn't end on an error line, and a value the line
// doesn't carry, or carries in a form the reader doesn't know, is empty. None
// of it is message text.
type TurnError struct {
	// Kind is the runner's own word for the error (rate_limit, server_error,
	// authentication_failed), kept for a kind the reader doesn't know too.
	Kind string
	// At is the error line's own timestamp, in UTC: when the turn failed, not
	// when a pass read it.
	At time.Time
	// LimitType is the runner's word for the usage limit (five_hour,
	// seven_day).
	LimitType string
	// LimitResets is when the usage limit resets, in UTC: the later time when
	// the line gives two.
	LimitResets time.Time
}

// errorWord is the only form an error's kind or a limit's type is kept in: a
// short lower-case word, so nothing else a line holds in their place reaches
// the record.
var errorWord = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// maxResetSeconds bounds a reset time: the first second of the year 5000 or
// so, far past any limit's reset and within what a record line can hold.
const maxResetSeconds = 95_617_584_000

// limitFields are the two values a usage limit is read from, raw so that one
// in an unknown form doesn't cost the other.
type limitFields struct {
	ResetsAt      json.RawMessage `json:"resetsAt"`
	RateLimitType json.RawMessage `json:"rateLimitType"`
}

// turnErrorOf is what error line l says about its error.
func turnErrorOf(l turnLine) TurnError {
	var e TurnError
	if errorWord.MatchString(l.Error) {
		e.Kind = l.Error
	}
	var stamp string
	if json.Unmarshal(l.Timestamp, &stamp) == nil {
		if at, err := time.Parse(time.RFC3339, stamp); err == nil {
			e.At = at.UTC()
		}
	}
	if errorKinds[l.Error] != TurnEndRateLimit {
		return e
	}
	// The runner writes the limit in apiErrorParams.rate_limit_info, in
	// quotaLimits, or in both. Where the two differ the later reset is kept,
	// with its own type, so nobody counts on a limit lifting before it does.
	var params struct {
		Info limitFields `json:"rate_limit_info"`
	}
	var quota limitFields
	_ = json.Unmarshal(l.APIErrorParams, &params)
	_ = json.Unmarshal(l.QuotaLimits, &quota)
	kept, keptAt := params.Info.read()
	other, otherAt := quota.read()
	if otherAt.After(keptAt) {
		kept, keptAt, other = other, otherAt, kept
	}
	if kept == "" {
		kept = other
	}
	e.LimitType, e.LimitResets = kept, keptAt
	return e
}

// read is f's limit type and reset time, each zero when it is missing or in a
// form the reader doesn't know.
func (f limitFields) read() (string, time.Time) {
	var word string
	if json.Unmarshal(f.RateLimitType, &word) != nil || !errorWord.MatchString(word) {
		word = ""
	}
	sec, err := strconv.ParseInt(string(f.ResetsAt), 10, 64)
	if err != nil || sec <= 0 || sec >= maxResetSeconds {
		return word, time.Time{}
	}
	return word, time.Unix(sec, 0).UTC()
}

// ReadTurnEnd reads the last TailBytes of the transcript at path and says how
// its last main-chain turn ended. It refuses a path at or below any of
// refuse (the instance the session ran in), so the watcher never opens a file
// inside an instance. The file must be a regular file the user owns, opened
// without following a symlink or blocking; anything else is unreadable.
//
// The last line whose type is "user" or "assistant" and that isn't a
// subagent's decides: an assistant line carrying the runner's error flag is
// the error its kind names (a usage limit, a failed request, or a kind the
// reader doesn't know), an assistant line with stop_reason end_turn is a
// clean end, and anything else is not. The runner's own
// bookkeeping lines after the turn (summaries, costs, hook results) have
// other types and are passed over. A line cut by the start of the tail, and a
// line that doesn't decode, are passed over too.
func ReadTurnEnd(path string, refuse ...string) (TurnEnd, error) {
	end, _, err := ReadTurn(path, refuse...)
	return end, err
}

// ReadTurn is ReadTurnEnd that also returns what the error line says, for a
// turn that ended on one.
func ReadTurn(path string, refuse ...string) (TurnEnd, TurnError, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return TurnEndUnreadable, TurnError{}, errors.New("the transcript path is not absolute and clean")
	}
	for _, r := range refuse {
		if r != "" && within(path, filepath.Clean(r)) {
			return TurnEndUnreadable, TurnError{}, errors.New("the transcript path is inside the instance")
		}
	}
	tail, err := readTail(path, TailBytes, "the transcript")
	if err != nil {
		return TurnEndUnreadable, TurnError{}, err
	}
	end, turnErr := turnEnd(tail)
	return end, turnErr, nil
}

// turnEnd judges a tail: see ReadTurnEnd and ReadTurn.
func turnEnd(tail []byte) (TurnEnd, TurnError) {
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
		switch {
		case l.Type == "assistant" && l.APIError:
			if te, ok := errorKinds[l.Error]; ok {
				return te, turnErrorOf(l)
			}
			return TurnEndUnknownError, turnErrorOf(l)
		case l.Type == "assistant" && l.Message.StopReason == "end_turn":
			return TurnEndClean, TurnError{}
		}
		return TurnEndNotClean, TurnError{}
	}
	return TurnEndNotClean, TurnError{}
}

// cwdLine is the part of a transcript line ReadLastCwd decodes.
type cwdLine struct {
	IsSidechain bool   `json:"isSidechain"`
	Cwd         string `json:"cwd"`
}

// ReadLastCwd reads the last TailBytes of the transcript at path and returns
// the working directory its last line not written by a subagent records:
// where the session was running when it last wrote. It returns "" when no
// such line in the tail carries one. The file is opened as ReadTurnEnd opens
// it. The value is the transcript's, so a caller checks it before using it.
func ReadLastCwd(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the transcript path is not absolute and clean")
	}
	tail, err := readTail(path, TailBytes, "the transcript")
	if err != nil {
		return "", err
	}
	lines := bytes.Split(tail, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var l cwdLine
		if json.Unmarshal(line, &l) != nil || l.IsSidechain || l.Cwd == "" {
			continue
		}
		return l.Cwd, nil
	}
	return "", nil
}

// turnIDLine is the part of a transcript line ReadLastTurnID decodes.
type turnIDLine struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	UUID        string `json:"uuid"`
}

// turnIDChunk is how much of the transcript ReadLastTurnID reads at a time,
// walking back from its end.
const turnIDChunk = 1 << 20

// turnIDMaxRead bounds how far back from its end ReadLastTurnID reads a
// transcript. A var so tests can lower it.
var turnIDMaxRead int64 = 64 << 20

// ErrTurnBeyondBound is ReadLastTurnID's answer for a transcript whose last
// turn line isn't within turnIDMaxRead of its end: the turn can't be told.
var ErrTurnBeyondBound = errors.New("no turn line within the last 64 MiB of the transcript")

// ReadLastTurnID returns the uuid of the last main-chain turn line of the
// transcript at path: the last line whose type is "user" or "assistant", that
// isn't a subagent's, and that carries a uuid. It walks back from the end
// until it finds one, however much comes after it: Claude Code writes
// attachment and other lines far larger than TailBytes after a turn, and a
// read of the tail alone would find no turn there. It returns "" only when
// the whole file holds no such line. The walk stops after turnIDMaxRead
// bytes, and a file longer than that with no turn line within them returns
// ErrTurnBeyondBound. The file is opened as ReadTurnEnd opens it. The value
// is an identifier to compare, never shown.
func ReadLastTurnID(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the transcript path is not absolute and clean")
	}
	f, info, err := openOwned(path, "the transcript")
	if err != nil {
		return "", err
	}
	defer f.Close()
	// head is the start of a line whose beginning lies before pos, carried
	// to the next read back; every line after it was looked at already.
	var head []byte
	size := info.Size()
	for pos := size; ; {
		if size-pos >= turnIDMaxRead {
			return "", ErrTurnBeyondBound
		}
		n := min(int64(turnIDChunk), pos, turnIDMaxRead-(size-pos))
		pos -= n
		block := make([]byte, n, n+int64(len(head)))
		if _, err := f.ReadAt(block, pos); err != nil && err != io.EOF {
			return "", fmt.Errorf("reading the transcript: %w", err)
		}
		block = append(block, head...)
		lines := bytes.Split(block, []byte("\n"))
		first := 0
		if pos > 0 {
			// The first piece may start mid-line: keep it for the next read.
			first = 1
		}
		for i := len(lines) - 1; i >= first; i-- {
			if id := turnIDOf(lines[i]); id != "" {
				return id, nil
			}
		}
		if pos == 0 {
			return "", nil
		}
		head = lines[0]
	}
}

// turnIDOf is the uuid of line when it is a main-chain turn line, "" when it
// isn't.
func turnIDOf(line []byte) string {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return ""
	}
	var l turnIDLine
	if json.Unmarshal(line, &l) != nil || l.IsSidechain || l.UUID == "" {
		return ""
	}
	if l.Type != "user" && l.Type != "assistant" {
		return ""
	}
	return l.UUID
}

// readTail returns the last max bytes of path, starting at a line boundary:
// when the read starts mid-file, the partial line before the first newline is
// dropped. what names the file in errors. An error opening a file that
// doesn't exist wraps fs.ErrNotExist.
func readTail(path string, max int64, what string) ([]byte, error) {
	data, _, err := readTailCut(path, max, what)
	return data, err
}

// readTailCut is readTail that also reports cut: the file is longer than max,
// so lines before the returned tail weren't read. A last line longer than max
// returns no data, cut.
func readTailCut(path string, max int64, what string) ([]byte, bool, error) {
	f, info, err := openOwned(path, what)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return tailAt(f, info.Size(), max, what)
}

// openOwned opens path to read: a regular file the user owns, never through
// a symlink and without blocking. info is the open file's. The caller closes
// it.
func openOwned(path, what string) (f *os.File, info os.FileInfo, err error) {
	f, err = os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("opening %s (only a regular file is read, never through a symlink): %w", what, err)
	}
	info, err = f.Stat()
	switch {
	case err != nil:
		err = fmt.Errorf("inspecting %s: %w", what, err)
	case !info.Mode().IsRegular():
		err = fmt.Errorf("%s is not a regular file", what)
	case !hostdir.OwnedByUser(info):
		err = fmt.Errorf("%s is not owned by the current user", what)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// tailAt is readTailCut over the first size bytes of an open file.
func tailAt(f io.ReaderAt, size, max int64, what string) ([]byte, bool, error) {
	start := size - max
	if start < 0 {
		start = 0
	}
	data, err := io.ReadAll(io.NewSectionReader(f, start, size-start))
	if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", what, err)
	}
	if start > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return nil, true, nil
		}
		data = data[i+1:]
	}
	return data, start > 0, nil
}

// within reports whether path is base or below it.
func within(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+string(filepath.Separator))
}
