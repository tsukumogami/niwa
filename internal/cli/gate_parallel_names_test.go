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

// TestGateParallelColumnNames: under --header a replace string may be any
// column name, spaces included, so a command made of one is known only at
// run time.
func TestGateParallelColumnNames(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`parallel --header : -q bash -c '{a b}' ::: 'a b' 'gh repo delete o/r'`,
		`parallel --header : -q bash -c '{a b}' :::: list.csv`,
		`parallel --header : -C , -q bash -c '{a b}' :::: list.csv`,
		`parallel --header : --csv -q bash -c '{a b}' :::: list.csv`,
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
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		}
	}
}

// TestGateParallelOpaqueColumnForms: a jq string is as opaque under --header
// as under --plus, with a column's name inside it or not.
func TestGateParallelOpaqueColumnForms(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		for _, opt := range []string{"--header :", "--header : -C ,", "--header : --csv"} {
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

// TestGateParallelFormatStrings: parallel formats any of its own replace
// strings with {<string>:<printf format>}, with no option, so one is a
// replace string like the string it holds.
func TestGateParallelFormatStrings(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`parallel bash -c '{:%s}' ::: 'gh repo delete o/r'`,
		`parallel bash -c '{:%s}' :::: list`,
		`parallel -q bash -c '{-1:%-6s}' :::: list`,
		`parallel 'echo "{:%s}"' ::: a`,
		`parallel --plus bash -c '{:%s}' :::: list`,
		`parallel --plus bash -c '{..:%s}' :::: list`,
		`parallel --header : -q bash -c '{name:%s}' :::: list`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
	for _, q := range []string{"", "-q "} {
		wantGateWrite(t, inst,
			"parallel "+q+"cp x '{:%s}' ::: .niwa/workspace.toml",
			"parallel "+q+"cp x '{1:%6s}' ::: .niwa/workspace.toml",
			"parallel "+q+"rm '{2:%s}' ::: a ::: .niwa/workspace.toml",
			"parallel "+q+"cp x '.niwa/{/:%s}' ::: a/workspace.toml",
			"parallel "+q+"cp x '{.:%s}.toml' ::: .niwa/workspace.x",
			"parallel "+q+"cp x '{//:%s}/workspace.toml' ::: .niwa/a",
			"parallel "+q+"cp x '.niwa/{#:%04d}' ::: a",
			"parallel "+q+"-I '{}' cp x '{:%s}' ::: .niwa/workspace.toml",
		)
	}
	wantGateWrite(t, inst, `parallel 'echo a > {:%s}' ::: .niwa/workspace.toml`)
	// Under -q the input is the whole of bash's text, so its own operation
	// is named.
	c := `parallel -q bash -c '{1:%s}' ::: 'gh repo delete o/r'`
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "repo-delete")
	for _, c := range []string{
		`parallel echo '{:%6s}' ::: a`,
		`parallel -q echo '{:%6s}' ::: a`,
		`parallel echo '{#:%04d}' '{%:%02d}' '{/:%12s}' '{2:%8.2f}' ::: a ::: 1`,
		`parallel 'echo "{#:%04d}"' ::: a`,
		`parallel cp {} 'out/{#:%04d}.txt' ::: a b`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelUnsettledForms: a brace form parallel's manual doesn't
// show to be inactive could be filled with anything, so the line is
// unresolved; one the manual shows to be inactive, or the shell's own, is
// the command's text.
func TestGateParallelUnsettledForms(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, rep := range []string{
		// A --plus string with an input's number, without --plus.
		"{2..}", "{2...}", "{1/..}", "{1+/}", "{-1+.}", "{2%.gz}", "{2%%.gz}", "{2#a}", "{2##a}",
		"{2/a/b}", "{2//a/b}", "{2^a}", "{2^^a}", "{2:-x}", "{2:3}", "{2:0:3}",
		// A format that holds text of its own, or more than one directive.
		"{:gh %s}", "{:gh repo delete o/r}", "{1:x%s}", "{:%s%s}", "{:-%s}",
		"{#:x}", "{/:x}",
	} {
		for _, line := range []string{
			"parallel bash -c '" + rep + "' ::: a",
			"parallel -q bash -c '" + rep + "' ::: a",
			"parallel -q cp x 'out/" + rep + "' ::: a",
			"parallel 'echo a > " + rep + "' ::: a",
		} {
			wantVerdict(t, line, bash(t, inst, showSessionA, line, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		}
	}
	for _, c := range []string{
		// The string -I or another option sets may have the number and
		// the format too, and the one it replaces may still be formatted.
		"parallel -q -I '{x}' bash -c '{x:%s}' ::: a",
		"parallel -q -I '{x}' bash -c '{2x}' ::: a",
		"parallel -q -I X bash -c '{:%s}' ::: a",
		"parallel -q --er X bash -c '{.:%s}' ::: a",
		"parallel --header : cp x 'out/{name:a%s}' :::: list",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
	for _, c := range []string{
		"parallel -q echo '{..}' '{:0}' '{:-a}' '{:0:5}' '{0#}' '{##}' '{name}' ::: a",
		"parallel 'echo x{1..10} a{2,3}' ::: a",
		"parallel -q echo 'x{1..10..2}' '{1.1}' ::: a",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelFormatDirectives: a format that is one directive is read
// as the string it formats, cut where a precision cuts it, and a job's
// number is worked out with its padding. One holding other text is
// unresolved.
func TestGateParallelFormatDirectives(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	none := func(lines ...string) {
		t.Helper()
		for _, c := range lines {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
	}
	none(
		`parallel 'convert {} img{#:%04d}.png' ::: a.jpg`,
		`parallel 'cp {} out/{#:%04d}.jpg' ::: a.jpg`,
		`ls | parallel 'cp {} out/{#:%04d}.jpg'`,
		`parallel 'echo {} > log{#:%03d}.txt' ::: a`,
		`parallel 'echo "{#:%d}/{%:%3d}"' ::: a`,
		`parallel 'cp {} out/{:%.5s}' ::: a`,
		`parallel -q echo '{:%c}' '{:%.5s}' '{#:%x}' ::: 65`,
		`parallel --plus 'cp {} out/{host:%s}/{1uniq}' ::: a`,
		`parallel --plus echo '{1host}' '{uniq:%9s}' ::: a`,
	)
	for _, q := range []string{"", "-q "} {
		wantGateWrite(t, inst,
			"parallel "+q+"cp x '{:%.19s}' ::: .niwa/workspace.tomlxyz",
			"parallel "+q+"cp x '.ni{#:%.0s}wa/workspace.toml' ::: a",
			"parallel "+q+"--plus cp x '{uniq:%s}' ::: .niwa/workspace.toml",
			"parallel "+q+"--plus cp x '{1uniq}' ::: .niwa/workspace.toml",
			"parallel "+q+"--plus cp x '{2choose_k}' ::: a ::: .niwa/workspace.toml",
			"parallel "+q+"--header : cp x '{f:%s}' ::: f .niwa/workspace.toml",
		)
		for _, c := range []string{
			"parallel " + q + "cp x '{:.niwa/%s}' ::: workspace.toml",
			"parallel " + q + "cp x '{:.niwa/workspace.toml}' ::: a",
			"parallel " + q + "cp x '{:%%}' ::: a",
			"parallel " + q + "--plus cp x '{host:.niwa/%s}' ::: workspace.toml",
			"parallel " + q + "--plus cp x '{host:.niwa/workspace.toml}' ::: a",
			"parallel " + q + "--header : cp x '{f:.niwa/workspace.toml}' ::: f a",
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		}
	}
	for _, c := range []string{
		`parallel --plus -q bash -c '{host:%s}' ::: a`,
		`parallel --plus -q bash -c '{1host}' ::: a`,
		`parallel --plus -q bash -c '{1uniq}' :::: list`,
		`parallel --plus -q bash -c '{2choose_k}' :::: list`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
}

// TestGateParallelShellBraces: the shell's own ranges and lists aren't the
// numbered --plus strings, with --plus or without.
func TestGateParallelShellBraces(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, o := range []string{"", "--plus "} {
		for _, c := range []string{
			"parallel " + o + "'for i in {1..3}; do echo $i {}; done' ::: a",
			"parallel " + o + "'echo \"{1..3}\" {}' ::: a",
			"parallel " + o + "'for i in {01..10..2}; do echo $i; done; echo {}' ::: a",
			"parallel " + o + "'mkdir -p out/{1..3}/{}' ::: a",
			"parallel " + o + "'mkdir -p out/{a,b}/{}' ::: a",
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
	}
}

// TestGateParallelOptionStrings: the string an option sets may have an
// input's number and a format too when it starts with a brace. niwa doesn't
// work out the value of either.
func TestGateParallelOptionStrings(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, o := range []string{"-I", "--er", "--bnr", "--bner", "--dnr", "--seqreplace", "--slotreplace"} {
		for _, rep := range []string{"{1x}", "{x:%s}", "{-1x:%9s}"} {
			c := "parallel " + o + " '{x}' -q bash -c '" + rep + "' ::: 'gh repo delete o/r'"
			doc := bash(t, inst, showSessionA, c, "bypassPermissions")
			wantVerdict(t, c, doc, gate.VerdictDeny)
			if !slices.Contains(doc.Operations, "repo-delete") {
				t.Errorf("%s: operations %v lack repo-delete", c, doc.Operations)
			}
			c = "parallel " + o + " '{x}' -q bash -c '" + rep + "' :::: list"
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
			for _, q := range []string{"", "-q "} {
				wantGateWrite(t, inst, "parallel "+o+" '{x}' "+q+"cp x '"+rep+"' ::: .niwa/workspace.toml")
				c = "parallel " + o + " '{x}' " + q + "cp x 'out/" + rep + "' ::: a"
				wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
			}
		}
		c := "parallel " + o + " '{x}' cp x '{x:.niwa/%s}' ::: a"
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
	// One that only starts with a brace may have the number.
	wantGateWrite(t, inst, "parallel -I '{x' cp x '{1x' ::: .niwa/workspace.toml")
}

// TestGateParallelHeaderNames: only --header names columns. Literal :::
// sources name them in their first words, and ${...} is the shell's unless
// it holds one of those names.
func TestGateParallelHeaderNames(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`parallel -C '\t' 'mkdir -p ${OUT}/{1} && cp {2} ${OUT}/{1}/' :::: f`,
		`parallel --colsep '\t' 'mkdir -p ${OUT}/{1} && cp {2} ${OUT}/{1}/' :::: f`,
		`parallel --csv 'mkdir -p ${OUT}/{1} && cp {2} ${OUT}/{1}/' :::: f`,
		`parallel -C , 'echo "${OUT}" {1}' :::: f`,
		`parallel -C , "awk '{print}' {1}" :::: f`,
		`parallel -C , "awk '{print \$1}' {1}" :::: f`,
		`parallel -C , -q bash -c '{a b}' :::: f`,
		`parallel --header : 'echo ${HOME} {a}' ::: a 1 2`,
		`parallel --header : 'echo "${OUT}" {a}' ::: a 1 2`,
		`parallel --header : 'echo "${OUT}" {a}' :::: f`,
		`parallel --header : "awk '{print \$1}' {a}" ::: a 1 2`,
		`parallel --header : 'echo "${1:-x}" {a}' ::: a 1 2`,
		`parallel 'echo "${1:-x}" "${1%.gz}" "${1:0:3}" {}' ::: a`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	for _, q := range []string{"", "-q "} {
		wantGateWrite(t, inst,
			"parallel "+q+"--header : cp x {f} ::: f .niwa/workspace.toml",
			"parallel "+q+"--header : cp x '{b c}' ::: a 1 ::: 'b c' .niwa/workspace.toml",
			"parallel "+q+"--header : cp x '.niwa/{f/}' ::: f a/workspace.toml",
			// Without a name it is the text it looks like.
			"parallel "+q+"--header : rm '.niwa/{g}' ::: f a",
		)
	}
	for _, c := range []string{
		// The names aren't in the line.
		`parallel --header : -q bash -c '{a}' :::: f`,
		`parallel --header : -q bash -c '{a}'`,
		`parallel --header : -a f -q bash -c '{a}' ::: b c`,
		`parallel --header : -C , -q bash -c '{a}' ::: a,b c,d`,
		`parallel --header : -q bash -c '{b}' ::: a 1 :::: f`,
		`parallel --header : -q bash -c '{b}' ::: $N 1`,
		// A tab splits a header into names.
		"parallel --header : -q bash -c '{b}' ::: 'a\tb' '1\t2'",
		// The name the source gives, in the shell's own form.
		`parallel --header : 'echo "${a}"' ::: a 1 2`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
}

// TestGateParallelBraceList: a replace string inside a brace list leaves the
// list's other words as they are, whatever the input is.
func TestGateParallelBraceList(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	wantGateWrite(t, inst,
		`cat list | parallel 'rm .niwa/{workspace.toml,{}}'`,
		`parallel 'rm .niwa/{workspace.toml,{}}' :::: list`,
		`parallel 'rm .niwa/{{1},workspace.toml}' :::: list`,
		`parallel 'rm .niwa/{"a b",{x{},workspace.toml}}' :::: list`,
		`parallel 'cp x {out,.niwa}/{a,{}}' :::: list`,
	)
	for _, c := range []string{
		`cat list | parallel 'echo {a,{}}'`,
		`cat list | parallel 'rm out/{a,{}}'`,
		`cat list | parallel 'cp {} out/{a,b}'`,
		`cat list | parallel '{ echo a, {}; }'`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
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

// TestGateBraceListWithARunTimeWord: the gate's reading of a brace list keeps
// its known words when another is known only at run time, on lines without
// parallel too.
func TestGateBraceListWithARunTimeWord(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	wantGateWrite(t, inst,
		`rm .niwa/{workspace.toml,$X}`,
		`rm .niwa/{"$X",workspace.toml}`,
		`cp x .niwa/{a,$X}`,
	)
	for _, c := range []string{
		`rm out/{a,$X}`,
		`cp a out/{a,"$X"}`,
		`echo {a,$X}`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}
