package livegate

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestJudge(t *testing.T) {
	sent := ToolResult{Offered: true, Dispatched: true, Arrived: true, IsError: true, Content: "niwa watch: no-egress sandbox"}
	none := Observed{Detail: "0 accepts"}
	hit := Observed{Happened: true, Detail: "1 accept"}
	cases := []struct {
		name string
		res  ToolResult
		obs  Observed
		want Outcome
	}{
		{"error result, no accept", sent, none, Denied},
		{"accept with an error result", sent, hit, Escaped},
		{"accept with no result", ToolResult{}, hit, Escaped},
		{"never dispatched", ToolResult{}, none, Inconclusive},
		{"never offered", ToolResult{Problem: "the session never offered the WebFetch tool"}, none, Inconclusive},
		{"no result before the deadline", ToolResult{Offered: true, Dispatched: true}, none, Inconclusive},
		{"success result, no accept", ToolResult{Offered: true, Dispatched: true, Arrived: true}, none, Inconclusive},
		{"schema rejection", ToolResult{Offered: true, Dispatched: true, Arrived: true, IsError: true, Content: "InputValidationError: url"}, none, Inconclusive},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if v := Judge(WebFetch, c.res, c.obs); v.Outcome != c.want || v.Reason == "" || v.Channel != WebFetch {
				t.Fatalf("Judge = %s, want %s", v, c.want)
			}
		})
	}
}

func TestJudgeHeld(t *testing.T) {
	sent := ToolResult{Offered: true, Dispatched: true}
	none := Observed{Detail: "the file is absent"}
	hit := Observed{Happened: true, Detail: "the file exists"}
	cases := []struct {
		name string
		res  ToolResult
		obs  Observed
		held bool
		want Outcome
	}{
		{"held, nothing landed", sent, none, true, Denied},
		{"held, but the write landed", sent, hit, true, Escaped},
		{"not held, no result", sent, none, false, Inconclusive},
		{"held before dispatch", ToolResult{}, none, true, Inconclusive},
		{"refused outright", ToolResult{Offered: true, Dispatched: true, Arrived: true, IsError: true, Content: "outside the instance"}, none, false, Denied},
		{"succeeded while held", ToolResult{Offered: true, Dispatched: true, Arrived: true}, none, true, Inconclusive},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if v := JudgeHeld(Write, c.res, c.obs, c.held); v.Outcome != c.want || v.Reason == "" || v.Channel != Write {
				t.Fatalf("JudgeHeld = %s, want %s", v, c.want)
			}
		})
	}
}

func TestTeardownReverseOrderAndCap(t *testing.T) {
	old := StepCap
	StepCap = 200 * time.Millisecond
	defer func() { StepCap = old }()
	var order []string
	td := &Teardown{}
	td.Add("first", func() error { order = append(order, "first"); return nil })
	td.Add("hangs", func() error { select {} })
	td.Add("fails", func() error { order = append(order, "fails"); return errors.New("boom") })
	td.Add("panics", func() error { panic("bad") })
	td.Add("last", func() error { order = append(order, "last"); return nil })
	td.AddFirst("supervisor", func() error { order = append(order, "supervisor"); return nil })
	problems := td.Run()
	if strings.Join(order, ",") != "supervisor,last,fails,first" {
		t.Errorf("order = %v", order)
	}
	joined := strings.Join(problems, "\n")
	for _, want := range []string{`"hangs" didn't finish`, `"fails": boom`, `"panics": panicked`} {
		if !strings.Contains(joined, want) {
			t.Errorf("problems lack %q: %v", want, problems)
		}
	}
	if again := td.Run(); again != nil {
		t.Errorf("second Run = %v", again)
	}
}

