package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/authority/blocktest"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func TestWriteInstanceContext(t *testing.T) {
	root := guardInstance(t)
	var out bytes.Buffer
	if err := writeInstanceContext(&out, root, instanceHookPayload{}); err != nil {
		t.Fatal(err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(out.Bytes(), &inj); err != nil {
		t.Fatalf("output is not the SessionStart JSON: %v\n%s", err, out.String())
	}
	if inj.HookSpecificOutput.HookEventName != hookEventSessionStart {
		t.Errorf("hookEventName = %q", inj.HookSpecificOutput.HookEventName)
	}
	text := inj.HookSpecificOutput.AdditionalContext
	for _, want := range []string{"This directory is a niwa instance root.", "public/niwa", "public/koto", "<repo>/<slug>"} {
		if !strings.Contains(text, want) {
			t.Errorf("context lacks %q:\n%s", want, text)
		}
	}

	out.Reset()
	if err := writeInstanceContext(&out, t.TempDir(), instanceHookPayload{}); err != nil || out.Len() != 0 {
		t.Errorf("outside an instance: want no output, got %q (%v)", out.String(), err)
	}
}

func TestBuildSessionStartInjection_IncludesRootContext(t *testing.T) {
	root := guardInstance(t)
	encoded, err := buildSessionStartInjection(root, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(encoded, &inj); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inj.HookSpecificOutput.AdditionalContext, "This directory is a niwa instance root.") {
		t.Errorf("ephemeral injection should carry the layout context:\n%s", inj.HookSpecificOutput.AdditionalContext)
	}
}

// hookDispatch dispatches one worker through the dispatch fakes, as --role
// coordinator with permission mode plan, under the workspace policy body,
// and returns the workspace root, the worker's instance and its launch. No
// koto is on PATH and no koto dispatcher is set, so the hook's koto correction
// doesn't run unless a prep sets one; each prep runs before the dispatch.
func hookDispatch(t *testing.T, body string, preps ...func(t *testing.T)) (root, inst string, req launchRequest) {
	t.Helper()
	stubKoto(t, false, nil)
	t.Setenv(config.KotoDispatcherAnchorEnv, "")
	t.Setenv(config.KotoDispatcherPrefixEnv, "")
	plainTerminalEnv(t)
	testCallerRecordsRoot(t)
	for _, prep := range preps {
		prep(t)
	}
	root, f := authorityWorkspace(t, body, "")
	var reqs []launchRequest
	captureLaunchRequest(f, &reqs)
	dispatchRoles = []string{"coordinator"}
	dispatchPermissionMode = "plan"
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if len(reqs) != 1 {
		t.Fatalf("launches = %d, want 1", len(reqs))
	}
	return root, f.instancePath, reqs[0]
}

// hookContext runs the instance-root SessionStart hook in inst for a payload
// naming sessionID and source, and returns the additionalContext it printed.
func hookContext(t *testing.T, inst, sessionID, source string) string {
	t.Helper()
	var out bytes.Buffer
	payload := instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: sessionID, Cwd: inst, Source: source}
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatalf("source %q: the hook failed: %v", source, err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(out.Bytes(), &inj); err != nil {
		t.Fatalf("source %q: output is not the SessionStart JSON: %v\n%s", source, err, out.String())
	}
	return inj.HookSpecificOutput.AdditionalContext
}

// TestInstanceContextBlockOnCompact: after compaction the instance-root hook
// hands a bound dispatched session its authority block again, once, after
// the layout context, and it is the block the launch delivered.
func TestInstanceContextBlockOnCompact(t *testing.T) {
	_, inst, req := hookDispatch(t, r8aExample)
	text := hookContext(t, inst, dispatchTestSessionID, "compact")
	if n := strings.Count(text, authority.BlockHeader); n != 1 {
		t.Fatalf("the context holds the block header %d times, want once:\n%s", n, text)
	}
	if want := launchBlock(t, req); !strings.HasSuffix(text, "\n\n"+want) {
		t.Errorf("the context doesn't end with the launch's block:\n%s\nwant it to end with:\n%s", text, want)
	}
	if !strings.HasPrefix(text, "This directory is a niwa instance root.") {
		t.Errorf("the layout context doesn't come first:\n%s", text)
	}
}

// redeliverySources are the SessionStart sources the hook hands the block
// back on.
var redeliverySources = []string{"resume", "clear", "compact"}

// hookOutput is the hook's raw stdout for a payload, so a test can compare
// it byte for byte.
func hookOutput(t *testing.T, inst string, payload instanceHookPayload) string {
	t.Helper()
	var out bytes.Buffer
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatalf("the hook failed: %v", err)
	}
	return out.String()
}

