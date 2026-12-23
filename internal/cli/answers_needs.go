package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
)

// The needs read: [session.answers.needs]. Where a workspace configures it,
// the observer asks it, before the table, about every session whose mode
// reads auto and that stands on a dialog, and matches the dialog's pending
// question-tool calls against the needs it lists (observe.DialogCase). Its
// list then decides which dialogs stand, in place of niwa's own wait record.
// With no needs table nothing here runs.
//
// The command gets its request on stdin as every [session.answers] command
// does, with question set to needs, and prints one JSON document, the needs
// document, version 1:
//
//	{"v": 1, "session": ..., "wait": {"harness_session": "<session id>",
//	  "activity_hook": "seen", "ended_at": null, ...},
//	 "needs": [{"identity": "n-12", "need_kind": "ask", "blocking": true,
//	  "dialog_tag": "[need n-12]"}]}
//
// Every other key is ignored. The document must be about the session asked:
// a wait must name it as its harness_session; with no wait, a top-level
// session naming it vouches for the list, and a null session gives a list
// with nothing blocking, since nothing then names a need as blocking. A wait
// still in effect whose activity hook isn't seen can't say which needs
// block. Each entry's dialog_tag must be exactly `[need <identity>]` for its
// own identity. A document that breaks any of these, an error object
// ({"v": 1, "error": {...}}), an unknown v, and anything that isn't one JSON
// object are unreadable, never an empty list; so is a run that fails or runs
// past its time.

// The needs document's version niwa reads.
const needsDocVersion = "1"

// The activity hook word a wait in effect must carry for its blocking marks
// to be read.
const needsActivitySeen = "seen"

// needsRequest is the needs question's request: the dialog questions' common
// fields, with no dialog and no hold.
type needsRequest struct {
	Schema        string `json:"schema"`
	Question      string `json:"question"`
	SessionID     string `json:"session_id"`
	DispatchID    string `json:"dispatch_id"`
	WorkspaceRoot string `json:"workspace_root"`
	Instance      string `json:"instance"`
}

// needsDoc is the needs document as read. Raw fields tell a null from a
// missing key and from a value of the wrong kind.
type needsDoc struct {
	V       json.RawMessage `json:"v"`
	Error   json.RawMessage `json:"error"`
	Session json.RawMessage `json:"session"`
	Wait    json.RawMessage `json:"wait"`
	Needs   json.RawMessage `json:"needs"`
}

// needsWait is the part of the document's wait niwa reads.
type needsWait struct {
	HarnessSession *string         `json:"harness_session"`
	ActivityHook   string          `json:"activity_hook"`
	EndedAt        json.RawMessage `json:"ended_at"`
}

// needsEntry is one need as read.
type needsEntry struct {
	Identity  *string `json:"identity"`
	NeedKind  *string `json:"need_kind"`
	Blocking  *bool   `json:"blocking"`
	DialogTag *string `json:"dialog_tag"`
}

// needsError is the part of an error object niwa quotes: its code.
type needsError struct {
	Code string `json:"code"`
}

// needsConnected reports whether root's workspace configures a needs read. A
// configuration that can't be read configures none, as for a mode command
// with final_say: the answer gate reports it after the table.
func (g *answerGate) needsConnected(root string) bool {
	l := g.load(root)
	return l.err == nil && l.cfg.Needs.Configured()
}

// needs asks m's workspace's needs read about its session and returns what it
// gave. A workspace with no needs table answers not Configured, and nothing
// runs. A run that settles nothing, and a document that can't be read, are
// Unreadable, with Detail saying why.
func (g *answerGate) needs(m observe.Marker) observe.Needs {
	if !g.needsConnected(m.WorkspaceRoot) {
		return observe.Needs{}
	}
	c := g.load(m.WorkspaceRoot).cfg.Needs
	out := observe.Needs{Configured: true, Command: answerCommandName(c)}
	var v observe.AnswerVerdict
	run, ok := g.exec(&v, m, observe.QuestionNeeds, c, func(req answerRequest) any {
		return needsRequest{
			Schema: req.Schema, Question: req.Question, SessionID: req.SessionID,
			DispatchID: req.DispatchID, WorkspaceRoot: req.WorkspaceRoot, Instance: req.Instance,
		}
	})
	if !ok {
		out.Unreadable = true
		out.Detail = v.Detail
		if v.Reason == observe.WhyAnswerFailed {
			out.Detail = "failed: " + v.Detail
		}
		return out
	}
	list, why := readNeeds(run.stdout, m.SessionID)
	if why != "" {
		out.Unreadable, out.Detail = true, scrubGateText(redactWith(run.redact, why), maxAnswerReason)
		return out
	}
	out.List = list
	return out
}

