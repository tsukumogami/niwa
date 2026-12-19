package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// parallelNames returns n harmless input names.
func parallelNames(n int) []string {
	var in []string
	for i := range n {
		in = append(in, fmt.Sprintf("f%d", i))
	}
	return in
}

// wantGateWrite checks that each line is denied with gate-write among its
// operations.
func wantGateWrite(t *testing.T, inst string, lines ...string) {
	t.Helper()
	for _, c := range lines {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		if doc.Verdict != gate.VerdictDeny || !slices.Contains(doc.Operations, "gate-write") {
			t.Errorf("%.120s: verdict %q operations %v, want a gate-write deny", c, doc.Verdict, doc.Operations)
		}
	}
}

// TestGateParallelColumnNames: under --header or a column option a replace
// string may be any column name, spaces included, so a command made of one
// is known only at run time.
func TestGateParallelColumnNames(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`parallel --header : -q bash -c '{a b}' ::: 'a b' 'gh repo delete o/r'`,
		`parallel --header : -q bash -c '{a b}' :::: list.csv`,
		`parallel --header : -C , -q bash -c '{a b}' :::: list.csv`,
		`parallel -C , -q bash -c '{a b}' :::: list.csv`,
		`parallel --colsep , -q bash -c '{name}' :::: list.csv`,
		`parallel --csv -q bash -c '{a b}' :::: list.csv`,
		`parallel --header : 'bash -c {a b}' :::: list.csv`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
}

// TestGateParallelPlusNames: --plus adds replace strings that are names,
// and a jq one that may hold braces of its own.
func TestGateParallelPlusNames(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, rep := range []string{
		"{slot}", "{sshlogin}", "{host}", "{agrp}", "{hgrp}", "{slot-1}", "{seq-1}",
		"{choose_k}", "{uniq}", "{..}", "{:-{a}", "'{%jq:.a%}'", "'{%jq:{a:.b} | .a%}'",
	} {
		c := "parallel --plus -q bash -c " + rep + " ::: a"
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
	// Without --plus they are the command's own words.
	c := "parallel -q echo {host} {slot} ::: a"
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
}

// TestGateParallelUncomputedForms: a replace string whose value niwa
// doesn't work out is read with each input as given, so a writer's target
// is seen.
func TestGateParallelUncomputedForms(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		wantGateWrite(t, inst,
			"parallel "+q+"--header : cp x {name} ::: name .niwa/workspace.toml",
			"parallel "+q+"--header : rm {f} ::: f .claude/settings.json",
			"parallel "+q+"--header : cp {a} {b} ::: a x ::: b .niwa/workspace.toml",
			"parallel "+q+"--plus cp x {:-a} ::: .niwa/workspace.toml",
			"parallel "+q+"--plus cp x {..} ::: .niwa/workspace.toml",
			"parallel "+q+"--plus cp x {+/} ::: .niwa/workspace.toml",
			"parallel "+q+"--plus cp x {:0} ::: .niwa/workspace.toml",
			"parallel "+q+"--plus cp x {/a/b} ::: .niwa/workspace.toml",
			"parallel "+q+"--plus cp {1} {2..} ::: a ::: .niwa/workspace.toml",
		)
	}
	for _, c := range []string{
		"parallel --header : cp x {name} ::: name out.txt",
		"parallel --plus cp {} out/{/..} ::: a.tar.gz b.tar.gz",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelOpaqueForms: a jq program can make any path, and a column
// name that isn't a plain word tells the gate nothing about its value, so a
// line holding one is unresolved.
func TestGateParallelOpaqueForms(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		for _, c := range []string{
			"parallel " + q + `--plus cp x '{%jq:".niwa/workspace.toml"%}' ::: a`,
			"parallel " + q + "--plus cp x '{%jq:.a%}' ::: a",
			"parallel " + q + "--header : cp x '.niwa/{a b}' :::: list.csv",
			"parallel " + q + "-C , cp x '.niwa/{a b}' :::: list.csv",
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		}
	}
}

// TestGateParallelOpaqueColumnForms: a jq string is as opaque beside the
// column options as under --plus, with a column's name inside it or not.
func TestGateParallelOpaqueColumnForms(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		for _, opt := range []string{"--header :", "-C ,", "--csv"} {
			for _, in := range []string{"", " :::: list.csv", " ::: a"} {
				c := "parallel " + q + opt + " cp x '.niwa/{%jq:{a}%}'" + in
				wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
			}
		}
	}
}

// TestGateParallelJobNumber: the first job's number and slot are 1, so a
// target built from one is a path the gate can read.
func TestGateParallelJobNumber(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		for _, rep := range []string{"{#}", "{%}"} {
			wantGateWrite(t, inst,
				"parallel "+q+"cp x .niwa/"+rep+" ::: a",
				"parallel "+q+"cp x .niwa/"+rep+" ::: a ::: b",
				"parallel "+q+"rm .claude/hooks/"+rep+".sh ::: a b",
			)
			c := "parallel " + q + "cp x out/" + rep + " ::: a ::: b"
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
	}
	// A number needs no quotes, so it reads the same inside the text's own.
	wantGateWrite(t, inst, `parallel 'echo x > ".niwa/{#}"' ::: a`)
}

