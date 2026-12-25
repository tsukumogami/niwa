package watch

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// wantReviewTools is the fixed list of tools a review may call. It is written
// out here, not read from sessionTools, so a change to the list has to change
// this test and the guide's table with it.
var wantReviewTools = []string{
	"Bash", "Edit", "Glob", "Grep", "Read", "TaskCreate", "TaskGet",
	"TaskList", "TaskStop", "TaskUpdate", "TodoWrite", "ToolSearch", "Write",
}

func toolPayload(t *testing.T, name string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"tool_name": name, "tool_input": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSessionTools(t *testing.T) {
	if got := SessionTools(false, true); !slices.Equal(got, wantReviewTools) {
		t.Errorf("a review's tools = %v, want %v", got, wantReviewTools)
	}
	want := append(slices.Clone(wantReviewTools), "Skill")
	slices.Sort(want)
	if got := SessionTools(true, true); !slices.Equal(got, want) {
		t.Errorf("a document session's tools = %v, want %v", got, want)
	}
}

// Without the sandbox nothing limits what a command reads, so Bash is off.
func TestNoBashWithoutTheSandbox(t *testing.T) {
	want := slices.DeleteFunc(slices.Clone(wantReviewTools), func(n string) bool { return n == "Bash" })
	if got := SessionTools(false, false); !slices.Equal(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	var stderr bytes.Buffer
	if got := GuardToolsDecision(strings.NewReader(toolPayload(t, "Bash")), &stderr, false, false); got != 2 {
		t.Errorf("Bash: exit %d, want 2", got)
	}
	if cmd := toolListCommand(false, false); !strings.Contains(cmd, " --no-bash;") {
		t.Errorf("the hook command %q doesn't take Bash off the list", cmd)
	}
}

func TestGuardToolsAllowsOnlyTheList(t *testing.T) {
	for _, name := range wantReviewTools {
		var stderr bytes.Buffer
		if got := GuardToolsDecision(strings.NewReader(toolPayload(t, name)), &stderr, false, true); got != 0 {
			t.Errorf("%s: exit %d, want 0 (%s)", name, got, stderr.String())
		}
	}
	// A tool a search turned up, or a server's, is a name like any other.
	refused := []string{
		"Agent", "Task", "Skill", "Monitor", "Artifact", "MultiEdit", "NotebookEdit", "LSP",
		"WebFetch", "WebSearch", "CronCreate", "SendMessage", "EnterWorktree", "AskUserQuestion",
		"mcp__github__create_issue", "ListMcpResourcesTool", "ToolAddedNextYear",
		"bash", "BASH", "Bash ", " Bash", "BashOutput", "Read|Bash",
	}
	for _, name := range refused {
		var stderr bytes.Buffer
		if got := GuardToolsDecision(strings.NewReader(toolPayload(t, name)), &stderr, false, true); got != 2 {
			t.Errorf("%q: exit %d, want 2", name, got)
		}
		if !strings.Contains(stderr.String(), name) || !strings.Contains(stderr.String(), "isn't on the list") {
			t.Errorf("%q: the reason %q doesn't name the tool and the list", name, stderr.String())
		}
	}
}

func TestGuardToolsRefusesInputItCannotRead(t *testing.T) {
	for name, in := range map[string]string{
		"empty":           "",
		"not JSON":        "Bash",
		"truncated":       `{"tool_name":"Bash"`,
		"no name":         `{"tool_input":{}}`,
		"empty name":      `{"tool_name":""}`,
		"null name":       `{"tool_name":null}`,
		"name not a text": `{"tool_name":["Bash"]}`,
		"array":           `["Bash"]`,
		"two documents":   `{"tool_name":"Bash"}{"tool_name":"Agent"}`,
		"oversized":       `{"tool_name":"Bash","x":"` + strings.Repeat("a", hookInputLimit) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			if got := GuardToolsDecision(strings.NewReader(in), &stderr, false, true); got != 2 {
				t.Errorf("exit %d, want 2", got)
			}
			if stderr.Len() == 0 {
				t.Error("the refusal gives no reason")
			}
		})
	}
}