// layoutOnly is the hook's stdout with no session named: the layout context
// alone, which is what every payload printed before the block was handed
// back.
func layoutOnly(t *testing.T, inst string) string {
	t.Helper()
	out := hookOutput(t, inst, instanceHookPayload{})
	if strings.Contains(out, authority.BlockHeader) || !strings.Contains(out, "This directory is a niwa instance root.") {
		t.Fatalf("the layout context isn't the layout alone:\n%s", out)
	}
	return out
}

// hookBlock is the block at the end of a context, from its header on.
func hookBlock(t *testing.T, text string) string {
	t.Helper()
	at := strings.Index(text, authority.BlockHeader)
	if at < 0 {
		t.Fatalf("the context holds no authority block:\n%s", text)
	}
	if n := strings.Count(text, authority.BlockHeader); n != 1 {
		t.Fatalf("the context holds the block header %d times, want once:\n%s", n, text)
	}
	if at < 2 || text[at-2:at] != "\n\n" {
		t.Errorf("the block isn't set off from what comes before it by a blank line:\n%s", text)
	}
	return text[at:]
}

// TestInstanceContextSources: the block comes back on resume, clear and
// compact only; a startup, an unknown source and a payload with no source
// print exactly what the hook printed before the block was handed back.
func TestInstanceContextSources(t *testing.T) {
	_, inst, req := hookDispatch(t, r8aExample)
	want := launchBlock(t, req)
	before := layoutOnly(t, inst)
	for _, source := range []string{"startup", "unknown", "", "Compact", "resume "} {
		got := hookOutput(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: dispatchTestSessionID, Cwd: inst, Source: source})
		if got != before {
			t.Errorf("source %q: the output changed:\n%s\nwant, byte for byte:\n%s", source, got, before)
		}
	}
	for _, source := range redeliverySources {
		text := hookContext(t, inst, dispatchTestSessionID, source)
		if got := hookBlock(t, text); got != want {
			t.Errorf("source %q: block\n%s\nwant the launch's\n%s", source, got, want)
		}
		var layout sessionStartInjection
		if err := json.Unmarshal([]byte(before), &layout); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(text, strings.TrimRight(layout.HookSpecificOutput.AdditionalContext, "\n")+"\n\n") {
			t.Errorf("source %q: the layout context doesn't come first, unchanged:\n%s", source, text)
		}
	}
}

// TestInstanceContextStartupGolden pins the startup output for a dispatched
// session: the SessionStart document holding the layout context alone.
func TestInstanceContextStartupGolden(t *testing.T) {
	_, inst, _ := hookDispatch(t, r8aExample)
	got := hookOutput(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: dispatchTestSessionID, Cwd: inst, Source: "startup"})
	const want = `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"This directory is a niwa instance root.\nThis instance has no repos.\nWorktrees here are created with EnterWorktree using a name of the form \u003crepo\u003e/\u003cslug\u003e.\n"}}` + "\n"
	if got != want {
		t.Errorf("startup output\n%q\nwant\n%q", got, want)
	}
}

// TestInstanceContextNotDispatched: a session with a launch record that the
// check doesn't answer as its instance's dispatched session gets no block
// on any source.
func TestInstanceContextNotDispatched(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	// A mapping a hook wrote, not dispatch, binds nothing: the check
	// answers not-dispatched (hook-mapping).
	checkMapping(t, root, dispatchTestSessionID, inst, "", m.DispatchID)
	doc, err := checkSession(dispatchTestSessionID, inst, nil)
	if err != nil || doc.State != authority.StateNotDispatched {
		t.Fatalf("check answers %q (%v), want not-dispatched", doc.State, err)
	}
	before := layoutOnly(t, inst)
	for _, source := range append([]string{"startup"}, redeliverySources...) {
		got := hookOutput(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: dispatchTestSessionID, Cwd: inst, Source: source})
		if got != before {
			t.Errorf("source %q: a not-dispatched session's output changed:\n%s", source, got)
		}
	}
}

