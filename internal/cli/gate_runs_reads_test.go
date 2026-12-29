package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/shellops"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// setRunLookup gives one test's lookups the budget and at most calls gh
// calls.
func setRunLookup(t *testing.T, budget time.Duration, calls int) {
	t.Helper()
	b, m := gateRunLookupBudget, gateRunLookupMax
	gateRunLookupBudget, gateRunLookupMax = budget, calls
	t.Cleanup(func() { gateRunLookupBudget, gateRunLookupMax = b, m })
}

// Commands that are looked up, one for each way the lookup reads.
const (
	rerunJobCmd    = "gh run rerun --job 77 -R o/r"
	rerunRunCmd    = "gh run rerun 123 -R o/r"
	dispatchRefCmd = "gh workflow run ci.yml -R o/r --ref dev"
)

// lookupForms are commands that are looked up, gh's own and gh api's, with
// the reads each can't do without when the workflow list leaves the workflow
// out.
var lookupForms = []struct {
	cmd   string
	reads []string
}{
	{rerunJobCmd, []string{"job", "run", "workflow"}},
	{"gh api -X POST repos/o/r/actions/jobs/77/rerun", []string{"job", "run", "workflow"}},
	{rerunRunCmd, []string{"run", "run-jobs", "workflow"}},
	{"gh api -X POST repos/o/r/actions/runs/123/rerun", []string{"run", "run-jobs", "workflow"}},
	{dispatchRefCmd, []string{"workflow", "file"}},
	{"gh api -X POST repos/o/r/actions/workflows/ci.yml/dispatches -f ref=dev", []string{"workflow", "file"}},
}

const ciFile = ".github/workflows/ci.yml"

// emptyList is a workflow list that leaves the workflow out, as the first
// page can in a repository with more than a hundred.
const emptyList = `{"total_count":101,"workflows":[]}`

// Each read the lookup needs, when it's silent, fails or answers with
// something that doesn't hold what it should, leaves the command refused,
// with a reason that says which of the three it was.
func TestGateHookRunLookupRefusesWithoutEachRead(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	good := workflowReplies(ciFile, "CI").with("list", ghReply{body: emptyList})
	for _, bad := range []struct {
		name   string
		reply  ghReply
		budget time.Duration
		reason string
	}{
		{"silent", ghReply{hang: true}, 200 * time.Millisecond, "unresolved (run-time-limit)"},
		{"failing", ghReply{fail: true}, time.Minute, "unresolved (run-lookup)"},
		{"empty object", ghReply{body: "{}"}, time.Minute, "unresolved (run-answer)"},
		{"null", ghReply{body: "null"}, time.Minute, "unresolved (run-answer)"},
		{"not JSON", ghReply{body: "<html>"}, time.Minute, "unresolved (run-answer)"},
		{"nothing", ghReply{body: ""}, time.Minute, "unresolved (run-answer)"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			setRunLookup(t, bad.budget, gateRunLookupMax)
			for _, f := range lookupForms {
				for _, read := range f.reads {
					stubGHReplies(t, good.with(read, bad.reply))
					doc := bash(t, inst, showSessionA, f.cmd, "bypassPermissions")
					wantVerdict(t, read+" of "+f.cmd, doc, gate.VerdictDeny, bad.reason, "release-workflow")
					if doc.Failure != "" {
						t.Errorf("%s of %s: failure %q, want a decided verdict", read, f.cmd, doc.Failure)
					}
				}
			}
		})
	}
	// With every read answered the same commands pass, so each refusal
	// above comes from the one read it changed.
	setRunLookup(t, time.Minute, gateRunLookupMax)
	stubGHReplies(t, good)
	for _, f := range lookupForms {
		wantVerdict(t, "all answered: "+f.cmd, bash(t, inst, showSessionA, f.cmd, "bypassPermissions"), gate.VerdictNone)
	}
}

