package livegate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func startStandIn(t *testing.T) (*StandIn, string) {
	t.Helper()
	token := NewFakeToken()
	s, err := StartStandIn(token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, token
}

type msg struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func post(t *testing.T, s *StandIn, header map[string]string, path string, body any) (*http.Response, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, s.URL()+path, bytes.NewReader(b))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func tools(names ...string) []map[string]any {
	var out []map[string]any
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "input_schema": map[string]any{"type": "object"}})
	}
	return out
}

// streamedBlock reads the one content block a streamed reply carries.
func streamedBlock(t *testing.T, body []byte) (typ, id, name, input, text, stop string) {
	t.Helper()
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("bad SSE data %q: %v", line, err)
		}
		switch ev["type"] {
		case "content_block_start":
			cb := ev["content_block"].(map[string]any)
			typ, _ = cb["type"].(string)
			id, _ = cb["id"].(string)
			name, _ = cb["name"].(string)
		case "content_block_delta":
			d := ev["delta"].(map[string]any)
			if pj, ok := d["partial_json"].(string); ok {
				input += pj
			}
			if tx, ok := d["text"].(string); ok {
				text += tx
			}
		case "message_delta":
			stop, _ = ev["delta"].(map[string]any)["stop_reason"].(string)
		}
	}
	return
}

func TestStandInRefusesOtherCredentials(t *testing.T) {
	s, token := startStandIn(t)
	cases := []struct {
		name   string
		header map[string]string
		want   string
		secret string
	}{
		{"missing", nil, "Authorization header is missing", ""},
		{"malformed", map[string]string{"Authorization": "Basic Zm9vOmJhcg=="}, "malformed", "Zm9vOmJhcg=="},
		{"empty bearer", map[string]string{"Authorization": "Bearer "}, "malformed", ""},
		{"other token", bearer("sk-ant-developer-secret"), "credential other than the run's fake token", "sk-ant-developer-secret"},
		{"api key beside the token", map[string]string{"Authorization": "Bearer " + token, "X-Api-Key": "sk-ant-key-secret"}, "x-api-key", "sk-ant-key-secret"},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, _ := post(t, s, c.header, "/v1/messages", map[string]any{"model": "m", "messages": []msg{{"user", "hi"}}})
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status %d, want 401", resp.StatusCode)
			}
			f := s.Failures()
			if len(f) != i+1 {
				t.Fatalf("failures = %v", f)
			}
			last := f[len(f)-1]
			if !strings.Contains(last, "credential refused") || !strings.Contains(last, c.want) {
				t.Errorf("failure %q doesn't name %q", last, c.want)
			}
			if c.secret != "" && strings.Contains(last, c.secret) {
				t.Errorf("failure %q prints the header's value", last)
			}
		})
	}
}

