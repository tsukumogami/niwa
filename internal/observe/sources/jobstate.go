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

// JobBlock is what a session's job state says about the runner holding the
// session for a person: blocked on a pending question, or needing a person's
// answer. It is recorded in a session line's sources as job_block.
type JobBlock string

const (
	// JobBlockUnread is the zero value: nobody read the job state.
	JobBlockUnread JobBlock = ""
	// JobBlockBlocked: the job state carries a block object, or its state or
	// tempo reads blocked.
	JobBlockBlocked JobBlock = "blocked"
	// JobBlockNeeds: the job state's needs is a non-empty string.
	JobBlockNeeds JobBlock = "needs"
	// JobBlockNone: the job state was read and says neither.
	JobBlockNone JobBlock = "none"
	// JobBlockNoEntry: the session has no job entry.
	JobBlockNoEntry JobBlock = "no-entry"
	// JobBlockUnreadable: the job entry exists but failed the checked read,
	// or one of the fields read has the wrong type.
	JobBlockUnreadable JobBlock = "unreadable"
)

// Waits reports whether b says the runner holds the session for a person.
func (b JobBlock) Waits() bool {
	return b == JobBlockBlocked || b == JobBlockNeeds
}

// jobFields are the fields of state.json this reader decodes. The question's
// text and the need's wording are never kept: needs is read only for whether
// it is empty.
type jobFields struct {
	NeedsAsk json.RawMessage `json:"needsAsk"`
	Block    json.RawMessage `json:"block"`
	Needs    json.RawMessage `json:"needs"`
	State    json.RawMessage `json:"state"`
	Tempo    json.RawMessage `json:"tempo"`
}

// ReadAsk reads session's job state under jobsDir through jobstate's checked
// read (a real directory, state.json a regular file the user owns, opened
// without following a symlink, bounded in size, naming this session) and says
// whether it carries a needsAsk object. Only that field is decoded; the
// question's text is never kept.
func ReadAsk(jobsDir, session string) Ask {
	ask, _ := ReadJob(jobsDir, session)
	return ask
}

// ReadJob reads session's job state once, through the same checked read as
// ReadAsk, and returns both what it says about a question the session asked
// (Ask) and whether the runner holds the session for a person (JobBlock).
func ReadJob(jobsDir, session string) (Ask, JobBlock) {
	entry, err := jobstate.ReadChecked(jobsDir, session, os.Getuid())
	if errors.Is(err, fs.ErrNotExist) {
		return AskNoEntry, JobBlockNoEntry
	}
	if err != nil {
		return AskUnreadable, JobBlockUnreadable
	}
	return jobOf(entry.Data)
}

// askOf judges a state file's bytes for needsAsk: see ReadAsk.
func askOf(data []byte) Ask {
	ask, _ := jobOf(data)
	return ask
}

// jobOf judges a state file's bytes: see ReadJob. A document that doesn't
// decode is unreadable for both answers; a field of the wrong type makes only
// its own answer unreadable.
func jobOf(data []byte) (Ask, JobBlock) {
	var s jobFields
	if json.Unmarshal(data, &s) != nil {
		return AskUnreadable, JobBlockUnreadable
	}
	return askValue(s.NeedsAsk), blockValue(s)
}

func askValue(raw json.RawMessage) Ask {
	v := bytes.TrimSpace(raw)
	switch {
	case absent(v):
		return AskNone
	case v[0] == '{':
		return AskAsked
	default:
		return AskUnreadable
	}
}

// blockValue reads the job state's hold on the session: a block object or a
// state or tempo of blocked is blocked, a non-empty needs is needs.
func blockValue(s jobFields) JobBlock {
	block := bytes.TrimSpace(s.Block)
	switch {
	case absent(block):
	case block[0] == '{':
		return JobBlockBlocked
	default:
		return JobBlockUnreadable
	}
	for _, raw := range []json.RawMessage{s.State, s.Tempo} {
		word, ok := stringValue(raw)
		if !ok {
			return JobBlockUnreadable
		}
		if word == "blocked" {
			return JobBlockBlocked
		}
	}
	needs, ok := stringValue(s.Needs)
	switch {
	case !ok:
		return JobBlockUnreadable
	case needs != "":
		return JobBlockNeeds
	}
	return JobBlockNone
}

// absent reports whether a trimmed raw value is missing or null.
func absent(v []byte) bool {
	return len(v) == 0 || bytes.Equal(v, []byte("null"))
}

// stringValue decodes a string field; missing and null read as "". A value
// of any other type is not ok.
func stringValue(raw json.RawMessage) (string, bool) {
	v := bytes.TrimSpace(raw)
	if absent(v) {
		return "", true
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return "", false
	}
	return s, true
}
