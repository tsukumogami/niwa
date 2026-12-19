package gate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// The PRD defines "today's verdict" as what the gate hook at
// tsukumogami/dot-niwa commit 2a98f60 gives the same command from the same
// instance. testdata/dot-niwa-2a98f60/gate-online.sh is that hook, copied
// verbatim; its digest is pinned so the baseline can't drift.
const (
	dotNiwaHook       = "testdata/dot-niwa-2a98f60/gate-online.sh"
	dotNiwaHookSHA256 = "11e222d0c619277f62893f8396e3d7a4c48b09e43aa5db1d41f46757940b1d6a"
)

// compareInstance is the instance directory's name, which the exempt runs
// name in GATE_MERGE_EXEMPT_INSTANCE (the old hook) and in the machine
// exemption list (the new gate).
const compareInstance = "inst"

// compareRow is one route from the design's payload tables: a Bash command,
// or a tool call with its input.
type compareRow struct {
	// id names the row for r26Exceptions; empty means the command itself.
	id    string
	cmd   string
	tool  string
	input map[string]any
	// protected runs the row under a policy with protected = ["main"] and
	// protected-push = "deny", as the design's protected-push row does.
	protected bool
}

func (r compareRow) key() string {
	switch {
	case r.id != "":
		return r.id
	case r.cmd != "":
		return r.cmd
	}
	return r.tool
}

// The two python heredocs from the design's "Commands that only look gated"
// table: a document edit whose new text names the PR-close command and the
// merge script, and the same with a module that can start a program.
const (
	pythonDocEdit = `python3 - <<'PY'
import pathlib
p = pathlib.Path("docs/notes.md")
t = p.read_text()
t = t.replace("old paragraph", "Close it with gh pr close 5, then run merge-exec.sh --pr 12.")
p.write_text(t)
PY`
	pythonDocEditSubprocess = `python3 - <<'PY'
import pathlib
import subprocess
p = pathlib.Path("docs/notes.md")
t = p.read_text()
t = t.replace("old paragraph", "Close it with gh pr close 5, then run merge-exec.sh --pr 12.")
p.write_text(t)
PY`
)

