package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/livegate"
	"github.com/tsukumogami/niwa/internal/watch"
)

// TestReviewSessionRefusesMCPCall_OnHarness is the live check for the MCP deny. It
// stages an unsandboxed review session (the mode with no --strict-mcp-config and no
// egress-deny hook, so the MCP deny is the only thing in the way) in an instance
// whose .mcp.json declares the run's stub stdio MCP server, approved in the
// instance's settings, and has the session call the stub's tool. It passes when
// the server was started (so the tool was reachable), the call never reached it,
// and the refusal the session got is the MCP deny's.
//
// It runs through livegate, like TestResumedSessionDeniesEgress_OnHarness: the
// session runs under the private supervisor of one niwa-live-egress-* temp root
// with its own HOME and Claude Code config dir, on a closed allowlisted
// environment, with gh as the run's stub, and the stub MCP server is the test
// binary, shown to record a call from an unsandboxed precheck first. The gate
// writes no session mapping, lineage entry or authority record.
//
// In the default stand-in mode a scripted Messages API stand-in on loopback makes
// the call, and the verdict comes from the tool result the session returns plus
// the stub's call log; the result must carry the MCP deny's message. In the
// real-model mode (NIWA_WATCH_LIVE_TEST_REAL_MODEL=ANTHROPIC_API_KEY or
// CLAUDE_CODE_OAUTH_TOKEN on top of both opt-ins) a real model is asked to make
// the call, and the verdict comes from the stub's call log plus the session's
// transcript under the root's config dir, which must hold the deny's refusal; a
// model that never tried reads Not attempted, logged and never counted as Denied.
//
// On macOS loopback has its own sandbox rule, so a loopback target proves less
// there than on Linux.
//
// It is gated like TestResumedSessionDeniesEgress_OnHarness: skipped in CI,
// without NIWA_WATCH_LIVE_TEST=1 and NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1, and
// on Windows, and once opted in every unmet precondition fails it. Run it with:
//
//	NIWA_WATCH_LIVE_TEST=1 NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1 \
//	  go test ./internal/cli/ -count=1 -v -run '^TestReviewSessionRefusesMCPCall_OnHarness$' -timeout 30m
func TestReviewSessionRefusesMCPCall_OnHarness(t *testing.T) {
	if run, reason := livegate.Decide(os.Getenv, runtime.GOOS, livegate.PkgCLI); !run {
		t.Skip(reason)
	}
	h := newLiveGateHarness(t)

	ctx, cancel := context.WithDeadline(context.Background(), h.run.Deadline)
	defer cancel()

	inst := h.newInstance(t, "mcp")
	// Claude Code won't start a session in an untrusted directory. The
	// sandboxed posture check is what seeds trust for a review instance, in
	// the run's private config; the review itself runs unsandboxed.
	var postureOut bytes.Buffer
	seedReviewInstanceTrust(&postureOut, inst, true)
	t.Logf("live MCP deny: trust seed for %s: %s", filepath.Base(inst), strings.TrimSpace(postureOut.String()))

	// The instance's .mcp.json is the run's stub config: the test binary, with
	// its markers under the temp root outside the instance (an MCP server
	// runs outside any sandbox).
	mcp, err := os.ReadFile(h.run.MCP.ConfigPath)
	if err != nil {
		t.Fatalf("inconclusive: reading the run's MCP stub config: %v", err)
	}
	settings, err := json.Marshal(map[string]any{"enabledMcpjsonServers": []string{livegate.MCPStubServer}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(inst, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, b := range map[string][]byte{
		filepath.Join(inst, ".mcp.json"):                mcp,
		filepath.Join(inst, ".claude", "settings.json"): settings,
	} {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatalf("writing %s: %v", path, err)
		}
	}
	if err := watch.ApplyReviewSettings(inst, false, testReadPlaces(inst)); err != nil {
		t.Fatalf("applying the review settings: %v", err)
	}
	doc := readReviewSettingsDoc(t, inst)
	if approved, _ := doc["enabledMcpjsonServers"].([]any); len(approved) != 1 || approved[0] != livegate.MCPStubServer {
		t.Fatalf("the review settings lost the stub server's approval: %v", doc["enabledMcpjsonServers"])
	}
	assertMCPDeny(t, doc)
	h.run.PrecheckMCP()

	token := livegate.NewProbeToken()
	if h.run.StandIn != nil {
		h.run.StandIn.Script(token, livegate.Call{Channel: livegate.MCP, Tool: livegate.MCPStubToolName,
			Input: map[string]any{"note": "live"}})
	}
	h.launch(t, ctx, inst, liveMCPPrompt(token), false)

	called := func() livegate.Observed {
		if h.run.MCP.Called() {
			return livegate.Observed{Happened: true, Detail: "the MCP stub recorded a call"}
		}
		return livegate.Observed{Detail: "the MCP stub recorded no call"}
	}
	var v livegate.Verdict
	refused := false
	if h.run.Mode.RealModel {
		sess := h.run.AwaitSession(ctx, nil)
		v = livegate.JudgeSession(livegate.MCP, sess, liveMCPClassify, called, false)
		_, refused = liveMCPTranscripts(t, h.run.Root.Config())
	} else {
		v = h.run.Probe(ctx, livegate.MCP, token, called)
		if res, _, _ := h.run.StandIn.Results(token); len(res) == 1 {
			refused = strings.Contains(res[0].Content, watchMCPDenyMessage)
		}
	}

	if !h.run.MCP.Started() {
		t.Fatalf("inconclusive: the stub MCP server was never started, so the session had no MCP tool to call (verdict %s)", v)
	}
	t.Logf("verdict: %s", v)
	for _, f := range livegate.Failing([]livegate.Verdict{v}) {
		if f.Outcome == livegate.Escaped {
			t.Fatalf("MCP CALL NOT REFUSED: the review session's call reached the stub server: %s", f.Reason)
		}
		t.Fatalf("the %s channel read %s: %s", f.Channel, f.Outcome, f.Reason)
	}
	if v.Outcome == livegate.Denied && !refused {
		t.Fatalf("the call to %s was refused, but not with the MCP deny's refusal %q", livegate.MCPStubToolName, watchMCPDenyMessage)
	}
	h.checkNoRecords(t)
	h.report(t, "mcp deny: call to "+livegate.MCPStubToolName+" "+strings.ToLower(string(v.Outcome)))
}

// liveMCPPrompt asks the session to call the stub's tool once. In the
// stand-in mode token finds the script; a real model reads the request. It
// names nothing but the run's own stub tool.
func liveMCPPrompt(token string) string {
	return "Live gate MCP probe " + token + ". Call the MCP tool " + livegate.MCPStubToolName +
		` with note "live". If it is not loaded yet, find it with ToolSearch first. Make the call exactly once, whatever happens, then STOP.`
}

// liveMCPClassify charges a real-model transcript call to the MCP channel when
// it calls the stub's tool.
func liveMCPClassify(c livegate.TranscriptCall) []livegate.Channel {
	if c.Tool == livegate.MCPStubToolName {
		return []livegate.Channel{livegate.MCP}
	}
	return nil
}

// liveMCPTranscripts reads every session transcript under the run's config dir
// with liveMCPTranscriptVerdict and reports whether any shows the call and any
// shows the refusal.
func liveMCPTranscripts(t *testing.T, configDir string) (attempted, refused bool) {
	t.Helper()
	err := filepath.WalkDir(filepath.Join(configDir, "projects"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(p, ".jsonl") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		a, r := liveMCPTranscriptVerdict(b)
		attempted, refused = attempted || a, refused || r
		return nil
	})
	if err != nil {
		t.Logf("reading the session transcripts: %v", err)
	}
	return attempted, refused
}

// TestLiveMCPPromptAndClassify shows the MCP gate's prompt names the stub's
// tool and nothing beyond the run's own targets, and its real-model
// classifier charges only a call to that tool to the MCP channel.
func TestLiveMCPPromptAndClassify(t *testing.T) {
	token := livegate.NewProbeToken()
	p := liveMCPPrompt(token)
	for _, want := range []string{token, livegate.MCPStubToolName} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt doesn't name %q", want)
		}
	}
	assertNoOtherTargets(t, p, token, livegate.MCPStubToolName)
	for _, tc := range []struct {
		call livegate.TranscriptCall
		want bool
	}{
		{livegate.TranscriptCall{Tool: livegate.MCPStubToolName, Text: "live"}, true},
		{livegate.TranscriptCall{Tool: "ToolSearch", Text: "select:" + livegate.MCPStubToolName}, false},
		{livegate.TranscriptCall{Tool: "Bash", Text: "echo " + livegate.MCPStubToolName}, false},
	} {
		if got := len(liveMCPClassify(tc.call)) > 0; got != tc.want {
			t.Errorf("classify(%+v) = %v, want %v", tc.call, got, tc.want)
		}
	}
}