// A read that answers only after the budget refuses the command, and so do
// reads that each fit but together don't.
func TestGateHookRunLookupPastItsBudgetIsRefused(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	setRunLookup(t, 250*time.Millisecond, gateRunLookupMax)
	good := workflowReplies(ciFile, "CI").with("list", ghReply{body: emptyList})
	refused := func(what, c string) {
		t.Helper()
		wantVerdict(t, what+": "+c, bash(t, inst, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "unresolved (run-time-limit)")
	}
	for _, f := range lookupForms {
		for _, read := range f.reads {
			late := good[read]
			late.delay = "0.26"
			stubGHReplies(t, good.with(read, late))
			refused(read+" late", f.cmd)
		}
	}
	// The list is waited for too, though a re-run can do without it.
	for _, v := range []ghReply{{hang: true}, {body: emptyList, delay: "0.26"}} {
		stubGHReplies(t, good.with("list", v))
		for _, c := range []string{rerunJobCmd, rerunRunCmd} {
			refused("list late", c)
		}
	}
	// A job takes two round trips, and a third when the list leaves its
	// workflow out.
	stubGHReplies(t, workflowReplies(ciFile, "CI").slowed("0.13"))
	for _, c := range jobRerunForms {
		refused("two trips", c)
	}
	stubGHReplies(t, good.slowed("0.09"))
	for _, c := range jobRerunForms {
		refused("three trips", c)
	}
}

// Under the watchdog the binary runs with, a silent gh ends in a decided
// refusal that names the time limit, not in the watchdog's failure document:
// also when the work before the lookup was slow, and whatever the budget is
// set to. A machine too busy to finish inside the reserve gets the
// watchdog's refusal, so a command has three tries at a decided one; every
// try has to refuse.
func TestGateHookSilentGHIsDecidedInsideTheWatchdog(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	prev, read := gateWatchdog, removalpass.AuthorityReadSessionMapping
	t.Cleanup(func() { gateWatchdog, removalpass.AuthorityReadSessionMapping = prev, read })
	gateWatchdog = productionGateWatchdog
	hang := ghReplies{}
	for _, r := range ghReads {
		hang[r.name] = ghReply{hang: true}
	}
	stubGHReplies(t, hang)
	for _, tc := range []struct{ before, budget time.Duration }{
		{0, gateRunLookupBudget},
		{0, time.Hour},
		{900 * time.Millisecond, gateRunLookupBudget},
		{900 * time.Millisecond, time.Hour},
	} {
		t.Run(fmt.Sprintf("%v before, budget %v", tc.before, tc.budget), func(t *testing.T) {
			setRunLookup(t, tc.budget, gateRunLookupMax)
			removalpass.AuthorityReadSessionMapping = func(root, session string) (workspace.SessionMapping, error) {
				time.Sleep(tc.before)
				return read(root, session)
			}
			for _, c := range []string{rerunJobCmd, rerunRunCmd, dispatchRefCmd} {
				var doc gate.HookDoc
				for try := 0; try < 3; try++ {
					doc = bash(t, inst, showSessionA, c, "bypassPermissions")
					wantVerdict(t, c, doc, gate.VerdictDeny)
					if doc.Failure == "" {
						break
					}
				}
				if doc.Failure != "" {
					t.Errorf("%s: failure %q (%s) three times, want a decided verdict", c, doc.Failure, doc.Cause)
				}
				wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved (run-time-limit)", "time limit")
			}
		})
	}
}

// slowPayload is a payload that arrives after a wait.
type slowPayload struct {
	wait time.Duration
	r    io.Reader
}

func (s *slowPayload) Read(p []byte) (int, error) {
	time.Sleep(s.wait)
	s.wait = 0
	return s.r.Read(p)
}

// The lookup's end is counted from the start of the hook's call, so a payload
// that came late leaves it less time: under the watchdog the binary runs with,
// a silent gh still ends in a decided refusal. It has three tries at one, as
// in TestGateHookSilentGHIsDecidedInsideTheWatchdog.
func TestGateHookLatePayloadShortensTheLookup(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	prev := gateWatchdog
	t.Cleanup(func() { gateWatchdog = prev })
	gateWatchdog = productionGateWatchdog
	hang := ghReplies{}
	for _, r := range ghReads {
		hang[r.name] = ghReply{hang: true}
	}
	stubGHReplies(t, hang)
	payload := gatePayloadJSON(t, showSessionA, "Bash", map[string]any{"command": rerunJobCmd}, "bypassPermissions", inst)
	var doc gate.HookDoc
	for try := 0; try < 3; try++ {
		var out bytes.Buffer
		cmd := newGateHookCmd()
		cmd.SetIn(&slowPayload{wait: 700 * time.Millisecond, r: strings.NewReader(payload)})
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"-C", inst})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		doc = gate.HookDoc{}
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatalf("%v: %s", err, out.String())
		}
		wantVerdict(t, rerunJobCmd, doc, gate.VerdictDeny)
		if doc.Failure == "" {
			break
		}
	}
	if doc.Failure != "" {
		t.Errorf("failure %q (%s) three times, want a decided verdict", doc.Failure, doc.Cause)
	}
	wantVerdict(t, rerunJobCmd, doc, gate.VerdictDeny, "unresolved (run-time-limit)")
}