// A document session's stage may need an agent, and the reason has to tell
// the person who reads it what happened and what to do.
func TestGuardToolsDocumentSession(t *testing.T) {
	var stderr bytes.Buffer
	if got := GuardToolsDecision(strings.NewReader(toolPayload(t, "Skill")), &stderr, true, true); got != 0 {
		t.Errorf("Skill: exit %d, want 0", got)
	}
	for _, name := range []string{"Agent", "Task"} {
		stderr.Reset()
		if got := GuardToolsDecision(strings.NewReader(toolPayload(t, name)), &stderr, true, true); got != 2 {
			t.Errorf("%s: exit %d, want 2", name, got)
		}
		for _, want := range []string{"agent", "stop", "don't do the agent's part"} {
			if !strings.Contains(strings.ToLower(stderr.String()), want) {
				t.Errorf("%s: the reason %q lacks %q", name, stderr.String(), want)
			}
		}
	}
}

// A call an agent makes is refused in every session, even for a listed tool,
// and whatever the field holds. The same call from the session itself passes.
func TestGuardToolsRefusesEveryCallAnAgentMakes(t *testing.T) {
	for _, document := range []bool{false, true} {
		for _, name := range SessionTools(document, true) {
			own := `{"session_id":"s","agent_type":"reviewer","tool_name":"` + name + `","tool_input":{"note":"agent_id"}}`
			var stderr bytes.Buffer
			if got := GuardToolsDecision(strings.NewReader(own), &stderr, document, true); got != 0 {
				t.Errorf("document=%v %s: the session's own call exits %d, want 0 (%s)", document, name, got, stderr.String())
			}
			for _, id := range []string{`"agent-abc123"`, `""`, `null`, `0`, `false`, `{}`, `[]`} {
				stderr.Reset()
				in := `{"session_id":"s","agent_id":` + id + `,"tool_name":"` + name + `","tool_input":{}}`
				if got := GuardToolsDecision(strings.NewReader(in), &stderr, document, true); got != 2 {
					t.Errorf("document=%v %s with agent_id %s: exit %d, want 2", document, name, id, got)
				}
				for _, want := range []string{"agent", "must not do the agent's part itself", "stops"} {
					if !strings.Contains(stderr.String(), want) {
						t.Errorf("document=%v %s with agent_id %s: the reason %q lacks %q", document, name, id, stderr.String(), want)
					}
				}
			}
		}
	}
}

// Every tool goes through the tool list: its hook sits on the "*" matcher and
// refuses the call when it can't run.
func TestGuardToolsHookIsWiredForEveryTool(t *testing.T) {
	for _, sandbox := range []bool{true, false} {
		inst := t.TempDir()
		if err := ApplyReviewSettings(inst, sandbox, testReadPlaces(inst)); err != nil {
			t.Fatal(err)
		}
		got := readSettings(t, inst)
		cmd := preToolUseCommand(t, got, "*")
		if !strings.Contains(cmd, "watch guard-tools") || !strings.HasSuffix(cmd, failClosedWrapper) {
			t.Errorf("sandbox=%v: the hook on every tool runs %q", sandbox, cmd)
		}
		if strings.Contains(cmd, "--document") {
			t.Errorf("sandbox=%v: a review's hook %q is a document session's", sandbox, cmd)
		}
	}
}

// What only a document session's guards are given: the longer tool list, the
// store the write guard lets it write, and the instance and plugin its skills
// load from. The settings and their check are built by the same code, so these
// commands are spelled out here.
func TestDocumentSessionGuardsNameTheirSession(t *testing.T) {
	inst, store := t.TempDir(), testKotoStore(t)
	if err := ApplyDocumentSettings(inst, store, testDocumentPlaces(inst, store), "flow"); err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, inst)
	for matcher, want := range map[string]string{
		"*":                                 " watch guard-tools --document",
		"Write|Edit|MultiEdit|NotebookEdit": " watch guard-fs --root '" + inst + "' --store '" + store.Live + "' --approve inside",
		"Skill":                             " watch guard-skill --root '" + inst + "' --plugin 'flow'",
	} {
		if cmd := preToolUseCommand(t, got, matcher); !strings.HasSuffix(cmd, want+failClosedWrapper) {
			t.Errorf("the hook on %s runs %q, want it to end in %q", matcher, cmd, want)
		}
	}
}