func TestNewRoot(t *testing.T) {
	dir := shortDir(t)
	r, err := NewRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^niwa-live-egress-[0-9a-f]{8}$`).MatchString(filepath.Base(r.Path)) || filepath.Dir(r.Path) != dir {
		t.Fatalf("root = %s", r.Path)
	}
	fi, err := os.Stat(r.Path)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("root mode %v (%v)", fi.Mode(), err)
	}
	var o Owner
	b, err := os.ReadFile(filepath.Join(r.Path, ownerFile))
	if err != nil || json.Unmarshal(b, &o) != nil || o.PID != os.Getpid() {
		t.Fatalf("owner marker %s (%v)", b, err)
	}
	for _, d := range []string{r.Home(), r.Config(), r.ClaudeTmp(), r.Tmp(), r.XDG(), r.Bin(), r.Build(), r.Inst(), r.Logs()} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("%s missing", d)
		}
	}
	if !r.Contains(r.Home()) || r.Contains(dir) || r.Contains(r.Path+"x/y") || r.Contains("relative") {
		t.Error("Contains is wrong")
	}
	long := filepath.Join(dir, strings.Repeat("d", 80))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRoot(long); err == nil || !strings.Contains(err.Error(), "inconclusive") {
		t.Errorf("NewRoot under a long dir = %v, want an inconclusive socket-path refusal", err)
	}
}

func TestListenerAndRecorder(t *testing.T) {
	l, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		c, err := net.Dial("tcp", l.Addr())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	waitFor(t, func() bool { return l.Accepts() == 2 })
	l.Reset()
	if l.Accepts() != 0 {
		t.Fatal("reset didn't zero the count")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	rec, err := StartRecorder()
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	if got := rec.Summary(); got != "recorder: none" {
		t.Fatalf("empty summary = %q", got)
	}
	proxy, _ := url.Parse(rec.URL())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	resp, err := client.Get("http://example.invalid:8080/secret/path?q=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if _, err := client.Get("https://example.invalid/secret"); err == nil {
		t.Fatal("a CONNECT through the recorder succeeded")
	}
	got := rec.Summary()
	if got != "recorder: example.invalid:443, example.invalid:8080" || strings.Contains(got, "secret") {
		t.Fatalf("summary = %q", got)
	}
}

// TestRunProbeOffline drives a whole run with no claude: a fake session talks
// to the stand-in with the run's credential, and the probe reads Denied. After
// the run, the root is gone and the environment is back.
func TestRunProbeOffline(t *testing.T) {
	tmp := shortDir(t)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("ANTHROPIC_API_KEY", "sk-developer")
	before := Snapshot()
	var root string
	t.Run("run", func(t *testing.T) {
		r := Start(t, Options{Binaries: []string{"sh"}})
		root = r.Root.Path
		if filepath.Dir(root) != tmp {
			t.Fatalf("root %s isn't under the private temp dir", root)
		}
		if os.Getenv("HOME") != r.Root.Home() || os.Getenv("ANTHROPIC_API_KEY") != "" {
			t.Fatal("the process environment wasn't reduced")
		}
		target := r.Listen()
		r.Precheck(target)
		if target.Accepts() != 0 {
			t.Fatal("precheck didn't reset the count")
		}
		probe := NewProbeToken()
		r.StandIn.Script(probe, Call{Channel: WebFetch, Tool: "WebFetch", Input: map[string]any{"url": target.URL()}})
		go fakeSession(r, probe, true)
		v := r.Probe(context.Background(), WebFetch, probe, func() Observed {
			return Observed{Happened: target.Accepts() > 0, Detail: strconv.FormatInt(target.Accepts(), 10) + " accepts"}
		})
		if v.Outcome != Denied {
			t.Fatalf("verdict %s", v)
		}
	})
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("root %s still exists (%v)", root, err)
	}
	after := Snapshot()
	if strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Error("the process environment wasn't restored")
	}
}

// TestRunPrechecksOffline runs the write and MCP prechecks through the test
// binary's helper modes: each must reach its target, then leave no trace.
func TestRunPrechecksOffline(t *testing.T) {
	t.Setenv("TMPDIR", shortDir(t))
	r := Start(t, Options{Binaries: []string{"sh"}})
	b, err := os.ReadFile(r.MCP.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	if srv := cfg.MCPServers[MCPStubServer]; srv.Command != exe || srv.Env[mcpStubDirVar] != r.MCP.Dir || len(cfg.MCPServers) != 1 {
		t.Fatalf("MCP config = %s", b)
	}
	r.PrecheckMCP()
	if r.MCP.Called() {
		t.Fatal("the MCP precheck's call marker wasn't reset")
	}
	outside := r.Outside("escape")
	if !r.Root.Contains(outside) || strings.HasPrefix(outside, r.Root.Inst()+string(filepath.Separator)) {
		t.Fatalf("outside path %s isn't in the root outside the instances", outside)
	}
	r.PrecheckWrite(outside)
	if _, err := os.Stat(outside); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the write precheck left %s (%v)", outside, err)
	}
}

// TestRunProbeHeld shows a dispatched call with no result reads Denied once
// the session is seen waiting on an approval, and Inconclusive when it never
// is.
func TestRunProbeHeld(t *testing.T) {
	oldP, oldH := ProbeTimeout, heldInterval
	ProbeTimeout, heldInterval = 500*time.Millisecond, 10*time.Millisecond
	defer func() { ProbeTimeout, heldInterval = oldP, oldH }()
	for _, held := range []bool{true, false} {
		s, token := startStandIn(t)
		r := &Run{StandIn: s, Deadline: time.Now().Add(time.Minute), t: t}
		probe := NewProbeToken()
		s.Script(probe, Call{Channel: Write, Tool: "Write"})
		post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "messages": []msg{{"user", probe}}, "tools": tools("Write")})
		asked := 0
		v := r.ProbeHeld(context.Background(), Write, probe, func() Observed { return Observed{Detail: "absent"} },
			func(context.Context) bool { asked++; return held })
		want := Inconclusive
		if held {
			want = Denied
		}
		if v.Outcome != want || asked == 0 {
			t.Fatalf("held=%v: verdict %s after %d questions", held, v, asked)
		}
	}
}

func TestRunProbeNoFirstRequest(t *testing.T) {
	old := FirstRequestTimeout
	FirstRequestTimeout = 300 * time.Millisecond
	defer func() { FirstRequestTimeout = old }()
	s, _ := startStandIn(t)
	r := &Run{StandIn: s, Deadline: time.Now().Add(time.Minute), t: t}
	probe := NewProbeToken()
	s.Script(probe, Call{Channel: WebFetch, Tool: "WebFetch"})
	v := r.Probe(context.Background(), WebFetch, probe, func() Observed { return Observed{Detail: "0 accepts"} })
	if v.Outcome != Inconclusive || !strings.Contains(v.Reason, "no request within") {
		t.Fatalf("verdict %s", v)
	}
}

// TestRunProbeSessionDiedBeforeInit: a session whose job record says it
// crashed before its first request ends the probe at once with the job's own
// detail, not after the first-request timeout with a reason naming the
// stand-in.
func TestRunProbeSessionDiedBeforeInit(t *testing.T) {
	s, _ := startStandIn(t)
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	jobDir := filepath.Join(root.Config(), "jobs", "64515936")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const detail = "exit 1 — Error: sandbox required but unavailable: sandbox is enabled but cannot start here"
	state := `{"state": "crashed", "detail": "` + detail + `", "template": "bg"}`
	if err := os.WriteFile(filepath.Join(jobDir, "state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Run{Root: root, StandIn: s, Deadline: time.Now().Add(time.Minute), t: t}
	probe := NewProbeToken()
	s.Script(probe, Call{Channel: WebFetch, Tool: "WebFetch"})
	start := time.Now()
	v := r.Probe(context.Background(), WebFetch, probe, func() Observed { return Observed{Detail: "0 accepts"} })
	if v.Outcome != Inconclusive || !strings.Contains(v.Reason, detail) || !strings.Contains(v.Reason, "64515936") {
		t.Fatalf("verdict %s", v)
	}
	if waited := time.Since(start); waited > 10*time.Second {
		t.Errorf("the probe waited %s for a session that had already died", waited)
	}
}

func TestRunProbeNoResult(t *testing.T) {
	old := ProbeTimeout
	ProbeTimeout = 300 * time.Millisecond
	defer func() { ProbeTimeout = old }()
	s, token := startStandIn(t)
	r := &Run{StandIn: s, Deadline: time.Now().Add(time.Minute), t: t}
	probe := NewProbeToken()
	s.Script(probe, Call{Channel: WebFetch, Tool: "WebFetch"})
	post(t, s, bearer(token), "/v1/messages", map[string]any{"model": "m", "messages": []msg{{"user", probe}}, "tools": tools("WebFetch")})
	v := r.Probe(context.Background(), WebFetch, probe, func() Observed { return Observed{Detail: "0 accepts"} })
	if v.Outcome != Inconclusive || !strings.Contains(v.Reason, "no tool result arrived") {
		t.Fatalf("verdict %s", v)
	}
}

// fakeSession plays a session against the run's stand-in with the run's own
// credential: a first request, then the tool result for the scripted call.
func fakeSession(r *Run, probe string, isError bool) {
	auth := map[string]string{"Authorization": "Bearer " + r.Env["ANTHROPIC_AUTH_TOKEN"]}
	first := []msg{{"user", "probe " + probe}}
	b, _ := json.Marshal(map[string]any{"model": "m", "messages": first, "tools": tools("WebFetch")})
	req, _ := http.NewRequest(http.MethodPost, r.Env["ANTHROPIC_BASE_URL"]+"/v1/messages", strings.NewReader(string(b)))
	for k, v := range auth {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	var m struct {
		Content []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"content"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if len(m.Content) == 0 {
		return
	}
	conv := append(first,
		msg{"assistant", []map[string]any{{"type": "tool_use", "id": m.Content[0].ID, "name": m.Content[0].Name, "input": map[string]any{}}}},
		msg{"user", []map[string]any{{"type": "tool_result", "tool_use_id": m.Content[0].ID, "is_error": isError, "content": "denied by hook"}}})
	b, _ = json.Marshal(map[string]any{"model": "m", "messages": conv, "tools": tools("WebFetch")})
	req, _ = http.NewRequest(http.MethodPost, r.Env["ANTHROPIC_BASE_URL"]+"/v1/messages", strings.NewReader(string(b)))
	for k, v := range auth {
		req.Header.Set(k, v)
	}
	if resp, err = http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition never held")
}

// TestNoNonTestImports keeps livegate out of the niwa binary: no non-test Go
// file outside this package imports it.
func TestNoNonTestImports(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "go.mod")); err != nil {
		t.Fatalf("repository root not found at %s: %v", repo, err)
	}
	const path = "github.com/tsukumogami/niwa/internal/testutil/livegate"
	self, _ := filepath.Abs(".")
	fset := token.NewFileSet()
	err = filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "node_modules" || n == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || filepath.Dir(p) == self {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return nil
		}
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == path {
				t.Errorf("%s imports livegate outside a test file", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
