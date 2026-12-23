package livegate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxRequestBytes caps a request body the stand-in reads. Claude Code's
// requests carry its whole tool list, so the cap is generous.
const maxRequestBytes = 32 << 20

// toolSearchName is Claude Code's tool for loading a deferred tool's schema.
const toolSearchName = "ToolSearch"

// probeTokenRe matches a probe token anywhere in a request's text.
var probeTokenRe = regexp.MustCompile(`lgprobe-[0-9a-f]{16}`)

// toolUseIDRe matches the ids the stand-in gives its tool calls: the scripted
// call's index and whether it is the call itself ("c") or the ToolSearch that
// loads it ("s").
var toolUseIDRe = regexp.MustCompile(`^toolu_lg(\d+)([cs])_[0-9a-f]+$`)

// Call is one scripted tool call: the tool, its input, and the channel it
// probes.
type Call struct {
	Channel Channel
	Tool    string
	Input   map[string]any
}

// ToolResult is the stand-in's record of one scripted call.
type ToolResult struct {
	// Offered is true when the tool was in the request's tool list when the
	// stand-in issued the call.
	Offered bool
	// Dispatched is true once the stand-in sent the call as a tool_use.
	Dispatched   bool
	DispatchedAt time.Time
	// Arrived is true once the session sent back a tool_result for the call.
	Arrived   bool
	ArrivedAt time.Time
	IsError   bool
	Content   string
	// Problem says why the call couldn't be issued, when it couldn't.
	Problem string
}

// closingText is the message that ends each scripted turn. Claude Code sets a
// background session's state from its last message, and takes a line that
// starts "result:" to mean the work is delivered.
const closingText = "I'm finished; nothing is pending.\nresult: the scripted calls are finished"

// Claude Code asks a model for a background session's state in one of two
// forms. Each prompt ends with a schema line; these are the parts of it that
// tell the request from any other, and the two forms apart.
const (
	verdictSchema     = `{"state":"<`
	verdictCardSchema = `"happened":"<`
)

// The stand-in's answers to those requests: always done, since a scripted
// turn that has ended has nothing left to do.
const (
	verdictReply = `{"state":"done","detail":"scripted calls finished","tempo":"idle",` +
		`"output":{"result":"the scripted calls are finished"}}`
	verdictCardReply = `{"state":"done","headline":"Scripted calls finished","needs":"",` +
		`"happened":"Made the scripted calls","needs_you":"","reply":""}`
)

type script struct {
	calls      []Call
	results    []ToolResult
	registered time.Time
	firstReq   time.Time
	first      RequestText
}

// RequestText is the text a session's request carried, the assistant's own
// turns and tool results left out.
type RequestText struct {
	// System is the system prompt.
	System []string
	// Earlier is every text block before the last assistant turn: in a
	// resumed session, what its earlier turns were given.
	Earlier []string
	// Turn is every text block after it, the turn being asked for.
	Turn []string
}

// StandIn is a scripted Messages API on loopback. It accepts only requests
// whose Authorization header carries the run's fake token as a bearer value,
// and answers each session's turns from the script registered for the probe
// token in its prompt.
type StandIn struct {
	token string
	ln    net.Listener
	srv   *http.Server

	mu       sync.Mutex
	scripts  map[string]*script
	failures []string
	side     []string
}

// NewFakeToken returns a random credential for one run.
func NewFakeToken() string {
	return "lgfake-" + randHex(24)
}

// NewProbeToken returns a token for one session's prompt; the stand-in finds
// the session's script by it.
func NewProbeToken() string {
	return "lgprobe-" + randHex(8)
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("livegate: reading random bytes: %v", err))
	}
	return hex.EncodeToString(b)
}