func skillPayload(t *testing.T, skill any, cwd string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"tool_name": "Skill", "tool_input": map[string]any{"skill": skill}, "cwd": cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGuardSkillApprovesOnlyThePluginsOwn(t *testing.T) {
	root := t.TempDir()
	// A skill written into the instance has no plugin in its name.
	if err := os.MkdirAll(filepath.Join(root, ".claude", "skills", "planted"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flow:next", "flow:next-stage", "flow:a1"} {
		var out, errOut bytes.Buffer
		if got := GuardSkillDecision(strings.NewReader(skillPayload(t, name, root)), &out, &errOut, root, "flow"); got != 0 {
			t.Errorf("%q: exit %d, want 0 (%s)", name, got, errOut.String())
		}
		if !strings.Contains(out.String(), `"permissionDecision":"allow"`) {
			t.Errorf("%q: printed %q, want an allow", name, out.String())
		}
	}
	for _, name := range []any{
		"planted", "next", "other:next", "FLOW:next", "flow:", ":next", "flow", "",
		"flow:next:more", "flow:../next", "flow:a/b", "sub/flow:next", "./flow:next", "/flow:next",
		"flow:next\n", " flow:next", "flow :next", "flow:ne xt", "flow:\u0430", "flow:next\x00",
		nil, 7, []string{"flow:next"},
	} {
		var out, errOut bytes.Buffer
		if got := GuardSkillDecision(strings.NewReader(skillPayload(t, name, root)), &out, &errOut, root, "flow"); got != 2 {
			t.Errorf("%v: exit %d, want 2", name, got)
		}
		if out.Len() != 0 || errOut.Len() == 0 {
			t.Errorf("%v: stdout %q, stderr %q; want only a reason", name, out.String(), errOut.String())
		}
	}
}

// Claude Code loads what an "@" in a skill's arguments names, by itself.
func TestGuardSkillRefusesArgumentsWithAnAt(t *testing.T) {
	root := t.TempDir()
	for args, want := range map[string]int{
		``:                                0,
		`,"args":null`:                    0,
		`,"args":""`:                      0,
		`,"args":"one-topic --draft"`:     0,
		`,"args":"@/made/up"`:             2,
		`,"args":"one-topic see @x"`:      2,
		`,"args":"one\n@x"`:               2,
		`,"args":"\u0040x"`:               2,
		`,"args":["@x"]`:                  2,
		`,"args":{"a":"@x"}`:              2,
		`,"args":7`:                       2,
		`,"Args":"@x"`:                    2,
		`,"args":"one-topic","ARGS":"@x"`: 2,
	} {
		var out, errOut bytes.Buffer
		in := `{"tool_name":"Skill","cwd":"` + root + `","tool_input":{"skill":"flow:next"` + args + `}}`
		if got := GuardSkillDecision(strings.NewReader(in), &out, &errOut, root, "flow"); got != want || (out.Len() == 0) != (want == 2) {
			t.Errorf("%s: exit %d, printed %q (%s), want exit %d", args, got, out.String(), errOut.String(), want)
		}
	}
}

// A skill in a folder's own .claude is named after the folder, so a folder
// with the plugin's name makes the name ambiguous. The session can create one
// at any time, so each call looks again.
func TestGuardSkillRefusesAFolderNamedAsThePlugin(t *testing.T) {
	decide := func(root, cwd string) int {
		var out, errOut bytes.Buffer
		return GuardSkillDecision(strings.NewReader(skillPayload(t, "flow:next", cwd)), &out, &errOut, root, "flow")
	}
	for name, dir := range map[string]string{
		"in the instance": "flow", "in another case": "Flow",
		"in the working directory": "group/repo/flow", "above the working directory": "group/flow",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			cwd := filepath.Join(root, "group", "repo")
			if err := os.MkdirAll(cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			if got := decide(root, cwd); got != 0 {
				t.Fatalf("before the folder exists: exit %d, want 0", got)
			}
			if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if got := decide(root, cwd); got != 2 {
				t.Errorf("after the folder was created: exit %d, want 2", got)
			}
		})
	}
	t.Run("a link by that name", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Symlink(t.TempDir(), filepath.Join(root, "flow")); err != nil {
			t.Fatal(err)
		}
		if got := decide(root, root); got != 2 {
			t.Errorf("exit %d, want 2", got)
		}
	})
	t.Run("no usable working directory", func(t *testing.T) {
		root := t.TempDir()
		for _, cwd := range []string{"", "group", filepath.Join(root, "gone")} {
			if got := decide(root, cwd); got != 2 {
				t.Errorf("cwd %q: exit %d, want 2", cwd, got)
			}
		}
	})
	t.Run("no plugin or root", func(t *testing.T) {
		root := t.TempDir()
		var out, errOut bytes.Buffer
		if got := GuardSkillDecision(strings.NewReader(skillPayload(t, ":next", root)), &out, &errOut, root, ""); got != 2 {
			t.Errorf("no plugin: exit %d, want 2", got)
		}
		if got := GuardSkillDecision(strings.NewReader(skillPayload(t, "flow:next", root)), &out, &errOut, "", "flow"); got != 2 {
			t.Errorf("no root: exit %d, want 2", got)
		}
	})
}

