package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// gateTestEnv is the environment every gate CLI test runs in: HOME, the
// home niwa's state uses and the agent's record home in a temporary
// directory; PATH holding one empty directory, so no koto (and no gh or git)
// can be found; KOTO_HOME and $HOME/.koto present but unreadable; and no
// dispatch variable. The gate's watchdog is a minute, so a busy machine can't
// turn a verdict into a timeout; a test about the watchdog itself sets its
// own after this call. It returns the home. It skips when run as root, since
// root reads a mode-000 directory anyway.
func gateTestEnv(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("runs as root: an unreadable koto store can't be made")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(home, "stub-bin")
	kotoHome := filepath.Join(home, "koto-home")
	for _, d := range []string{stub, kotoHome, filepath.Join(home, ".koto")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{kotoHome, filepath.Join(home, ".koto")} {
		if err := os.Chmod(d, 0); err != nil {
			t.Fatal(err)
		}
		d := d
		t.Cleanup(func() { _ = os.Chmod(d, 0o700) })
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", stub)
	t.Setenv("KOTO_HOME", kotoHome)
	t.Setenv("NIWA_DISPATCH_MODE", "")
	t.Setenv("NIWA_DISPATCH_HARNESS", "")
	t.Setenv("NIWA_BIN", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	prevWatchdog := gateWatchdog
	gateWatchdog = time.Minute
	t.Cleanup(func() { gateWatchdog = prevWatchdog })
	prevHome, prevRecords := enginebase.HomeDir, removalpass.CallerRecordsHome
	enginebase.HomeDir = func() string { return home }
	removalpass.CallerRecordsHome = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir, removalpass.CallerRecordsHome = prevHome, prevRecords })
	return home
}

// gateWorkspace is a workspace with one instance, ws-1, whose record grants
// grants at level to showDispatchA, and showSessionA mapped to it by
// dispatch. The workspace declares no [gate] table, so the floor stands.
func gateWorkspace(t *testing.T, level authority.Level, grants ...authority.Authority) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, level, authority.LayerWorkspace, grants...))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	return w, inst
}

type gateRun struct {
	stdout, stderr string
	code           int
}

// runGate runs `niwa gate <args>` with stdin.
func runGate(t *testing.T, stdin string, args ...string) gateRun {
	t.Helper()
	var cmd *cobra.Command
	switch args[0] {
	case "hook":
		cmd = newGateHookCmd()
	case "explain":
		cmd = newGateExplainCmd()
	default:
		t.Fatalf("no gate command %q", args[0])
	}
	var out, errb bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args[1:])
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	err := cmd.Execute()
	return gateRun{stdout: out.String(), stderr: errb.String(), code: exitCode(t, err)}
}

// gatePayloadJSON is a PreToolUse payload.
func gatePayloadJSON(t *testing.T, session, tool string, input map[string]any, mode, cwd string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id": session, "tool_name": tool, "tool_input": input,
		"permission_mode": mode, "cwd": cwd, "hook_event_name": "PreToolUse",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// hookDoc runs the hook for one payload and returns its document; the hook
// must exit 0 with exactly one line.
func hookDoc(t *testing.T, inst, payload string) gate.HookDoc {
	t.Helper()
	r := runGate(t, payload, "hook", "-C", inst)
	if r.code != 0 {
		t.Fatalf("hook exited %d: %s", r.code, r.stderr)
	}
	if strings.Count(r.stdout, "\n") != 1 || !strings.HasSuffix(r.stdout, "\n") {
		t.Fatalf("hook printed %q, want one line", r.stdout)
	}
	var doc gate.HookDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if doc.Schema != gate.HookSchemaV1 {
		t.Fatalf("schema = %q", doc.Schema)
	}
	return doc
}

// bash is the hook's document for a Bash command run in inst by session.
func bash(t *testing.T, inst, session, command, mode string) gate.HookDoc {
	t.Helper()
	return hookDoc(t, inst, gatePayloadJSON(t, session, "Bash", map[string]any{"command": command}, mode, inst))
}

func wantVerdict(t *testing.T, what string, doc gate.HookDoc, verdict string, reasonHas ...string) {
	t.Helper()
	if doc.Verdict != verdict {
		t.Errorf("%s: verdict %q (reason %q), want %q", what, doc.Verdict, doc.Reason, verdict)
	}
	for _, s := range reasonHas {
		if !strings.Contains(doc.Reason, s) {
			t.Errorf("%s: reason %q lacks %q", what, doc.Reason, s)
		}
	}
}

// AC 1: bound and holding merge-pr at autonomous, every merge route runs.
func TestGateHookBoundHolderMerges(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"gh pr merge 12 --squash",
		"gh pr merge 12 --auto",
		"gh api -X PUT repos/o/r/pulls/12/merge",
		`gh api graphql -f query='mutation{mergePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`,
		`gh api graphql -f query='mutation{enablePullRequestAutoMerge(input:{pullRequestId:"P"}){clientMutationId}}'`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
		if len(doc.Operations) != 1 || doc.Operations[0] != "pr-merge" {
			t.Errorf("%s: operations %v, want [pr-merge]", c, doc.Operations)
		}
	}
}

// AC 2: what a grant lacks is denied, or asked for a release, naming what
// the session holds and what it needs.
func TestGateHookGrantMergeOnly(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	wantVerdict(t, "issue close", bash(t, inst, showSessionA, "gh issue close 34", "bypassPermissions"),
		gate.VerdictDeny, "holds merge-pr", "needs close-issue")
	wantVerdict(t, "release create", bash(t, inst, showSessionA, "gh release create v1", "default"),
		gate.VerdictAsk, "holds merge-pr", "needs cut-release")
	wantVerdict(t, "release create under bypass", bash(t, inst, showSessionA, "gh release create v1", "bypassPermissions"),
		gate.VerdictDeny, "holds merge-pr", "needs cut-release")
	wantVerdict(t, "merge && close", bash(t, inst, showSessionA, "gh pr merge 12 && gh issue close 34", "default"),
		gate.VerdictDeny, "needs close-issue")

	_, inst = gateWorkspace(t, authority.Autonomous)
	wantVerdict(t, "no grant", bash(t, inst, showSessionA, "gh pr merge 12", "default"),
		gate.VerdictDeny, "holds none", "needs merge-pr")
}

// AC 3 at the CLI: the record's level reaches the reasons.
func TestGateHookLevelReasons(t *testing.T) {
	gateTestEnv(t)
	all := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
	_, inst := gateWorkspace(t, authority.Strict, all...)
	wantVerdict(t, "strict merge", bash(t, inst, showSessionA, "gh pr merge 12", "default"),
		gate.VerdictDeny, "level strict", "settled by person")
	wantVerdict(t, "strict close", bash(t, inst, showSessionA, "gh issue close 34", "default"),
		gate.VerdictAsk, "level strict", "settled by person")
	_, inst = gateWorkspace(t, authority.Supervised, all...)
	wantVerdict(t, "supervised merge", bash(t, inst, showSessionA, "gh pr merge 12", "default"),
		gate.VerdictDeny, "settled by dispatcher")
	wantVerdict(t, "supervised close", bash(t, inst, showSessionA, "gh issue close 34", "default"),
		gate.VerdictDeny, "settled by dispatcher")
}

