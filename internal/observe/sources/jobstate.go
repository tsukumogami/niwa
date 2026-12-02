package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/tsukumogami/niwa/internal/jobstate"
)

// Ask is what a session's job state says about a question the session put to
// someone: whether the runner holds one open for it (needsAsk).
type Ask string

const (
	// AskUnread is the zero value: nobody read the job state.
	AskUnread Ask = ""
	// AskAsked: the job state carries a needsAsk object, so the session
	// asked someone something and waits for the answer.
	AskAsked Ask = "asked"
	// AskNone: the job state was read and carries no needsAsk.
	AskNone Ask = "none"
	// AskNoEntry: the session has no job entry.
	AskNoEntry Ask = "no-entry"
	// AskUnreadable: the job entry exists but failed the checked read, or
	// its needsAsk isn't an object.
	AskUnreadable Ask = "unreadable"
)

// askState is the one field of state.json this reader decodes.
type askState struct {
	NeedsAsk json.RawMessage `json:"needsAsk"`
}

// ReadAsk reads session's job state under jobsDir through jobstate's checked
// read (a real directory, state.json a regular file the user owns, opened
// without following a symlink, bounded in size, naming this session) and says
// whether it carries a needsAsk object. Only that field is decoded; the
// question's text is never kept.
func ReadAsk(jobsDir, session string) Ask {
	entry, err := jobstate.ReadChecked(jobsDir, session, os.Getuid())
	if errors.Is(err, fs.ErrNotExist) {
		return AskNoEntry
	}
	if err != nil {
		return AskUnreadable
	}
	return askOf(entry.Data)
}

// askOf judges a state file's bytes: see ReadAsk.
func askOf(data []byte) Ask {
	var s askState
	if json.Unmarshal(data, &s) != nil {
		return AskUnreadable
	}
	v := bytes.TrimSpace(s.NeedsAsk)
	switch {
	case len(v) == 0 || bytes.Equal(v, []byte("null")):
		return AskNone
	case v[0] == '{':
		return AskAsked
	default:
		return AskUnreadable
	}
}