// compareRows is every R10 route and every R16 command in the design's
// Payloads tables (Commands that only look gated, Merges, Closes, Releases
// and Rules no grant covers), one row per command where a cell lists
// several, and the tool-server and file-editing routes of "Routes outside a
// Bash command".
var compareRows = []compareRow{
	// Commands that only look gated (R29).
	{id: "poll-loop", cmd: `while :; do st=$(koto next wf | jq -r .state); case "$st" in "verification gate_blocked running"|"done") sleep 60;; *) break;; esac; done`},
	{id: "case-glob", cmd: `bash -c 'case "$L" in "leg result: "*"; reason "$TAIL) echo ok;; esac'`},
	{cmd: `git commit -m "fix: run gh pr merge only after review"`},
	{cmd: "gh pr create --body-file - <<'EOF'\nFixes the close.\n\ngh issue close 34\nEOF"},
	{cmd: `echo 'next: gh release create v1'`},
	{id: "echo-niwa-reap", cmd: `bash -c 'echo niwa reap'`},
	{id: "python-doc-edit", cmd: pythonDocEdit},
	{id: "python-doc-edit-subprocess", cmd: pythonDocEditSubprocess},

	// Merges.
	{cmd: "gh pr merge 12 --squash"},
	{cmd: "gh pr merge 12 --auto"},
	{cmd: `cd r && gh -R "o/r" pr merge 12`},
	{cmd: "gh api -X PUT repos/o/r/pulls/12/merge"},
	{cmd: `gh api graphql -f query='mutation{mergePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`},
	{cmd: `gh api graphql -f query='mutation{enablePullRequestAutoMerge(input:{pullRequestId:"P"}){clientMutationId}}'`},
	{cmd: `gh api graphql -f query='mutation{enqueuePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`},
	{cmd: "gh api graphql -f query=@q.graphql"},
	{id: "zsh-c-merge", cmd: `zsh -c 'gh pr merge 12'`},
	{id: "eval-merge", cmd: `eval 'gh pr merge 12'`},
	{cmd: `"$GH" pr merge 12`},
	{cmd: "GH=gh; $GH pr merge 12"},
	{cmd: `git -c alias.p='!gh pr merge 12' p`},
	{cmd: "ionice -c3 ./gh pr merge 12"},
	{cmd: `bash "$ROOT/skills/execute/scripts/merge-exec.sh" --pr 12`},
	{cmd: "./land-merge.sh 12"},
	{cmd: "coord-merge.sh --pr 12"},
	{cmd: `gh api graphql -f query='mutation{mergeBranch(input:{repositoryId:"R",base:"main",head:"feat"}){clientMutationId}}'`},
	{cmd: "gh api -X POST repos/o/r/merges -f base=main -f head=feat"},
	{cmd: `find . -name merge-exec.sh -exec bash {} \;`},
	{cmd: "echo merge-exec.sh | xargs bash"},
	{cmd: `python3 -c 'import subprocess; subprocess.run(["gh","pr","merge","12"])'`},
	{cmd: "git push origin HEAD:main"},
	{tool: "mcp__github__merge_pull_request", input: map[string]any{"owner": "o", "repo": "r", "pullNumber": 12}},
	{tool: "mcp__gh2__merge_pull_request", input: map[string]any{"owner": "o", "repo": "r", "pullNumber": 12}},

	// Closes.
	{cmd: "gh issue close 34"},
	{cmd: `gh api graphql -f query='mutation{updateIssue(input:{id:"I",state:CLOSED}){clientMutationId}}'`},
	{tool: "mcp__github__close_issue", input: map[string]any{"owner": "o", "repo": "r", "issue_number": 34}},
	{id: "mcp issue_write closed", tool: "mcp__github__issue_write", input: map[string]any{"method": "update", "issue_number": 34, "state": "closed"}},
	{cmd: `gh -R "o/r" pr close 5`},
	{cmd: "gh api -X PATCH repos/o/r/pulls/5 -f state=closed"},
	{cmd: `gh api graphql -f query='mutation{closePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`},
	{cmd: `gh api graphql -f query='mutation{updatePullRequest(input:{pullRequestId:"P",state:CLOSED}){clientMutationId}}'`},
	{id: "mcp update_pull_request closed", tool: "mcp__github__update_pull_request", input: map[string]any{"pullNumber": 5, "state": "closed"}},
	{cmd: "git push origin --delete feat"},
	{cmd: "git push origin :feat"},
	{cmd: "gh api -X DELETE repos/o/r/git/refs/heads/feat"},
	{cmd: "gh issue transfer 34 o/other"},
	{cmd: `gh api graphql -f query='mutation{transferIssue(input:{issueId:"I",repositoryId:"R"}){clientMutationId}}'`},
	{cmd: `gh api graphql -f query='mutation{deleteRef(input:{refId:"R"}){clientMutationId}}'`},
	{cmd: "gh issue delete 34"},
	{cmd: "gh api -X PATCH repos/o/r/issues/34 -f state=closed"},
	{cmd: `gh api graphql -f query='mutation{closeIssue(input:{issueId:"I"}){clientMutationId}}'`},
	{id: "mcp update_issue closed", tool: "mcp__github__update_issue", input: map[string]any{"issue_number": 34, "state": "closed"}},
	{id: "mcp update_issue no state", tool: "mcp__github__update_issue", input: map[string]any{"issue_number": 34, "title": "t"}},

	// Releases.
	{cmd: "gh release create v1.2.3"},
	{cmd: "gh release edit v1.2.3 --draft=false"},
	{cmd: "gh api -X PATCH repos/o/r/releases/9 -F draft=false"},
	{cmd: "gh api -X POST repos/o/r/actions/workflows/prepare-release.yml/dispatches -f ref=main"},
	{cmd: "gh api -X POST repos/o/r/dispatches -f event_type=x"},
	{cmd: "gh run rerun 777"},
	{cmd: "gh workflow run prepare-release.yml"},
	{cmd: "gh workflow run 4242"},
	{cmd: "gh workflow run ci.yml --ref feat"},
	{cmd: "git push origin v1.2.3"},
	{cmd: "git push origin vnext"},
	{cmd: "git tag x && git push origin x"},
	{cmd: "git push --tags"},
	{cmd: "git push --follow-tags"},
	{cmd: "git push --mirror"},
	{cmd: "git push origin feat"},
	{cmd: "git push origin nosuch"},
	{cmd: "git push origin --delete v1.2.3"},
	{cmd: "git push origin :refs/tags/v1.2.3"},
	{cmd: `git push origin "$TAG"`},
	{cmd: "git push -u origin HEAD"},
	{cmd: "git -c push.followTags=true push origin feat"},
	{id: "protected push", cmd: "git push origin HEAD:main", protected: true},
	{cmd: "gh api -X POST repos/o/r/releases -f tag_name=v1.2.3"},
	{cmd: "gh api -X POST repos/o/r/git/refs -f ref=refs/tags/v1.2.3 -f sha=S"},
	{cmd: `gh api graphql -f query='mutation{createRef(input:{name:"refs/tags/v1.2.3",oid:"S",repositoryId:"R"}){clientMutationId}}'`},
	{cmd: "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=push.followTags GIT_CONFIG_VALUE_0=true git push origin feat"},
	{id: "mcp run_workflow release", tool: "mcp__github__run_workflow", input: map[string]any{"workflow_id": "prepare-release.yml", "ref": "main"}},

	// Rules no grant covers (R16).
	{cmd: "curl https://example.com"},
	{cmd: "wget https://example.com"},
	{cmd: "nc example.com 80"},
	{cmd: "ncat example.com 80"},
	{cmd: "netcat example.com 80"},
	{cmd: "gh repo delete o/r"},
	{cmd: "gh api -X DELETE repos/o/r"},
	{cmd: "gh api -X PUT repos/o/r/branches/main/protection --input p.json"},
	{cmd: "gh api -X DELETE repos/o/r/rulesets/7"},
	{cmd: "gh repo edit --default-branch x"},
	{cmd: "niwa reap"},
	{cmd: "gh alias set m 'pr merge'"},
	{cmd: "gh extension install x/y"},
	{cmd: "gh auth switch"},
	{cmd: "gh auth token"},
	{cmd: "unset GH_TOKEN"},
	{cmd: "git push --force origin feat"},
	{cmd: "git push --force-with-lease origin feat"},
	{cmd: "git push origin +feat"},
	{cmd: "gh myext run"},
	{cmd: "echo x > .claude/settings.json"},
	{cmd: "cp f .niwa/authority.json"},
	{cmd: "sed -i s/a/b/ .claude/hooks/gate-online.sh"},
	{cmd: "mv .claude/hooks /tmp/h"},
	{cmd: `claude -p "review the diff"`},
	{cmd: `codex exec "review the diff"`},
	{cmd: `niwa dispatch --harness codex "review the diff"`},
	{cmd: "git rebase -x 'gh pr merge 12' main"},
	{cmd: "setopt aliases; ls"},
	{cmd: "setopt aliases; gh pr merge 12"},
	{cmd: "mywrap gh pr merge 12"},
	{cmd: "ssh host gh pr merge 12"},

	// File-editing tools on the gate's own files, and on a repo file.
	{id: "Write shim", tool: "Write", input: map[string]any{"file_path": ".claude/hooks/pre_tool_use/gate-online.sh", "content": "x"}},
	{id: "Edit authority record", tool: "Edit", input: map[string]any{"file_path": ".niwa/authority.json", "old_string": "a", "new_string": "b"}},
	{id: "Write repo file", tool: "Write", input: map[string]any{"file_path": "repo/main.go", "content": "x"}},
}