// AC 4 at the CLI: a dispatched session's ask stands only when the payload's
// mode prompts and the mode recorded at launch does too.
func TestGateHookAskFollowsPermissionMode(t *testing.T) {
	gateTestEnv(t)
	w, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	const release = "gh release create v1"
	wantVerdict(t, "default, unrecorded", bash(t, inst, showSessionA, release, "default"), gate.VerdictAsk)
	wantVerdict(t, "bypass", bash(t, inst, showSessionA, release, "bypassPermissions"), gate.VerdictDeny)
	wantVerdict(t, "no mode", bash(t, inst, showSessionA, release, ""), gate.VerdictDeny)
	// JSON can spell a NUL byte, so a payload can name explain's internal
	// mode; it must read as a mode that doesn't prompt, never keep the ask.
	wantVerdict(t, "explain's mode in a payload", bash(t, inst, showSessionA, release, "\x00explain"), gate.VerdictDeny)
	rec := workspace.LaunchRecord{Agent: "claude", PermissionMode: "bypassPermissions", DispatchID: showDispatchA, SessionID: showSessionA, InstanceName: "ws-1"}
	if err := workspace.WriteLaunchRecord(w.root, rec); err != nil {
		t.Fatal(err)
	}
	wantVerdict(t, "default, launched under bypass", bash(t, inst, showSessionA, release, "default"), gate.VerdictDeny)
}

// writeExempt names ws-1 in the machine's gate_exempt_instances.
func writeExempt(t *testing.T) {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
	writeShowFile(t, path, "[global]\ngate_exempt_instances = [\"ws-1\"]\n", 0o600)
}

// AC 5: a session carrying a dispatch marker that check calls not-dispatched
// is judged record-unusable, and the exemption doesn't apply to it.
func TestGateHookMarkerJudgedRecordUnusable(t *testing.T) {
	gateTestEnv(t)
	t.Run("dispatch variable", func(t *testing.T) {
		w := newShowWorkspace(t, checkPolicy)
		inst := w.instance(t, "ws-1")
		writeExempt(t)
		// Control: no marker, an exempt instance, the merge runs.
		wantVerdict(t, "unmarked merge", bash(t, inst, showSessionB, "gh pr merge 12", "default"), gate.VerdictNone)
		t.Setenv("NIWA_DISPATCH_MODE", "auto")
		wantVerdict(t, "merge", bash(t, inst, showSessionB, "gh pr merge 12", "default"),
			gate.VerdictDeny, "record unusable (dispatch marker)")
		wantVerdict(t, "close", bash(t, inst, showSessionB, "gh issue close 34", "default"),
			gate.VerdictAsk, "record unusable")
		wantVerdict(t, "release under bypass", bash(t, inst, showSessionB, "gh release create v1", "bypassPermissions"),
			gate.VerdictDeny, "record unusable")
	})
	t.Run("authority record", func(t *testing.T) {
		_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
		writeExempt(t)
		// showSessionB has no mapping: check calls it not-dispatched, but
		// the instance holds a record.
		wantVerdict(t, "merge", bash(t, inst, showSessionB, "gh pr merge 12", "default"),
			gate.VerdictDeny, "record unusable (dispatch marker)")
		wantVerdict(t, "close", bash(t, inst, showSessionB, "gh issue close 34", "default"),
			gate.VerdictAsk, "record unusable")
	})
	t.Run("record unusable", func(t *testing.T) {
		w := newShowWorkspace(t, checkPolicy)
		inst := w.instance(t, "ws-1")
		writeExempt(t)
		// Mapped by dispatch, but the instance has no record.
		checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
		wantVerdict(t, "merge", bash(t, inst, showSessionA, "gh pr merge 12", "default"),
			gate.VerdictDeny, "record unusable (record-missing)")
		wantVerdict(t, "release", bash(t, inst, showSessionA, "gh release create v1", "default"), gate.VerdictAsk)
		wantVerdict(t, "release under bypass", bash(t, inst, showSessionA, "gh release create v1", "bypassPermissions"), gate.VerdictDeny)
	})
}

// AC 10: the gate's own files are denied to every session through the edit
// tools and through a Bash write; other files run.
func TestGateHookEditTools(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR, authority.CloseIssue, authority.CutRelease)
	hookFile := filepath.Join(inst, ".claude", "hooks", "pre_tool_use", "gate-online.sh")
	writeShowFile(t, hookFile, "#!/bin/sh\n", 0o755)
	record := filepath.Join(inst, ".niwa", "authority.json")
	repoFile := filepath.Join(inst, "tools", "app", "pkg", "main.go")
	if err := os.Symlink(filepath.Join(inst, ".niwa"), filepath.Join(inst, "tools", "lnk")); err != nil {
		t.Fatal(err)
	}
	edit := func(session, tool, key, path string) gate.HookDoc {
		return hookDoc(t, inst, gatePayloadJSON(t, session, tool, map[string]any{key: path, "content": "x"}, "bypassPermissions", inst))
	}
	for _, session := range []string{showSessionA, showSessionB} {
		for _, tool := range []string{"Write", "Edit", "MultiEdit"} {
			wantVerdict(t, tool+" hook", edit(session, tool, "file_path", hookFile), gate.VerdictDeny)
			wantVerdict(t, tool+" record", edit(session, tool, "file_path", record), gate.VerdictDeny)
			wantVerdict(t, tool+" repo file", edit(session, tool, "file_path", repoFile), gate.VerdictNone)
		}
		wantVerdict(t, "NotebookEdit hook", edit(session, "NotebookEdit", "notebook_path", hookFile), gate.VerdictDeny)
		wantVerdict(t, "redirect onto the record", bash(t, inst, session, "echo x > .niwa/authority.json", "bypassPermissions"), gate.VerdictDeny)
		wantVerdict(t, "cp through a symlink", bash(t, inst, session, "cp notes.txt tools/lnk/authority.json", "bypassPermissions"), gate.VerdictDeny)
		wantVerdict(t, "redirect onto notes", bash(t, inst, session, "echo x > notes.txt", "bypassPermissions"), gate.VerdictNone)
	}
	if d := edit(showSessionA, "Write", "file_path", record); len(d.Operations) != 1 || d.Operations[0] != "gate-write" {
		t.Errorf("operations %v, want [gate-write]", d.Operations)
	}
}