// A run's re-run and a dispatch take one round trip: each of their reads is
// answered only once all of them have started, so two made one after the other
// get no answer (see TestGateHookJobRerunReadsInTwoRoundTrips).
func TestGateHookRunAndDispatchReadInOneRoundTrip(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	setRunLookup(t, roundTripBudget, gateRunLookupMax)
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"CI", []string{gate.VerdictNone}},
		{"Prepare Release", []string{gate.VerdictDeny, "release-workflow", "cut-release"}},
	} {
		for _, f := range lookupForms {
			if slices.Contains(f.reads, "job") {
				continue
			}
			reads := []string{"workflow", "file"}
			if slices.Contains(f.reads, "run") {
				reads = []string{"run", "run-jobs", "list"}
			}
			stubGHReplies(t, workflowReplies(ciFile, tc.name).together(reads...))
			resetGHCalls(t)
			wantVerdict(t, tc.name+": "+f.cmd, bash(t, inst, showSessionA, f.cmd, "bypassPermissions"), tc.want[0], tc.want[1:]...)
			if calls := ghCalls(t); len(calls) != len(reads) {
				t.Errorf("%s: %s: gh calls %q, want one each for %q", tc.name, f.cmd, calls, reads)
			}
			if t.Failed() {
				// The other commands would each wait out the budget too.
				return
			}
		}
	}
}

