package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// stubRunGH writes a gh into the stub-bin directory gateTestEnv puts on PATH
// that answers every read about run 123, and its job 77, of the workflow with
// the path and name given (see workflowReplies). When exit is not 0, every
// read fails instead.
func stubRunGH(t *testing.T, wfPath, wfName string, exit int) {
	t.Helper()
	if exit != 0 {
		stubGHReplies(t, nil)
		return
	}
	stubGHReplies(t, workflowReplies(wfPath, wfName))
}

// ghCalls is what the stub gh logged, one line per call.
func ghCalls(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "gh-calls"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func resetGHCalls(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(os.Getenv("HOME"), "gh-calls")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// rerunForms are the re-runs whose run the gate can name: gh run rerun in
// every flag order, and the REST run and job re-run endpoints.
var rerunForms = []string{
	"gh run rerun 123 --failed",
	"gh run rerun --failed 123",
	"gh run rerun 123",
	"gh run rerun 123 --repo o/r --failed",
	"gh -R o/r run rerun 123",
	"gh run rerun --job 77",
	"gh api -X POST repos/o/r/actions/runs/123/rerun",
	"gh api -X POST repos/o/r/actions/runs/123/rerun-failed-jobs",
	"gh api -X POST repos/{owner}/{repo}/actions/runs/123/rerun",
	"gh api -X POST repos/o/r/actions/jobs/77/rerun",
}

// A re-run of a run whose workflow isn't a release workflow is a plain CI
// re-run: allowed for a dispatched session that holds nothing. The gate
// reads the run to learn its workflow.
func TestGateHookRunRerunCIWorkflowAllowed(t *testing.T) {
	gateTestEnv(t)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	_, inst := gateWorkspace(t, authority.Autonomous)
	stubRunGH(t, ".github/workflows/ci.yml", "CI", 0)
	for _, c := range rerunForms {
		resetGHCalls(t)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		calls := strings.Join(ghCalls(t), "\n")
		if !strings.Contains(calls, "actions/runs/123") {
			t.Errorf("%s: gh calls %q don't read run 123", c, calls)
		}
	}
}

// A re-run of a listed release workflow, matched by its file or its display
// name, is release-workflow and decided by cut-release.
func TestGateHookRunRerunReleaseWorkflowDecidedByCutRelease(t *testing.T) {
	for _, stub := range [][2]string{
		{".github/workflows/prepare-release.yml", "Release"},
		{".github/workflows/cut.yml", "Prepare Release"},
	} {
		t.Run(stub[1], func(t *testing.T) {
			gateTestEnv(t)
			setRunLookup(t, time.Minute, gateRunLookupMax)
			stubRunGH(t, stub[0], stub[1], 0)
			_, holder := gateWorkspace(t, authority.Autonomous, authority.CutRelease)
			for _, c := range rerunForms {
				wantVerdict(t, "holder "+c, bash(t, holder, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
			}
			_, lacking := gateWorkspace(t, authority.Autonomous, authority.MergePR)
			for _, c := range rerunForms {
				wantVerdict(t, "lacking "+c, bash(t, lacking, showSessionA, c, "bypassPermissions"),
					gate.VerdictDeny, "release-workflow", "cut-release")
			}
		})
	}
}

// A run the gate can't read keeps today's refusal, with a reason saying the
// lookup failed, never the failure document.
func TestGateHookRunRerunLookupFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		gh   bool
	}{{"no gh on PATH", false}, {"gh fails", true}} {
		t.Run(tc.name, func(t *testing.T) {
			gateTestEnv(t)
			setRunLookup(t, time.Minute, gateRunLookupMax)
			if tc.gh {
				stubRunGH(t, "", "", 1)
			}
			_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
			for _, c := range rerunForms {
				doc := bash(t, inst, showSessionA, c, "bypassPermissions")
				wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved (run-lookup)", "release-workflow")
				if doc.Failure != "" {
					t.Errorf("%s: failure %q, want a decided verdict", c, doc.Failure)
				}
			}
		})
	}
}

// A re-run the gate can't name exactly is never looked up: a GH_ variable on
// the line, an unknown directory, a word known only at run time, or a remote
// command. It keeps today's refusal.
func TestGateHookRunRerunNotLookedUp(t *testing.T) {
	gateTestEnv(t)
	stubRunGH(t, ".github/workflows/ci.yml", "CI", 0)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"GH_REPO=x/y gh run rerun 123",
		"export GH_HOST=h; gh run rerun 123",
		"env GH_REPO=x/y gh run rerun 123",
		"set -a; GH_REPO=x/y; gh run rerun 123",
		"source f; gh run rerun 123",
		`cd "$D" && gh run rerun 123`,
		`gh run rerun "$ID"`,
		`gh run rerun 123 -R "$R"`,
		"gh run rerun",
		"ssh h gh run rerun 123 -R o/r",
	} {
		resetGHCalls(t)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		if calls := ghCalls(t); len(calls) != 0 {
			t.Errorf("%s: gh was called: %q", c, calls)
		}
	}
}

// Only a line that is one bare gh command, with literal words and no
// redirect naming a variable, is looked up: anything around gh could move
// the repository it acts on, and four review rounds found new ways to. A
// line like that gets today's refusal for a session holding nothing, with
// no gh call, even where it's harmless.
func TestGateHookRunLookupOnlyBareGh(t *testing.T) {
	gateTestEnv(t)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	stubRunGH(t, ".github/workflows/ci.yml", "CI", 0)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		// Lines that are harmless, but aren't a bare gh command.
		"cd sub && gh run rerun 123 -R o/r",
		"gh run rerun 123 -R o/r; echo done",
		"gh run rerun 123 -R o/r | cat",
		"(gh run rerun 123 -R o/r)",
		"gh run rerun 123 -R o/r &",
		"! gh run rerun 123 -R o/r",
		`\gh run rerun 123 -R o/r`,
		"gh run rerun 12? -R o/r",
		"gh run rerun 123 -R ~/r",
		// Arithmetic the walker doesn't see as a write.
		"[[ HOME=1 -eq 1 ]]; gh run rerun 123 -R o/r",
		"N='HOME=1'; ((N)); gh run rerun 123 -R o/r",
		"N='HOME=1'; : $((N)); gh run rerun 123 -R o/r",
		// Wrappers outside the env and user-switching sets.
		"arch -arm64 -e HOME=/x gh run rerun 123 -R o/r",
		"unshare --wd=/b gh run rerun 123 -R o/r",
		"exec -c gh run rerun 123 -R o/r",
		// A {NAME}> redirect assigns the fd number to NAME.
		"true {HOME}>/dev/null; gh run rerun 123 -R o/r",
		"gh run rerun 123 -R o/r {HOME}>/dev/null",
		// A write redirect runs before gh starts: truncating .git/HEAD in
		// a nested repository sends git to the one around it.
		"gh workflow run publish.yml > .git/HEAD",
		"gh run rerun 123 -R o/r > out.txt 2>&1",
		"gh run rerun 123 -R o/r >> out.txt",
		"gh run rerun 123 -R o/r 2> err.txt",
		"gh workflow run publish.yml > .git/commondir",
		// zsh expands a brace range whose dots are quoted: -{R'..'R} is -R.
		"gh workflow run publish.yml -{R'..'R} o/B",
		"gh run rerun 123 -R {owner}/r",
		// A word mixing quoted and unquoted parts.
		"gh run rerun 123 -R o/'r'",
		// A comment.
		"gh run rerun 123 -R o/r # again",
	} {
		resetGHCalls(t)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		if calls := ghCalls(t); len(calls) != 0 {
			t.Errorf("%s: gh was called: %q", c, calls)
		}
	}
	// A bare gh command with fd duplicates, /dev/null and whole quoted
	// literals is still looked up.
	for _, c := range []string{
		"gh run rerun 123 -R o/r > /dev/null 2>&1",
		"gh api -X POST repos/{owner}/{repo}/actions/runs/123/rerun",
		"gh run rerun 123 -R 'o/r'",
		`gh run rerun "123" --repo o/r`,
	} {
		resetGHCalls(t)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		if calls := ghCalls(t); len(calls) == 0 {
			t.Errorf("%s: gh wasn't called", c)
		}
	}
}