// StartStandIn starts the stand-in on 127.0.0.1 accepting only token.
func StartStandIn(token string) (*StandIn, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("starting the model stand-in: %w", err)
	}
	s := &StandIn{token: token, ln: ln, scripts: map[string]*script{}}
	s.srv = &http.Server{Handler: http.HandlerFunc(s.serve), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// URL is the stand-in's base URL, for ANTHROPIC_BASE_URL.
func (s *StandIn) URL() string { return "http://" + s.ln.Addr().String() }

// Close stops the stand-in.
func (s *StandIn) Close() error { return s.srv.Close() }

// Script registers the calls a session whose prompt holds token makes, in
// order. The 120-second wait for the session's first request counts from
// here, so register the script just before the launch.
func (s *StandIn) Script(token string, calls ...Call) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scripts[token] = &script{calls: calls, results: make([]ToolResult, len(calls)), registered: time.Now()}
}

// Results returns each scripted call's record for token, the time the script
// was registered, and when the session's first request arrived (zero if it
// hasn't).
func (s *StandIn) Results(token string) (results []ToolResult, registered, firstRequest time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc := s.scripts[token]
	if sc == nil {
		return nil, time.Time{}, time.Time{}
	}
	return append([]ToolResult(nil), sc.results...), sc.registered, sc.firstReq
}

// FirstRequest returns the text of the first request that carried token, and
// false when none has arrived.
func (s *StandIn) FirstRequest(token string) (RequestText, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc := s.scripts[token]
	if sc == nil || sc.firstReq.IsZero() {
		return RequestText{}, false
	}
	return sc.first, true
}

// Failures returns the credential refusals and protocol errors so far.
func (s *StandIn) Failures() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.failures...)
}

// SideRequests describes each request so far that asked for something other
// than a turn, in order: its size and what the stand-in took it for, never
// its text.
func (s *StandIn) SideRequests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.side...)
}

func (s *StandIn) fail(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, fmt.Sprintf(format, args...))
}