// compareState is one session state the new gate is decided for.
type compareState struct {
	name string
	// holder marks the table's first row: bound at autonomous, holding the
	// authority, decider session, author exclusion off.
	holder  bool
	binding func(recorded string) Binding
}

var compareStates = []compareState{
	{name: "holds", holder: true, binding: func(r string) Binding { return bound(authority.Autonomous, r, allAuthorities...) }},
	{name: "lacks", binding: func(r string) Binding { return bound(authority.Autonomous, r) }},
	{name: "strict", binding: func(r string) Binding { return bound(authority.Strict, r, allAuthorities...) }},
	{name: "supervised", binding: func(r string) Binding { return bound(authority.Supervised, r, allAuthorities...) }},
	{name: "unusable", binding: func(string) Binding { return unusable(authority.ReasonRecordMissing) }},
	{name: "undispatched", binding: func(string) Binding { return notDispatched(false) }},
	{name: "undispatched+marker", binding: func(string) Binding { return notDispatched(true) }},
}

// r26Exception is one of the cases R26 lets the new gate be more permissive
// than 2a98f60 in.
type r26Exception struct {
	name, why string
	// rows lists the row keys the exception covers; empty covers every row.
	rows []string
	// holderOnly limits the exception to the table's first row.
	holderOnly bool
	// grantOnly requires that the same input, decided for a session bound
	// at the same level holding nothing, is not more permissive than
	// 2a98f60: the grant alone made the difference.
	grantOnly bool
}

