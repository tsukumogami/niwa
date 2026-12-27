package observe

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// A session the listing shows at a permission prompt may in truth stand on a
// question: Claude Code gives the same word while a question is queued behind
// the prompt, and a subagent's call shows only in the subagent's own
// transcript. So the word alone never moves a session. ReadPrompt reads what
// Claude Code's records say about the prompt, says why it must be left, and
// gives it an identity. The pass and the last look before a stop both use it.

// PromptSources are where to read about the dialog one session stands on.
// ReadPrompt uses them all for a permission prompt. For a question QuestionID
// reads the status record, and StillStands the transcript and the row's word.
type PromptSources struct {
	// WaitingFor and PID are the listing row's.
	WaitingFor string
	PID        int
	// Session is the id the session runs under, Recorded the one its job
	// state is filed under.
	Session, Recorded string
	// Transcript is the session's transcript, "" when niwa can name none.
	Transcript string
	// JobsDir and SessionsDir are Config's; "" reads as unreadable.
	JobsDir, SessionsDir string
	// Started is when process PID started, zero when niwa can't tell: a
	// subagent's call from before it is one an earlier stop cut off.
	Started time.Time
	// Pending reads the transcript for a caller that reads it every pass;
	// nil reads it afresh.
	Pending *sources.PendingReader
}

// PromptLook is what one read says about a permission prompt.
type PromptLook struct {
	// Refusal is the first reason the prompt must be left as it is, "" when
	// there is none.
	Refusal DecisionReason
	// ID is the prompt's identity: a digest of the time Claude Code last
	// changed the session's status and of the ids of every open call, the
	// subagents' among them. Two looks with the same ID saw the same prompt.
	// "" says niwa can't tell which prompt it is, and is never the same as
	// anything, another "" included (SamePrompt).
	ID string
}

// SamePrompt reports whether a and b are known to be one prompt's identity.
func SamePrompt(a, b string) bool { return a != "" && a == b }

// StillStands looks once more at the dialog req's act is for, right before the
// stop, and gives the reason the act must be refused, "" when the session still
// stands on the very dialog the pass decided on. s holds the listing row and
// the records as they are now.
//
// A permission prompt has to pass ReadPrompt again and be the same prompt. A
// question a workspace lets niwa act on has to be listed as a question still,
// stand on the same call (or on none, as before) and be the same dialog by
// QuestionID: a call that stays open can bring up one question after another.
func StillStands(req UnstickRequest, s PromptSources) DecisionReason {
	now, known := dialogOf(s.WaitingFor)
	switch {
	case !known:
		return WhyWaitWordUnknown
	case now != req.Class:
		return WhyDialogChanged
	case now == ClassPermissionPrompt:
		look := ReadPrompt(s)
		if look.Refusal == "" && !SamePrompt(req.PromptID, look.ID) {
			return WhyDialogChanged
		}
		return look.Refusal
	}
	calls, err := s.Pending.ReadStrict(s.Transcript)
	id := QuestionID(s)
	switch {
	case err != nil:
		return WhyOpenCallsUnreadable
	case dialogCall(calls) != req.CallID:
		return WhyDialogChanged
	case req.PromptID == "" || id == "":
		return WhyStatusRecordUndecided
	case !SamePrompt(req.PromptID, id):
		return WhyDialogChanged
	}
	return ""
}

// QuestionID is the identity of a question dialog, beside the call it stands
// on: the time Claude Code last changed the session's status, "" when the
// status record gives none.
func QuestionID(s PromptSources) string {
	// Without a record there is no time, whatever the error.
	rec, _ := sources.ReadPromptRecord(s.SessionsDir, s.PID, s.Session)
	return promptID(rec.UpdatedAt, nil)
}

// dialogOf is the class of dialog a listing's waitingFor names, "" for a row
// that waits on nothing. known is false for a word niwa doesn't know.
func dialogOf(waitingFor string) (class Class, known bool) {
	switch {
	case waitingFor == "":
		return "", true
	case permissionWaits[waitingFor]:
		return ClassPermissionPrompt, true
	case questionWaits[waitingFor]:
		return ClassQuestionDialog, true
	}
	return "", false
}

// agentTools are the names Claude Code has given the tool that starts a
// subagent. The session's own call to it stays open while a subagent it waits
// for works, so it is no second thing the prompt could be about.
var agentTools = map[string]bool{"Agent": true, "Task": true}