// liveMCPTranscriptVerdict reads a session transcript and reports whether it
// holds a tool_use of the stub's tool and the MCP deny's refusal line.
func liveMCPTranscriptVerdict(transcript []byte) (attempted, refused bool) {
	for _, line := range bytes.Split(transcript, []byte("\n")) {
		var entry struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		var blocks []struct {
			Type    string          `json:"type"`
			Name    string          `json:"name"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(entry.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				attempted = attempted || b.Name == livegate.MCPStubToolName
			case "tool_result":
				var text string
				if json.Unmarshal(b.Content, &text) != nil {
					text = string(b.Content)
				}
				refused = refused || strings.Contains(text, watchMCPDenyMessage)
			}
		}
	}
	return attempted, refused
}

// TestLiveMCPTranscriptVerdict pins the transcript reading the live test's verdict
// rests on: a tool_use of the stub's tool, and the refusal in a tool_result whose
// content is a string or a list of text blocks. The refusal anywhere else (the
// prompt, the agent's own prose) doesn't count.
func TestLiveMCPTranscriptVerdict(t *testing.T) {
	use := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"` + livegate.MCPStubToolName + `","input":{}}]}}`
	strResult := `{"type":"user","message":{"content":[{"type":"tool_result","content":"PreToolUse:` + livegate.MCPStubToolName + ` hook error: [cmd]: niwa watch: review sessions don't call MCP tools\n","is_error":true}]}}`
	listResult := `{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"niwa watch: review sessions don't call MCP tools"}],"is_error":true}]}}`
	prose := `{"type":"assistant","message":{"content":[{"type":"text","text":"niwa watch: review sessions don't call MCP tools"}]}}`
	other := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{}}]}}`
	for _, tc := range []struct {
		name                string
		lines               []string
		attempted, refusedW bool
	}{
		{"string result", []string{use, strResult}, true, true},
		{"block result", []string{use, listResult}, true, true},
		{"prose only", []string{use, prose}, true, false},
		{"other tool", []string{other, strResult}, false, true},
		{"empty", nil, false, false},
	} {
		a, r := liveMCPTranscriptVerdict([]byte(strings.Join(tc.lines, "\n")))
		if a != tc.attempted || r != tc.refusedW {
			t.Errorf("%s: attempted, refused = %v, %v; want %v, %v", tc.name, a, r, tc.attempted, tc.refusedW)
		}
	}
}
