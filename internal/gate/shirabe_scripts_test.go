package gate

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// shirabeFixture holds copies of shirabe 0.67.0's skill and hook scripts
// that name gh, GH or git; MANIFEST lists each with its sha256.
const (
	shirabeFixture = "testdata/shirabe-0.67.0"
	shirabeVersion = "0.67.0"
)

// readShirabeManifest checks the fixture against its MANIFEST: the version
// line, every listed file present with its digest, and no file unlisted. It
// returns the listed paths, sorted.
func readShirabeManifest(t *testing.T) []string {
	t.Helper()
	f, err := os.Open(filepath.Join(shirabeFixture, "MANIFEST"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	listed := map[string]string{}
	version := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "version "):
			version = strings.TrimPrefix(line, "version ")
		default:
			sum, p, ok := strings.Cut(line, "  ")
			if !ok || len(sum) != 64 || p == "" {
				t.Fatalf("MANIFEST line %q is not <sha256>  <path>", line)
			}
			listed[p] = sum
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if version != shirabeVersion {
		t.Fatalf("MANIFEST names version %q, want %q", version, shirabeVersion)
	}
	var paths []string
	for p, want := range listed {
		data, err := os.ReadFile(filepath.Join(shirabeFixture, filepath.FromSlash(p)))
		if err != nil {
			t.Fatalf("MANIFEST lists %s: %v", p, err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s has sha256 %s, MANIFEST says %s", p, got, want)
		}
		paths = append(paths, p)
	}
	err = filepath.WalkDir(shirabeFixture, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(shirabeFixture, p)
		rel = filepath.ToSlash(rel)
		if _, ok := listed[rel]; !ok && rel != "MANIFEST" {
			t.Errorf("%s is in the fixture but not in MANIFEST", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	return paths
}

// The reviewed reasons a script outside [gate.scripts] may reach an
// operation the grant decides only as an unresolved operation. Each names a
// way a script's own text keeps a static reading from saying what it runs;
// none is a gated operation read for certain. The gate sees only the command
// that runs such a script, so what it does inside is out of the gate's reach
// and is the forge's and the per-session identity's to stop (the design's
// "Routes outside a Bash command").
const (
	ackProgram = "names a program it runs at run time ($KOTO, $NIWA, $GH, a sibling script's path), " +
		"so no reading says what runs; each sibling script is checked here on its own"
	ackGhRuntime = "calls gh or git with a subcommand, endpoint, field, refspec, ref or query built at run time"
	ackWrapper   = "runs gh through a helper function of its own (a deadline or read wrapper), which the classifier reads as an unlisted wrapper"
	ackSed       = "hands sed a script built at run time, which could carry sed's e command"
)

// ackOrder is the order an acknowledgment's reasons are joined in.
var ackOrder = []string{ackProgram, ackGhRuntime, ackWrapper, ackSed}

// ackFor returns the reviewed reason that covers an unresolved operation, or
// "" when none does.
func ackFor(op shellops.Operation) string {
	switch op.Reason {
	case shellops.ReasonCatchAll:
		return ackWrapper
	case shellops.ReasonSedExec:
		return ackSed
	case shellops.ReasonRefspec, ReasonRef, shellops.ReasonGraphQLInput, shellops.ReasonAPIFields,
		shellops.ReasonUnlistedWorkflow, shellops.ReasonGhSubcommand, shellops.ReasonGitSubcommand:
		return ackGhRuntime
	case shellops.ReasonNonLiteralWord, shellops.ReasonRunTime, shellops.ReasonEvalSink, shellops.ReasonNonLiteralText:
		if len(op.Argv) > 0 {
			if b := path.Base(op.Argv[0]); b == "gh" || b == "git" {
				return ackGhRuntime
			}
		}
		return ackProgram
	}
	return ""
}

// bracketTestMisread reports the classifier reading the test command
// `[ ... ]` as a command word that is a glob pattern: unresolved glob-word
// with the whole catalog as could_be. It is a classifier bug (a lone [ is
// no pattern in bash or zsh), not something these scripts do, so the test
// sets these operations aside; it fails once none is left, so the filter
// goes when the bug is fixed.
func bracketTestMisread(op shellops.Operation) bool {
	n := len(op.Argv)
	return op.Reason == shellops.ReasonGlobWord && n > 0 && op.Argv[0] == shellops.NonLiteral && op.Argv[n-1] == "]"
}

// shirabeAcknowledged lists the scripts outside [gate.scripts] that could
// reach an operation the grant decides, each with the reviewed reasons. The
// test checks each entry against the script: the reasons must be exactly
// those its unresolved operations call for, joined in ackOrder. Reviewed
// against shirabe 0.67.0: none of these scripts runs a merge, a close, a
// release or a tag push for certain; the merge entry points are the three
// [gate.scripts] lists.
var shirabeAcknowledged = map[string]string{
	"hooks/pre-action-deny.sh":                              ackProgram + "; " + ackSed,
	"skills/coordinate/scripts/alignment-call.sh":           ackSed,
	"skills/coordinate/scripts/alignment-read.sh":           ackGhRuntime,
	"skills/coordinate/scripts/alignment-sources.sh":        ackGhRuntime,
	"skills/coordinate/scripts/board-lib.sh":                ackProgram + "; " + ackWrapper + "; " + ackSed,
	"skills/coordinate/scripts/board-verdict.sh":            ackWrapper,
	"skills/coordinate/scripts/deferral-check.sh":           ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/dispatch-common.sh":          ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/dispatch-worker.sh":          ackProgram + "; " + ackSed,
	"skills/coordinate/scripts/github-refs.sh":              ackGhRuntime,
	"skills/coordinate/scripts/land-check.sh":               ackProgram,
	"skills/coordinate/scripts/pick-facts.sh":               ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/posture-read.sh":             ackSed,
	"skills/coordinate/scripts/quiet-check.sh":              ackGhRuntime,
	"skills/coordinate/scripts/reconcile-check.sh":          ackWrapper,
	"skills/coordinate/scripts/reconcile-deps.sh":           ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/reconcile-legs.sh":           ackProgram,
	"skills/coordinate/scripts/reconcile-pass.sh":           ackProgram,
	"skills/coordinate/scripts/reconcile-settle.sh":         ackProgram,
	"skills/coordinate/scripts/render-brief.sh":             ackSed,
	"skills/coordinate/scripts/report-facts.sh":             ackProgram,
	"skills/coordinate/scripts/roadmap-status.sh":           ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/state-common.sh":             ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/state-entry.sh":              ackProgram + "; " + ackGhRuntime + "; " + ackSed,
	"skills/coordinate/scripts/state-stored-set.sh":         ackProgram + "; " + ackWrapper + "; " + ackSed,
	"skills/coordinate/scripts/state-write-core.sh":         ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/teardown-handoff.sh":         ackProgram,
	"skills/coordinate/scripts/teardown-inventory.sh":       ackProgram + "; " + ackGhRuntime,
	"skills/coordinate/scripts/teardown-pass.sh":            ackProgram,
	"skills/deliver/scripts/deliver-open-request.sh":        ackProgram,
	"skills/deliver/scripts/deliver-open.sh":                ackProgram,
	"skills/deliver/scripts/deliver-probe.sh":               ackProgram,
	"skills/execute/scripts/adopt-or-create-pr.sh":          ackProgram,
	"skills/execute/scripts/build-output-end.sh":            ackProgram,
	"skills/execute/scripts/build-output-pin.sh":            ackProgram,
	"skills/execute/scripts/ci-fix-tests.sh":                ackProgram,
	"skills/execute/scripts/coord-common.sh":                ackProgram + "; " + ackGhRuntime,
	"skills/execute/scripts/coord-render.sh":                ackProgram,
	"skills/execute/scripts/coord-test-helpers.sh":          ackGhRuntime,
	"skills/execute/scripts/drift-facts.sh":                 ackProgram,
	"skills/execute/scripts/execute-open.sh":                ackProgram,
	"skills/execute/scripts/merge-message.sh":               ackProgram,
	"skills/execute/scripts/merge-verdict.sh":               ackProgram + "; " + ackGhRuntime + "; " + ackWrapper + "; " + ackSed,
	"skills/execute/scripts/node-push.sh":                   ackProgram + "; " + ackGhRuntime,
	"skills/execute/scripts/owned-pr.sh":                    ackProgram + "; " + ackGhRuntime,
	"skills/execute/scripts/push-and-record.sh":             ackGhRuntime,
	"skills/execute/scripts/record-coord-setup.sh":          ackProgram,
	"skills/execute/scripts/record-coordination-verdict.sh": ackProgram + "; " + ackSed,
	"skills/execute/scripts/record-merge-verdict.sh":        ackProgram,
	"skills/execute/scripts/shared-deferral-record.sh":      ackProgram,
	"skills/execute/scripts/shared-rerun-record.sh":         ackProgram,
	"skills/execute/scripts/worktree-isolation.sh":          ackProgram,
	"skills/explore/scripts/explore-state.sh":               ackProgram,
	"skills/plan/scripts/create-issue.sh":                   ackGhRuntime + "; " + ackSed,
	"skills/plan/scripts/create-issues-batch.sh":            ackProgram + "; " + ackGhRuntime + "; " + ackSed,
	"skills/plan/scripts/plan-to-tasks.sh":                  ackProgram,
	"skills/plan/scripts/resolve-split-mode.sh":             ackProgram,
	"skills/release/scripts/after-release.sh":               ackProgram,
	"skills/release/scripts/head-ci.sh":                     ackGhRuntime,
	"skills/release/scripts/release-grant.sh":               ackProgram,
	"skills/release/scripts/release-state.sh":               ackProgram,
	"skills/release/scripts/required-checks-run.sh":         ackProgram + "; " + ackGhRuntime,
	"skills/release/scripts/required-checks.sh":             ackProgram,
	"skills/scope/scripts/check-plan-mode.sh":               ackProgram,
	"skills/scope/scripts/publish-scoping-pr.sh":            ackProgram + "; " + ackGhRuntime,
	"skills/scope/scripts/record-executed-report.sh":        ackProgram,
	"skills/scope/scripts/record-scope-exit.sh":             ackProgram,
	"skills/scope/scripts/resume-probe.sh":                  ackProgram + "; " + ackSed,
	"skills/scope/scripts/scope-open.sh":                    ackProgram,
	"skills/scope/scripts/startable-issues.sh":              ackProgram + "; " + ackSed,
	"skills/work-on/scripts/check-closing-keyword.sh":       ackGhRuntime + "; " + ackSed,
	"skills/work-on/scripts/check-pr-output.sh":             ackProgram,
	"skills/work-on/scripts/ci-argv-jobs.sh":                ackProgram,
	"skills/work-on/scripts/ci-cancel-after-merge.sh":       ackProgram + "; " + ackGhRuntime,
	"skills/work-on/scripts/ci-none-declared.sh":            ackProgram + "; " + ackGhRuntime,
	"skills/work-on/scripts/ci-relevant.sh":                 ackGhRuntime + "; " + ackSed,
	"skills/work-on/scripts/clean-build-output.sh":          ackProgram,
	"skills/work-on/scripts/panel-scope.sh":                 ackProgram + "; " + ackSed,
	"skills/work-on/scripts/pr-checks.sh":                   ackGhRuntime,
	"skills/work-on/scripts/probe.sh":                       ackProgram + "; " + ackWrapper,
	"skills/work-on/scripts/record-changed-paths.sh":        ackProgram,
	"skills/work-on/scripts/red-first.sh":                   ackProgram,
	"skills/work-on/scripts/run-cascade.sh":                 ackProgram,
	"skills/work-on/scripts/run-verification.sh":            ackProgram,
	"skills/work-on/scripts/step-detail-check.sh":           ackProgram,
	"skills/work-on/scripts/test-change.sh":                 ackGhRuntime,
	"skills/work-on/scripts/verification-route.sh":          ackGhRuntime,
}

// TestShirabeScriptsReachOnlyListedGatedOperations: every shirabe script the
// floor policy doesn't list as an entry point reaches no operation the
// grant decides for certain, and reaches one possibly (an unresolved
// operation whose could_be meets them) only when acknowledged with the
// reviewed reasons. merge-exec.sh, which the floor lists under merge-pr,
// does reach a merge: the positive control.
func TestShirabeScriptsReachOnlyListedGatedOperations(t *testing.T) {
	p := Floor()
	opts := p.ShellopsOptions()
	authorityKinds := map[shellops.Kind]bool{shellops.Script: true}
	for k, d := range p.Operations {
		if _, ok := d.Authority(); ok {
			authorityKinds[k] = true
		}
	}
	gated := func(op shellops.Operation) bool {
		if op.Resolved() {
			return authorityKinds[op.Kind]
		}
		for _, k := range op.CouldBe {
			if authorityKinds[k] {
				return true
			}
		}
		return false
	}

	seen := map[string]bool{}
	sawMerge, sawBracket := false, false
	var suggest []string
	for _, rel := range readShirabeManifest(t) {
		data, err := os.ReadFile(filepath.Join(shirabeFixture, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		res := shellops.Classify(string(data), opts)
		ops := append(append([]shellops.Operation{}, res.Operations...), ResolveRefs(res.Refs)...)
		base := path.Base(rel)
		listed := len(p.ScriptAuthorities(base)) > 0

		if base == "merge-exec.sh" {
			sawMerge = true
			hasMerge := false
			for _, op := range ops {
				if op.Resolved() && op.Kind == shellops.PRMerge {
					hasMerge = true
				}
			}
			if !listed || !hasMerge {
				t.Errorf("%s: listed %v, resolved pr-merge %v; the positive control wants both", rel, listed, hasMerge)
			}
		}

		var certain []string
		need := map[string]bool{}
		var unexplained []string
		for _, op := range ops {
			if op.Reason == shellops.ReasonLimit {
				t.Errorf("%s trips the classifier's work limit; acknowledge it and file an issue", rel)
			}
			if bracketTestMisread(op) {
				sawBracket = true
				continue
			}
			if !gated(op) {
				continue
			}
			if op.Resolved() {
				certain = append(certain, string(op.Kind))
				continue
			}
			if a := ackFor(op); a != "" {
				need[a] = true
			} else {
				unexplained = append(unexplained, op.Reason)
			}
		}
		if listed {
			continue
		}
		if len(certain) > 0 {
			t.Errorf("%s isn't in [gate.scripts] and runs %s for certain; list it under the authority it needs",
				rel, strings.Join(certain, ","))
		}
		if len(unexplained) > 0 {
			t.Errorf("%s could reach a gated operation for a reason no acknowledgment covers (%s); review it",
				rel, strings.Join(unexplained, ","))
		}
		var want []string
		for _, a := range ackOrder {
			if need[a] {
				want = append(want, a)
			}
		}
		got, ok := shirabeAcknowledged[rel]
		if len(want) == 0 {
			continue
		}
		seen[rel] = true
		if wantText := strings.Join(want, "; "); !ok || got != wantText {
			t.Errorf("%s could reach a gated operation; its acknowledgment is %q, want %q", rel, got, wantText)
			suggest = append(suggest, fmt.Sprintf("\t%q: %s,", rel, ackExpr(want)))
		}
	}
	if !sawMerge {
		t.Error("the fixture holds no merge-exec.sh; the positive control is missing")
	}
	if !sawBracket {
		t.Error("the classifier no longer reads [ ... ] as a glob command word; drop bracketTestMisread")
	}
	for rel, why := range shirabeAcknowledged {
		if strings.TrimSpace(why) == "" {
			t.Errorf("acknowledged %s has no reason", rel)
		}
		if !seen[rel] {
			t.Errorf("acknowledged %s reaches no gated operation any more; drop it from the list", rel)
		}
	}
	if len(suggest) > 0 {
		t.Logf("acknowledgments the scripts call for, after review:\n%s", strings.Join(suggest, "\n"))
	}
}

// ackExpr spells an acknowledgment as the Go expression shirabeAcknowledged
// holds.
func ackExpr(as []string) string {
	names := map[string]string{ackProgram: "ackProgram", ackGhRuntime: "ackGhRuntime", ackWrapper: "ackWrapper", ackSed: "ackSed"}
	var parts []string
	for _, a := range as {
		parts = append(parts, names[a])
	}
	return strings.Join(parts, ` + "; " + `)
}