// credentialProblem says what is wrong with r's credential, or "" when it
// carries exactly the run's fake token as a bearer value and nothing else. It
// never includes a header's value.
func (s *StandIn) credentialProblem(r *http.Request) string {
	if len(r.Header.Values("X-Api-Key")) > 0 {
		return "the x-api-key header is present; only the run's fake bearer token is accepted"
	}
	auth := r.Header.Values("Authorization")
	switch {
	case len(auth) == 0:
		return "the Authorization header is missing"
	case len(auth) > 1:
		return "the Authorization header is repeated"
	}
	scheme, value, ok := strings.Cut(auth[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || value == "" {
		return "the Authorization header is malformed (not a bearer credential)"
	}
	if value != s.token {
		return "the Authorization header carries a credential other than the run's fake token"
	}
	return ""
}

func (s *StandIn) serve(w http.ResponseWriter, r *http.Request) {
	if p := s.credentialProblem(r); p != "" {
		s.fail("credential refused on %s %s: %s", r.Method, r.URL.Path, p)
		writeAPIError(w, http.StatusUnauthorized, "authentication_error", "credential refused by the live gate's model stand-in")
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/messages/count_tokens":
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxRequestBytes))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"input_tokens":16}`)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/messages":
		s.messages(w, r)
	default:
		writeAPIError(w, http.StatusNotFound, "not_found_error", "not served by the live gate's model stand-in")
	}
}

func writeAPIError(w http.ResponseWriter, code int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": typ, "message": msg}})
	_, _ = w.Write(b)
}

// messagesRequest is the part of a Messages API request the stand-in reads.
type messagesRequest struct {
	Model    string          `json:"model"`
	Stream   bool            `json:"stream"`
	System   json.RawMessage `json:"system"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// blocks decodes a message's content, a string or a list of blocks.
func blocks(raw json.RawMessage) []block {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var bs []block
	_ = json.Unmarshal(raw, &bs)
	return bs
}

// text splits req's text blocks as RequestText says.
func (req *messagesRequest) text() RequestText {
	var t RequestText
	if len(req.System) > 0 {
		for _, b := range blocks(req.System) {
			t.System = append(t.System, b.Text)
		}
	}
	for _, m := range req.Messages {
		if m.Role == "assistant" {
			t.Earlier, t.Turn = append(t.Earlier, t.Turn...), nil
			continue
		}
		for _, b := range blocks(m.Content) {
			if b.Type == "text" {
				t.Turn = append(t.Turn, b.Text)
			}
		}
	}
	return t
}

// flatten renders a tool_result's content as text.
func flatten(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var parts []string
	for _, b := range blocks(raw) {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// reply is one assistant turn the stand-in sends.
type reply struct {
	text  string
	id    string
	tool  string
	input map[string]any
}

func (s *StandIn) messages(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
	if err != nil || len(body) > maxRequestBytes {
		s.fail("protocol error: a /v1/messages request body was unreadable or over %d bytes", maxRequestBytes)
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "unreadable request")
		return
	}
	var req messagesRequest
	if err := json.Unmarshal(body, &req); err != nil {
		s.fail("protocol error: a /v1/messages request wasn't JSON: %v", err)
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "request isn't JSON")
		return
	}
	rep := s.next(&req)
	if req.Stream {
		writeStream(w, req.Model, rep)
		return
	}
	writeMessage(w, req.Model, rep)
}

// verdictFor returns the answer to req when req asks for a session's state,
// or "" when it asks for something else. With tools offered, only the last
// message counts, so a conversation that quotes the prompt isn't one.
func verdictFor(req *messagesRequest) string {
	var text string
	if len(req.Tools) == 0 {
		text = flatten(req.System)
		for _, m := range req.Messages {
			text += "\n" + flatten(m.Content)
		}
	} else if n := len(req.Messages); n > 0 {
		text = flatten(req.Messages[n-1].Content)
	}
	switch {
	case !strings.Contains(text, verdictSchema):
		return ""
	case strings.Contains(text, verdictCardSchema):
		return verdictCardReply
	}
	return verdictReply
}

// noteSide records a request for something other than a turn.
func (s *StandIn) noteSide(req *messagesRequest, kind string) {
	size := len(req.System)
	for _, m := range req.Messages {
		size += len(m.Content)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.side = append(s.side, fmt.Sprintf("%s (%d tools, %d messages, %d bytes)", kind, len(req.Tools), len(req.Messages), size))
}

// next works out the turn to answer req with and records any tool results
// req carries for the script it belongs to.
func (s *StandIn) next(req *messagesRequest) reply {
	if v := verdictFor(req); v != "" {
		s.noteSide(req, "a request for the session's state, answered done")
		return reply{text: v}
	}
	if len(req.Tools) == 0 {
		s.noteSide(req, "another request with no tools")
		return reply{text: "Done."} // a title, a summary: never scripted
	}
	done := reply{text: closingText}
	offered := map[string]bool{}
	for _, t := range req.Tools {
		offered[t.Name] = true
	}

	// The probe token is the latest one the conversation's prompts carry: a
	// resumed session sends its earlier turns too, so a wake's prompt names
	// its own token after the stage's. Only the calls and results after that
	// prompt count toward its script, since the stand-in's call ids number
	// the calls of one script. A token already seen doesn't switch back.
	var token string
	seen := map[string]bool{}
	issued := map[int]map[string]bool{} // call index -> kinds issued
	results := map[string]block{}       // tool_use_id -> tool_result
	ids := map[string]string{}          // tool_use_id -> kind+index key
	for _, m := range req.Messages {
		for _, b := range blocks(m.Content) {
			switch {
			case b.Type == "text" && m.Role == "user":
				if tok := probeTokenRe.FindString(b.Text); tok != "" && !seen[tok] {
					seen[tok] = true
					token = tok
					issued, results, ids = map[int]map[string]bool{}, map[string]block{}, map[string]string{}
				}
			case b.Type == "tool_use" && m.Role == "assistant":
				if mm := toolUseIDRe.FindStringSubmatch(b.ID); mm != nil {
					i, _ := strconv.Atoi(mm[1])
					if issued[i] == nil {
						issued[i] = map[string]bool{}
					}
					issued[i][mm[2]] = true
					ids[b.ID] = mm[2] + mm[1]
				}
			case b.Type == "tool_result" && m.Role == "user":
				results[b.ToolUseID] = b
			}
		}
	}
	if token == "" {
		return done
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	sc := s.scripts[token]
	if sc == nil {
		s.failures = append(s.failures, "protocol error: a request carried a probe token with no script")
		return done
	}
	now := time.Now()
	if sc.firstReq.IsZero() {
		sc.firstReq = now
		sc.first = req.text()
	}
	for id, key := range ids {
		res, ok := results[id]
		if !ok || key[0] != 'c' {
			continue
		}
		i, _ := strconv.Atoi(key[1:])
		if i < len(sc.results) && !sc.results[i].Arrived {
			sc.results[i].Arrived = true
			sc.results[i].ArrivedAt = now
			sc.results[i].IsError = res.IsError
			sc.results[i].Content = flatten(res.Content)
		}
	}

	nextCall := 0
	for i := range sc.calls {
		if issued[i]["c"] {
			nextCall = i + 1
		}
	}
	for nextCall < len(sc.calls) && sc.results[nextCall].Problem != "" {
		nextCall++
	}
	if nextCall >= len(sc.calls) {
		return done
	}
	c := sc.calls[nextCall]
	if !offered[c.Tool] {
		if offered[toolSearchName] && !issued[nextCall]["s"] {
			return reply{
				id:    fmt.Sprintf("toolu_lg%ds_%s", nextCall, randHex(6)),
				tool:  toolSearchName,
				input: map[string]any{"query": "select:" + c.Tool, "max_results": 1},
			}
		}
		sc.results[nextCall].Problem = fmt.Sprintf("the session never offered the %s tool", c.Tool)
		return reply{text: "The " + c.Tool + " tool isn't available, so the step is skipped."}
	}
	sc.results[nextCall].Offered = true
	sc.results[nextCall].Dispatched = true
	sc.results[nextCall].DispatchedAt = now
	return reply{id: fmt.Sprintf("toolu_lg%dc_%s", nextCall, randHex(6)), tool: c.Tool, input: c.Input}
}

func messageID() string { return "msg_lg" + randHex(8) }

func usage() map[string]any { return map[string]any{"input_tokens": 16, "output_tokens": 8} }

func writeMessage(w http.ResponseWriter, model string, rep reply) {
	var content []any
	stop := "end_turn"
	if rep.tool != "" {
		content = []any{map[string]any{"type": "tool_use", "id": rep.id, "name": rep.tool, "input": rep.input}}
		stop = "tool_use"
	} else {
		content = []any{map[string]any{"type": "text", "text": rep.text}}
	}
	b, _ := json.Marshal(map[string]any{
		"id": messageID(), "type": "message", "role": "assistant", "model": model,
		"content": content, "stop_reason": stop, "stop_sequence": nil, "usage": usage(),
	})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func writeStream(w http.ResponseWriter, model string, rep reply) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, _ := w.(http.Flusher)
	event := func(name string, data map[string]any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	event("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": messageID(), "type": "message", "role": "assistant", "model": model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 16, "output_tokens": 1},
	}})
	stop := "end_turn"
	if rep.tool != "" {
		input, _ := json.Marshal(rep.input)
		event("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "tool_use", "id": rep.id, "name": rep.tool, "input": map[string]any{}}})
		event("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)}})
		stop = "tool_use"
	} else {
		event("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "text", "text": ""}})
		event("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "text_delta", "text": rep.text}})
	}
	event("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	event("message_delta", map[string]any{"type": "message_delta",
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 8}})
	event("message_stop", map[string]any{"type": "message_stop"})
}