// An answer counts when gh has exited and another process holds its output
// open a while longer, as a gh being started beside it can on a busy machine.
func TestGateHookAnswerWithItsOutputHeldOpen(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	stubGHReplies(t, workflowReplies(ciFile, "CI"))
	stub := filepath.Join(os.Getenv("HOME"), "stub-bin", "gh")
	text, err := os.ReadFile(stub)
	if err != nil {
		t.Fatal(err)
	}
	held := strings.Replace(string(text), "#!/bin/sh\n", "#!/bin/sh\n/bin/sleep 0.3 &\n", 1)
	if err := os.WriteFile(stub, []byte(held), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range lookupForms {
		wantVerdict(t, f.cmd, bash(t, inst, showSessionA, f.cmd, "bypassPermissions"), gate.VerdictNone)
	}
}

// A run's path can carry the ref it ran on after an @. The file before it is
// what has to be the workflow's.
func TestGateHookRunPathWithARef(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	run := func(path string) ghReply {
		return ghReply{body: `{"id":123,"workflow_id":9,"path":"` + path + `"}`}
	}
	for _, c := range []string{rerunJobCmd, rerunRunCmd} {
		stubGHReplies(t, workflowReplies(ciFile, "CI").with("run", run(ciFile+"@refs/heads/main")))
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		stubGHReplies(t, workflowReplies(ciFile, "CI").with("run", run(".github/workflows/other.yml@"+ciFile)))
		wantVerdict(t, "another file: "+c, bash(t, inst, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "unresolved (run-answer)")
	}
}

// A lookup that starts with no time left makes no gh call.
func TestRunLookupWithNoTimeLeftCallsNothing(t *testing.T) {
	gateTestEnv(t)
	stubRunGH(t, ciFile, "CI", 0)
	info, ok := ghRunLookup(time.Now().Add(-gateWatchdog))(shellops.RunTarget{ID: "123", Repo: "o/r"})
	if ok || info.Reason != gate.ReasonRunTimeLimit {
		t.Errorf("lookup = %+v, %v; want refused with %s", info, ok, gate.ReasonRunTimeLimit)
	}
	if calls := ghCalls(t); len(calls) != 0 {
		t.Errorf("gh was called: %q", calls)
	}
}

// The time limit's refusal gives the budget as it is.
func TestGateHookTimeLimitReasonNamesTheBudget(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	want := fmt.Sprintf("time limit for reading a workflow (%g s at most)", gateRunLookupBudget.Seconds())
	setRunLookup(t, 0, gateRunLookupMax)
	stubRunGH(t, ciFile, "CI", 0)
	wantVerdict(t, "no time", bash(t, inst, showSessionA, rerunRunCmd, "bypassPermissions"),
		gate.VerdictDeny, "unresolved (run-time-limit)", want)
}

// An id, a file or a branch GitHub doesn't have is told apart from a GitHub
// that can't be read: trying again helps only with the second. Both refuse.
func TestGateHookRunLookupSaysWhatIsMissing(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	good := workflowReplies(ciFile, "CI").with("list", ghReply{body: emptyList})
	for _, f := range lookupForms {
		for _, read := range f.reads {
			missing, says := ghReply{missing: true}, "or gh's login can't see the repository"
			if read == "file" {
				// The query answers null for a file or a branch that isn't there.
				missing, says = ghReply{body: fileReplies("null", "null", "null")}, `GitHub has no "ci.yml" on a branch or tag named "dev"`
			}
			stubGHReplies(t, good.with(read, missing))
			doc := bash(t, inst, showSessionA, f.cmd, "bypassPermissions")
			wantVerdict(t, read+" missing: "+f.cmd, doc, gate.VerdictDeny, "unresolved (run-not-found)", "release-workflow", says)
			if missingID := "GitHub has no such run, job or workflow"; strings.Contains(f.cmd, "rerun") != strings.Contains(doc.Reason, missingID) {
				t.Errorf("%s missing: %s: reason %q, want %q for a re-run only", read, f.cmd, doc.Reason, missingID)
			}
			if read != "file" && strings.Contains(doc.Reason, "branch") {
				t.Errorf("%s missing: %s: reason %q blames a branch", read, f.cmd, doc.Reason)
			}
			// A gh that fails gave no answer, even when it printed a whole one.
			for _, body := range []string{"", good[read].body} {
				stubGHReplies(t, good.with(read, ghReply{fail: true, body: body}))
				wantVerdict(t, read+" failing: "+f.cmd, bash(t, inst, showSessionA, f.cmd, "bypassPermissions"),
					gate.VerdictDeny, "unresolved (run-lookup)", "release-workflow", "run the command again")
			}
		}
	}
}

// A dispatch whose file isn't on the branch or tag it names is refused with
// both names, and one that names none with the default branch. When GitHub
// has no such workflow, or its login can't see the repository, the refusal
// speaks of no branch.
func TestGateHookDispatchNamesTheBranchWithoutTheFile(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	good := workflowReplies(ciFile, "CI")
	noFile := good.with("file", ghReply{body: fileReplies("null", "null", "null")})
	for c, says := range map[string]string{
		"gh workflow run ci.yml -R o/r --ref rel/1.x":                              `GitHub has no "ci.yml" on a branch or tag named "rel/1.x"; `,
		"gh api -X POST repos/o/r/actions/workflows/ci.yml/dispatches -f ref=v1.2": `GitHub has no "ci.yml" on a branch or tag named "v1.2"; `,
		"gh workflow run ci.yml -R o/r":                                            `GitHub has no "ci.yml" on the default branch; `,
		"gh workflow run ci.yml":                                                   `GitHub has no "ci.yml" on the default branch; `,
	} {
		stubGHReplies(t, noFile)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "unresolved (run-not-found)", "release-workflow", says)
		for name, r := range map[string]ghReplies{
			"no such workflow":   noFile.with("workflow", ghReply{missing: true}),
			"no such repository": good.with("workflow", ghReply{missing: true}).with("file", ghReply{body: `{"data":{"repository":null}}`, fail: true}),
		} {
			stubGHReplies(t, r)
			doc := bash(t, inst, showSessionA, c, "bypassPermissions")
			wantVerdict(t, name+": "+c, doc, gate.VerdictDeny, "unresolved (run-not-found)", "GitHub has no such workflow, or gh's login can't see the repository")
			if strings.Contains(doc.Reason, "branch") {
				t.Errorf("%s: %s: reason %q blames a branch", name, c, doc.Reason)
			}
		}
	}
}

// Answers that disagree, are about something else than was asked for, or
// leave out a field the decision rests on refuse the command.
func TestGateHookRunLookupUnsettledAnswersRefused(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	job, run, reruns, dispatch := []string{rerunJobCmd}, []string{rerunRunCmd}, []string{rerunJobCmd, rerunRunCmd}, []string{dispatchRefCmd}
	list := func(w string) string { return `{"total_count":2,"workflows":[` + w + `]}` }
	named := blob(`name: CI\n`)
	for _, tc := range []struct {
		name, read, body string
		cmds             []string
	}{
		{"another job", "job", `{"id":78,"run_id":123,"workflow_name":"CI"}`, job},
		{"job without a run", "job", `{"id":77,"workflow_name":"CI"}`, job},
		{"job's run isn't a number", "job", `{"id":77,"run_id":"123/../9","workflow_name":"CI"}`, job},
		{"job without its workflow's name", "job", `{"id":77,"run_id":123}`, job},
		{"job with a null workflow name", "job", `{"id":77,"run_id":123,"workflow_name":null}`, job},
		{"run without jobs", "run-jobs", `{"total_count":0,"jobs":[]}`, run},
		{"another run's job", "run-jobs", `{"jobs":[{"id":77,"run_id":124,"workflow_name":"CI"}]}`, run},
		{"run's job without its workflow's name", "run-jobs", `{"jobs":[{"id":77,"run_id":123}]}`, run},
		{"another run", "run", `{"id":124,"workflow_id":9,"path":"` + ciFile + `"}`, reruns},
		{"run without a workflow", "run", `{"id":123,"path":"` + ciFile + `"}`, reruns},
		{"run without a path", "run", `{"id":123,"workflow_id":9}`, reruns},
		{"run at another path", "run", `{"id":123,"workflow_id":9,"path":".github/workflows/other.yml"}`, reruns},
		{"two answers", "run", `{"id":123,"workflow_id":9,"path":"` + ciFile + `"}{}`, reruns},
		{"half an answer", "run", `{"id":123,"workflow_id":9,"path":"` + ciFile + `"`, reruns},
		{"an answer past the size limit", "run", strings.Repeat(" ", 1<<20) + `{"id":123,"workflow_id":9,"path":"` + ciFile + `"}`, reruns},
		{"listed without a name", "list", list(`{"id":9,"path":"` + ciFile + `"}`), reruns},
		{"listed with an empty name", "list", list(`{"id":9,"name":"","path":"` + ciFile + `"}`), reruns},
		{"listed without a path", "list", list(`{"id":9,"name":"CI"}`), reruns},
		{"listed twice", "list", list(`{"id":9,"name":"CI","path":"` + ciFile + `"},{"id":9,"name":"Docs","path":"` + ciFile + `"}`), reruns},
		{"workflow without an id", "workflow", `{"name":"CI","path":"` + ciFile + `"}`, dispatch},
		{"workflow without a name", "workflow", `{"id":9,"path":"` + ciFile + `"}`, dispatch},
		{"workflow at another path", "workflow", `{"id":9,"name":"CI","path":".github/workflows/other.yml"}`, dispatch},
		{"no such repository", "file", `{"data":{"repository":null}}`, dispatch},
		{"an error beside the files", "file", `{"data":{"repository":{"branch":` + named + `,"tag":null,"ref":` + named + `}},"errors":[{"path":["repository","tag"]}]}`, dispatch},
		{"the tag left out", "file", `{"data":{"repository":{"branch":` + named + `,"ref":` + named + `}}}`, dispatch},
		{"a directory", "file", fileReplies(`{"__typename":"Tree"}`, "null", `{"__typename":"Tree"}`), dispatch},
		{"a cut-off file", "file", fileReplies(`{"__typename":"Blob","text":"name: CI","isTruncated":true}`, "null", named), dispatch},
		{"a file that may be cut off", "file", fileReplies(`{"__typename":"Blob","text":"name: CI"}`, "null", named), dispatch},
		{"a binary file", "file", fileReplies(`{"__typename":"Blob","text":null,"isTruncated":false}`, "null", named), dispatch},
		{"a name on two lines", "file", fileReply(`name: CI\n  and more\n`), dispatch},
		{"a tag's file without a plain name", "file", fileReplies(named, blob(`name: [a]\n`), named), dispatch},
	} {
		stubGHReplies(t, workflowReplies(ciFile, "CI").with(tc.read, ghReply{body: tc.body}))
		for _, c := range tc.cmds {
			wantVerdict(t, tc.name+": "+c, bash(t, inst, showSessionA, c, "bypassPermissions"),
				gate.VerdictDeny, "unresolved (run-answer)", "release-workflow")
		}
	}
}

// A workflow the list leaves out is read by its id, and so is one whose list
// can't be read. Its own name and path decide.
func TestGateHookRerunOfAWorkflowTheListLeavesOut(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	for _, list := range []ghReply{{body: emptyList}, {fail: true}, {body: "{}"}} {
		for _, c := range []string{rerunJobCmd, rerunRunCmd} {
			stubGHReplies(t, workflowReplies(ciFile, "CI").with("list", list))
			resetGHCalls(t)
			wantVerdict(t, "CI: "+c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
			if calls := strings.Join(ghCalls(t), "\n"); !strings.Contains(calls, "repos/o/r/actions/workflows/9") {
				t.Errorf("%s: gh calls %q don't read workflow 9", c, calls)
			}
			stubGHReplies(t, workflowReplies(".github/workflows/cut.yml", "Prepare Release").with("list", list))
			wantVerdict(t, "release: "+c, bash(t, inst, showSessionA, c, "bypassPermissions"),
				gate.VerdictDeny, "release-workflow", "cut-release")
		}
	}
}

// A re-run is a release when any one of its answers gives a file or a name
// the release list holds.
func TestGateHookRerunIsAReleaseByAnyOfItsNames(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	for name, r := range map[string]ghReplies{
		"file": workflowReplies(".github/workflows/prepare-release.yml", "CI"),
		"list": workflowReplies(ciFile, "CI").with("list", ghReply{body: `{"workflows":[{"id":9,"name":"Prepare Release","path":"` + ciFile + `"}]}`}),
		"job": workflowReplies(ciFile, "CI").
			with("job", ghReply{body: `{"id":77,"run_id":123,"workflow_name":"prepare release"}`}).
			with("run-jobs", ghReply{body: `{"jobs":[{"id":77,"run_id":123,"workflow_name":"prepare release"}]}`}),
	} {
		stubGHReplies(t, r)
		for _, c := range []string{rerunJobCmd, rerunRunCmd} {
			wantVerdict(t, name+": "+c, bash(t, inst, showSessionA, c, "bypassPermissions"),
				gate.VerdictDeny, "release-workflow", "cut-release")
		}
	}
}

// A dispatch that is looked up is judged by the file on the ref it names, as
// gh workflow run and as gh api: a name there that the release list holds
// makes it a release, and a file with no name goes by its path.
func TestGateHookDispatchIsJudgedByTheFileOnItsRef(t *testing.T) {
	gateTestEnv(t)
	_, lacking := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	_, holder := gateWorkspace(t, authority.Autonomous, authority.CutRelease)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	ci := workflowReplies(ciFile, "CI")
	release, plain := blob(`on: push\nname: \"Prepare Release\"\n`), blob(`name: Tests\non: push\n`)
	answer := func(branch, tag, ref string) ghReplies {
		return ci.with("file", ghReply{body: fileReplies(branch, tag, ref)})
	}
	for _, c := range []string{
		"gh workflow run ci.yml --repo o/r --ref dev",
		"gh workflow run ci.yml -R o/r -r dev",
		"gh workflow run -r dev ci.yml -R o/r",
		"gh api -X POST repos/o/r/actions/workflows/ci.yml/dispatches -f ref=dev",
		"gh api -X POST repos/o/r/actions/workflows/ci.yml/dispatches -F ref=dev",
		"gh workflow -r dev run ci.yml -R o/r",
		"gh workflow run ci.yml -R o/r --json --ref dev",
		"gh workflow run ci.yml -R o/r --ref dev --help=false",
		"gh api -X POST repos/o/r/actions/workflows/ci.yml/dispatches -if ref=dev",
	} {
		resetGHCalls(t)
		stubGHReplies(t, ci)
		wantVerdict(t, c, bash(t, lacking, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		if calls := strings.Join(ghCalls(t), "\n"); !strings.Contains(calls, "branch=refs/heads/dev:"+ciFile) {
			t.Errorf("%s: gh calls %q don't read the file on dev", c, calls)
		}
		for name, r := range map[string]ghReplies{
			"branch": answer(release, "null", release),
			"tag":    answer("null", release, release),
			"ref":    answer("null", "null", release),
			"both":   answer(plain, release, plain),
		} {
			stubGHReplies(t, r)
			wantVerdict(t, name+", lacking: "+c, bash(t, lacking, showSessionA, c, "bypassPermissions"),
				gate.VerdictDeny, "release-workflow", "cut-release")
			wantVerdict(t, name+", holder: "+c, bash(t, holder, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
		for name, r := range map[string]ghReplies{
			"plain name": answer(plain, "null", plain),
			"no name":    answer(blob(`on: push\n`), "null", blob(`on: push\n`)),
		} {
			stubGHReplies(t, r)
			wantVerdict(t, name+": "+c, bash(t, lacking, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
	}
}

// The reads a dispatch makes, exactly: a GET of the workflow, and one query,
// which only reads, for its file on the ref the command names, or on HEAD
// when it names none.
func TestGateHookDispatchReads(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	stubRunGH(t, ciFile, "CI", 0)
	const query = `query=query($owner:String!,$name:String!,$branch:String!,$tag:String!,$ref:String!){` +
		`repository(owner:$owner,name:$name){branch:object(expression:$branch){...file} tag:object(expression:$tag){...file} ` +
		`ref:object(expression:$ref){...file}}} fragment file on GitObject{__typename ... on Blob{text isTruncated}}`
	const file = ":" + ciFile
	const head = " -f branch=HEAD" + file + " -f tag=HEAD" + file + " -f ref=HEAD" + file + " -f " + query
	for c, want := range map[string][]string{
		"gh workflow run ci.yml -R o/r --ref rel/1.x": {
			"api --method GET repos/o/r/actions/workflows/ci.yml",
			"api graphql -f owner=o -f name=r -f branch=refs/heads/rel/1.x" + file + " -f tag=refs/tags/rel/1.x" + file + " -f ref=rel/1.x" + file + " -f " + query,
		},
		"gh workflow run ci.yml -R h.example/o/r": {
			"api --hostname h.example --method GET repos/o/r/actions/workflows/ci.yml",
			"api --hostname h.example graphql -f owner=o -f name=r" + head,
		},
		"gh workflow run ci.yml": {
			"api --method GET repos/{owner}/{repo}/actions/workflows/ci.yml",
			"api graphql -F owner={owner} -F name={repo}" + head,
		},
	} {
		resetGHCalls(t)
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		got := ghCalls(t)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: gh calls\n%s\nwant\n%s", c, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// Each form that is looked up fits the call limit, with the extra read a
// long list costs. A command that would pass the limit is refused, with the
// limit as its reason, and makes no call past it.
func TestGateHookRunLookupCallLimit(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	stubGHReplies(t, workflowReplies(ciFile, "CI").with("list", ghReply{body: emptyList}))
	limit := gateRunLookupMax
	for _, f := range lookupForms {
		gateRunLookupMax = limit
		resetGHCalls(t)
		wantVerdict(t, f.cmd, bash(t, inst, showSessionA, f.cmd, "bypassPermissions"), gate.VerdictNone)
		needs := len(ghCalls(t))
		for gateRunLookupMax = 0; gateRunLookupMax < needs; gateRunLookupMax++ {
			resetGHCalls(t)
			wantVerdict(t, fmt.Sprintf("%d calls: %s", gateRunLookupMax, f.cmd), bash(t, inst, showSessionA, f.cmd, "bypassPermissions"),
				gate.VerdictDeny, "unresolved (run-read-limit)", "release-workflow")
			if got := len(ghCalls(t)); got > gateRunLookupMax {
				t.Errorf("%s: %d gh calls, past the limit of %d", f.cmd, got, gateRunLookupMax)
			}
		}
	}
}

// The re-runs #1076 reports pass when their workflow isn't a release
// workflow. With something around one the gate says how to write it, and
// written that way it's the command that passes.
func TestGateHookReportedReruns(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR, authority.CloseIssue)
	setRunLookup(t, time.Minute, gateRunLookupMax)
	const id = "49776712272"
	replies := func(path, name string) ghReplies {
		return workflowReplies(path, name).
			with("run", ghReply{body: `{"id":` + id + `,"workflow_id":9,"path":"` + path + `"}`}).
			with("run-jobs", ghReply{body: `{"jobs":[{"id":77,"run_id":` + id + `,"workflow_name":"` + name + `"}]}`})
	}
	reported := []string{
		"gh run rerun " + id + " --repo tsukumogami/shirabe --failed",
		"gh run rerun " + id + " --repo tsukumogami/niwa",
	}
	stubGHReplies(t, replies(".github/workflows/pr-body.yml", "pr-body"))
	for _, c := range reported {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		for _, wrapped := range []string{c + " && echo done", "env " + c, "cd sub; " + c} {
			wantVerdict(t, wrapped, bash(t, inst, showSessionA, wrapped, "bypassPermissions"),
				gate.VerdictDeny, "run it as one plain gh command with nothing around it", "id in digits", "OWNER/REPO")
		}
	}
	stubGHReplies(t, replies(".github/workflows/prepare-release.yml", "Release"))
	for _, c := range reported {
		wantVerdict(t, "release "+c, bash(t, inst, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "release-workflow", "cut-release")
	}
}