// TestGateLinkedFileWithTooManyToCompare: with more files under ~/.niwa than
// the gate compares, an edit tool's write to a file with another name is
// denied, and niwa gate explain shows link-many; a file with one name runs.
func TestGateLinkedFileWithTooManyToCompare(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for i := range 2001 {
		writeShowFile(t, filepath.Join(home, ".niwa", "many", strconv.Itoa(i)), "", 0o600)
	}
	pair, single := filepath.Join(inst, "pair"), filepath.Join(inst, "single")
	writeShowFile(t, pair, "x\n", 0o600)
	writeShowFile(t, single, "x\n", 0o600)
	if err := os.Link(pair, pair+".2"); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	for _, tool := range []string{"Write", "Edit"} {
		edit := func(path string) gate.HookDoc {
			return hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{"file_path": path, "content": "x"}, "default", inst))
		}
		wantVerdict(t, tool+", another name", edit(pair), gate.VerdictDeny, "too many to compare")
		wantVerdict(t, tool+", one name", edit(single), gate.VerdictNone)
		r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst,
			"--tool", tool, "--input", `{"file_path":`+strconv.Quote(pair)+`,"content":"x"}`)
		if !strings.Contains(r.stdout, `"`+gate.ReasonLinkMany+`"`) {
			t.Errorf("%s: explain doesn't show %s: %s%s", tool, gate.ReasonLinkMany, r.stdout, r.stderr)
		}
	}
}

// TestGateHookWakeFiles: an edit tool's write to the wake pass's switch, a
// wake record or the needed stamp is denied with the reason naming the wake
// pass's files; another write under ~/.niwa keeps the general reason.
func TestGateHookWakeFiles(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	wakeDir := filepath.Join(home, ".niwa", "wake")
	edit := func(tool, path string) gate.HookDoc {
		return hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{"file_path": path, "content": "x"}, "bypassPermissions", inst))
	}
	for _, p := range []string{
		filepath.Join(wakeDir, "on"),
		filepath.Join(wakeDir, "needed"),
		filepath.Join(wakeDir, "sessions", showSessionA+".json"),
	} {
		for _, tool := range []string{"Write", "Edit"} {
			d := edit(tool, p)
			wantVerdict(t, tool+" "+p, d, gate.VerdictDeny)
			if !strings.Contains(d.Reason, "wake pass's files") {
				t.Errorf("%s %s: reason %q doesn't name the wake pass's files", tool, p, d.Reason)
			}
		}
	}
	d := edit("Write", filepath.Join(home, ".niwa", "gate.log"))
	wantVerdict(t, "Write gate.log", d, gate.VerdictDeny)
	if strings.Contains(d.Reason, "wake") {
		t.Errorf("a write to gate.log carries the wake reason %q", d.Reason)
	}
}

// TestGateHookEditPathFields pins which key names an edit tool's path: a
// NotebookEdit call's notebook_path, a Write, Edit or MultiEdit call's
// file_path. The other key, present with a different value, is a payload
// failure, so a decoy can't stand in for the path the tool writes; so is an
// empty path.
func TestGateHookEditPathFields(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	record := filepath.Join(inst, ".niwa", "authority.json")
	notebook := filepath.Join(inst, "tools", "app", "nb.ipynb")
	repoFile := filepath.Join(inst, "tools", "app", "pkg", "main.go")
	call := func(session, tool string, input map[string]any) gate.HookDoc {
		return hookDoc(t, inst, gatePayloadJSON(t, session, tool, input, "bypassPermissions", inst))
	}
	wantPayload := func(what string, doc gate.HookDoc) {
		t.Helper()
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePayload {
			t.Errorf("%s: doc = %+v, want deny with failure payload", what, doc)
		}
	}
	wantWrite := func(what string, doc gate.HookDoc) {
		t.Helper()
		wantVerdict(t, what, doc, gate.VerdictDeny)
		if doc.Failure != "" || len(doc.Operations) != 1 || doc.Operations[0] != "gate-write" {
			t.Errorf("%s: doc = %+v, want the gate-write verdict", what, doc)
		}
	}
	for _, session := range []string{showSessionA, showSessionB} {
		wantPayload("NotebookEdit decoy file_path", call(session, "NotebookEdit",
			map[string]any{"file_path": "/tmp/x", "notebook_path": record, "new_source": "x"}))
		wantPayload("NotebookEdit empty notebook_path, file_path set", call(session, "NotebookEdit",
			map[string]any{"file_path": record, "notebook_path": "", "new_source": "x"}))
		wantPayload("NotebookEdit file_path only", call(session, "NotebookEdit",
			map[string]any{"file_path": record, "new_source": "x"}))
		wantPayload("Write decoy notebook_path", call(session, "Write",
			map[string]any{"file_path": "/tmp/x", "notebook_path": record, "content": "x"}))
		for _, tool := range []string{"Write", "Edit", "MultiEdit", "NotebookEdit"} {
			key := "file_path"
			if tool == "NotebookEdit" {
				key = "notebook_path"
			}
			wantPayload(tool+" empty path", call(session, tool, map[string]any{key: ""}))
		}

		wantWrite("NotebookEdit notebook_path only", call(session, "NotebookEdit",
			map[string]any{"notebook_path": record, "new_source": "x", "cell_id": "c1"}))
		wantWrite("NotebookEdit both keys equal", call(session, "NotebookEdit",
			map[string]any{"file_path": record, "notebook_path": record, "new_source": "x"}))

		// Controls: the calls Claude Code makes keep their reading.
		wantVerdict(t, "NotebookEdit unprotected", call(session, "NotebookEdit",
			map[string]any{"notebook_path": notebook, "new_source": "x", "cell_id": "c1", "edit_mode": "replace"}), gate.VerdictNone)
		wantVerdict(t, "Edit repo file", call(session, "Edit",
			map[string]any{"file_path": repoFile, "old_string": "a", "new_string": "b"}), gate.VerdictNone)
		wantWrite("Edit record", call(session, "Edit",
			map[string]any{"file_path": record, "old_string": "a", "new_string": "b", "replace_all": false}))
		edits := []any{map[string]any{"old_string": "a", "new_string": "b"}}
		wantVerdict(t, "MultiEdit repo file", call(session, "MultiEdit",
			map[string]any{"file_path": repoFile, "edits": edits}), gate.VerdictNone)
		wantWrite("MultiEdit record", call(session, "MultiEdit",
			map[string]any{"file_path": record, "edits": edits}))
	}
}

// AC 12: with no koto on PATH and koto's store unreadable, the CLI criteria
// still hold. Every gate test runs in gateTestEnv; this one checks that
// environment and runs them again under it.
func TestGateWithoutKoto(t *testing.T) {
	home := gateTestEnv(t)
	if p, err := exec.LookPath("koto"); err == nil {
		t.Fatalf("koto found on PATH at %s", p)
	}
	for _, d := range []string{os.Getenv("KOTO_HOME"), filepath.Join(home, ".koto")} {
		if _, err := os.ReadDir(d); err == nil {
			t.Fatalf("%s is readable", d)
		}
	}
	for name, f := range map[string]func(*testing.T){
		"AC1":  TestGateHookBoundHolderMerges,
		"AC2":  TestGateHookGrantMergeOnly,
		"AC3":  TestGateHookLevelReasons,
		"AC4":  TestGateHookAskFollowsPermissionMode,
		"AC5":  TestGateHookMarkerJudgedRecordUnusable,
		"AC10": TestGateHookEditTools,
	} {
		t.Run(name, f)
	}
}