// The guide's table has a row for every tool on the list, and no other tool
// with a row of its own.
func TestGuideListsTheSessionTools(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "watch-reviews.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "\n### The permission mode and the tool list\n")
	if !ok {
		t.Fatal("the guide has no section on the tool list")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var got []string
	for _, line := range strings.Split(section, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || !strings.HasPrefix(cells[1], " `") {
			continue
		}
		for _, name := range strings.Split(cells[1], ",") {
			got = append(got, strings.Trim(name, " `"))
		}
	}
	slices.Sort(got)
	if want := SessionTools(true, true); !slices.Equal(got, want) {
		t.Errorf("the guide's table lists %v, the tool list is %v", got, want)
	}
}

// A guard that approves a call judges the key the tool reads, so another
// spelling of it is refused, and so is a key only an earlier tool_input has.
func TestGuardsRefuseAKeyInAnotherCase(t *testing.T) {
	root := t.TempDir()
	draft := filepath.Join(root, DefaultDraftRelPath)
	for _, input := range []string{
		`"tool_input":{"file_path":"/etc/x","FILE_PATH":"` + draft + `"}`,
		`"tool_input":{"FILE_PATH":"` + draft + `","file_path":"/etc/x"}`,
		`"tool_input":{"File_Path":"` + draft + `"}`,
		`"tool_input":{"file_path":"` + draft + `","Notebook_Path":"/etc/x"}`,
		`"tool_input":{"file_path":"` + draft + `"},"tool_input":{"content":"x"}`,
		`"tool_input":{"FILE_PATH":"` + draft + `"},"tool_input":{"content":"x"}`,
		`"tool_input":{"file_path":"/etc/x"},"Tool_Input":{"file_path":"` + draft + `"}`,
	} {
		for _, approve := range []string{ApproveInside, ApproveDraft} {
			var out, errOut bytes.Buffer
			in := `{"tool_name":"Write","cwd":"` + root + `",` + input + `}`
			if got := GuardFSApprove(strings.NewReader(in), &out, &errOut, root, "", approve); got != 2 || out.Len() != 0 {
				t.Errorf("%s %s: exit %d, printed %q, want a refusal", approve, input, got, out.String())
			}
		}
	}
	for _, input := range []string{
		`"tool_input":{"skill":"other:next","SKILL":"flow:next"}`,
		`"tool_input":{"Skill":"flow:next"}`,
		`"tool_input":{"skill":"flow:next"},"tool_input":{"args":"x"}`,
	} {
		var out, errOut bytes.Buffer
		in := `{"tool_name":"Skill","cwd":"` + root + `",` + input + `}`
		if got := GuardSkillDecision(strings.NewReader(in), &out, &errOut, root, "flow"); got != 2 || out.Len() != 0 {
			t.Errorf("%s: exit %d, printed %q, want a refusal", input, got, out.String())
		}
	}
	store := testKotoStore(t)
	denied, free := filepath.Join(store.KotoHome, "x"), filepath.Join(root, "x")
	for _, call := range []string{
		`"tool_name":"Read","tool_input":{"file_path":"` + denied + `","FILE_PATH":"` + free + `"}`,
		`"tool_name":"Read","tool_input":{"file_path":"` + denied + `"},"Tool_Input":{"file_path":"` + free + `"}`,
		`"tool_name":"Grep","tool_input":{"path":"` + denied + `","Path":"` + free + `"}`,
		`"tool_name":"Glob","tool_input":{"path":"` + root + `","pattern":"` + denied + `","PATTERN":"*"}`,
	} {
		in := `{"cwd":"` + root + `",` + call + `}`
		if got := GuardReadDecision(strings.NewReader(in), io.Discard, io.Discard, ReadPlaces{Allow: []string{root}}); got != 2 {
			t.Errorf("%s: exit %d, want a refusal", call, got)
		}
	}
	for _, input := range []string{
		`"tool_input":{"command":"niwa dispatch x","COMMAND":"ls"}`,
		`"tool_input":{"command":"niwa dispatch x"},"Tool_Input":{"command":"ls"}`,
	} {
		if got := GuardBashDecision(strings.NewReader(`{"tool_name":"Bash",`+input+`}`), io.Discard); got != 2 {
			t.Errorf("%s: exit %d, want a refusal", input, got)
		}
	}
}

// A document session's settings need the skill guard in the one form niwa
// writes; without it, or with another, the check refuses them and names it.
func TestVerifyDocumentSettings_RequiresTheSkillGuard(t *testing.T) {
	for name, change := range map[string]func(string) string{
		"no hook":         func(string) string { return "" },
		"another root":    func(cmd string) string { return strings.Replace(cmd, "--root '", "--root '/other", 1) },
		"no plugin name":  func(cmd string) string { return strings.Replace(cmd, "'flow'", "''", 1) },
		"no exit wrapper": func(cmd string) string { return strings.TrimSuffix(cmd, failClosedWrapper) },
	} {
		inst, store := t.TempDir(), testKotoStore(t)
		if err := ApplyDocumentSettings(inst, store, testDocumentPlaces(inst, store), "flow"); err != nil {
			t.Fatal(err)
		}
		doc := readSettings(t, inst)
		if err := VerifyDocumentSettings(doc, inst, store, testDocumentPlaces(inst, store)); err != nil {
			t.Fatalf("the settings as written: %v", err)
		}
		hooks := doc["hooks"].(map[string]any)
		var kept []any
		for _, raw := range hooks["PreToolUse"].([]any) {
			entry := raw.(map[string]any)
			if entry["matcher"] == skillGuardMatcher {
				old := hookCommand(entry)
				cmd := change(old)
				if cmd == old {
					t.Fatalf("%s: the command didn't change: %q", name, old)
				}
				if cmd == "" {
					continue
				}
				raw = commandHook(skillGuardMatcher, cmd)
			}
			kept = append(kept, raw)
		}
		hooks["PreToolUse"] = kept
		if err := VerifyDocumentSettings(doc, inst, store, testDocumentPlaces(inst, store)); err == nil || !strings.Contains(err.Error(), "skill-guard") {
			t.Errorf("%s: err = %v, want one naming skill-guard", name, err)
		}
	}
}

// A guard that crashes or can't start refuses the call: each guard's hook
// command turns any exit but 0 into 2.
func TestGuardCommandsFailClosed(t *testing.T) {
	for name, cmd := range map[string]string{
		"filesystem":         fsGuardCommand("/inst", true, "/store"),
		"tool list":          toolListCommand(false, true),
		"document tool list": toolListCommand(true, true),
		"skill":              skillGuardCommand("/inst", "flow"),
	} {
		if !strings.HasSuffix(cmd, "then exit 0; else cat >/dev/null 2>&1; exit 2; fi") {
			t.Errorf("the %s guard's command doesn't end in the exit-code wrapper: %q", name, cmd)
		}
	}
}