// TestInstanceContextRecordUnusable: a dispatched session whose record is
// broken or missing gets the block saying the grant couldn't be read, naming
// niwa authority check, and holding no Authority line.
func TestInstanceContextRecordUnusable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, inst string)
	}{
		// Each spoils both copies, the root copy check reads among them.
		{"malformed", func(t *testing.T, inst string) { writeRawRecord(t, inst, "{broken") }},
		{"missing", func(t *testing.T, inst string) { removeRecord(t, inst) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst, _ := hookDispatch(t, r8aExample)
			tc.spoil(t, inst)
			doc, err := checkSession(dispatchTestSessionID, inst, nil)
			if err != nil || doc.State != authority.StateRecordUnusable {
				t.Fatalf("check answers %q (%v), want record-unusable", doc.State, err)
			}
			for _, source := range redeliverySources {
				block := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, source))
				assertUnreadableBlock(t, source, block)
			}
			if got, before := hookOutput(t, inst, instanceHookPayload{SessionID: dispatchTestSessionID, Cwd: inst, Source: "startup"}), layoutOnly(t, inst); got != before {
				t.Errorf("startup output changed:\n%s", got)
			}
		})
	}
}

// assertUnreadableBlock wants the block that says the grant couldn't be read.
func assertUnreadableBlock(t *testing.T, source, block string) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	if len(lines) != 2+len(authority.BlockStatements) {
		t.Errorf("source %q: %d lines, want the header, one can't-read line and the statements:\n%s", source, len(lines), block)
	}
	if len(lines) > 1 && (!strings.Contains(lines[1], "couldn't be read") || !strings.Contains(lines[1], "niwa authority check")) {
		t.Errorf("source %q: second line %q doesn't say the grant couldn't be read and name the check", source, lines[1])
	}
	if strings.Contains(block, "Authority: ") {
		t.Errorf("source %q: the can't-read block holds an Authority line:\n%s", source, block)
	}
	if !strings.HasSuffix(block, strings.Join(authority.BlockStatements, "\n")+"\n") {
		t.Errorf("source %q: the statements aren't last:\n%s", source, block)
	}
}

// TestInstanceContextNoSession: no session id, an invalid one and a session
// with no launch record print the layout context alone on every source, and
// never reach the lookup.
func TestInstanceContextNoSession(t *testing.T) {
	_, inst, _ := hookDispatch(t, r8aExample)
	prev := resolveHookAuthority
	t.Cleanup(func() { resolveHookAuthority = prev })
	resolveHookAuthority = func(string, string) (authority.CheckDoc, error) {
		t.Error("the lookup ran for a session that isn't a dispatched one")
		return authority.CheckDoc{}, errors.New("unreachable")
	}
	before := layoutOnly(t, inst)
	for _, session := range []string{"", "not-a-session", strings.ToUpper(dispatchTestSessionID), "../" + dispatchTestSessionID, blockChildSession} {
		for _, source := range append([]string{"startup"}, redeliverySources...) {
			got := hookOutput(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: session, Cwd: inst, Source: source})
			if got != before {
				t.Errorf("session %q, source %q: output changed:\n%s", session, source, got)
			}
		}
	}
}

// TestInstanceContextLookupFails: a lookup that fails or panics for a
// dispatched session gives the can't-read block, the layout context stays,
// and the hook, run as the command with its payload on stdin, exits 0.
func TestInstanceContextLookupFails(t *testing.T) {
	_, inst, _ := hookDispatch(t, r8aExample)
	prev := resolveHookAuthority
	t.Cleanup(func() { resolveHookAuthority = prev })
	for _, tc := range []struct {
		name    string
		resolve func(string, string) (authority.CheckDoc, error)
	}{
		{"error", func(string, string) (authority.CheckDoc, error) {
			return authority.CheckDoc{}, errors.New("the authority policy can't be loaded")
		}},
		{"panic", func(string, string) (authority.CheckDoc, error) { panic("resolving the grant") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolveHookAuthority = tc.resolve
			for _, source := range redeliverySources {
				text := runInstanceContextCmd(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: dispatchTestSessionID, Cwd: inst, Source: source})
				if !strings.HasPrefix(text, "This directory is a niwa instance root.") {
					t.Errorf("source %q: the layout context is gone:\n%s", source, text)
				}
				assertUnreadableBlock(t, source, hookBlock(t, text))
			}
			text := runInstanceContextCmd(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: dispatchTestSessionID, Cwd: inst, Source: "startup"})
			if strings.Contains(text, authority.BlockHeader) {
				t.Errorf("startup: a block was added:\n%s", text)
			}
		})
	}
}