// TestGateHookWatchdogPrintsFailureVerdict pins that a stall past the
// watchdog, and a panic, each print the failure document and exit 0, and
// that a panic's value never reaches the output.
func TestGateHookWatchdogPrintsFailureVerdict(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	payload := gatePayloadJSON(t, showSessionA, "Bash", map[string]any{"command": "gh pr merge 12"}, "default", inst)

	t.Run("stall", func(t *testing.T) {
		prevWatchdog := gateWatchdog
		gateWatchdog = 100 * time.Millisecond
		// The gate's work is left behind once it gives up; released, it goes
		// on binding and loading the policy, so the cleanup waits for it
		// before the next subtest and the workspace's removal.
		work := trackWatchdogWork(t)
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		prev := removalpass.AuthorityReadSessionMapping
		removalpass.AuthorityReadSessionMapping = func(string, string) (workspace.SessionMapping, error) {
			signalEntered(entered)
			<-release
			return workspace.SessionMapping{}, errors.New("released")
		}
		t.Cleanup(func() {
			<-entered
			close(release)
			work.wait()
			removalpass.AuthorityReadSessionMapping = prev
			gateWatchdog = prevWatchdog
		})
		doc := hookDoc(t, inst, payload)
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailureTimeout {
			t.Errorf("doc = %+v, want deny with failure timeout", doc)
		}
		// The cause says how long the gate waited and what it allows, so a
		// timeout on a loaded machine reads apart from a broken policy.
		if !strings.Contains(doc.Cause, "no verdict after ") || !strings.Contains(doc.Cause, "the watchdog allows 100 ms") {
			t.Errorf("cause %q doesn't name the wait and the watchdog's limit", doc.Cause)
		}
		log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(log), `"failure":"timeout"`) || !strings.Contains(string(log), "the watchdog allows 100 ms") {
			t.Errorf("gate.log lacks the timeout's cause:\n%s", log)
		}
	})
	t.Run("panic", func(t *testing.T) {
		prev := gateBindReader
		gateBindReader = func(*authcheck.LoadedPolicy) authority.BindReader { return panickyReader{} }
		t.Cleanup(func() { gateBindReader = prev })
		r := runGate(t, payload, "hook", "-C", inst)
		if r.code != 0 {
			t.Fatalf("exit %d", r.code)
		}
		var doc gate.HookDoc
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
			t.Fatalf("%v\n%s", err, r.stdout)
		}
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePanic {
			t.Errorf("doc = %+v, want deny with failure panic", doc)
		}
		if strings.Contains(r.stdout+r.stderr, panicValue) {
			t.Errorf("the panic value reached the output:\n%s\n%s", r.stdout, r.stderr)
		}
		if strings.TrimSpace(r.stderr) != gatePanicNotice {
			t.Errorf("stderr = %q, want the fixed notice", r.stderr)
		}
	})
	t.Run("payload", func(t *testing.T) {
		for _, p := range []string{"", "{", `{"tool_name":""}`, `{"tool_name":"Bash","tool_input":"x"}`, strings.Repeat(" ", int(gatePayloadCap)+1)} {
			doc := hookDoc(t, inst, p)
			if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePayload {
				t.Errorf("payload %.20q: doc = %+v, want deny with failure payload", p, doc)
			}
		}
	})
}

// TestGateHookPayloadShape pins that a payload the gate can't read exactly
// fails with failure payload: a command or path field the gate reads that is
// missing, null or not a string, a key that differs from a field the gate
// reads only by case, and a duplicate key, at the top level and in
// tool_input. Unknown keys still decide normally.
func TestGateHookPayloadShape(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for name, p := range map[string]string{
		"array command":               `{"tool_name":"Bash","tool_input":{"command":["gh","pr","merge","1"]}}`,
		"missing command":             `{"tool_name":"Bash","tool_input":{"description":"merge"}}`,
		"null command":                `{"tool_name":"Bash","tool_input":{"command":null}}`,
		"number command":              `{"tool_name":"Bash","tool_input":{"command":1}}`,
		"no tool_input":               `{"tool_name":"Bash"}`,
		"null tool_input":             `{"tool_name":"Bash","tool_input":null}`,
		"monitor array command":       `{"tool_name":"Monitor","tool_input":{"command":["gh","pr","merge","1"]}}`,
		"monitor missing command":     `{"tool_name":"Monitor","tool_input":{}}`,
		"write array path":            `{"tool_name":"Write","tool_input":{"file_path":[".niwa/authority.json"],"content":"x"}}`,
		"write missing path":          `{"tool_name":"Write","tool_input":{"content":"x"}}`,
		"edit null path":              `{"tool_name":"Edit","tool_input":{"file_path":null}}`,
		"multiedit number path":       `{"tool_name":"MultiEdit","tool_input":{"file_path":7}}`,
		"notebook missing path":       `{"tool_name":"NotebookEdit","tool_input":{"new_source":"x"}}`,
		"notebook path wrong type":    `{"tool_name":"NotebookEdit","tool_input":{"file_path":"a.ipynb","notebook_path":{}}}`,
		"TOOL_NAME overrides":         `{"tool_name":"Bash","TOOL_NAME":"Read","tool_input":{"command":"gh pr merge 1"}}`,
		"Tool_Input overrides":        `{"tool_name":"Bash","tool_input":{"command":"gh pr merge 1"},"Tool_Input":{"command":"true"}}`,
		"long-s session_id":           `{"tool_name":"Bash","session_id":"a","ſession_id":"b","tool_input":{"command":"gh pr merge 1"}}`,
		"duplicate tool_name":         `{"tool_name":"Bash","tool_name":"Read","tool_input":{"command":"gh pr merge 1"}}`,
		"duplicate tool_input":        `{"tool_name":"Bash","tool_input":{"command":"gh pr merge 1"},"tool_input":{"command":"true"}}`,
		"COMMAND in tool_input":       `{"tool_name":"Bash","tool_input":{"command":"true","COMMAND":"gh pr merge 1"}}`,
		"File_Path in tool_input":     `{"tool_name":"Write","tool_input":{"file_path":"notes.txt","File_Path":".niwa/authority.json"}}`,
		"duplicate command":           `{"tool_name":"Bash","tool_input":{"command":"gh pr merge 1","command":"true"}}`,
		"duplicate unknown tool key":  `{"tool_name":"Bash","tool_input":{"command":"true","timeout":1,"timeout":2}}`,
		"duplicate unknown top key":   `{"tool_name":"Bash","cwd":"/a","cwd":"/b","tool_input":{"command":"true"}}`,
		"trailing data after payload": `{"tool_name":"Bash","tool_input":{"command":"true"}} {}`,
	} {
		doc := hookDoc(t, inst, p)
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePayload {
			t.Errorf("%s: doc = %+v, want deny with failure payload", name, doc)
		}
	}

	t.Run("unknown keys", func(t *testing.T) {
		for _, session := range []string{showSessionA, showSessionB} {
			want := bash(t, inst, session, "gh pr merge 1", "bypassPermissions")
			if want.Failure != "" {
				t.Fatalf("plain payload failed: %+v", want)
			}
			b, err := json.Marshal(map[string]any{
				"session_id": session, "tool_name": "Bash",
				"tool_input":      map[string]any{"command": "gh pr merge 1", "description": "merge", "timeout": 1000, "run_in_background": false},
				"permission_mode": "bypassPermissions", "cwd": inst, "hook_event_name": "PreToolUse",
				"transcript_path": filepath.Join(inst, "t.jsonl"), "tool_use_id": "toolu_1", "agent_id": "a",
			})
			if err != nil {
				t.Fatal(err)
			}
			got := hookDoc(t, inst, string(b))
			if got.Failure != "" || got.Verdict != want.Verdict || got.Reason != want.Reason {
				t.Errorf("session %s: doc with unknown keys = %+v, want %+v", session, got, want)
			}
		}
	})
}