// readNeeds reads the needs document from out, checked against the session
// asked about. why says what couldn't be read, "" when nothing.
func readNeeds(out *capBuffer, sessionID string) ([]observe.Need, string) {
	if out.over {
		return nil, "the needs document is over 64 KiB"
	}
	dec := json.NewDecoder(bytes.NewReader(out.buf))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, "the needs document is not a JSON object"
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, "the needs document is more than one JSON value"
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		return nil, "the needs document is not a JSON object"
	}
	var doc needsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "the needs document's fields don't parse"
	}
	if string(bytes.TrimSpace(doc.V)) != needsDocVersion {
		return nil, "the needs document's v is not " + needsDocVersion
	}
	if !isNull(doc.Error) {
		var e needsError
		if err := json.Unmarshal(doc.Error, &e); err != nil || e.Code == "" {
			return nil, "the needs read refused"
		}
		return nil, "the needs read refused: " + scrubGateText(e.Code, 64)
	}
	var entries []needsEntry
	if isNull(doc.Needs) || json.Unmarshal(doc.Needs, &entries) != nil {
		return nil, "the needs document's needs is not a list"
	}
	list := make([]observe.Need, 0, len(entries))
	blocking := false
	for _, e := range entries {
		switch {
		case e.Identity == nil || *e.Identity == "":
			return nil, "a need has no identity"
		case e.NeedKind == nil:
			return nil, "a need has no need_kind"
		case e.Blocking == nil:
			return nil, "a need doesn't say whether it is blocking"
		case e.DialogTag == nil || *e.DialogTag != observe.NeedTag(*e.Identity):
			return nil, "a need's dialog_tag isn't [need <identity>] for its own identity"
		}
		blocking = blocking || *e.Blocking
		list = append(list, observe.Need{Identity: *e.Identity, Kind: *e.NeedKind, Blocking: *e.Blocking, Tag: *e.DialogTag})
	}
	if why := needsSessionCheck(doc, sessionID, blocking); why != "" {
		return nil, why
	}
	return list, ""
}

// needsSessionCheck checks that the document is about the session asked
// about, and that its blocking marks can be read. blocking says an entry is
// marked blocking.
func needsSessionCheck(doc needsDoc, sessionID string, blocking bool) string {
	const other = "the needs document is about another session"
	if !isNull(doc.Wait) {
		var w needsWait
		if err := json.Unmarshal(doc.Wait, &w); err != nil {
			return "the needs document's wait doesn't parse"
		}
		if w.HarnessSession == nil || *w.HarnessSession != sessionID {
			return other
		}
		if isNull(w.EndedAt) && w.ActivityHook != needsActivitySeen {
			return "the session's wait is in effect but its activity hook isn't seen, so which needs block can't be told"
		}
		return ""
	}
	if isNull(doc.Session) {
		if blocking {
			return "the needs document names no session and no wait, yet marks a need blocking"
		}
		return ""
	}
	var s string
	if err := json.Unmarshal(doc.Session, &s); err != nil || s != sessionID {
		return other
	}
	return ""
}

// isNull reports whether a raw field is missing or null.
func isNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || string(t) == "null"
}

// needs is Config.Needs: the pass's gate asks the needs read on the pass's
// budget, once for each session the pass decides about on a dialog whose mode
// reads auto.
func (a *observerAnswers) needs(m observe.Marker, _ time.Time) observe.Needs {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.needs(m)
}

// needsConnected is Config.NeedsConnected. It runs nothing and spends no
// budget.
func (a *observerAnswers) needsConnected(m observe.Marker) bool {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.needsConnected(m.WorkspaceRoot)
}