// breakLaunchRecord overwrites the launch record of the session the dispatch
// mapping names with a file that doesn't parse, keeping its mode, and checks
// the check still answers the session bound.
func breakLaunchRecord(t *testing.T, root, inst string) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	path, err := workspace.LaunchRecordPath(root, m.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.ReadLaunchRecordChecked(root, m.DispatchID); err == nil {
		t.Fatal("the launch record still reads")
	}
	if doc, err := checkSession(dispatchTestSessionID, inst, nil); err != nil || doc.State != authority.StateBound {
		t.Fatalf("check answers %q (%v), want bound", doc.State, err)
	}
}

// lockLaunchStore makes the launch store unreadable until the test ends, so
// listing it fails.
func lockLaunchStore(t *testing.T, root string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	dir := workspace.LaunchDir(root)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := workspace.ListLaunchRecords(root); err == nil {
		t.Fatal("the launch store still lists")
	}
}

// TestInstanceContextBrokenLaunchRecord: a dispatched session whose launch
// record doesn't parse gets the can't-read block on resume, clear and
// compact, never the layout alone, and a startup still prints the layout
// alone.
func TestInstanceContextBrokenLaunchRecord(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	before := layoutOnly(t, inst)
	breakLaunchRecord(t, root, inst)
	for _, source := range redeliverySources {
		assertUnreadableBlock(t, source, hookBlock(t, hookContext(t, inst, dispatchTestSessionID, source)))
	}
	if got := hookOutput(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: dispatchTestSessionID, Cwd: inst, Source: "startup"}); got != before {
		t.Errorf("startup output changed:\n%s", got)
	}
}

// TestInstanceContextUnreadableLaunchStore: a dispatched session whose
// launch store can't be read gets the can't-read block on resume, clear and
// compact.
func TestInstanceContextUnreadableLaunchStore(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	lockLaunchStore(t, root)
	if doc, err := checkSession(dispatchTestSessionID, inst, nil); err != nil || doc.State != authority.StateBound {
		t.Fatalf("check answers %q (%v), want bound", doc.State, err)
	}
	for _, source := range redeliverySources {
		assertUnreadableBlock(t, source, hookBlock(t, hookContext(t, inst, dispatchTestSessionID, source)))
	}
}

// TestInstanceContextLaunchStorePanics: a panic in the launch-store read
// once the dispatch mapping has named the session's dispatch gives the
// can't-read block, and the hook, run as the command, exits 0. For a session
// with no mapping the same panic gives the layout alone: nothing says that
// session was dispatched.
func TestInstanceContextLaunchStorePanics(t *testing.T) {
	_, inst, _ := hookDispatch(t, r8aExample)
	before := layoutOnly(t, inst)
	prev := hookLaunchStore
	t.Cleanup(func() { hookLaunchStore = prev })
	hookLaunchStore = func(string, string, string) (bool, bool) { panic("reading the launch store") }
	for _, source := range redeliverySources {
		text := runInstanceContextCmd(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: dispatchTestSessionID, Cwd: inst, Source: source})
		if !strings.HasPrefix(text, "This directory is a niwa instance root.") {
			t.Errorf("source %q: the layout context is gone:\n%s", source, text)
		}
		assertUnreadableBlock(t, source, hookBlock(t, text))
		got := hookOutput(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: blockChildSession, Cwd: inst, Source: source})
		if got != before {
			t.Errorf("source %q: a session with no mapping got more than the layout:\n%s", source, got)
		}
	}
}

// TestInstanceContextResumedUnderNewID: a dispatched session its agent
// resumed under a new id has no mapping and no launch record of its own, and
// still gets its block through the tie the check follows: the launch's block
// with the store intact, the can't-read block with its record broken.
func TestInstanceContextResumedUnderNewID(t *testing.T) {
	root, inst, req := hookDispatch(t, r8aExample)
	resumedRecordDir(t, dispatchTestSessionID, resumedSessionID, inst)
	if _, err := workspace.ReadSessionMapping(root, resumedSessionID); err == nil {
		t.Fatal("the resumed id has a mapping of its own")
	}
	want := launchBlock(t, req)
	for _, source := range redeliverySources {
		if got := hookBlock(t, hookContext(t, inst, resumedSessionID, source)); got != want {
			t.Errorf("source %q: block\n%s\nwant the launch's\n%s", source, got, want)
		}
	}
	breakLaunchRecord(t, root, inst)
	for _, source := range redeliverySources {
		assertUnreadableBlock(t, source, hookBlock(t, hookContext(t, inst, resumedSessionID, source)))
	}
}

