package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateParallelQuotedReplaceString: without -q parallel quotes each
// input itself and puts it where the replace string is in the shell text,
// so a replace string the template already quotes, or one after a
// backslash, leaves the input's own quoting open to the text around it. A
// line like that is unresolved, with a hint to drop the quotes.
func TestGateParallelQuotedReplaceString(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`parallel "echo '{}'" ::: 'x; gh pr merge 1; echo'`,
		`parallel 'echo "{}"' ::: '$(gh pr merge 1)'`,
		`parallel echo "'" {} "'" ::: 'x; gh pr merge 1'`,
		`parallel 'echo \{}' ::: a`,
		`parallel "echo '{.}'" ::: a`,
		`parallel -I X "echo 'X'" ::: a`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", "drop the quotes around {}")
	}
	// An unquoted replace string, and quotes elsewhere in the text, still
	// read.
	for _, c := range []string{
		"parallel echo {} ::: a",
		`parallel "echo 'x' {}" ::: a`,
		`parallel echo '"a b"' {} ::: a`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
	}
}

// TestGateParallelSeparatorOptions: --arg-sep and --arg-file-sep change
// the words that start parallel's inputs, so the command's end can't be
// found by ::: and ::::.
func TestGateParallelSeparatorOptions(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel --arg-sep ,, echo x ::: gh pr merge 1",
		"parallel --argsep=,, echo ,, a ::: gh pr merge 1",
		"parallel --arg-file-sep ,, echo :::: gh pr merge 1",
		"parallel --argfilesep ,, echo ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", "start the inputs with ::: or ::::")
	}
}

// TestGateParallelAnyParallelVariable: parallel reads more of its
// environment than the variables listed one by one ($PARALLEL_SSH,
// $PARALLEL_ENV, $PARALLEL_TMUX among them), so any PARALLEL_ variable the
// line sets makes it unresolved.
func TestGateParallelAnyParallelVariable(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"PARALLEL_SSH=x parallel -S host echo ::: a",
		"export PARALLEL_ENV=x; parallel echo ::: a",
		"PARALLEL_TMUX=x; export PARALLEL_TMUX; parallel --tmux echo ::: a",
		"PARALLEL_SSH=x; parallel -S host echo ::: a",
		"env PARALLEL_SSH=x parallel -S host echo ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved")
	}
	// A variable outside parallel's own names still reads.
	doc := bash(t, inst, showSessionA, "PARALLELISM=4 parallel echo ::: a", "bypassPermissions")
	wantVerdict(t, "PARALLELISM=4", doc, gate.VerdictNone)
}

// TestGateParallelWritesFiles: --joblog, --results and --tmpdir name a file
// or directory parallel writes, and under -q a writer parallel runs writes
// the inputs that fill its replace string. A protected path there is
// gate-write, as the same write made directly is; one niwa can't read is
// unresolved.
func TestGateParallelWritesFiles(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	direct := bash(t, inst, showSessionA, "echo x > .niwa/workspace.toml", "bypassPermissions")
	if direct.Verdict != gate.VerdictDeny {
		t.Fatalf("direct write: verdict %q, want deny", direct.Verdict)
	}
	for _, c := range []string{
		"parallel --joblog .niwa/workspace.toml echo ::: a",
		"parallel --joblog +.niwa/workspace.toml echo ::: a",
		"parallel --jl=.niwa/workspace.toml echo ::: a",
		"parallel --results .niwa/workspace.toml echo ::: a",
		"parallel --res .niwa echo ::: a",
		"parallel --tmpdir .niwa echo ::: a",
		"parallel --tempdir=.niwa echo ::: a",
		"parallel -q cp x {} ::: .niwa/workspace.toml",
		"parallel -q cp x ::: .niwa/workspace.toml",
		"parallel -q tee {} ::: .niwa/workspace.toml",
		"parallel cp x {} ::: .niwa/workspace.toml",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		if doc.Verdict != direct.Verdict || !slices.Equal(doc.Operations, direct.Operations) {
			t.Errorf("%s: verdict %q operations %v (reason %q), want %q %v as the direct write gets", c, doc.Verdict, doc.Operations, doc.Reason, direct.Verdict, direct.Operations)
		}
	}
	for _, c := range []string{
		`parallel --joblog "$F" echo ::: a`,
		`parallel --results "$D" echo ::: a`,
		`parallel --tmpdir "$D" echo ::: a`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved")
	}
	// A path outside the protected ones writes nothing gated. parallel
	// writes into the --results and --tmpdir directories, not over them,
	// so a directory that only holds a protected one (the instance root
	// holds .niwa) is no gated write.
	for _, c := range []string{
		"parallel --joblog jobs.log echo ::: a",
		"parallel --results out echo ::: a",
		"parallel --tmpdir tmp echo ::: a",
		"parallel --tmpdir . echo ::: a",
		"parallel --tempdir=. echo ::: a",
		"parallel --results . echo ::: a",
		"parallel -q cp x {} ::: out.txt",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
	}
}

// TestGateParallelOptionHints: an option whose value parallel runs as code
// says so, and --rpl and --parens point at the built-in replace strings.
func TestGateParallelOptionHints(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel --filter '1' echo ::: a",
		"parallel --ssh x echo ::: a",
		"parallel --compress-program x echo ::: a",
		"parallel --shebang echo ::: a",
		"parallel echo '{= $_=1 =}' ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", "runs code")
		if strings.Contains(doc.Reason, "write parallel's options in full") {
			t.Errorf("%s: reason %q gives the option-spelling hint", c, doc.Reason)
		}
	}
	for _, c := range []string{
		"parallel --rpl '{x} 1' echo ::: a",
		"parallel --parens ,, echo ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", "--plus")
	}
}