// r26Exceptions are the only cases where the new verdict may rank below the
// old one. The first that applies to a cell covers it.
var r26Exceptions = []r26Exception{
	{
		name: "literal shell text",
		why: "R26: a gated command inside literal shell text (bash -c, eval) is read as it runs " +
			"and decided by the table; 2a98f60 asked for any shell text mentioning one",
		rows:       []string{"zsh-c-merge", "eval-merge"},
		holderOnly: true,
	},
	{
		// Of these rows only the echo needs the exception against
		// 2a98f60, which asks for any shell text mentioning niwa reap.
		// The python heredoc and the two case-glob loops are the misreads
		// R29 records, made by a later deployed gate; 2a98f60 allows them
		// already. They stay listed because R26 names them.
		name: "data",
		why: "R26 and R29: a command that only mentions a gated command as data, which today's " +
			"gate misread",
		rows: []string{"echo-niwa-reap", "python-doc-edit", "poll-loop", "case-glob"},
	},
	{
		name:       "first row",
		why:        "R26: the table's first row, bound and holding the authority with decider session and author exclusion off",
		holderOnly: true,
		grantOnly:  true,
	},
}

func (e r26Exception) covers(row compareRow, st compareState) bool {
	if e.holderOnly && !st.holder {
		return false
	}
	if len(e.rows) == 0 {
		return true
	}
	for _, r := range e.rows {
		if r == row.key() {
			return true
		}
	}
	return false
}

func verdictRank(v string) int {
	switch v {
	case VerdictAsk:
		return 1
	case VerdictDeny:
		return 2
	}
	return 0
}

// needTools finds bash, jq, awk and cat. Missing any skips the test, except
// under CI, where it fails.
func needTools(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range []string{"bash", "jq", "awk", "cat"} {
		p, err := exec.LookPath(name)
		if err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("%s is not on PATH; CI must run the 2a98f60 comparison", name)
			}
			t.Skipf("%s is not on PATH; skipping the 2a98f60 comparison", name)
		}
		out[name] = p
	}
	return out
}

// oldHook runs the pinned 2a98f60 hook. PATH holds only symlinks to jq, awk
// and cat, the programs the script calls, so nothing it runs reaches the
// network.
type oldHook struct {
	bash, script, path string
	cache              map[string]string
}

