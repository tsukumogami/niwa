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

// ghReply is how the stand-in gh answers one read: with body after delay
// (seconds, as sleep takes them), by exiting 1 when fail is set, after body
// if there is one, or never when hang is.
type ghReply struct {
	body  string
	delay string
	fail  bool
	hang  bool
	// missing answers as gh does for a 404: GitHub's error on stdout, gh's
	// own on stderr, and exit 1.
	missing bool
	// after holds the answer back until each of these reads has started.
	after []string
}

// ghReplies is a stand-in's answer to each read the lookup can make, by the
// names in ghReads.
type ghReplies map[string]ghReply

// ghReads are the lookup's reads and the shell pattern that finds each in
// gh's arguments, in the order the stand-in tries them.
var ghReads = []struct{ name, pattern string }{
	{"file", "*graphql*"},
	{"job", "*actions/jobs/*"},
	{"run-jobs", "*actions/runs/*/jobs*"},
	{"run", "*actions/runs/*"},
	{"list", "*actions/workflows\\?*"},
	{"workflow", "*actions/workflows/*"},
}

// workflowReplies answers every read about job 77 of run 123 of workflow 9,
// whose file and name are given. The run's own name is a title, which a
// workflow can set to anything. The file on the branch a dispatch names has
// the same name.
func workflowReplies(path, name string) ghReplies {
	wf := `{"id":9,"name":"` + name + `","path":"` + path + `"}`
	return ghReplies{
		"job":      {body: `{"id":77,"run_id":123,"workflow_name":"` + name + `"}`},
		"run-jobs": {body: `{"total_count":1,"jobs":[{"id":77,"run_id":123,"workflow_name":"` + name + `"}]}`},
		"run":      {body: `{"id":123,"workflow_id":9,"path":"` + path + `","name":"bump deps"}`},
		"list":     {body: `{"total_count":2,"workflows":[{"id":8,"name":"Docs","path":".github/workflows/docs.yml"},` + wf + `]}`},
		"workflow": {body: wf},
		"file":     {body: fileReply("name: " + name + "\\non: push\\n")},
	}
}

// fileReply answers the query for a workflow's file on a branch that shares
// its name with no tag. text is the file as a JSON string holds it.
func fileReply(text string) string {
	return fileReplies(blob(text), "null", blob(text))
}

// fileReplies answers the query with what the branch, the tag and the ref as
// written have.
func fileReplies(branch, tag, ref string) string {
	return `{"data":{"repository":{"branch":` + branch + `,"tag":` + tag + `,"ref":` + ref + `}}}`
}

// blob is a whole file in the query's answer.
func blob(text string) string {
	return `{"__typename":"Blob","text":"` + text + `","isTruncated":false}`
}

// slowed is r with every answer taking delay seconds.
func (r ghReplies) slowed(delay string) ghReplies {
	out := ghReplies{}
	for k, v := range r {
		v.delay = delay
		out[k] = v
	}
	return out
}

// together is r with each of reads answered only once all of them have
// started, so a lookup that waits for one before it starts another gets no
// answer.
func (r ghReplies) together(reads ...string) ghReplies {
	out := r
	for _, read := range reads {
		v := r[read]
		v.after = reads
		out = out.with(read, v)
	}
	return out
}

// with is r with one read answered by v.
func (r ghReplies) with(read string, v ghReply) ghReplies {
	out := ghReplies{read: v}
	for k, old := range r {
		if k != read {
			out[k] = old
		}
	}
	return out
}

