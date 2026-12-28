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
// ReadPrompt and ReadQuestion use them all.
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

// PromptLook is what one read says about a permission prompt or a question.
type PromptLook struct {
	// Refusal is the first reason the prompt must be left as it is, "" when
	// there is none.
	Refusal DecisionReason
	// ID is the prompt's identity: a digest of the time Claude Code last
	// changed the session's status, of its word for the wait and of the ids of
	// every open call, the subagents' among them. ReadQuestion says what a
	// question's holds. Two looks with the same ID saw the same prompt.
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
// question a workspace lets niwa act on has to pass ReadQuestion again, stand on
// the same call of the session's own (or on none, as before) and be the same
// question: a call that stays open can bring up one question after another.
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
	look, callID := readQuestion(s)
	switch {
	case look.Refusal != "":
		return look.Refusal
	case callID != req.CallID:
		return WhyDialogChanged
	case req.PromptID == "":
		return WhyStatusRecordUndecided
	case !SamePrompt(req.PromptID, look.ID):
		return WhyDialogChanged
	}
	return ""
}

// ReadQuestion reads the question s's session stands on, from the records
// ReadPrompt reads and in the same order. A question is left when some open
// call couldn't be told, since it may be another question; when a subagent's
// question is open beside another one, since Claude Code can leave the status
// time as it is when one of the two is answered; when no question is open but
// a subagent is at work or has a call open, since the dialog may be about any
// of their calls and the next one looks the same; and when the status record
// gives no time or doesn't name a question's wait.
//
// Its ID is a digest of that time, the record's word for the wait and the id of
// a subagent's open question. A subagent's other calls come and go behind the
// dialog and don't count. The session's own call isn't in it: StillStands
// compares that one with the act's.
func ReadQuestion(s PromptSources) PromptLook {
	look, _ := readQuestion(s)
	return look
}

// readQuestion is ReadQuestion with the session's own call the question
// stands on (dialogCall), "" when there is none.
func readQuestion(s PromptSources) (look PromptLook, callID string) {
	job := sources.ReadJobLook(s.JobsDir, s.Session, s.Recorded)
	calls := readOpenCalls(s, job.Agents)
	// Read last on purpose, as in ReadPrompt, and with the same limit. Without
	// a record there is no time, whatever the error.
	rec, _ := sources.ReadPromptRecord(s.SessionsDir, s.PID, s.Session)

	switch {
	case !calls.known || calls.unseen,
		!calls.question && (calls.subagents > 0 || len(job.Agents.Working) > 0):
		look.Refusal = WhyOpenCallsUnreadable
	case calls.questionBeside():
		look.Refusal = WhySubagentBesideCall
	case !questionWaits[rec.WaitingFor] || rec.UpdatedAt == 0:
		look.Refusal = WhyStatusRecordUndecided
	default:
		look.ID = promptID(rec, calls.subagentQuestions)
	}
	return look, calls.dialog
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
// from a call or its result. A file that can't be read, a form niwa doesn't
// know and a missing field that every such session carries all give a refusal.
//
// The status record is read last. Its time moves when the session goes from
// one dialog to the next, so a dialog that changed before this read shows,
// unless the time stood still: it can when one of two waiting subagents is
// answered. A subagent whose call came after its transcript was read is then
// missed.
//
// A renamed field that says a question is open isn't noticed: a job state with
// no needsAsk and no block reads as one that asks nothing, and a question tool
// under another name reads as an ordinary call.
func ReadPrompt(s PromptSources) PromptLook {
	job := sources.ReadJobLook(s.JobsDir, s.Session, s.Recorded)
	calls := readOpenCalls(s, job.Agents)
	// The error says only why the record reads as unreadable, which the
	// refusal says too.
	rec, _ := sources.ReadPromptRecord(s.SessionsDir, s.PID, s.Session)

	look := PromptLook{Refusal: promptRefusal(s.WaitingFor, job, calls, rec)}
	if calls.known && rec.Status == sources.StatusRecordPermission {
		look.ID = promptID(rec, calls.ids)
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
	// unseen says the session waits for more subagents than have a call open:
	// another one's may be open where niwa doesn't look.
	unseen bool
	// dialog is the session's own call a question stands on (dialogCall),
	// ownQuestion says it is a question tool's, and subagentQuestions are the
	// ids of the subagents' question calls.
	dialog            string
	ownQuestion       bool
	subagentQuestions []string
}

// questionBeside reports whether a subagent's question is open beside another
// question, the session's own or a subagent's.
func (c openCalls) questionBeside() bool {
	n := len(c.subagentQuestions)
	return n > 1 || n == 1 && c.ownQuestion
}

// readOpenCalls reads the open calls of s's session and of its subagents,
// agents being those its job state shows at work.
func readOpenCalls(s PromptSources, agents sources.JobAgents) openCalls {
	var c openCalls
	own, ownErr := s.Pending.ReadStrict(s.Transcript)
	c.dialog = dialogCall(own)
	started := 0
	for _, call := range own {
		c.ownQuestion = c.ownQuestion || questionTools[call.Name]
		c.ids = append(c.ids, call.ID)
		if agentTools[call.Name] {
			started++
		} else {
			c.own++
		}
	}
	subs, subsErr := sources.ReadSubagentCalls(s.Transcript, s.Started, agents.Working)
	for _, call := range subs {
		if questionTools[call.Name] {
			c.subagentQuestions = append(c.subagentQuestions, call.ID)
		}
		c.ids = append(c.ids, call.ID)
		c.subagents++
	}
	c.question = c.ownQuestion || len(c.subagentQuestions) > 0
	c.unseen = started > c.subagents
	// With two found a permission prompt is left whatever else is open.
	c.known = ownErr == nil && subsErr == nil && agents.Known && (!c.unseen || c.subagents >= 2)
	return c
}

// promptID is the identity of the dialog the status record rec and the open
// calls ids give, "" when the record gives no time.
func promptID(rec sources.PromptRecord, ids []string) string {
	if rec.UpdatedAt == 0 {
		return ""
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	data, err := json.Marshal(struct {
		At         int64
		WaitingFor string
		Calls      []string
	}{rec.UpdatedAt, rec.WaitingFor, ids})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