// TestInstanceContextStrangerWithBrokenStore: a session with no dispatch
// mapping and no record in the store gets the layout alone, byte for byte,
// and never reaches the lookup, even when the store holds a record that
// doesn't parse or can't be read at all: neither can be the stranger's. A
// person's chat, whose mapping a hook wrote and which names no dispatch, is
// one such session.
func TestInstanceContextStrangerWithBrokenStore(t *testing.T) {
	const person = "c3d4e5f6-3333-4333-8333-c3d4e5f6a7b8"
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, root, inst string)
	}{
		{"intact", func(*testing.T, string, string) {}},
		{"broken record", breakLaunchRecord},
		{"unreadable store", func(t *testing.T, root, _ string) { lockLaunchStore(t, root) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, inst, _ := hookDispatch(t, r8aExample)
			checkMapping(t, root, person, inst, "", "")
			before := layoutOnly(t, inst)
			tc.spoil(t, root, inst)
			prev := resolveHookAuthority
			t.Cleanup(func() { resolveHookAuthority = prev })
			resolveHookAuthority = func(string, string) (authority.CheckDoc, error) {
				t.Error("the lookup ran for a session that isn't a dispatched one")
				return authority.CheckDoc{}, errors.New("unreachable")
			}
			for _, session := range []string{person, blockChildSession} {
				for _, source := range append([]string{"startup"}, redeliverySources...) {
					got := hookOutput(t, inst, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: session, Cwd: inst, Source: source})
					if got != before {
						t.Errorf("session %q, source %q: output changed:\n%s\nwant, byte for byte:\n%s", session, source, got, before)
					}
				}
			}
		})
	}
}