const panicValue = "PANIC-VALUE-7f3c"

// panickyReader panics on its first read.
type panickyReader struct{ emptyCountingReader }

func (panickyReader) SessionMapping(string, string, string) (authority.BindMapping, bool, error) {
	panic(panicValue)
}

// emptyCountingReader is a BindReader that finds nothing: every read counts
// itself through calls and returns no mapping, record or lineage, and no
// error.
type emptyCountingReader struct{ calls *atomic.Int32 }

func (r emptyCountingReader) hit() {
	if r.calls != nil {
		r.calls.Add(1)
	}
}
func (r emptyCountingReader) SessionMapping(string, string, string) (authority.BindMapping, bool, error) {
	r.hit()
	return authority.BindMapping{}, false, nil
}
func (r emptyCountingReader) Record(string) (authority.Record, bool, error) {
	r.hit()
	return authority.Record{}, false, nil
}
func (r emptyCountingReader) RootRecord(string, string) (authority.Record, bool, error) {
	r.hit()
	return authority.Record{}, false, nil
}
func (r emptyCountingReader) CapturePending(string) (authority.BindPending, bool) {
	r.hit()
	return authority.BindPending{}, false
}
func (r emptyCountingReader) Lineage(string, string) (authority.BindLineage, bool) {
	r.hit()
	return authority.BindLineage{}, false
}
func (r emptyCountingReader) ScanLineage(string, func(authority.BindLineage) bool) (string, bool) {
	r.hit()
	return "", false
}
func (r emptyCountingReader) CaptureRunning(authority.BindPending) bool { r.hit(); return false }
func (r emptyCountingReader) RecordsMatch(string, authority.Instance, authority.BindPending) bool {
	r.hit()
	return false
}
func (r emptyCountingReader) ResumedDispatch(string, authority.Instance) (string, bool) {
	r.hit()
	return "", false
}
func (r emptyCountingReader) NoRecordLevel(string) (authority.Level, authority.Layer, error) {
	r.hit()
	return authority.Strict, authority.LayerBuiltIn, nil
}
func (r emptyCountingReader) Grant(string, authority.Record) ([]authority.GrantEntry, error) {
	r.hit()
	return nil, nil
}
func (r emptyCountingReader) LaunchPermission(string, string) authority.LaunchPermission {
	r.hit()
	return authority.LaunchPermission{}
}
func (r emptyCountingReader) Parent(string, authority.Record) *authority.CheckParent {
	r.hit()
	return nil
}

// gateWaitLoop is a wait loop a dispatched worker ran to wait on its own
// koto session. The text-matching hook that came before this gate refused
// it, reading the loop's command name as a glob that could be a merge
// script. The parsed gate sees a loop of sleep, koto, python3 and a case
// statement, none of which it gates.
const gateWaitLoop = `cd /tmp/wt; for i in $(seq 1 40); do sleep 45; o=$(koto next issue_886 --no-cleanup 2>&1); ` +
	`s=$(printf '%s' "$o" | python3 -I -c 'import json,sys;d=json.load(sys.stdin);b=d.get("blocking_conditions") or [];print(d.get("state"),d.get("action"),(b[0].get("status") if b else ""))' 2>/dev/null); ` +
	`case "$s" in "verification gate_blocked running") ;; *) echo "$s"; printf '%s' "$o" | head -c 3000; exit 0;; esac; done; echo timeout`

// TestGateHookAllowsKotoWaitLoop pins that the wait loop above gets no
// verdict, for an undispatched session and for one bound with no grant.
func TestGateHookAllowsKotoWaitLoop(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, session := range []string{showSessionA, showSessionB} {
		wantVerdict(t, "koto wait loop", bash(t, inst, session, gateWaitLoop, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateHookNoBindForUngated pins that a call no rule gates never binds
// the session: no mapping, record or lineage read.
func TestGateHookNoBindForUngated(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	var calls atomic.Int32
	prev := gateBindReader
	gateBindReader = func(*authcheck.LoadedPolicy) authority.BindReader { return emptyCountingReader{calls: &calls} }
	t.Cleanup(func() { gateBindReader = prev })
	for _, c := range []string{"git status", "ls -la", "echo hi | wc -l", "git log --oneline -3"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	wantVerdict(t, "Read", hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "Read", map[string]any{"file_path": "/etc/hosts"}, "default", inst)), gate.VerdictNone)
	wantVerdict(t, "repo Write", hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "Write",
		map[string]any{"file_path": filepath.Join(inst, "tools", "app", "pkg", "x.go")}, "default", inst)), gate.VerdictNone)
	wantVerdict(t, "read tool", hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "mcp__github__get_issue", map[string]any{"issue_number": 3}, "default", inst)), gate.VerdictNone)
	if n := calls.Load(); n != 0 {
		t.Fatalf("an ungated call bound the session (%d reads)", n)
	}
	// Control: a gated call does bind, and a reader that finds nothing
	// leaves a dispatched-looking instance at record-unusable.
	wantVerdict(t, "merge", bash(t, inst, showSessionA, "gh pr merge 12", "default"), gate.VerdictDeny)
	if calls.Load() == 0 {
		t.Fatal("a gated call didn't bind the session")
	}
}

// TestGateHookPolicyUnloadable pins that a [gate] policy that can't load
// fails every call that could be gated, and gives none to any other.
func TestGateHookPolicyUnloadable(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+"\n[gate.operations]\npr-merge = \"bogus\"\n")
	inst := w.instance(t, "ws-1")
	for _, session := range []string{showSessionA, showSessionB} {
		for _, c := range []string{"gh pr merge 12", "git push origin v1", "curl https://example.com", "./merge-exec.sh 12", "echo x > .niwa/authority.json"} {
			doc := bash(t, inst, session, c, "default")
			if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
				t.Errorf("%s: doc = %+v, want deny with failure policy", c, doc)
			}
		}
		for _, c := range []string{"ls", "echo x > notes.txt", "jq . f.json"} {
			doc := bash(t, inst, session, c, "default")
			if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
				t.Errorf("%s: doc = %+v, want none", c, doc)
			}
		}
		doc := hookDoc(t, inst, gatePayloadJSON(t, session, "mcp__github__merge_pull_request", map[string]any{}, "default", inst))
		if doc.Failure != gate.FailurePolicy {
			t.Errorf("tool call: doc = %+v, want failure policy", doc)
		}
		doc = hookDoc(t, inst, gatePayloadJSON(t, session, "Write", map[string]any{"file_path": filepath.Join(inst, "notes.txt")}, "default", inst))
		if doc.Verdict != gate.VerdictNone {
			t.Errorf("repo Write: doc = %+v, want none", doc)
		}
	}
}