// TestGateParallelMissingInput: a number past the last source is filled
// with nothing, so the text around it is the whole word.
func TestGateParallelMissingInput(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		wantGateWrite(t, inst,
			"parallel "+q+"cp x .niwa/{2} ::: a",
			"parallel "+q+"cp x .niwa/workspace.toml{2} ::: a",
			"parallel "+q+"rm .niwa/workspace.toml{9} ::: a",
			"parallel "+q+"rm .niwa/workspace.toml{-3} ::: a",
			"parallel "+q+"rm .niwa/workspace.toml{0} ::: a",
		)
	}
	// Without -q nothing is left of the word at all.
	wantGateWrite(t, inst, "parallel cp x .niwa/workspace.toml {2} ::: a")
	c := "parallel cp x out/{2} ::: a"
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
}

// TestGateParallelCombinationLimit: when the sources make more
// combinations than the gate reads, the line is unresolved.
func TestGateParallelCombinationLimit(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	a := " ::: " + strings.Join(parallelNames(30), " ")
	for _, c := range []string{
		"parallel cp x {1}/{2}" + a + a,
		"parallel cp x {1}{2}" + a + a,
		"parallel -q cp x {1}/{2}" + a + a,
		"parallel cp x {1}/{2}/{3} ::: a b c" + a + a,
		"parallel --link cp x {1}/{2}" + a + a,
		"parallel cp x {1}/{2}" + a + " :::+ " + strings.Join(parallelNames(30), " "),
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved", "512")
	}
	// Within it, every combination is read.
	wantGateWrite(t, inst,
		"parallel cp x {1}/{2} ::: .niwa a b c d e ::: workspace.toml 1 2 3 4 5",
		"parallel -q cp x {1}/{2} ::: .niwa a b c d e ::: workspace.toml 1 2 3 4 5",
	)
	c := "parallel cp x {1}/{2} ::: a b c d e f ::: 1 2 3 4 5 6"
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
}

// TestGateParallelManyInputs: ordinary lines with many inputs are read in
// full, and soon enough for the gate's watchdog. The bound is loose, since
// CI runs this under the race detector.
func TestGateParallelManyInputs(t *testing.T) {
	gateTestEnv(t)
	prev := gateWatchdog
	gateWatchdog = time.Minute
	t.Cleanup(func() { gateWatchdog = prev })
	_, inst := gateWorkspace(t, authority.Autonomous)
	at := time.Now()
	for _, c := range []string{
		"parallel gofmt -l ::: " + strings.Join(parallelNames(40), " "),
		"parallel gofmt -l ::: " + strings.Join(parallelNames(512), " "),
		"parallel cp {} out/{/} ::: " + strings.Join(parallelNames(512), " "),
		"parallel -q cp {} out/{/} ::: " + strings.Join(parallelNames(512), " "),
		"parallel --plus cp {} out/{/..} ::: " + strings.Join(parallelNames(512), " "),
	} {
		start := time.Now()
		wantVerdict(t, c[:40], bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		t.Logf("%.40s: %v", c, time.Since(start))
	}
	protected := " ::: " + strings.Join(parallelNames(400), " ") + " .niwa/workspace.toml"
	wantGateWrite(t, inst, "parallel cp x {}"+protected, "parallel -q cp x {}"+protected, "parallel rm"+protected)
	if took := time.Since(at); took > 30*time.Second {
		t.Errorf("reading the lines took %v", took)
	}
}

// TestGateParallelUnreadableWordHint: a word niwa can't read could hold
// code for parallel to run, which is a different thing to fix than an
// option that does.
func TestGateParallelUnreadableWordHint(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel echo $X ::: a",
		`parallel cp {} "$OUT" ::: a b`,
		`parallel -q cp {} "$OUT" ::: a b`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", "write out")
		if strings.Contains(doc.Reason, "runs code") {
			t.Errorf("%s: reason %q says an option runs code", c, doc.Reason)
		}
	}
	c := `parallel echo "$X" '{= $_=1 =}' ::: a`
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved", "runs code")
}

// TestGateParallelGroupedCopy: with -n or -N each input is also read alone,
// so a copy from a protected file reads as a write over it; cp -t names the
// target and reads as the copy it is.
func TestGateParallelGroupedCopy(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	wantGateWrite(t, inst, "parallel -n2 cp ::: .niwa/workspace.toml out")
	for _, c := range []string{
		"parallel -n2 cp -t out ::: .niwa/workspace.toml b",
		"parallel -N2 cp -t out ::: .niwa/workspace.toml b",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}