// runInstanceContextCmd runs `niwa instance context` with payload on stdin
// from the instance root, fails the test unless it exits 0, and returns the
// additionalContext it printed.
func runInstanceContextCmd(t *testing.T, inst string, payload instanceHookPayload) string {
	t.Helper()
	t.Setenv("CLAUDE_PROJECT_DIR", inst)
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	instanceContextCmd.SetIn(bytes.NewReader(raw))
	instanceContextCmd.SetOut(&out)
	t.Cleanup(func() {
		instanceContextCmd.SetIn(nil)
		instanceContextCmd.SetOut(nil)
	})
	if err := instanceContextCmd.RunE(instanceContextCmd, nil); err != nil {
		t.Fatalf("source %q: the hook failed: %v", payload.Source, err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(out.Bytes(), &inj); err != nil {
		t.Fatalf("source %q: output is not the SessionStart JSON: %v\n%s", payload.Source, err, out.String())
	}
	return inj.HookSpecificOutput.AdditionalContext
}

// TestInstanceContextBlockOnceWithFailedKotoCorrection: a koto dispatcher
// correction that fails leaves the context alone: the block still comes once
// and nothing in the context is about the correction, which is logged.
func TestInstanceContextBlockOnceWithFailedKotoCorrection(t *testing.T) {
	_, inst, req := hookDispatch(t, r8aExample, withCallerDispatcher)
	log := kotoLogHome(t)
	want := launchBlock(t, req)
	for _, source := range redeliverySources {
		text := hookContext(t, inst, dispatchTestSessionID, source)
		if got := hookBlock(t, text); got != want {
			t.Errorf("source %q: block\n%s\nwant\n%s", source, got, want)
		}
		if strings.Contains(text, "koto dispatcher") {
			t.Errorf("source %q: the correction is in the context:\n%s", source, text)
		}
	}
	text := hookContext(t, inst, dispatchTestSessionID, "startup")
	if strings.Contains(text, "koto dispatcher") || strings.Contains(text, authority.BlockHeader) {
		t.Errorf("startup: want neither the correction nor the block:\n%s", text)
	}
	if lines := recordLines(t, log); len(lines) != len(redeliverySources)+1 {
		t.Errorf("the log holds %d lines, want one for each start: %v", len(lines), lines)
	}
}

// TestInstanceContextParity: the hook's block is the dispatch launch block
// for the same launch permission mode, its authorities are the ones
// `niwa authority check` answers for the session, a Claude wake prompt
// doesn't carry a second copy, and a level change alters the Level line
// alone.
func TestInstanceContextParity(t *testing.T) {
	root, inst, req := hookDispatch(t, r8aExample)
	launch := launchBlock(t, req)
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if got := renderAuthorityBlock(root, inst, m.DispatchID, "plan"); got != launch {
		t.Fatalf("the launch block isn't the renderer's:\n%s\n%s", launch, got)
	}
	block := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "resume"))
	if block != launch {
		t.Errorf("hook block\n%s\nlaunch block\n%s", block, launch)
	}
	if !hasLine(block, "Permission mode: plan") {
		t.Errorf("the hook block doesn't carry the launch permission mode:\n%s", block)
	}

	out := runAuthorityCmd(t, inst, "check", "--json", "--session", dispatchTestSessionID, "-C", inst).mustSucceed(t).stdout
	var doc struct {
		State string `json:"state"`
		Grant []struct {
			Authority string `json:"authority"`
		} `json:"grant"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.State != string(authority.StateBound) {
		t.Fatalf("check answer (%v):\n%s", err, out)
	}
	var fromCheck, fromBlock []string
	for _, g := range doc.Grant {
		fromCheck = append(fromCheck, g.Authority)
	}
	for _, l := range strings.Split(block, "\n") {
		if a, ok := strings.CutPrefix(l, "Authority: "); ok {
			name, _, _ := strings.Cut(a, " -- ")
			fromBlock = append(fromBlock, name)
		}
	}
	if strings.Join(fromBlock, ",") != strings.Join(fromCheck, ",") || len(fromCheck) != 3 {
		t.Errorf("block authorities %v, check grant %v", fromBlock, fromCheck)
	}

	if got := authorityWakePrompt(claudeLaunchSpec(), root, inst, m.DispatchID, "plan", "next task"); got != "next task" {
		t.Errorf("a Claude wake prompt carries more than the task, so the block would arrive twice: %q", got)
	}

	writeWorkspaceConfig(t, root, strings.Replace(r8aExample, `level = "supervised"`, `level = "strict"`, 1))
	after := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "compact"))
	a, b := strings.Split(block, "\n"), strings.Split(after, "\n")
	if len(a) != len(b) {
		t.Fatalf("line counts %d and %d", len(a), len(b))
	}
	var diff []string
	for i := range a {
		if a[i] != b[i] {
			diff = append(diff, a[i]+" | "+b[i])
		}
	}
	if len(diff) != 1 || diff[0] != "Level: supervised | Level: strict" {
		t.Errorf("the blocks differ in %v, want the Level line alone", diff)
	}
}

// TestInstanceContextModeAgreesWithCheckWhenUnrecorded: a mapped session whose
// launch record is gone still gets the block from the check answer, and its
// Permission mode line says what check says, not a mode niwa couldn't read.
func TestInstanceContextModeAgreesWithCheckWhenUnrecorded(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	path, err := workspace.LaunchRecordPath(root, m.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	out := runAuthorityCmd(t, inst, "check", "--session", dispatchTestSessionID, "-C", inst).mustSucceed(t).stdout
	var checkMode string
	for _, l := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(l, "permission mode: "); ok {
			checkMode = v
		}
	}
	if checkMode != "unknown from "+authority.PermissionSourceUnrecorded {
		t.Fatalf("check's permission mode is %q, want unknown from unrecorded:\n%s", checkMode, out)
	}

	for _, source := range redeliverySources {
		block := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, source))
		if !hasLine(block, "Permission mode: "+checkMode) {
			t.Errorf("source %q: the block's mode line doesn't say what check says (%q):\n%s", source, checkMode, block)
		}
	}
}

// TestInstanceContextParentLine: the hook reads the parent's address now. An
// unchanged parent mapping gives the launch's Parent line; a removed one
// gives the session id with no address; one written after the launch gives
// its address.
func TestInstanceContextParentLine(t *testing.T) {
	stubKoto(t, false, nil)
	t.Setenv(config.KotoDispatcherAnchorEnv, "")
	t.Setenv(config.KotoDispatcherPrefixEnv, "")
	plainTerminalEnv(t)
	testCallerRecordsRoot(t)
	root, f := authorityWorkspace(t, r8aExample, "[global]\nprincipal = \"dana\"\n")
	var reqs []launchRequest
	captureLaunchRequest(f, &reqs)
	captureSessions(t, blockParentSession, blockChildSession)
	dispatchRoles = []string{"coordinator"}
	dispatchName = "parent"
	if _, stderr, err := runDispatchCmd(t, "parent task"); err != nil {
		t.Fatalf("parent dispatch: %v\n%s", err, stderr)
	}
	dispatchName = ""
	parentInst := f.instancePath
	parentMapping, err := workspace.ReadSessionMapping(root, blockParentSession)
	if err != nil || parentMapping.SessionName == "" {
		t.Fatalf("parent mapping %+v: %v", parentMapping, err)
	}
	parentMapping.Ephemeral = false
	if err := workspace.WriteSessionMapping(root, parentMapping); err != nil {
		t.Fatal(err)
	}
	chdir(t, parentInst)
	t.Setenv("CLAUDE_CODE_SESSION_ID", blockParentSession)
	if _, stderr, err := runDispatchCmd(t, "child task"); err != nil {
		t.Fatalf("child dispatch: %v\n%s", err, stderr)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	if len(reqs) != 2 {
		t.Fatalf("launches = %d, want 2", len(reqs))
	}
	child := f.instancePath
	launch := launchBlock(t, reqs[1])
	withAddress := `Parent: "` + parentMapping.SessionName + `" (session "` + blockParentSession + `", link observed)`
	if got := blockLine(launch, "Parent: "); got != withAddress {
		t.Fatalf("launch Parent line %q, want %q", got, withAddress)
	}

	// (a) The parent's mapping as it was at launch.
	for _, source := range redeliverySources {
		block := hookBlock(t, hookContext(t, child, blockChildSession, source))
		if got := blockLine(block, "Parent: "); got != blockLine(launch, "Parent: ") {
			t.Errorf("unchanged mapping, source %q: Parent line %q, launch %q", source, got, blockLine(launch, "Parent: "))
		}
		if block != launch {
			t.Errorf("unchanged mapping, source %q: block\n%s\nlaunch\n%s", source, block, launch)
		}
	}

	// (b) The parent's mapping removed.
	if err := workspace.DeleteSessionMapping(root, blockParentSession); err != nil {
		t.Fatal(err)
	}
	noAddress := `Parent: session "` + blockParentSession + `" (link observed), no address recorded`
	for _, source := range redeliverySources {
		block := hookBlock(t, hookContext(t, child, blockChildSession, source))
		if got := blockLine(block, "Parent: "); got != noAddress {
			t.Errorf("removed mapping, source %q: Parent line %q, want %q", source, got, noAddress)
		}
		if got := blockLine(block, "Escalation target: "); got != `Escalation target: session "`+blockParentSession+`"` {
			t.Errorf("removed mapping, source %q: %q", source, got)
		}
	}

	// (c) A parent mapping written after the launch.
	parentMapping.SessionName = "relaunched-" + blockParentSession[:8]
	if err := workspace.WriteSessionMapping(root, parentMapping); err != nil {
		t.Fatal(err)
	}
	later := `Parent: "` + parentMapping.SessionName + `" (session "` + blockParentSession + `", link observed)`
	for _, source := range redeliverySources {
		block := hookBlock(t, hookContext(t, child, blockChildSession, source))
		if got := blockLine(block, "Parent: "); got != later {
			t.Errorf("later mapping, source %q: Parent line %q, want %q", source, got, later)
		}
	}
}

// hostileGoldenDir holds the renderer's hostile-input goldens, made absolute
// at load because some tests change the working directory.
var hostileGoldenDir, _ = filepath.Abs(filepath.Join("..", "authority", "testdata", "authority-block"))

// TestInstanceContextHostileGolden feeds every hostile value through each
// interpolated field of an answer the hook renders, on each source the block
// comes back on, and wants the renderer's hostile goldens byte for byte: the
// layout rules hold, the nine statements come last, unchanged and in order,
// and no quoted value runs past 200 runes.
func TestInstanceContextHostileGolden(t *testing.T) {
	_, inst, _ := hookDispatch(t, r8aExample)
	prev := resolveHookAuthority
	t.Cleanup(func() { resolveHookAuthority = prev })

	const (
		dispatchID = "3c803591-4c01-486f-a927-f96ec399d6a7"
		parentID   = "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40"
		parentDp   = "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b"
		parentName = "plugin_coordinator-1a2b3c4d"
	)
	record := func() authority.Record {
		return authority.Record{
			Schema:      authority.SchemaV1,
			Present:     true,
			DispatchID:  dispatchID,
			Level:       authority.Autonomous,
			LevelSource: authority.LayerWorkspace,
			Principal:   &authority.PrincipalDoc{Name: "dana", Source: "declared", Trust: "observed"},
			Grant: []authority.GrantEntry{
				{Authority: authority.MergePR, Sources: []authority.Source{authority.RoleSource("coordinator")},
					Reason: authority.GrantReason{Text: "lands its lane's reviewed pull requests", Source: authority.ReasonRole}},
				{Authority: authority.CloseIssue, Sources: []authority.Source{authority.SourceDispatch},
					Reason: authority.GrantReason{Text: "closes the issues its pull requests fix", Source: authority.ReasonDispatch}},
				{Authority: authority.CutRelease, Sources: []authority.Source{authority.RoleSource("coordinator")}},
			},
		}
	}
	parent := func() *authority.CheckParent {
		yes := true
		return &authority.CheckParent{DispatchID: parentDp, DispatchSource: "observed", SessionID: parentID,
			SessionSource: "observed", SessionName: parentName, AcceptsSessionMessages: &yes}
	}
	bound := func(rec authority.Record, p *authority.CheckParent) authority.CheckDoc {
		return authority.CheckBound(authority.BindingMapping, rec, p, authority.LaunchPermission{Found: true, Mode: "acceptEdits"}, nil)
	}
	channels := []struct {
		name string
		set  func(v string) authority.CheckDoc
	}{
		{"reason", func(v string) authority.CheckDoc {
			rec := record()
			rec.Grant[0].Reason = authority.GrantReason{Text: v, Source: authority.ReasonRole}
			return bound(rec, parent())
		}},
		{"principal", func(v string) authority.CheckDoc {
			rec := record()
			rec.Principal = &authority.PrincipalDoc{Name: v}
			return bound(rec, parent())
		}},
		{"parent-name", func(v string) authority.CheckDoc {
			p := parent()
			p.SessionName = v
			return bound(record(), p)
		}},
		{"parent-id", func(v string) authority.CheckDoc {
			p := parent()
			p.SessionID = v
			return bound(record(), p)
		}},
	}
	for _, ch := range channels {
		want, err := os.ReadFile(filepath.Join(hostileGoldenDir, "hostile-"+ch.name+".golden"))
		if err != nil {
			t.Fatal(err)
		}
		for _, source := range redeliverySources {
			var all strings.Builder
			for _, c := range blocktest.Hostile {
				doc := ch.set(c.Value)
				resolveHookAuthority = func(string, string) (authority.CheckDoc, error) { return doc, nil }
				block := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, source))
				for _, e := range blocktest.Check(block, authority.BlockHeader, authority.BlockStatements) {
					t.Errorf("%s through the %s on %s: %s", c.Name, ch.name, source, e)
				}
				if !strings.HasSuffix(block, strings.Join(authority.BlockStatements, "\n")+"\n") {
					t.Errorf("%s through the %s on %s: the statements aren't last", c.Name, ch.name, source)
				}
				all.WriteString("=== " + c.Name + "\n" + block)
			}
			if all.String() != string(want) {
				t.Errorf("the %s channel on %s differs from hostile-%s.golden:\n--- got\n%s--- want\n%s", ch.name, source, ch.name, all.String(), want)
			}
		}
	}
}

// The hook in a clone's or a worktree's settings says that the folder isn't the
// instance's root; the one at the root, also through a link, says that it is.
func TestInstanceContextOutsideTheRoot(t *testing.T) {
	root := guardInstance(t)
	worktree := filepath.Join(root, workspace.StateDir, "worktrees", "niwa-11111111")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "instance")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	const folder = "This directory is part of a niwa instance and isn't the instance's root."
	for dir, isRoot := range map[string]bool{
		root:                                  true,
		link:                                  true,
		root + "/":                            true,
		filepath.Join(root, "public", "niwa"): false,
		filepath.Join(link, "public", "niwa"): false,
		worktree:                              false,
	} {
		var out bytes.Buffer
		if err := writeInstanceContext(&out, dir, instanceHookPayload{}); err != nil {
			t.Fatal(err)
		}
		var inj sessionStartInjection
		if err := json.Unmarshal(out.Bytes(), &inj); err != nil {
			t.Fatalf("%s: %q: %v", dir, out.String(), err)
		}
		text := inj.HookSpecificOutput.AdditionalContext
		if strings.HasPrefix(text, "This directory is a niwa instance root.") != isRoot || strings.HasPrefix(text, folder) == isRoot || !strings.Contains(text, "- public/koto") {
			t.Errorf("in %s the hook says\n%s", dir, text)
		}
	}
}