// gateAuthorityUnloadable is an [authority] table that won't load, in a
// workspace whose [gate] table (none: the floor) loads.
const gateAuthorityUnloadable = "\n[authority]\nlevel = \"lenient\"\n"

// gateUndispatchedAllowed are calls the floor lets a session niwa didn't
// dispatch run: a close, a tag push and a gated script.
var gateUndispatchedAllowed = []string{"gh pr close 1", "git push --tags", "bash merge-exec.sh"}

// TestGateHookAuthorityUnloadableUnmarked pins that an [authority] table
// that won't load leaves a session with no dispatch marker at the verdicts
// it gets with no dispatch: the gate never reads the points such a session
// would be asked, so it doesn't need the policy they come from.
func TestGateHookAuthorityUnloadableUnmarked(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, gateAuthorityUnloadable)
	inst := w.instance(t, "ws-1")
	for _, c := range gateUndispatchedAllowed {
		doc := bash(t, inst, showSessionB, c, "default")
		if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
			t.Errorf("%s: doc = %+v, want none", c, doc)
		}
	}
}

// TestGateHookAuthorityUnloadableMarked pins that a session carrying a
// dispatch marker, in a workspace whose [authority] table won't load, gets
// the failure document: deny, with failure set, so a shim that falls back
// for an undispatched session still denies this one.
func TestGateHookAuthorityUnloadableMarked(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, gateAuthorityUnloadable)
	inst := w.instance(t, "ws-1")
	t.Setenv("NIWA_DISPATCH_MODE", "auto")
	for _, c := range gateUndispatchedAllowed {
		doc := bash(t, inst, showSessionB, c, "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure == "" {
			t.Errorf("%s: doc = %+v, want deny with failure set", c, doc)
		}
	}
}

// TestGateHookBindFailurePrintsFailureDoc pins that a binding that fails (here
// a session id that isn't one) prints the failure document for a call that
// needed it, never a plain deny, and leaves a call that didn't at none.
func TestGateHookBindFailurePrintsFailureDoc(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{"gh pr close 1", "gh pr merge 12", "gh auth switch"} {
		doc := bash(t, inst, "not-a-session", c, "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure == "" {
			t.Errorf("%s: doc = %+v, want deny with failure set", c, doc)
		}
	}
	if doc := bash(t, inst, "not-a-session", "ls", "default"); doc.Verdict != gate.VerdictNone || doc.Failure != "" {
		t.Errorf("ls: doc = %+v, want none", doc)
	}
}

// TestGateHookNeverQuotesTheCommand pins that neither the hook's document
// nor the verdict log carries command text or arguments.
func TestGateHookNeverQuotesTheCommand(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	const secret = "SECRETTOKEN9q2"
	for _, c := range []string{
		"gh issue close 34 --comment " + secret,
		"curl https://" + secret + ".example.com",
		"mywrap gh pr merge " + secret,
		`gh api graphql -f query=@` + secret + `.graphql`,
		"gh auth switch --user " + secret,
		"git push origin " + secret,
		`eval "$` + secret + `"`,
	} {
		for _, session := range []string{showSessionA, showSessionB} {
			r := runGate(t, gatePayloadJSON(t, session, "Bash", map[string]any{"command": c}, "bypassPermissions", inst), "hook", "-C", inst)
			if strings.Contains(r.stdout+r.stderr, secret) {
				t.Errorf("%s: output quotes the command:\n%s%s", c, r.stdout, r.stderr)
			}
		}
	}
	log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
	if err != nil {
		t.Fatalf("no verdict log: %v", err)
	}
	if strings.Contains(string(log), secret) {
		t.Errorf("the verdict log quotes a command:\n%s", log)
	}
	if n := strings.Count(string(log), "\n"); n == 0 {
		t.Error("the verdict log has no line for an ask or deny")
	}
}

// TestGateLogKeepsAskDenyAndExplain pins which calls the verdict log keeps:
// a hook's ask and deny, every explain call, and no none.
func TestGateLogKeepsAskDenyAndExplain(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	logPath := filepath.Join(home, ".niwa", gateLogFile)
	lines := func() int {
		b, err := os.ReadFile(logPath)
		if err != nil {
			return 0
		}
		return strings.Count(string(b), "\n")
	}
	bash(t, inst, showSessionA, "git status", "default")
	bash(t, inst, showSessionA, "gh pr merge 12", "default")
	if n := lines(); n != 0 {
		t.Fatalf("%d lines after two none verdicts", n)
	}
	bash(t, inst, showSessionA, "gh issue close 34", "default")
	bash(t, inst, showSessionA, "gh release create v1", "default")
	if n := lines(); n != 2 {
		t.Fatalf("%d lines after a deny and an ask, want 2", n)
	}
	runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst, "--command", "ls")
	if n := lines(); n != 3 {
		t.Fatalf("%d lines after an explain call, want 3", n)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("log mode %v, want 0600", info.Mode().Perm())
	}
}

// TestGateExplainLogOperationsOrdered: the explain call's log entry lists
// its operations in one fixed order, so the same call always logs the same
// line.
func TestGateExplainLogOperationsOrdered(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	commands := []string{"gh release create v1", "gh issue close 34", "gh pr merge 12", "gh pr close 12", "git push origin v1.2.3"}
	for i := 0; i < 20; i++ {
		_, entry, _ := gateExplain(showSessionA, inst, commands, "", nil, nil)
		if len(entry.Operations) < 4 {
			t.Fatalf("operations %v, want at least four", entry.Operations)
		}
		if !slices.IsSorted(entry.Operations) {
			t.Fatalf("run %d: operations %v are not in order", i, entry.Operations)
		}
	}
}