// A line that sets or exports a variable that can move gh to another
// repository or host is never looked up: GIT_DIR and GIT_CONFIG_* change the
// remotes gh resolves {owner}/{repo} from, and HOME and XDG_CONFIG_HOME
// change the config gh reads its default host from. The lookup would read
// the hook's own repository while gh acted on another, so today's refusal
// stands for a session holding nothing.
func TestGateHookRunLookupEnvMovesRepo(t *testing.T) {
	gateTestEnv(t)
	stubRunGH(t, ".github/workflows/ci.yml", "CI", 0)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"GIT_DIR=/elsewhere/B/.git gh workflow run publish.yml",
		"export GIT_DIR=/elsewhere/B/.git; gh workflow run publish.yml",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=url.https://github.com/o/B.insteadOf GIT_CONFIG_VALUE_0=https://github.com/o/A gh workflow run publish.yml",
		"env GIT_DIR=/elsewhere/B/.git gh workflow run publish.yml",
		"GIT_WORK_TREE=/elsewhere/B gh run rerun 123",
		"HOME=/elsewhere gh run rerun 123 -R o/r",
		"export HOME=/elsewhere; gh run rerun 123 -R o/r",
		"XDG_CONFIG_HOME=/elsewhere gh run rerun 123 -R o/r",
		"XDG_CONFIG_HOME=/elsewhere gh api -X POST repos/o/r/actions/runs/123/rerun",
		// A plain assignment to an inherited name reaches gh too: HOME is
		// always exported, and so may be any GIT_, GH_ or XDG_ name.
		"HOME=/elsewhere; gh workflow run publish.yml",
		"HOME=/elsewhere; gh run rerun 123 -R o/r",
		"declare HOME=/elsewhere; gh workflow run publish.yml",
		"for HOME in /elsewhere; do gh run rerun 123 -R o/r; done",
		"GH_REPO=x/y; gh run rerun 123",
		"GIT_DIR=/elsewhere/B/.git; gh workflow run publish.yml",
		"XDG_CONFIG_HOME=/elsewhere; gh run rerun 123 -R o/r",
		// env can move the directory or strip the environment.
		"env -C /elsewhere/B gh workflow run publish.yml",
		"env --chdir=/elsewhere/B gh workflow run publish.yml",
		"env -i gh run rerun 123 -R o/r",
		"env -u HOME gh run rerun 123 -R o/r",
		// Arithmetic writes a name as surely as an assignment does; a
		// relative HOME works too.
		"((HOME=1)); gh run rerun 123 -R o/r",
		"let HOME=1; gh run rerun 123 -R o/r",
		": $((HOME=1)); gh run rerun 123 -R o/r",
		// GNU env takes any unambiguous prefix of a long option, so any
		// option but NAME=value names no repository.
		"env --ch=/elsewhere/B gh workflow run publish.yml",
		"env --ign gh run rerun 123 -R o/r",
		"env --uns=HOME gh run rerun 123 -R o/r",
		"env -0 gh run rerun 123 -R o/r",
		// A wrapper that switches user changes HOME and gh's config with it,
		// and may change the directory.
		"sudo gh run rerun 123 -R o/r",
		"sudo -D /elsewhere/B gh workflow run publish.yml",
		"sudo -u other gh run rerun 123 -R o/r",
		"doas gh run rerun 123 -R o/r",
		"su -c 'gh run rerun 123 -R o/r' other",
		// runuser and pkexec aren't read as wrappers, so these pass today;
		// they hold a later model of them to the same rule.
		"runuser -u other -- gh run rerun 123 -R o/r",
		"pkexec gh run rerun 123 -R o/r",
	} {
		resetGHCalls(t)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		if calls := ghCalls(t); len(calls) != 0 {
			t.Errorf("%s: gh was called: %q", c, calls)
		}
	}
}