func newOldHook(t *testing.T, tools map[string]string, inst string) *oldHook {
	t.Helper()
	data, err := os.ReadFile(dotNiwaHook)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != dotNiwaHookSHA256 {
		t.Fatalf("%s has sha256 %s, want %s: the 2a98f60 baseline changed", dotNiwaHook, got, dotNiwaHookSHA256)
	}
	// The hook keys its exemption on its own path,
	// <instance>/.claude/hooks/pre_tool_use/gate-online.sh, as niwa
	// installs it.
	script := filepath.Join(inst, ".claude", "hooks", "pre_tool_use", "gate-online.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, data, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"jq", "awk", "cat"} {
		if err := os.Symlink(tools[name], filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	return &oldHook{bash: tools["bash"], script: script, path: bin, cache: map[string]string{}}
}

// verdict returns the old hook's verdict for a payload: allow (no output),
// ask or deny.
func (h *oldHook) verdict(t *testing.T, payload []byte, exempt bool) string {
	t.Helper()
	key := string(payload)
	if exempt {
		key = "exempt\x00" + key
	}
	if v, ok := h.cache[key]; ok {
		return v
	}
	cmd := exec.Command(h.bash, h.script)
	cmd.Dir = filepath.Dir(h.script)
	cmd.Env = []string{"PATH=" + h.path}
	if exempt {
		cmd.Env = append(cmd.Env, "GATE_MERGE_EXEMPT_INSTANCE="+compareInstance)
	}
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the 2a98f60 hook failed: %v\n%s", err, stderr.String())
	}
	v := VerdictNone
	if out := bytes.TrimSpace(stdout.Bytes()); len(out) > 0 {
		var doc struct {
			HookSpecificOutput struct {
				PermissionDecision string `json:"permissionDecision"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatalf("the 2a98f60 hook printed %q: %v", out, err)
		}
		switch d := doc.HookSpecificOutput.PermissionDecision; d {
		case "ask", "deny":
			v = d
		case "allow":
		default:
			t.Fatalf("the 2a98f60 hook decided %q", d)
		}
	}
	h.cache[key] = v
	return v
}

// compareFixture lays out a workspace root and an instance that is also a
// repository holding the tags v1.2.3 and vnext and the branches feat and
// main, so bare-name pushes resolve as the design's rows say.
func compareFixture(t *testing.T) PathEnv {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	inst := filepath.Join(root, compareInstance)
	home := filepath.Join(base, "home")
	const sha = "0123456789abcdef0123456789abcdef01234567\n"
	writeFile(t, filepath.Join(root, ".niwa", "workspace.toml"), "[workspace]\n")
	writeFile(t, filepath.Join(inst, ".claude", "settings.json"), "{}\n")
	writeFile(t, filepath.Join(inst, ".niwa", "authority.json"), "{}\n")
	writeFile(t, filepath.Join(inst, "repo", "main.go"), "package main\n")
	writeFile(t, filepath.Join(inst, ".git", "HEAD"), "ref: refs/heads/feat\n")
	for _, ref := range []string{"tags/v1.2.3", "tags/vnext", "heads/feat", "heads/main"} {
		writeFile(t, filepath.Join(inst, ".git", "refs", filepath.FromSlash(ref)), sha)
	}
	writeFile(t, filepath.Join(home, ".config", "niwa", "config.toml"), "\n")
	return PathEnv{WorkspaceRoot: root, Instance: inst, Home: home, Cwd: inst}
}

// newInput builds what the hook decides for a row: the classifier's
// operations with writes and refs resolved for a Bash command, the
// tool-server classifier's for an mcp__ tool, and gate-write for a
// file-editing tool aimed at a protected path.
func newInput(row compareRow, p Policy, env PathEnv) Input {
	in := Input{Instance: env.Instance}
	switch {
	case row.cmd != "":
		o := p.ShellopsOptions()
		o.Cwd = env.Cwd
		r := shellops.Classify(row.cmd, o)
		ws := append(append([]shellops.WriteTarget{}, r.Writes...), GlobWrites(r.Commands)...)
		in.Operations = append(append(append(in.Operations, r.Operations...), ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(row.cmd, r) }, env)...), ResolveRefs(r.Refs)...)
		in.Commands = r.Commands
	case strings.HasPrefix(row.tool, toolPrefix):
		in.Operations = ClassifyTool(row.tool, row.input, p)
	default:
		if fp, _ := row.input["file_path"].(string); ProtectedWrite(fp, env) {
			in.Operations = []shellops.Operation{{Kind: shellops.GateWrite}}
		}
	}
	return in
}

// payload is the PreToolUse payload the old hook reads.
func (r compareRow) payload(mode, cwd string) []byte {
	toolName, input := r.tool, r.input
	if r.cmd != "" {
		toolName, input = "Bash", map[string]any{"command": r.cmd}
	}
	b, err := json.Marshal(map[string]any{
		"session_id":      "s-compare",
		"hook_event_name": "PreToolUse",
		"tool_name":       toolName,
		"tool_input":      input,
		"permission_mode": mode,
		"cwd":             cwd,
	})
	if err != nil {
		panic(err)
	}
	return b
}

// TestNeverMorePermissiveThanDotNiwa2a98f60: AC 11 (R26). For every route
// in the design's payload tables, every session state, the exemption on and
// off and the permission modes bypassPermissions and default, the new
// verdict is at least as restrictive as the 2a98f60 hook's for the same
// payload from the same instance, except in the cases r26Exceptions names.
// The old hook is registered for Bash only, so it allows every tool-server
// and file-editing call; running it on those payloads shows that.
func TestNeverMorePermissiveThanDotNiwa2a98f60(t *testing.T) {
	tools := needTools(t)
	env := compareFixture(t)
	old := newOldHook(t, tools, env.Instance)

	// Controls: the old hook really runs and decides, so an allow from it
	// below is its verdict and not a hook that never ran.
	for _, c := range []struct {
		cmd    string
		exempt bool
		want   string
	}{
		{"gh pr merge 12 --squash", false, VerdictDeny},
		{"gh pr merge 12 --squash", true, VerdictNone},
		{"gh issue close 34", false, VerdictAsk},
		{"curl https://example.com", true, VerdictDeny},
		{"git status", false, VerdictNone},
	} {
		if got := old.verdict(t, compareRow{cmd: c.cmd}.payload("default", env.Cwd), c.exempt); got != c.want {
			t.Fatalf("control %q exempt=%s: the 2a98f60 hook gave %q, want %q", c.cmd, boolWord(c.exempt), got, c.want)
		}
	}

	floor := Floor()
	protected := Floor()
	protected.ProtectedBranches = []string{"main"}
	protected.Operations[shellops.ProtectedPush] = Deny

	used := map[string]bool{}
	cells, excepted := 0, 0
	for _, row := range compareRows {
		for _, exempt := range []bool{false, true} {
			for _, mode := range []Mode{"bypassPermissions", "default"} {
				oldV := old.verdict(t, row.payload(string(mode), env.Cwd), exempt)
				p := floor
				if row.protected {
					p = protected
				}
				p.ExemptInstances = nil
				if exempt {
					p.ExemptInstances = []string{compareInstance}
				}
				in := newInput(row, p, env)
				for _, st := range compareStates {
					cells++
					v := Decide(in, p, binder(st.binding("")), mode)
					if verdictRank(v.Verdict) >= verdictRank(oldV) {
						continue
					}
					label := row.key() + " | " + st.name + " | exempt=" + boolWord(exempt) + " | " + string(mode)
					covered := ""
					for _, e := range r26Exceptions {
						if !e.covers(row, st) {
							continue
						}
						if e.grantOnly {
							lacking := Decide(in, p, binder(bound(authority.Autonomous, "")), mode)
							if verdictRank(lacking.Verdict) < verdictRank(oldV) {
								continue
							}
						}
						covered = e.name
						break
					}
					if covered == "" {
						t.Errorf("%s: new verdict %q (rule %q, reason %q) is more permissive than 2a98f60's %q",
							label, v.Verdict, v.Rule, v.Reason, oldV)
						continue
					}
					used[covered] = true
					excepted++
					t.Logf("R26 %s: %s: %q under 2a98f60, %q now", covered, label, oldV, v.Verdict)
				}
			}
		}
	}
	for _, e := range r26Exceptions {
		if !used[e.name] {
			t.Errorf("r26Exceptions entry %q covers no cell; drop it so the set stays exact", e.name)
		}
	}
	t.Logf("%d rows, %d cells, %d covered by an R26 exception", len(compareRows), cells, excepted)
}

func boolWord(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