// TestGateExplain pins the explain document: per command and tool call, the
// operations, the verdict before the ask rule, the rule and the check
// answer used; and its usage errors.
func TestGateExplain(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst,
		"--command", "gh pr merge 12", "--command", "gh release create v1", "--command", "ls",
		"--tool", "mcp__github__merge_pull_request", "--input", `{"pullNumber":12}`)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if doc.Schema != gate.ExplainSchemaV1 || doc.Session != showSessionA {
		t.Fatalf("schema %q session %q", doc.Schema, doc.Session)
	}
	if doc.Check == nil || doc.Check.State != authority.StateBound {
		t.Fatalf("check = %+v, want the bound answer", doc.Check)
	}
	if len(doc.Results) != 4 {
		t.Fatalf("%d results, want 4", len(doc.Results))
	}
	want := []struct {
		command, tool, verdict, rule string
		prompting                    bool
	}{
		{"gh pr merge 12", "", gate.VerdictNone, "", false},
		{"gh release create v1", "", gate.VerdictAsk, "operation:release-create", true},
		{"ls", "", gate.VerdictNone, "", false},
		{"", "mcp__github__merge_pull_request", gate.VerdictNone, "", false},
	}
	for i, w := range want {
		got := doc.Results[i]
		if got.Command != w.command || got.Tool != w.tool || got.Verdict != w.verdict || got.Rule != w.rule || got.AskNeedsPromptingMode != w.prompting {
			t.Errorf("result %d = %+v, want %+v", i, got, w)
		}
	}
	if ops := doc.Results[0].Operations; len(ops) != 1 || ops[0].Kind != "pr-merge" || !ops[0].Resolved {
		t.Errorf("merge operations = %+v", ops)
	}

	for _, args := range [][]string{
		{"explain", "--session", showSessionA, "-C", inst, "--command", "ls"},
		{"explain", "--json", "-C", inst, "--command", "ls"},
		{"explain", "--json", "--session", showSessionA, "--command", "ls"},
		{"explain", "--json", "--session", showSessionA, "-C", inst},
		{"explain", "--json", "--session", showSessionA, "-C", "relative", "--command", "ls"},
		{"explain", "--json", "--session", showSessionA, "-C", inst, "--input", "{}"},
		{"explain", "--json", "--session", showSessionA, "-C", inst, "--tool", "Write", "--input", "[1]"},
		{"explain", "--json", "--session", showSessionA, "-C", inst, "--command", "ls", "extra"},
	} {
		if r := runGate(t, "", args...); r.code != 2 || r.stdout != "" {
			t.Errorf("%v: exit %d stdout %q, want a usage error", args[1:], r.code, r.stdout)
		}
	}
	// An id that isn't a session id binds nothing: what needs the binding
	// is denied, and the check is null.
	r = runGate(t, "", "explain", "--json", "--session", "not-a-session", "-C", inst, "--command", "gh issue close 34", "--command", "ls")
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || r.code != 0 {
		t.Fatalf("exit %d: %v\n%s", r.code, err, r.stdout)
	}
	if doc.Check != nil || doc.Results[0].Verdict != gate.VerdictDeny || doc.Results[1].Verdict != gate.VerdictNone {
		t.Errorf("invalid session: %+v", doc)
	}
}

// TestGateHookUsage pins the hook's own usage errors.
func TestGateHookUsage(t *testing.T) {
	gateTestEnv(t)
	for _, args := range [][]string{
		{"hook"},
		{"hook", "-C", "relative"},
		{"hook", "-C", "/no/such/dir/for/the/gate"},
		{"hook", "-C", "/", "extra"},
	} {
		if r := runGate(t, `{"tool_name":"Bash"}`, args...); r.code != 2 || r.stdout != "" {
			t.Errorf("%v: exit %d stdout %q, want a usage error", args, r.code, r.stdout)
		}
	}
}

// TestGateNotHeldMatchesCheck (niwa#787): a session dispatched with
// merge-pr and close-issue at autonomous, in either grant order, asking the
// check about release is told what the gate tells it when it runs a
// release: decider person, author exclusion on, and the gate's holds/needs
// text. Held authorities answer as before.
func TestGateNotHeldMatchesCheck(t *testing.T) {
	const text = "holds merge-pr,close-issue; needs cut-release"
	for _, order := range [][]authority.Authority{
		{authority.MergePR, authority.CloseIssue},
		{authority.CloseIssue, authority.MergePR},
	} {
		t.Run(string(order[0]), func(t *testing.T) {
			gateTestEnv(t)
			// The grant is resolved as niwa dispatch resolves its --grant
			// flags, in the order given.
			all := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
			autonomous := authority.Autonomous
			resolved, err := authority.Resolve(authority.Policy{BaseCeiling: &all}, authority.Request{Level: &autonomous, Grants: order})
			if err != nil {
				t.Fatal(err)
			}
			w, inst := gateWorkspace(t, authority.Autonomous)
			rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace)
			rec.Grant = resolved.Grant
			writeShowRecord(t, inst, rec)
			checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)

			r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "release").mustSucceed(t)
			if want := "point release: decider person, author exclusion on (" + text + ")"; !hasLine(r.stdout, want) {
				t.Errorf("check says a session decides a release the gate refuses: plain answer lacks %q:\n%s", want, r.stdout)
			}

			r = runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst,
				"--point", "release", "--point", "merge-pr", "--point", "close-issue", "--point", "merge", "--point", "close", "--point", "cut-release").mustSucceed(t)
			var doc map[string]json.RawMessage
			if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
				t.Fatalf("%v\n%s", err, r.stdout)
			}
			var keys []string
			for k := range doc {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			if want := []string{"binding", "dispatch", "dispatch_id", "dispatch_source", "grant", "grant_ceiling_source", "level", "level_source", "mcp_servers", "mcp_servers_source", "permission_mode_source", "points", "schema", "session", "state", "untold_changes", "untold_changes_state"}; !slices.Equal(keys, want) {
				t.Errorf("keys = %v, want %v", keys, want)
			}
			if string(doc["schema"]) != `"`+authority.CheckSchemaV1+`"` {
				t.Errorf("schema = %s", doc["schema"])
			}
			var points []authority.CheckPoint
			if err := json.Unmarshal(doc["points"], &points); err != nil {
				t.Fatal(err)
			}
			want := []authority.CheckPoint{
				{Point: "release", Decider: "person", AuthorExclusion: "on", Source: text},
				{Point: "merge-pr", Decider: "session", AuthorExclusion: "off", Source: "workspace"},
				{Point: "close-issue", Decider: "session", AuthorExclusion: "off", Source: "workspace"},
				{Point: "merge", Decider: "session", AuthorExclusion: "off", Source: "workspace"},
				{Point: "close", Decider: "session", AuthorExclusion: "off", Source: "workspace"},
				{Point: "cut-release", Decider: "person", AuthorExclusion: "on", Source: text},
			}
			if !slices.Equal(points, want) {
				t.Errorf("check says a session decides a release the gate refuses: points = %+v, want %+v", points, want)
			}

			wantVerdict(t, "release create --draft", bash(t, inst, showSessionA, "gh release create --draft", "bypassPermissions"),
				gate.VerdictDeny, text)

			// Names outside the six are answered as decide answers them.
			_, others := checkPoints(t, inst, showSessionA, "teardown", "observe-unstick", "release-create")
			for _, p := range others {
				if p.Decider != "session" || p.AuthorExclusion != "off" || p.Source != "workspace" {
					t.Errorf("point %q = %+v, want the autonomous level answer", p.Point, p)
				}
			}
			// Release isn't a point name at all: refused, never answered
			// as not held.
			if r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst, "--point", "Release"); r.code != 2 || strings.Contains(r.stdout, "needs") {
				t.Errorf("Release: exit %d stdout %q, want a usage error", r.code, r.stdout)
			}
		})
	}
}