// stubGHReplies writes a gh that answers with r into the stub-bin directory
// gateTestEnv puts on PATH. It logs its arguments to $HOME/gh-calls, marks the
// read as started with $HOME/started-<read>, and exits 1 on a read r doesn't
// name. Marks an earlier stand-in left are removed. One that waits gives up
// once its own file is gone, so none outlives the test's directory.
func stubGHReplies(t *testing.T, r ghReplies) {
	t.Helper()
	var b strings.Builder
	b.WriteString("#!/bin/sh\necho \"$*\" >> \"$HOME/gh-calls\"\ncase \"$*\" in\n")
	for _, read := range ghReads {
		v, ok := r[read.name]
		if !ok {
			// A later, wider pattern would match it.
			v.fail = true
		}
		if err := os.Remove(filepath.Join(os.Getenv("HOME"), "started-"+read.name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		b.WriteString(read.pattern + ")\n: > \"$HOME/started-" + read.name + "\"\n")
		for _, other := range v.after {
			b.WriteString("while [ ! -e \"$HOME/started-" + other + "\" ]; do [ -e \"$0\" ] || exit 1; /bin/sleep 0.02; done\n")
		}
		if v.hang {
			b.WriteString("while [ -e \"$0\" ]; do /bin/sleep 5; done; exit 1 ;;\n")
			continue
		}
		if v.delay != "" {
			b.WriteString("/bin/sleep " + v.delay + "\n")
		}
		if v.fail {
			b.WriteString("printf '%s\\n' '" + strings.ReplaceAll(v.body, "'", `'\''`) + "'; exit 1 ;;\n")
			continue
		}
		if v.missing {
			b.WriteString(`printf '%s' '{"message":"Not Found","status":"404"}'; echo 'gh: Not Found (HTTP 404)' >&2; exit 1 ;;` + "\n")
			continue
		}
		b.WriteString("printf '%s\\n' '" + strings.ReplaceAll(v.body, "'", `'\''`) + "' ;;\n")
	}
	b.WriteString("*) exit 1 ;;\nesac\n")
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "stub-bin", "gh"), []byte(b.String()), 0o755); err != nil {
		t.Fatal(err)
	}
}

// jobRerunForms are re-runs that name a job, the ones with the most to
// read before the workflow is known.
var jobRerunForms = []string{
	"gh run rerun --job 77 --repo o/r",
	"gh api -X POST repos/o/r/actions/jobs/77/rerun",
}

// roundTripBudget is the lookup's budget in a test that counts round trips. A
// lookup that reads as it should is done long before, on a busy machine too;
// one that makes its reads one after another waits it out and is refused.
const roundTripBudget = 30 * time.Second

// A job's re-run is decided by its workflow in two round trips, which the
// production budget of 1 s fits at 400 ms each: a CI workflow's is let
// through, and a release workflow's needs cut-release. The job has to be read
// before its run is known, so the workflow list has to be read beside one of
// them. The list and the run are each answered only once the other has been
// asked for, so what passes is a lookup that has both open at once. This one
// asks for the list first, and it's still open when the run is asked for. An
// order that reads them one after the other gets no answer. A fourth read
// could run beside another and cost no round trip, so the calls are counted
// too. No machine's speed counts.
func TestGateHookJobRerunReadsInTwoRoundTrips(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	setRunLookup(t, roundTripBudget, gateRunLookupMax)
	for _, tc := range []struct {
		path, name string
		want       []string
	}{
		{".github/workflows/ci.yml", "CI", []string{gate.VerdictNone}},
		{".github/workflows/cut.yml", "Prepare Release", []string{gate.VerdictDeny, "release-workflow", "cut-release"}},
	} {
		for _, c := range jobRerunForms {
			stubGHReplies(t, workflowReplies(tc.path, tc.name).together("list", "run"))
			resetGHCalls(t)
			wantVerdict(t, tc.name+": "+c, bash(t, inst, showSessionA, c, "bypassPermissions"), tc.want[0], tc.want[1:]...)
			if calls := ghCalls(t); len(calls) != 3 {
				t.Errorf("%s: %s: gh calls %q, want the job, its run and the list alone", tc.name, c, calls)
			}
			if t.Failed() {
				// The other commands would each wait out the budget too.
				return
			}
		}
	}
}

// The lookup's limits as the binary runs with them, read before any test
// replaces them (see productionGateWatchdog).
var (
	productionRunLookupBudget  = gateRunLookupBudget
	productionRunLookupReserve = gateRunLookupReserve
	productionRunLookupMax     = gateRunLookupMax
)

// The lookup's production limits, which docs/guides/gate-policy.md gives as
// numbers. TestGateHookProductionWatchdog pins the watchdog's 1.5 s.
func TestGateRunLookupProductionLimits(t *testing.T) {
	if want := time.Second; productionRunLookupBudget != want {
		t.Errorf("the production lookup budget is %v, want %v", productionRunLookupBudget, want)
	}
	if want := 200 * time.Millisecond; productionRunLookupReserve != want {
		t.Errorf("the production lookup reserve is %v, want %v", productionRunLookupReserve, want)
	}
	if want := 6; productionRunLookupMax != want {
		t.Errorf("the production limit is %d gh calls, want %d", productionRunLookupMax, want)
	}
}