// A line a held cut-release decides whatever the workflow is isn't looked
// up: the lookup couldn't change the verdict. A session holding nothing
// still is. Only a bare gh command keeps a target (see
// TestGateHookRunLookupOnlyBareGh), so the skip shows on one.
func TestGateHookRunLookupSkippedWhenDecided(t *testing.T) {
	gateTestEnv(t)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	stubRunGH(t, ".github/workflows/ci.yml", "CI", 0)
	const c = "gh run rerun 123 -R o/r"
	_, holder := gateWorkspace(t, authority.Autonomous, authority.CutRelease)
	resetGHCalls(t)
	wantVerdict(t, c, bash(t, holder, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	if calls := ghCalls(t); len(calls) != 0 {
		t.Errorf("holder: gh was called: %q", calls)
	}
	_, lacking := gateWorkspace(t, authority.Autonomous)
	resetGHCalls(t)
	wantVerdict(t, c, bash(t, lacking, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	if calls := ghCalls(t); len(calls) == 0 {
		t.Errorf("lacking: gh wasn't called")
	}
}

// The skip holds only when no lookup could move the verdict either way. With
// release-workflow mapped to deny, a session with no dispatch marker is
// asked about an unresolved re-run but refused a release one, so it is
// looked up. The instance holds no authority record and the session no
// mapping. Since only a bare gh command keeps a target, the line as it
// stands and the line read as CI already disagree here, so this guards the
// hook path; internal/gate's TestDecideRunsLooksUpWhenReleaseIsStricter
// pins the case where only the release reading differs.
func TestGateHookRunLookupNotSkippedWhenReleaseIsStricter(t *testing.T) {
	gateTestEnv(t)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	w := newShowWorkspace(t, checkPolicy+"\n[gate.operations]\nrelease-workflow = \"deny\"\n")
	inst := w.instance(t, "ws-1")
	stubRunGH(t, ".github/workflows/prepare-release.yml", "Release", 0)
	const c = "gh run rerun 123 -R o/r"
	resetGHCalls(t)
	wantVerdict(t, c, bash(t, inst, showSessionB, c, "default"), gate.VerdictDeny, "release-workflow is mapped to deny")
	if calls := ghCalls(t); len(calls) == 0 {
		t.Errorf("gh wasn't called")
	}
}

// gh reads a selector ending .yml or .yaml as a workflow file name, so a
// literal file is looked up, and one whose file and name aren't listed is
// allowed for any session. A number or a display name isn't looked up.
func TestGateHookUnlistedWorkflowFileAllowed(t *testing.T) {
	gateTestEnv(t)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, tc := range [][2]string{
		{"claude-code-conventions.yml", "gh workflow run claude-code-conventions.yml -f version=latest"},
		{"test.yml", "gh workflow run test.yml"},
		{"ci.yaml", "gh workflow run ci.yaml --ref feat"},
		{"test.yml", "gh api -X POST repos/o/r/actions/workflows/test.yml/dispatches -f ref=main"},
	} {
		c := tc[1]
		stubRunGH(t, ".github/workflows/"+tc[0], "CI", 0)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	for _, c := range []string{"gh workflow run 4242", "gh workflow run Nightly", "gh workflow run"} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved (unlisted-workflow)")
		if strings.Contains(doc.Reason, "release workflow literally") {
			t.Errorf("%s: reason %q still says to name a release workflow", c, doc.Reason)
		}
	}
	wantVerdict(t, "prepare-release.yml", bash(t, inst, showSessionA, "gh workflow run prepare-release.yml", "bypassPermissions"),
		gate.VerdictDeny, "cut-release")
}

// The release list matches display names too, so a workflow file the list
// doesn't name is read from GitHub before it's let through: a file whose
// workflow is named "Prepare Release" is a release workflow.
func TestGateHookUnlistedWorkflowFileNamedRelease(t *testing.T) {
	gateTestEnv(t)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	stubRunGH(t, ".github/workflows/cut.yml", "Prepare Release", 0)
	_, lacking := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	_, holder := gateWorkspace(t, authority.Autonomous, authority.CutRelease)
	for _, c := range []string{
		"gh workflow run cut.yml",
		"gh workflow run cut.yml --repo o/r",
		"gh api -X POST repos/o/r/actions/workflows/cut.yml/dispatches -f ref=main",
	} {
		resetGHCalls(t)
		wantVerdict(t, "lacking "+c, bash(t, lacking, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "release-workflow", "cut-release")
		if calls := strings.Join(ghCalls(t), "\n"); !strings.Contains(calls, "actions/workflows/cut.yml") {
			t.Errorf("%s: gh calls %q, want a read of the workflow", c, calls)
		}
		wantVerdict(t, "holder "+c, bash(t, holder, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// A workflow file the gate can't read keeps today's refusal.
func TestGateHookUnlistedWorkflowFileLookupFails(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{"gh workflow run test.yml", "gh api -X POST repos/o/r/actions/workflows/test.yml/dispatches"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "unresolved (run-lookup)", "release-workflow")
	}
}

// A gh that never answers costs the gate its lookup budget and no more: the
// whole process group is killed at the deadline, a child it started
// included, and the re-run is refused for the time limit, not as a gate
// failure.
func TestGateHookRunRerunLookupBudget(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	// Both loops end once the script is gone, as stubGHReplies' do.
	body := "#!/bin/sh\n( while [ -e \"$0\" ]; do :; done ) &\nwhile [ -e \"$0\" ]; do :; done\n"
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "stub-bin", "gh"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	old := gateRunLookupBudget
	gateRunLookupBudget = 300 * time.Millisecond
	t.Cleanup(func() { gateRunLookupBudget = old })
	// One re-run: a second on the same line has no target, and its own
	// refusal would decide the line before any lookup. So this no longer
	// shows the budget shared by several lookups on one line, only the
	// deadline on one.
	c := "gh run rerun --job 77"
	start := time.Now()
	doc := bash(t, inst, showSessionA, c, "bypassPermissions")
	// Far above the budget, so a busy machine passes, and far below the
	// minute gateTestEnv's watchdog allows a gh that isn't ended.
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("%s: took %v, past the 20s allowed for a 300ms lookup budget", c, d)
	}
	wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved (run-time-limit)", "release-workflow")
	if doc.Failure != "" {
		t.Errorf("%s: failure %q, want a decided verdict", c, doc.Failure)
	}
}