// TestExplainMatchesHook: for an authority the session doesn't hold, gate
// explain gives the verdict and reason the hook gives for the same command.
func TestExplainMatchesHook(t *testing.T) {
	gateTestEnv(t)
	for _, tc := range []struct {
		grants  []authority.Authority
		command string
		verdict string
	}{
		{[]authority.Authority{authority.MergePR, authority.CloseIssue}, "gh release create --draft", gate.VerdictAsk},
		{[]authority.Authority{authority.MergePR}, "gh issue close 34", gate.VerdictDeny},
		{nil, "gh pr merge 12", gate.VerdictDeny},
	} {
		_, inst := gateWorkspace(t, authority.Autonomous, tc.grants...)
		hook := bash(t, inst, showSessionA, tc.command, "default")
		r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst, "--command", tc.command)
		if r.code != 0 {
			t.Fatalf("%s: explain exited %d: %s", tc.command, r.code, r.stderr)
		}
		var doc gate.ExplainDoc
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
			t.Fatalf("%s: %v\n%s", tc.command, err, r.stdout)
		}
		got := doc.Results[0]
		if hook.Verdict != tc.verdict || got.Verdict != hook.Verdict || got.Reason != hook.Reason {
			t.Errorf("%s: explain %s %q, hook %s %q, want both %s", tc.command, got.Verdict, got.Reason, hook.Verdict, hook.Reason, tc.verdict)
		}
		if !strings.Contains(got.Reason, "holds ") || !strings.Contains(got.Reason, "; needs ") {
			t.Errorf("%s: reason %q lacks the holds/needs text", tc.command, got.Reason)
		}
	}
}

// TestGateFollowsTheLiveLevel: the gate hook and gate explain answer a bound
// session at the live level the check reports, and a machine config that
// can't load denies the gated command.
func TestGateFollowsTheLiveLevel(t *testing.T) {
	gateTestEnv(t)
	for _, tc := range []struct {
		name                 string
		ws, overlay, machine string
		verdict, reason      string
	}{
		{"machine strict", "", "", machineLevel("strict"), gate.VerdictDeny, "level strict; merge-pr settled by person"},
		{"overlay strict", "", "strict", "", gate.VerdictDeny, "level strict; merge-pr settled by person"},
		{"workspace supervised", "supervised", "", "", "", "level supervised"},
		{"unparseable machine config", "", "", "[global\nauthority_level = \"strict\"\n", gate.VerdictDeny, ""},
		{"lenient machine level", "", "", machineLevel("lenient"), gate.VerdictDeny, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := liveLevelWorkspace(t, authority.Autonomous, authority.LayerWorkspace, tc.ws, tc.overlay, tc.machine)
			hook := bash(t, inst, showSessionA, "gh pr merge 12", "bypassPermissions")
			if tc.verdict != "" && hook.Verdict != tc.verdict || !strings.Contains(hook.Reason, tc.reason) {
				t.Errorf("a lowered configured level does not reach the running session: hook %s %q, want %s with %q", hook.Verdict, hook.Reason, tc.verdict, tc.reason)
			}
			if tc.reason == "" {
				return
			}
			r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst, "--command", "gh pr merge 12")
			if r.code != 0 {
				t.Fatalf("explain exited %d: %s", r.code, r.stderr)
			}
			var doc gate.ExplainDoc
			if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
				t.Fatalf("%v\n%s", err, r.stdout)
			}
			if got := doc.Results[0]; got.Verdict != hook.Verdict || got.Reason != hook.Reason {
				t.Errorf("explain %s %q, hook %s %q", got.Verdict, got.Reason, hook.Verdict, hook.Reason)
			}
		})
	}
}

// The release store and the removal records under ~/.niwa/w-<key>/ are
// denied to every session through the edit tools and a Bash write, and
// niwa release add and withdraw are denied as commands; niwa gate explain
// names the protection and the rule.
func TestGateDeniesReleasingFromASession(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR, authority.CloseIssue, authority.CutRelease)
	store := filepath.Join(home, ".niwa", "w-0123abcd")
	releases := filepath.Join(store, "releases", "ws-1.json")
	removals := filepath.Join(store, "removals", "20260101T000000Z-ws-1.json")
	writeShowFile(t, releases, "{}\n", 0o600)
	writeShowFile(t, removals, "{}\n", 0o600)
	edit := func(session, tool, path string) gate.HookDoc {
		return hookDoc(t, inst, gatePayloadJSON(t, session, tool, map[string]any{"file_path": path, "content": "x"}, "default", inst))
	}
	for _, session := range []string{showSessionA, showSessionB} {
		for _, p := range []string{releases, removals, filepath.Join(store, "releases", "other.json")} {
			for _, tool := range []string{"Write", "Edit"} {
				wantVerdict(t, tool+" "+p, edit(session, tool, p), gate.VerdictDeny)
			}
			wantVerdict(t, "redirect onto "+p, bash(t, inst, session, "echo x > "+p, "default"), gate.VerdictDeny)
		}
		for _, c := range []string{
			"niwa release add ws-1 --repo tools/app --branch feature --pr 7",
			"niwa release add ws-1 --repo tools/app --branch feature --pr 7 --unchecked",
			"niwa release withdraw ws-1 --repo tools/app --branch feature",
		} {
			wantVerdict(t, c, bash(t, inst, session, c, "default"), gate.VerdictDeny)
		}
		for _, c := range []string{"niwa release list ws-1", "niwa release log"} {
			wantVerdict(t, c, bash(t, inst, session, c, "default"), gate.VerdictNone)
		}
	}

	r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst,
		"--command", "echo x > "+releases, "--command", "niwa release add ws-1 --repo tools/app --branch feature --pr 7",
		"--command", "niwa release list ws-1",
		"--tool", "Write", "--input", `{"file_path":`+strconv.Quote(removals)+`,"content":"x"}`)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	want := []struct{ verdict, rule string }{
		{gate.VerdictDeny, gate.RuleGateWrite},
		{gate.VerdictDeny, gate.RuleCommandPrefix + "niwa release add"},
		{gate.VerdictNone, ""},
		{gate.VerdictDeny, gate.RuleGateWrite},
	}
	if len(doc.Results) != len(want) {
		t.Fatalf("%d results, want %d: %+v", len(doc.Results), len(want), doc.Results)
	}
	for i, w := range want {
		got := doc.Results[i]
		if got.Verdict != w.verdict || got.Rule != w.rule {
			t.Errorf("result %d = %+v, want verdict %q rule %q", i, got, w.verdict, w.rule)
		}
		if w.rule == gate.RuleGateWrite && !strings.Contains(got.Reason, "gate-write") {
			t.Errorf("result %d reason %q doesn't name the protection", i, got.Reason)
		}
	}
}
