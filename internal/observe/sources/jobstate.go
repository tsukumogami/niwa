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
// session: a block record, a stated need for a person's answer, or only a
// state or tempo word of blocked. It is recorded in a session line's sources
// as job_block.
type JobBlock string

const (
	// JobBlockUnread is the zero value: nobody read the job state.
	JobBlockUnread JobBlock = ""
	// JobBlockRecord: the job state carries a block object.
	JobBlockRecord JobBlock = "block"
	// JobBlockNeeds: the job state carries no block object and its needs is
	// a non-empty string.
	JobBlockNeeds JobBlock = "needs"
	// JobBlockStateBlocked: the job state's state or tempo reads blocked,
	// with no block object and an empty needs. The runner leaves this behind
	// after a refused in-turn question with nothing pending, so it is not a
	// hold for a person.
	JobBlockStateBlocked JobBlock = "state-blocked"
	// JobBlockNone: the job state was read and says none of these.
	JobBlockNone JobBlock = "none"
	// JobBlockNoEntry: the session has no job entry.
	JobBlockNoEntry JobBlock = "no-entry"
	// JobBlockUnreadable: the job entry exists but failed the checked read,
	// or one of the fields read has the wrong type.
	JobBlockUnreadable JobBlock = "unreadable"
)

// Waits reports whether b says the runner holds the session for a person: a
// block record or a stated need. A blocked state or tempo alone doesn't.
func (b JobBlock) Waits() bool {
	return b == JobBlockRecord || b == JobBlockNeeds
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
	InFlight json.RawMessage `json:"inFlight"`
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
	r := ReadJobRecord(jobsDir, session)
	return r.Ask, r.Block
}

// Queued is how many messages or tasks wait in a session's queue, as its job
// state counts them. Known is false when the job state gives no usable count,
// so the zero value is a count nobody read and never reads as an empty queue.
type Queued struct {
	Known bool
	Count int
}

// JobRecord is everything the observer takes from one read of a session's job
// state.
type JobRecord struct {
	Ask    Ask
	Block  JobBlock
	Queued Queued
}

// ReadJobRecord is ReadJob with the queued count, from the same one read.
func ReadJobRecord(jobsDir, session string) JobRecord {
	entry, err := jobstate.ReadChecked(jobsDir, session, os.Getuid())
	if errors.Is(err, fs.ErrNotExist) {
		return JobRecord{Ask: AskNoEntry, Block: JobBlockNoEntry}
	}
	if err != nil {
		return JobRecord{Ask: AskUnreadable, Block: JobBlockUnreadable}
	}
	return jobOf(entry.Data)
}

// ReadResumedJobRecord is ReadJobRecord for a session that goes on under the
// id running while its job state is filed under recorded, the one it started
// under (jobstate.ReadResumed). Such a session has an entry, so one that isn't
// found is unreadable here, not a session without one.
func ReadResumedJobRecord(jobsDir, running, recorded string) JobRecord {
	entry, err := jobstate.ReadResumed(jobsDir, running, recorded, os.Getuid())
	if err != nil {
		return JobRecord{Ask: AskUnreadable, Block: JobBlockUnreadable}
	}
	return jobOf(entry.Data)
}

// jobOf judges a state file's bytes: see ReadJobRecord. A document that
// doesn't decode is unreadable for every answer; a field of the wrong type
// makes only its own answer unreadable.
func jobOf(data []byte) JobRecord {
	var s jobFields
	if json.Unmarshal(data, &s) != nil {
		return JobRecord{Ask: AskUnreadable, Block: JobBlockUnreadable}
	}
	return JobRecord{Ask: askValue(s.NeedsAsk), Block: blockValue(s), Queued: queuedValue(s.InFlight)}
}

// queuedValue reads the queued count of the job state's inFlight object. A
// missing object or count, one of the wrong type, one that isn't a whole
// number and one below zero all give none.
func queuedValue(raw json.RawMessage) Queued {
	var f struct {
		Queued *int `json:"queued"`
	}
	if json.Unmarshal(raw, &f) != nil || f.Queued == nil || *f.Queued < 0 {
		return Queued{}
	}
	return Queued{Known: true, Count: *f.Queued}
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

// blockValue reads the job state's hold on the session: a block object is a
// block record, then a non-empty needs is needs, then a state or tempo of
// blocked is state-blocked. The order keeps the state word from hiding a real
// hold. A field of the wrong type is unreadable.
func blockValue(s jobFields) JobBlock {
	block := bytes.TrimSpace(s.Block)
	switch {
	case absent(block):
	case block[0] == '{':
		return JobBlockRecord
	default:
		return JobBlockUnreadable
	}
	needs, ok := stringValue(s.Needs)
	switch {
	case !ok:
		return JobBlockUnreadable
	case needs != "":
		return JobBlockNeeds
	}
	blocked := false
	for _, raw := range []json.RawMessage{s.State, s.Tempo} {
		word, ok := stringValue(raw)
		if !ok {
			return JobBlockUnreadable
		}
		blocked = blocked || word == "blocked"
	}
	if blocked {
		return JobBlockStateBlocked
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