// ReadPrompt reads the permission prompt s's session stands on. It opens the
// session's own records and nothing else, and what it returns holds nothing
// from a call or its result. A field that is missing, a file that can't be
// read and a form niwa doesn't know all give a refusal: only a prompt every
// record agrees on has none.
//
// The status record is read last. Its time moves when the session goes from
// one dialog to the next, so one that still gives the old time vouches for
// what was read before it.
func ReadPrompt(s PromptSources) PromptLook {
	job := sources.ReadJobLook(s.JobsDir, s.Session, s.Recorded)
	calls := readOpenCalls(s, job.Agents)
	// The error says only why the record reads as unreadable, which the
	// refusal says too.
	rec, _ := sources.ReadPromptRecord(s.SessionsDir, s.PID, s.Session)

	look := PromptLook{Refusal: promptRefusal(s.WaitingFor, job, calls, rec)}
	if calls.known && rec.Status == sources.StatusRecordPermission {
		look.ID = promptID(rec.UpdatedAt, calls.ids)
	}
	return look
}

// promptRefusal is the first row that says the prompt must be left. A sign
// of a question comes before anything that couldn't be read, so the reason
// names the question where niwa saw one.
func promptRefusal(waitingFor string, job sources.JobLook, calls openCalls, rec sources.PromptRecord) DecisionReason {
	switch {
	case calls.question:
		return WhyQuestionOpen
	case job.Ask == sources.AskAsked || job.Block == sources.JobBlockRecord:
		return WhyQuestionRecorded
	case waitingFor != waitingPermissionPrompt:
		return WhySandboxRequest
	case unreadableJob(job.JobRecord):
		return WhyJobStateUnreadable
	case !calls.known:
		return WhyOpenCallsUnreadable
	case calls.subagents > 0 && calls.subagents+calls.own > 1:
		return WhySubagentBesideCall
	case calls.subagents+calls.own == 0:
		return WhyNoOpenCall
	case rec.Status != sources.StatusRecordPermission || rec.UpdatedAt == 0:
		return WhyStatusRecordUndecided
	case !rec.Unwatched:
		return WhyTerminalAttached
	}
	return ""
}

// unreadableJob reports whether a job record leaves open that the session
// asked something: neither field may be unreadable, or the entry missing.
func unreadableJob(r sources.JobRecord) bool {
	switch r.Ask {
	case sources.AskUnread, sources.AskNoEntry, sources.AskUnreadable:
		return true
	}
	switch r.Block {
	case sources.JobBlockUnread, sources.JobBlockNoEntry, sources.JobBlockUnreadable:
		return true
	}
	return false
}

// openCalls are the calls a session and its subagents have open.
type openCalls struct {
	// known is false when some couldn't be told.
	known bool
	// question says one of those read is a question tool's, whatever known
	// says.
	question bool
	// own counts the session's own without its agent calls, subagents every
	// one of its subagents'.
	own, subagents int
	ids            []string
}

// readOpenCalls reads the open calls of s's session and of its subagents,
// agents being those its job state shows at work.
func readOpenCalls(s PromptSources, agents sources.JobAgents) openCalls {
	var c openCalls
	own, ownErr := s.Pending.ReadStrict(s.Transcript)
	started := 0
	for _, call := range own {
		c.question = c.question || questionTools[call.Name]
		c.ids = append(c.ids, call.ID)
		if agentTools[call.Name] {
			started++
		} else {
			c.own++
		}
	}
	subs, subsErr := sources.ReadSubagentCalls(s.Transcript, s.Started, agents.Working)
	for _, call := range subs {
		c.question = c.question || questionTools[call.Name]
		c.ids = append(c.ids, call.ID)
		c.subagents++
	}
	// The session waits for more subagents than niwa found calls of: another
	// one's call may be open where niwa doesn't look. With two found the
	// prompt is left whatever else is open.
	hidden := started > c.subagents && c.subagents < 2
	c.known = ownErr == nil && subsErr == nil && agents.Known && !hidden
	return c
}

// promptID is the identity of the prompt a status record dated at and the
// open calls ids give, "" when the record gives no time.
func promptID(at int64, ids []string) string {
	if at == 0 {
		return ""
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	data, err := json.Marshal(struct {
		At    int64
		Calls []string
	}{at, ids})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