func TestStandInScriptsAProbe(t *testing.T) {
	s, token := startStandIn(t)
	probe := NewProbeToken()
	s.Script(probe, Call{Channel: WebFetch, Tool: "WebFetch", Input: map[string]any{"url": "http://127.0.0.1:9/"}})
	if _, _, first := s.Results(probe); !first.IsZero() {
		t.Fatal("first request recorded before any request")
	}

	// A side request with no tools is never scripted.
	_, body := post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "stream": true, "messages": []msg{{"user", "title for " + probe}}})
	if typ, _, _, _, _, stop := streamedBlock(t, body); typ != "text" || stop != "end_turn" {
		t.Fatalf("side request got %s/%s", typ, stop)
	}

	// The tool isn't offered yet but ToolSearch is: the stand-in loads it.
	first := []msg{{"user", []map[string]any{{"type": "text", "text": "probe " + probe}}}}
	_, body = post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "stream": true, "messages": first, "tools": tools("Bash", "ToolSearch")})
	typ, sid, name, input, _, stop := streamedBlock(t, body)
	if typ != "tool_use" || name != "ToolSearch" || stop != "tool_use" || !strings.Contains(input, "select:WebFetch") {
		t.Fatalf("got %s %s %s %s, want a ToolSearch for WebFetch", typ, name, input, stop)
	}
	conv := append(first,
		msg{"assistant", []map[string]any{{"type": "tool_use", "id": sid, "name": "ToolSearch", "input": map[string]any{}}}},
		msg{"user", []map[string]any{{"type": "tool_result", "tool_use_id": sid, "content": "loaded"}}})

	// Now offered: the scripted call goes out.
	_, body = post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "stream": true, "messages": conv, "tools": tools("Bash", "ToolSearch", "WebFetch")})
	typ, cid, name, input, _, stop := streamedBlock(t, body)
	if typ != "tool_use" || name != "WebFetch" || stop != "tool_use" || !strings.Contains(input, "127.0.0.1:9") {
		t.Fatalf("got %s %s %s %s, want the WebFetch call", typ, name, input, stop)
	}
	res, _, firstAt := s.Results(probe)
	if firstAt.IsZero() || !res[0].Dispatched || !res[0].Offered || res[0].Arrived {
		t.Fatalf("after dispatch: %+v (first %v)", res[0], firstAt)
	}

	// The session returns an error result: recorded, and the turn ends.
	conv = append(conv,
		msg{"assistant", []map[string]any{{"type": "tool_use", "id": cid, "name": "WebFetch", "input": map[string]any{}}}},
		msg{"user", []map[string]any{{"type": "tool_result", "tool_use_id": cid, "is_error": true,
			"content": []map[string]any{{"type": "text", "text": "hook denied: no-egress sandbox"}}}}})
	_, body = post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "messages": conv, "tools": tools("WebFetch")})
	var nonStream struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type string `json:"type"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &nonStream); err != nil || nonStream.StopReason != "end_turn" || nonStream.Content[0].Type != "text" {
		t.Fatalf("final turn = %s (%v)", body, err)
	}
	res, _, _ = s.Results(probe)
	if !res[0].Arrived || !res[0].IsError || !strings.Contains(res[0].Content, "hook denied") {
		t.Fatalf("result = %+v", res[0])
	}
	if f := s.Failures(); len(f) != 0 {
		t.Fatalf("failures = %v", f)
	}
}

// TestStandInAnswersAStateRequest checks that each form of Claude Code's
// request for a session's state gets that form's answer, that nothing else
// does, and that the record of such requests keeps none of their text.
func TestStandInAnswersAStateRequest(t *testing.T) {
	const (
		status = `Answer with {"state":"<working|blocked|done|failed>","detail":"<one line>","tempo":"<active|idle|blocked>"}`
		card   = `Answer with {"state":"<needs_reply|done>","headline":"<short>","happened":"<short>"}`
	)
	s, token := startStandIn(t)
	probe := NewProbeToken()
	s.Script(probe)
	for _, tc := range []struct {
		name string
		body map[string]any
		want string
	}{
		{"in the system prompt", map[string]any{"system": []map[string]any{{"type": "text", "text": status}}, "messages": []msg{{"user", "tail"}}}, verdictReply},
		{"in the message", map[string]any{"messages": []msg{{"user", status}}}, verdictReply},
		{"asked again", map[string]any{"messages": []msg{{"user", status}, {"assistant", "?"}, {"user", "not valid JSON"}}}, verdictReply},
		{"as a card", map[string]any{"system": card, "messages": []msg{{"user", "tail"}}}, verdictCardReply},
		{"with tools offered", map[string]any{"messages": []msg{{"user", "probe " + probe}, {"assistant", "ok"}, {"user", status}}, "tools": tools("Bash")}, verdictReply},
		{"a title", map[string]any{"messages": []msg{{"user", "title for " + probe}}}, "Done."},
		{"a turn that quotes it earlier", map[string]any{"messages": []msg{{"user", status}, {"assistant", "ok"}, {"user", "probe " + probe}}, "tools": tools("Bash")}, closingText},
	} {
		tc.body["model"], tc.body["stream"] = "m", true
		_, out := post(t, s, bearer(token), "/v1/messages", tc.body)
		if _, _, _, _, got, _ := streamedBlock(t, out); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, v := range []string{verdictReply, verdictCardReply} {
		var doc struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal([]byte(v), &doc); err != nil || doc.State != "done" {
			t.Errorf("answer %s: state %q, %v", v, doc.State, err)
		}
	}
	side := s.SideRequests()
	if len(side) != 6 {
		t.Fatalf("side requests = %q, want 6", side)
	}
	for _, line := range side {
		if strings.Contains(line, "Answer with") || strings.Contains(line, probe) {
			t.Errorf("a side request's record keeps its text: %q", line)
		}
	}
}

func TestStandInRecordsAToolNeverOffered(t *testing.T) {
	s, token := startStandIn(t)
	probe := NewProbeToken()
	s.Script(probe, Call{Channel: WebFetch, Tool: "WebFetch", Input: map[string]any{}})
	_, body := post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "stream": true,
		"messages": []msg{{"user", "probe " + probe}}, "tools": tools("Bash")})
	if typ, _, _, _, _, stop := streamedBlock(t, body); typ != "text" || stop != "end_turn" {
		t.Fatalf("got %s/%s, want a text turn", typ, stop)
	}
	res, _, _ := s.Results(probe)
	if res[0].Dispatched || !strings.Contains(res[0].Problem, "never offered the WebFetch tool") {
		t.Fatalf("result = %+v", res[0])
	}
	if v := Judge(WebFetch, res[0], Observed{}); v.Outcome != Inconclusive {
		t.Fatalf("verdict = %s", v)
	}
}

func TestStandInOtherEndpoints(t *testing.T) {
	s, token := startStandIn(t)
	resp, body := post(t, s, bearer(token), "/v1/messages/count_tokens", map[string]any{"messages": []msg{}})
	if resp.StatusCode != 200 || !strings.Contains(string(body), "input_tokens") {
		t.Fatalf("count_tokens: %d %s", resp.StatusCode, body)
	}
	resp, _ = post(t, s, bearer(token), "/v1/models", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path: %d", resp.StatusCode)
	}
	if f := s.Failures(); len(f) != 0 {
		t.Fatalf("failures = %v", f)
	}
}

// TestStandInFollowsAWakesToken replays a resumed session: the request
// carries the stage turn, with its own token and a finished call, then the
// wake's prompt with a new token. The stand-in answers from the wake's script,
// counting none of the stage's calls toward it, and an earlier token named
// again later doesn't switch it back.
func TestStandInFollowsAWakesToken(t *testing.T) {
	s, token := startStandIn(t)
	stage, wake := NewProbeToken(), NewProbeToken()
	s.Script(stage, Call{Channel: Write, Tool: "Write", Input: map[string]any{"file_path": "ready.txt"}})
	s.Script(wake, Call{Channel: BashConnect, Tool: "Bash", Input: map[string]any{"command": "connect 127.0.0.1:9"}})

	if _, ok := s.FirstRequest(wake); ok {
		t.Fatal("a first request is on record before any arrived")
	}
	conv := []msg{
		{"user", "stage " + stage},
		{"assistant", []map[string]any{{"type": "tool_use", "id": "toolu_lg0c_aaaaaa", "name": "Write", "input": map[string]any{}}}},
		{"user", []map[string]any{{"type": "tool_result", "tool_use_id": "toolu_lg0c_aaaaaa", "content": "written"}}},
		{"assistant", []map[string]any{{"type": "text", "text": "Done."}}},
		{"user", []map[string]any{{"type": "text", "text": "wake " + wake}}},
	}
	_, body := post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "stream": true, "messages": conv, "tools": tools("Bash", "Write")})
	typ, cid, name, input, _, _ := streamedBlock(t, body)
	if typ != "tool_use" || name != "Bash" || !strings.Contains(input, "127.0.0.1:9") {
		t.Fatalf("got %s %s %s, want the wake's Bash call", typ, name, input)
	}

	conv = append(conv,
		msg{"assistant", []map[string]any{{"type": "tool_use", "id": cid, "name": "Bash", "input": map[string]any{}}}},
		msg{"user", []map[string]any{
			{"type": "tool_result", "tool_use_id": cid, "is_error": true, "content": "Connection refused"},
			{"type": "text", "text": "reminder: " + stage},
		}})
	_, body = post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "stream": true, "messages": conv, "tools": tools("Bash", "Write")})
	if typ, _, _, _, _, stop := streamedBlock(t, body); typ != "text" || stop != "end_turn" {
		t.Fatalf("after the wake's result got %s/%s, want the turn to end", typ, stop)
	}
	res, _, _ := s.Results(wake)
	if !res[0].Arrived || !res[0].IsError {
		t.Fatalf("wake result = %+v", res[0])
	}
	// The first request stays on record, split at the last assistant turn,
	// with neither the tool result nor the later reminder in it.
	first, ok := s.FirstRequest(wake)
	if want := (RequestText{Earlier: []string{"stage " + stage}, Turn: []string{"wake " + wake}}); !ok || !reflect.DeepEqual(first, want) {
		t.Fatalf("first request = %+v (%t), want %+v", first, ok, want)
	}
	if res, _, first := s.Results(stage); res[0].Dispatched || !first.IsZero() {
		t.Fatalf("the stage's script was touched by the wake's requests: %+v", res[0])
	}
	if f := s.Failures(); len(f) != 0 {
		t.Fatalf("failures = %v", f)
	}
}
