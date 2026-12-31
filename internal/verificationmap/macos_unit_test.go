package verificationmap

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// unit-suite.sh checks that the four parts cli-shard.sh picks hold every
// internal/cli test once. The matrix gives each macOS job one of the four
// indexes, and macOSUnitLines are the lines that turn it into the tests the job
// runs: the index, the full list, the part picked from it, the part's two halves,
// the check that they hold the part once, go test over each half, and the check
// that a half finished the tests it was given.
// It checks the packages the same way: the other lines pick the ones that run
// beside a part, the one the fifth job is there for, the ones the last job runs
// alone and the ones it runs after that, and run go test over them.
// macos-removal.sh runs internal/removal in two halves, beside two of the parts.
const macOSUnitMatrix = `      matrix:
        include:
          - part: internal/cli 1 of 4
            cli_index: '0'
          - part: internal/cli 2 of 4
            cli_index: '1'
          - part: internal/cli 3 of 4
            cli_index: '2'
          - part: internal/cli 4 of 4
            cli_index: '3'
          - part: internal/gate
            cli_index: own
          - part: other packages
            cli_index: ''
`

var macOSUnitLines = []string{
	`          CLI_INDEX: ${{ matrix.cli_index }}`,
	`          if [ "$CLI_INDEX" = own ]; then`,
	`            scripts/ci/macos-packages.sh own scripts/ci/macos-beside-packages.txt > "$RUNNER_TEMP/pkgs-own.txt"`,
	`            xargs go test -race -count=1 -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-own.txt" || status=$?`,
	`            scripts/ci/macos-packages.sh beside "$CLI_INDEX" scripts/ci/macos-beside-packages.txt > "$RUNNER_TEMP/pkgs-beside.txt"`,
	`                xargs go test -race -count=1 -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-beside.txt" > "$RUNNER_TEMP/pkgs-beside.log" 2>&1 || status=$?`,
	`              go test -race -list '.*' ./internal/cli > "$RUNNER_TEMP/cli-list.txt" || { status=$?; cat "$RUNNER_TEMP/cli-list.txt"; exit "$status"; }`,
	`              grep -E '^(Test|Example|Fuzz)' "$RUNNER_TEMP/cli-list.txt" | LC_ALL=C sort > "$RUNNER_TEMP/cli-all.txt"`,
	`              scripts/ci/cli-shard.sh "$CLI_INDEX" 4 "$RUNNER_TEMP/cli-all.txt" scripts/ci/cli-pinned-tests.txt > "$RUNNER_TEMP/cli-mine.txt"`,
	`                scripts/ci/cli-shard.sh "$CLI_INDEX$half" 4 "$RUNNER_TEMP/cli-all.txt" scripts/ci/cli-pinned-tests.txt > "$RUNNER_TEMP/cli-mine-$half.txt"`,
	`              scripts/ci/check-split.sh "$cli_pkg, this shard's halves" "$RUNNER_TEMP/cli-mine.txt" "$RUNNER_TEMP/cli-mine-a.txt" "$RUNNER_TEMP/cli-mine-b.txt"`,
	`                  TMPDIR="${tmp%/}/cli-$half" go test -race -count=1 -timeout 30m -json -run "^($(paste -s -d '|' "$RUNNER_TEMP/cli-mine-$half.txt"))\$" ./internal/cli > "$RUNNER_TEMP/cli-test-$half.json" || status=$?`,
	`            go list ./... > "$RUNNER_TEMP/pkgs-all.txt"`,
	`            grep -v -x -F "$cli_pkg" "$RUNNER_TEMP/pkgs-all.txt" > "$RUNNER_TEMP/pkgs-rest.txt"`,
	`            scripts/ci/macos-packages.sh alone "$RUNNER_TEMP/pkgs-rest.txt" scripts/ci/macos-beside-packages.txt > "$RUNNER_TEMP/pkgs-alone.txt"`,
	`            scripts/ci/macos-packages.sh other "$RUNNER_TEMP/pkgs-rest.txt" scripts/ci/macos-beside-packages.txt > "$RUNNER_TEMP/pkgs-others.txt"`,
	`            for run in alone others; do`,
	`              xargs go test -race -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-$run.txt" || status=$?`,
	`                elif ! jq -n -R -r 'inputs | try fromjson catch empty | select(type == "object" and (.Test | type) == "string") | select(.Action == "pass" or .Action == "fail" or .Action == "skip") | .Test | select(contains("/") | not)' "$RUNNER_TEMP/cli-test-$half.json" > "$RUNNER_TEMP/cli-finished-$half.txt"; then`,
	`                elif ! scripts/ci/check-split.sh "$cli_pkg, half $half, asked for and finished" "$RUNNER_TEMP/cli-mine-$half.txt" "$RUNNER_TEMP/cli-finished-$half.txt"; then`,
	`            scripts/ci/macos-removal.sh run "$CLI_INDEX" "$RUNNER_TEMP/removal" &`,
	`            scripts/ci/macos-removal.sh report "$CLI_INDEX" "$RUNNER_TEMP/removal" || failed=1`,
}

func TestTheMacOSUnitJobsRunEveryPart(t *testing.T) {
	workflow := readRepo(t, testsYML)
	if err := checkMacOSUnitJobs(workflow); err != nil {
		t.Error(err)
	}
	for what, edit := range map[string][2]string{
		"a part is left out":    {"          - part: internal/cli 4 of 4\n            cli_index: '3'\n", ""},
		"a part runs twice":     {"cli_index: '2'", "cli_index: '1'"},
		"every job gets part 1": {"CLI_INDEX: ${{ matrix.cli_index }}", "CLI_INDEX: '0'"},
		"the list is cut":       {"go test -race -list '.*'", "go test -race -list 'TestA.*'"},
		"examples are dropped":  {"grep -E '^(Test|Example|Fuzz)'", "grep -E '^(Test|Fuzz)'"},
		"another list is used":  {`cli-shard.sh "$CLI_INDEX" 4 "$RUNNER_TEMP/cli-all.txt"`, `cli-shard.sh "$CLI_INDEX" 4 "$RUNNER_TEMP/cli-some.txt"`},
		"the call splits in 3":  {`cli-shard.sh "$CLI_INDEX" 4`, `cli-shard.sh "$CLI_INDEX" 3`},
		"tests are skipped":     {"go test -race -count=1 -timeout 30m -json -run", "go test -race -count=1 -timeout 30m -json -skip TestReap -run"},

		"one half runs twice":                {`cli-shard.sh "$CLI_INDEX$half" 4`, `cli-shard.sh "${CLI_INDEX}a" 4`},
		"the halves are of another split":    {`cli-shard.sh "$CLI_INDEX$half" 4`, `cli-shard.sh "$CLI_INDEX$half" 3`},
		"the halves aren't checked":          {`              scripts/ci/check-split.sh "$cli_pkg`, `              true "$cli_pkg`},
		"both processes run the whole part":  {`"$RUNNER_TEMP/cli-mine-$half.txt"))`, `"$RUNNER_TEMP/cli-mine.txt"))`},
		"what a half finished isn't checked": {`              elif ! scripts/ci/check-split.sh "$cli_pkg`, `              elif ! true "$cli_pkg`},
		"a half is checked against the part": {`finished" "$RUNNER_TEMP/cli-mine-$half.txt"`, `finished" "$RUNNER_TEMP/cli-mine.txt"`},
		"the halves get another limit":       {"-count=1 -timeout 30m -json", "-count=1 -timeout 60m -json"},
		"the halves share a folder":          {`TMPDIR="${tmp%/}/cli-$half" go test`, "go test"},

		"a part runs another part's packages":           {`macos-packages.sh beside "$CLI_INDEX"`, `macos-packages.sh beside 0`},
		"the packages beside come from another list":    {`"$CLI_INDEX" scripts/ci/macos-beside-packages.txt`, `"$CLI_INDEX" scripts/ci/macos-some-packages.txt`},
		"the packages alone are picked by another list": {`alone "$RUNNER_TEMP/pkgs-rest.txt" scripts/ci/macos-beside-packages.txt`, `alone "$RUNNER_TEMP/pkgs-rest.txt" scripts/ci/macos-some-packages.txt`},
		"the other packages are picked by another list": {`other "$RUNNER_TEMP/pkgs-rest.txt" scripts/ci/macos-beside-packages.txt`, `other "$RUNNER_TEMP/pkgs-rest.txt" scripts/ci/macos-some-packages.txt`},
		"the packages alone don't run":                  {`for run in alone others; do`, `for run in others; do`},
		"the other packages don't run":                  {`for run in alone others; do`, `for run in alone; do`},
		"the other packages are picked from fewer":      {"            go list ./... >", "            go list ./internal/... >"},
		"the picked packages aren't the ones run":       {`$' < "$RUNNER_TEMP/pkgs-$run.txt"`, `$' < "$RUNNER_TEMP/pkgs-rest.txt"`},
		"tests beside a part are skipped":               {`-skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-beside.txt"`, `-skip . < "$RUNNER_TEMP/pkgs-beside.txt"`},
		"the packages beside a part get another limit":  {`-timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-beside.txt"`, `-timeout 40m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-beside.txt"`},
		"a job runs another job's half of removal":      {`macos-removal.sh run "$CLI_INDEX"`, `macos-removal.sh run 2`},
		"no job runs removal's halves":                  {`macos-removal.sh run "$CLI_INDEX"`, `macos-removal.sh pick "$CLI_INDEX"`},
		"a failed half of removal passes":               {`macos-removal.sh report "$CLI_INDEX" "$RUNNER_TEMP/removal" || failed=1`, `macos-removal.sh report "$CLI_INDEX" "$RUNNER_TEMP/removal" || true`},
		"the result beside a part is saved for a cache": {`-race -count=1 -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-beside.txt"`, `-race -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-beside.txt"`},

		"no job is there for one package":             {"          - part: internal/gate\n            cli_index: own\n", ""},
		"the job for one package gets another's list": {`macos-packages.sh own scripts/ci/macos-beside-packages.txt`, `macos-packages.sh own scripts/ci/macos-some-packages.txt`},
		"the job for one package runs the ones alone": {`macos-packages.sh own scripts/ci/macos-beside-packages.txt`, `macos-packages.sh alone /dev/null scripts/ci/macos-beside-packages.txt`},
		"the job for one package runs another":        {`$' < "$RUNNER_TEMP/pkgs-own.txt"`, `$' < "$RUNNER_TEMP/pkgs-some.txt"`},
		"the package with its own job loses tests":    {`-skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-own.txt"`, `-skip . < "$RUNNER_TEMP/pkgs-own.txt"`},
		"the package with its own job, another limit": {`-timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-own.txt"`, `-timeout 40m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-own.txt"`},
		"the result of its own job is saved":          {`-race -count=1 -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-own.txt"`, `-race -timeout 20m -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' < "$RUNNER_TEMP/pkgs-own.txt"`},
		"the package with its own job fails unseen":   {`"$RUNNER_TEMP/pkgs-own.txt" || status=$?`, `"$RUNNER_TEMP/pkgs-own.txt" || true`},
	} {
		edited := strings.Replace(workflow, edit[0], edit[1], 1)
		if edited == workflow {
			t.Errorf("%s: the edit changes nothing", what)
		}
		if checkMacOSUnitJobs(edited) == nil {
			t.Errorf("%s: the check passes", what)
		}
	}
}

// checkMacOSUnitJobs says why the macOS unit jobs may not run each part of
// internal/cli's tests and each other package once, or nil when their matrix and
// macOSUnitLines are as they are here. It doesn't see a line added between those.
func checkMacOSUnitJobs(workflow string) error {
	job := block(strings.SplitAfter(withoutComments(workflow), "\n"), "  macos-unit:\n")
	if got := block(strings.SplitAfter(job, "\n"), "      matrix:\n"); got != macOSUnitMatrix {
		return fmt.Errorf("the matrix of macos-unit in %s changed. Check that its jobs still run each part cli-shard.sh picks once, with the packages beside it, and that prepare-release.yml names each job, then update the text here.\ngot:\n%s\nwant:\n%s", testsYML, got, macOSUnitMatrix)
	}
	for _, line := range macOSUnitLines {
		if strings.Count(job, line+"\n") != 1 {
			return fmt.Errorf("macos-unit in %s doesn't have this line once. Check that its jobs still run each part cli-shard.sh picks and each other package once, then update it here: %s", testsYML, line)
		}
	}
	return nil
}

// TestTheMacOSJobForOnePackageCarriesItsName compares the job that runs one
// package with the line that names the package. unit-suite.sh sees each package in
// one job either way; it doesn't see a job that runs another package than its name
// says, or two beside each other.
func TestTheMacOSJobForOnePackageCarriesItsName(t *testing.T) {
	const listPath = "scripts/ci/macos-beside-packages.txt"
	workflow, list, mod := readRepo(t, testsYML), readRepo(t, listPath), readRepo(t, "go.mod")
	if err := checkMacOSOwnJob(workflow, list, mod); err != nil {
		t.Error(err)
	}
	const (
		job  = "          - part: internal/gate\n            cli_index: own\n"
		line = "\nown github.com/tsukumogami/niwa/internal/gate\n"
	)
	for _, tc := range []struct{ what, path, old, new string }{
		{"the job has another package's name", testsYML, job, strings.Replace(job, "gate", "watch", 1)},
		{"no job runs the package", testsYML, job, ""},
		{"two jobs run it", testsYML, job, job + job},
		{"the line names another package", listPath, line, strings.Replace(line, "gate", "watch", 1)},
		{"the line names a longer path", listPath, line, "\nown github.com/tsukumogami/niwa/x/internal/gate\n"},
		{"the line is gone", listPath, line, "\n"},
		{"a second line gives the job two packages", listPath, line, line + "own github.com/tsukumogami/niwa/internal/watch\n"},
		{"the package is beside a part again", listPath, line, strings.Replace(line, "own", "0", 1)},
	} {
		w, l := workflow, list
		text := &w
		if tc.path == listPath {
			text = &l
		}
		if strings.Count(*text, tc.old) != 1 {
			t.Errorf("%s: %s doesn't have %q once; update this case", tc.what, tc.path, tc.old)
			continue
		}
		*text = strings.Replace(*text, tc.old, tc.new, 1)
		if checkMacOSOwnJob(w, l, mod) == nil {
			t.Errorf("%s: the check passes", tc.what)
		}
	}
}

var (
	macOSOwnJob  = regexp.MustCompile(`(?m)^ *- part: (.*)\n *cli_index: own$`)
	macOSOwnLine = regexp.MustCompile(`(?m)^[ \t]*own[ \t]+([^ \t\n]+)`)
	modulePath   = regexp.MustCompile(`(?m)^module (\S+)$`)
)

// checkMacOSOwnJob says why the job for one package in macos-unit may not run the
// package it's named after, or nil when it has one job and one "own" line, and
// both name the same package.
func checkMacOSOwnJob(workflow, list, mod string) error {
	matrix := block(strings.SplitAfter(withoutComments(workflow), "\n"), "  macos-unit:\n")
	jobs := macOSOwnJob.FindAllStringSubmatch(matrix, -1)
	lines := macOSOwnLine.FindAllStringSubmatch(list, -1)
	module := modulePath.FindStringSubmatch(mod)
	if len(jobs) != 1 || len(lines) != 1 || module == nil {
		return fmt.Errorf("macos-unit in %s has %d jobs with cli_index own, and scripts/ci/macos-beside-packages.txt has %d own lines; want one of each", testsYML, len(jobs), len(lines))
	}
	if want := module[1] + "/" + jobs[0][1]; lines[0][1] != want {
		return fmt.Errorf("macos-unit in %s has a job named for %s, and the own line of scripts/ci/macos-beside-packages.txt names %s; make them the same, and prepare-release.yml too", testsYML, want, lines[0][1])
	}
	return nil
}

// TestTheMacOSPartsAreCountedAlike compares the three places that say how many
// parts internal/cli has on macOS. If they differ, unit-suite.sh checks another
// split than the one the jobs run, and a test can be in no job.
func TestTheMacOSPartsAreCountedAlike(t *testing.T) {
	const suitePath = "scripts/ci/unit-suite.sh"
	workflow, suite := readRepo(t, testsYML), readRepo(t, suitePath)
	if err := checkMacOSPartCount(workflow, suite); err != nil {
		t.Error(err)
	}
	const last = "          - part: internal/cli 4 of 4\n            cli_index: '3'\n"
	for _, tc := range []struct{ what, path, old, new string }{
		{"four jobs, and the Linux check has three parts", suitePath, "\nmacos_parts=4\n", "\nmacos_parts=3\n"},
		{"the Linux check has no count", suitePath, "\nmacos_parts=4\n", "\n"},
		{"four jobs, each with a part of three", testsYML, `cli-shard.sh "$CLI_INDEX" 4 `, `cli-shard.sh "$CLI_INDEX" 3 `},
		{"three jobs, and the split has four parts", testsYML, last, ""},
		{"a job's name says another number", testsYML, "internal/cli 2 of 4", "internal/cli 2 of 5"},
		{"two jobs take one part", testsYML, "cli_index: '3'", "cli_index: '2'"},
	} {
		w, s := workflow, suite
		text := &w
		if tc.path == suitePath {
			text = &s
		}
		if strings.Count(*text, tc.old) != 1 {
			t.Errorf("%s: %s doesn't have %q once; update this case", tc.what, tc.path, tc.old)
			continue
		}
		*text = strings.Replace(*text, tc.old, tc.new, 1)
		if checkMacOSPartCount(w, s) == nil {
			t.Errorf("%s: the check passes", tc.what)
		}
	}
}

var (
	macOSPartsCall  = regexp.MustCompile(`(?m)^ *scripts/ci/cli-shard\.sh "\$CLI_INDEX" (\S+) `)
	macOSPartsSuite = regexp.MustCompile(`(?m)^macos_parts=(\S+)$`)
	macOSPartsJob   = regexp.MustCompile(`(?m)^ *- part: internal/cli (.*)\n *cli_index: '(.*)'$`)
)

// checkMacOSPartCount says where the number of internal/cli's parts on macOS
// differs: unit-suite.sh's macos_parts, the call of cli-shard.sh in the macOS
// unit jobs, and the entries of their matrix, by number, name and index.
func checkMacOSPartCount(workflow, suite string) error {
	job := block(strings.SplitAfter(withoutComments(workflow), "\n"), "  macos-unit:\n")
	inSuite := macOSPartsSuite.FindAllStringSubmatch(suite, -1)
	inCall := macOSPartsCall.FindAllStringSubmatch(job, -1)
	if len(inSuite) != 1 || len(inCall) != 1 {
		return fmt.Errorf("unit-suite.sh sets macos_parts %d times and macos-unit in %s calls cli-shard.sh %d times; want one of each", len(inSuite), testsYML, len(inCall))
	}
	jobs := macOSPartsJob.FindAllStringSubmatch(job, -1)
	want := fmt.Sprint(len(jobs))
	if inSuite[0][1] != want || inCall[0][1] != want {
		return fmt.Errorf("macos-unit in %s has %s jobs for internal/cli's parts, its call of cli-shard.sh says %s and macos_parts in unit-suite.sh %s; make them the same", testsYML, want, inCall[0][1], inSuite[0][1])
	}
	for i, m := range jobs {
		if name := fmt.Sprintf("%d of %s", i+1, want); m[1] != name || m[2] != fmt.Sprint(i) {
			return fmt.Errorf("macos-unit in %s: job %d of internal/cli's parts is %q with cli_index %q; want %q with %d", testsYML, i+1, m[1], m[2], name, i)
		}
	}
	return nil
}

// standInGo stands in for go in the macOS unit step. FAKE holds what a case
// sets: package-exit, alone-exit, cli-a-exit and cli-b-exit, the status of a go
// test run, list-exit, that of the test list, and tests, the tests that list
// holds. A half that passes finishes the tests it was asked for, less the one
// cli-a-misses or cli-b-misses names. With cli-a-garbled or cli-b-garbled, its
// -json stream holds no JSON. A run is named package, alone when it's over the
// root package only, or cli-a or cli-b after the half's folder for temporary
// files. The run that kill names kills what would write its status: the subshell,
// or macos-removal.sh for removal. In the folder "slow", a run named there takes
// a second, so the others end first; with "together", each run waits for the ones
// named there to start. removal-exit and removal-tests are the status of
// internal/removal's half, a run named removal, and the names that finish in it.
// beside, when a case has it, is the text of macos-beside-packages.txt, and shard
// a script in the place of cli-shard.sh, which is then real-shard.sh.
// $FAKE/runs gets a line for each run.
const standInGo = `#!/bin/sh
cli=example.com/niwa/internal/cli
status() { cat "$FAKE/$1-exit" 2>/dev/null || echo 0; }
begin() {
  echo "$*" >> "$FAKE/runs"
  : > "$FAKE/$1-started"
  if [ -e "$FAKE/slow/$1" ]; then sleep 1; fi
  if [ -e "$FAKE/together" ]; then
    n=0
    for other in $(cat "$FAKE/together"); do
      while [ ! -e "$FAKE/$other-started" ]; do
        n=$((n + 1))
        if [ "$n" -gt 200 ]; then echo "$other never started"; exit 9; fi
        sleep 0.1
      done
    done
  fi
}
killed() { [ "$(cat "$FAKE/kill" 2>/dev/null)" = "$1" ]; }
case "$*" in
  "list ./internal/cli") echo "$cli" ;;
  "list ./...") printf '%s\n' example.com/niwa example.com/niwa/cmd "$cli" example.com/niwa/internal/gate example.com/niwa/internal/new example.com/niwa/internal/removal ;;
  "test -race -list .* ./internal/cli")
    cat "$FAKE/tests"
    printf 'ok  \t%s\t0.01s\n' "$cli"
    exit "$(status list)"
    ;;
  "test -race -list .* ./internal/removal") printf '%s\n' TestR TestS TestT TestU ;;
  "test -race -count=1 -timeout 20m -json -run "*" ./internal/removal")
    begin removal "$8"
    if killed removal; then
      # The script that would write the status started the shell that started this.
      kill -9 "$(ps -o ppid= -p "$PPID" | tr -d ' ')"
      exit 0
    fi
    code=$(status removal)
    names=$(cat "$FAKE/removal-tests" 2>/dev/null || echo "$8" | tr -d '^()$' | tr '|' ' ')
    for name in $names; do printf '{"Action":"pass","Test":"%s","Elapsed":1}\n' "$name"; done
    if [ "$code" = 0 ]; then
      printf '{"Action":"output","Output":"ok  \\texample.com/niwa/internal/removal\\t401.4s\\n"}\n'
    else
      printf '{"Action":"output","Output":"FAIL\\texample.com/niwa/internal/removal\\t55.0s\\n"}\n'
    fi
    exit "$code"
    ;;
  "test -race -count=1 -timeout 30m -json -run "*" ./internal/cli")
    half=${TMPDIR##*/}
    if [ ! -d "$TMPDIR" ]; then echo "no folder $TMPDIR"; exit 9; fi
    begin "$half" "$8"
    if killed "$half"; then
      kill -9 "$PPID"
      exit 0
    fi
    code=$(status "$half")
    if [ "$code" = 0 ] && [ -e "$FAKE/$half-garbled" ]; then
      printf 'ok  \t%s\t901.4s\n' "$cli"
    elif [ "$code" = 0 ]; then
      misses=$(cat "$FAKE/$half-misses" 2>/dev/null)
      for name in $(echo "$8" | tr '^()|$' '     '); do
        if [ "$name" = "$misses" ]; then continue; fi
        printf '{"Action":"run","Test":"%s"}\n{"Action":"pass","Test":"%s/sub","Elapsed":1}\n{"Action":"pass","Test":"%s","Elapsed":1}\n' "$name" "$name" "$name"
      done
      printf '{"Action":"output","Output":"ok  \\t%s\\t901.4s\\n"}\n' "$cli"
    else
      printf '{"Action":"run","Test":"TestE"}\n{"Action":"output","Test":"TestE","Output":"%s says why\\n"}\n{"Action":"fail","Test":"TestE","Elapsed":1}\n' "$half"
      printf '{"Action":"output","Output":"FAIL\\t%s\\t77.0s\\n"}\n' "$cli"
    fi
    exit "$code"
    ;;
  "test -race -count=1 -timeout 20m -skip "* | "test -race -timeout 20m -skip "*)
    if [ "$3" = -count=1 ]; then shift; fi
    shift 6
    run=package
    if [ "$*" = example.com/niwa ]; then run=alone; fi
    begin "$run" "$*"
    if killed "$run"; then
      # Ends the subshell that would write the status: xargs' parent.
      kill -9 "$(ps -o ppid= -p "$PPID" | tr -d ' ')"
      exit 0
    fi
    code=$(status "$run")
    for name in "$@"; do
      if [ "$code" = 0 ]; then
        printf 'ok  \t%s\t795.4s\n' "$name"
      else
        printf 'TestG says why\nFAIL\t%s\t66.0s\n' "$name"
      fi
    done
    exit "$code"
    ;;
  *)
    echo "stand-in go: unexpected arguments: $*" >&2
    exit 64
    ;;
esac
`

// runMacOSUnitStep runs the shell lines of macos-unit's Test step as the runner
// does, with bash -e, in a folder that holds the scripts they call. The go they
// find is standInGo, and fake holds its files.
func runMacOSUnitStep(t *testing.T, index string, fake map[string]string) (out string, runs []string, err error) {
	t.Helper()
	rest := readRepo(t, testsYML)
	for _, line := range []string{"  macos-unit:\n", "      - name: Test\n", "        run: |\n"} {
		_, after, found := strings.Cut(rest, "\n"+line)
		if !found {
			t.Fatalf("macos-unit in %s has no step named Test with a script: no line %q", testsYML, line)
		}
		rest = "\n" + after
	}
	// The script ends at the first line indented less than it is.
	const indent = "          "
	var script strings.Builder
	for _, line := range strings.SplitAfter(rest[1:], "\n") {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, indent) {
			break
		}
		script.WriteString(strings.TrimPrefix(line, indent))
	}

	tree, bin, temp, tmp, fakeDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	// The cases run in parallel. No process may start while a script is open for
	// writing: it would hold the script open, and running that would fail with
	// "text file busy".
	write := func(path, text string) {
		t.Helper()
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ci := filepath.Join(tree, "scripts", "ci")
	for _, name := range []string{"cli-shard.sh", "check-split.sh", "macos-packages.sh", "macos-removal.sh", "go-test-report.sh"} {
		write(filepath.Join(ci, name), readRepo(t, "scripts/ci/"+name))
	}
	// Their own tests take seconds, and the Linux job runs them.
	write(filepath.Join(ci, "cli-shard_test.sh"), "#!/bin/sh\n")
	write(filepath.Join(ci, "go-test-report_test.sh"), "#!/bin/sh\n")
	write(filepath.Join(ci, "cli-pinned-tests.txt"), "2 TestA\n")
	write(filepath.Join(ci, "removal-pinned-tests.txt"), "2 TestR\n3 TestS\n")
	write(filepath.Join(ci, "macos-beside-packages.txt"), "0 example.com/niwa/internal/gate\n2,3 example.com/niwa/internal/removal\nalone example.com/niwa\n")
	write(filepath.Join(bin, "go"), standInGo)
	write(filepath.Join(fakeDir, "tests"), "TestD\nTestB\nTestA\nTestC\nTestE\nTestF\nTestG\nTestJ\nTestI\nTestH\n")
	for name, text := range fake {
		write(filepath.Join(fakeDir, name), text)
	}
	if text, given := fake["beside"]; given {
		write(filepath.Join(ci, "macos-beside-packages.txt"), text)
	}
	if text, given := fake["shard"]; given {
		write(filepath.Join(ci, "real-shard.sh"), readRepo(t, "scripts/ci/cli-shard.sh"))
		write(filepath.Join(ci, "cli-shard.sh"), text)
	}
	write(filepath.Join(temp, "step.sh"), script.String())

	cmd := exec.Command("bash", "-e", filepath.Join(temp, "step.sh"))
	cmd.Dir = tree
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RUNNER_TEMP="+temp,
		"CLI_INDEX="+index,
		"FAKE="+fakeDir,
		"TMPDIR="+tmp+"/", // macOS has the slash
	)
	b, err := cmd.CombinedOutput()
	if text, readErr := os.ReadFile(filepath.Join(fakeDir, "runs")); readErr == nil {
		runs = strings.Split(strings.TrimSpace(string(text)), "\n")
	}
	return string(b), runs, err
}

// TestTheMacOSUnitStepKeepsEveryResult runs the step's own lines: a job with
// more than one go test run, the two halves of a part and the packages beside
// it, lets each finish, prints each, says which one failed, and is red when any
// of them is, or never got to a result, and when a half that passed didn't finish
// each test it was given. No test runs when the halves don't hold the part's
// tests once.
func TestTheMacOSUnitStepKeepsEveryResult(t *testing.T) {
	const (
		gateOK     = "ok  \texample.com/niwa/internal/gate\t795.4s\n"
		gateFail   = "TestG says why\nFAIL\texample.com/niwa/internal/gate\t66.0s\n"
		cliOK      = "ok  \texample.com/niwa/internal/cli\t901.4s\n"
		cliFail    = "FAIL\texample.com/niwa/internal/cli\t77.0s\n"
		gatePassed = "\nexample.com/niwa/internal/gate: passed in "
		gateFailed = "::error::example.com/niwa/internal/gate: FAILED (exit "
		cliPassed  = "\nexample.com/niwa/internal/cli, this shard's part: passed in "
		cliFailed  = "::error::example.com/niwa/internal/cli, this shard's part: FAILED (exit "

		removalFailed = "::error::internal/removal, the half beside internal/cli "

		alone, others = "alone example.com/niwa", "package example.com/niwa/cmd example.com/niwa/internal/new"
		aloneOK       = "ok  \texample.com/niwa\t795.4s\n"
		aloneFail     = "FAIL\texample.com/niwa\t66.0s\n"
		alonePassed   = "the run over pkgs-alone.txt: passed in "
		aloneFailed   = "::error::the run over pkgs-alone.txt: FAILED (exit "
		othersOK      = "ok  \texample.com/niwa/cmd\t795.4s\n"
		othersFail    = "FAIL\texample.com/niwa/cmd\t66.0s\n"
		othersPassed  = "the run over pkgs-others.txt: passed in "
		othersFailed  = "::error::the run over pkgs-others.txt: FAILED (exit "
	)
	half := func(half, result string) string {
		if result == "passed" {
			return "\nexample.com/niwa/internal/cli, half " + half + ": passed in "
		}
		return "::error::example.com/niwa/internal/cli, half " + half + ": FAILED (exit " + result
	}
	unfinished := func(half string) string {
		return "::error::example.com/niwa/internal/cli, half " + half + ": FAILED (it didn't run the tests it was given)\n"
	}
	const wholeSplit = "example.com/niwa/internal/cli, this shard's halves: 1 + 1 = 2, each in exactly one part\n"
	// The cases without a list of their own have a package beside part 1.
	const ownList = "2,3 example.com/niwa/internal/removal\nalone example.com/niwa\nown example.com/niwa/internal/gate\n"
	half3, half4 := "removal ^(TestR|TestU)$", "removal ^(TestS|TestT)$"
	gate := "package example.com/niwa/internal/gate"
	part1, part2 := []string{"cli-a ^(TestE)$", "cli-b ^(TestI)$"}, []string{"cli-a ^(TestF)$", "cli-b ^(TestB|TestJ)$"}
	part3, part4 := []string{"cli-a ^(TestG)$", "cli-b ^(TestA|TestC)$", half3}, []string{"cli-a ^(TestH)$", "cli-b ^(TestD)$", half4}
	// dropped leaves TestI out of the half that has it, repeated has TestI in
	// the other half too.
	const (
		dropped  = "#!/bin/bash\nset -o pipefail\nif [ \"$1\" = 0b ]; then \"${0%/*}/real-shard.sh\" \"$@\" | sed s/TestI/TestE/; else \"${0%/*}/real-shard.sh\" \"$@\"; fi\n"
		repeated = "#!/bin/bash\n\"${0%/*}/real-shard.sh\" \"$@\"\nif [ \"$1\" = 0a ]; then echo TestI; fi\n"
	)
	for _, tc := range []struct {
		name  string
		index string
		fake  map[string]string
		red   bool
		runs  []string // in any order
		want  []string // in this order in the output
		lacks []string
	}{
		{name: "all pass, side by side", index: "0", fake: map[string]string{"together": "package cli-a cli-b"},
			runs: append(part1, gate), want: []string{wholeSplit, cliOK, "Slowest 25", half("a", "passed"), cliOK, "Slowest 25", half("b", "passed"), gateOK, gatePassed, cliPassed}, lacks: []string{"::error::"}},
		{name: "the package fails first", index: "0", fake: map[string]string{"package-exit": "1", "slow/cli-a": "", "slow/cli-b": ""}, red: true,
			runs: append(part1, gate), want: []string{cliOK, cliOK, gateFail, gateFailed, cliPassed}, lacks: []string{cliFailed}},
		{name: "the package fails last", index: "0", fake: map[string]string{"package-exit": "1", "slow/package": ""}, red: true,
			runs: append(part1, gate), want: []string{cliOK, cliOK, gateFail, gateFailed, cliPassed}, lacks: []string{cliFailed}},
		{name: "half a fails first", index: "0", fake: map[string]string{"cli-a-exit": "1", "slow/package": "", "slow/cli-b": ""}, red: true,
			runs: append(part1, gate), want: []string{"cli-a says why\n", cliFail, half("a", "1)"), cliOK, half("b", "passed"), gateOK, gatePassed, cliFailed + "1)"}, lacks: []string{gateFailed, half("b", "")}},
		{name: "half a fails last", index: "0", fake: map[string]string{"cli-a-exit": "1", "slow/cli-a": ""}, red: true,
			runs: append(part1, gate), want: []string{"cli-a says why\n", cliFail, half("a", "1)"), cliOK, half("b", "passed"), gateOK, gatePassed, cliFailed + "1)"}, lacks: []string{gateFailed, half("b", "")}},
		{name: "half b fails first", index: "0", fake: map[string]string{"cli-b-exit": "1", "slow/package": "", "slow/cli-a": ""}, red: true,
			runs: append(part1, gate), want: []string{cliOK, half("a", "passed"), "cli-b says why\n", cliFail, half("b", "1)"), gateOK, gatePassed, cliFailed + "1)"}, lacks: []string{gateFailed, half("a", "")}},
		{name: "half b fails last", index: "0", fake: map[string]string{"cli-b-exit": "1", "slow/cli-b": ""}, red: true,
			runs: append(part1, gate), want: []string{cliOK, half("a", "passed"), "cli-b says why\n", cliFail, half("b", "1)"), gateOK, gatePassed, cliFailed + "1)"}, lacks: []string{gateFailed, half("a", "")}},
		{name: "all fail", index: "0", fake: map[string]string{"cli-a-exit": "2", "cli-b-exit": "1", "package-exit": "1"}, red: true,
			runs: append(part1, gate), want: []string{cliFail, half("a", "2)"), cliFail, half("b", "1)"), gateFail, gateFailed, cliFailed + "1)"}},
		{name: "the package's run leaves no result", index: "0", fake: map[string]string{"kill": "package", "slow/cli-a": ""}, red: true,
			runs: append(part1, gate), want: []string{cliOK, cliOK, gateFailed + "unknown", cliPassed}},
		{name: "half a leaves no result", index: "0", fake: map[string]string{"kill": "cli-a", "slow/cli-b": ""}, red: true,
			runs: append(part1, gate), want: []string{half("a", "unknown"), cliOK, half("b", "passed"), gatePassed, cliFailed + "1)"}, lacks: []string{half("b", "")}},
		{name: "half b leaves no result", index: "0", fake: map[string]string{"kill": "cli-b", "slow/cli-a": ""}, red: true,
			runs: append(part1, gate), want: []string{cliOK, half("a", "passed"), half("b", "unknown"), gatePassed, cliFailed + "1)"}, lacks: []string{half("a", "")}},
		{name: "the part's tests can't be listed", index: "0", fake: map[string]string{"list-exit": "3", "slow/package": ""}, red: true,
			runs: []string{gate}, want: []string{"\nTestD\n", gateOK, gatePassed, cliFailed + "3)"}, lacks: []string{gateFailed}},
		{name: "the list holds no test", index: "0", fake: map[string]string{"tests": "", "slow/package": ""}, red: true,
			runs: []string{gate}, want: []string{gateOK, gatePassed, cliFailed}, lacks: []string{gateFailed}},
		{name: "the part gets no test", index: "1", fake: map[string]string{"tests": "TestE\n"}, red: true,
			want: []string{"::error::this shard picked no internal/cli tests", cliFailed + "1)"}},
		{name: "a half gets no test", index: "0", fake: map[string]string{"tests": "TestE\n"}, red: true,
			runs: []string{gate}, want: []string{"the part cli-mine-b.txt is empty", gatePassed, cliFailed + "1)"}},
		{name: "a test is in no half", index: "0", fake: map[string]string{"shard": dropped}, red: true,
			runs: []string{gate}, want: []string{"no part has these:\n  TestI\n", gatePassed, cliFailed + "1)"}},
		{name: "a test is in both halves", index: "0", fake: map[string]string{"shard": repeated}, red: true,
			runs: []string{gate}, want: []string{"the parts have these more than once:\n  TestI\n", gatePassed, cliFailed + "1)"}},
		{name: "half b finishes fewer tests than it was given", index: "1", fake: map[string]string{"cli-b-misses": "TestJ"}, red: true, runs: part2,
			want: []string{cliOK, half("a", "passed"), cliOK, "half b, asked for and finished: no part has these:\n  TestJ\n", unfinished("b"), cliFailed + "1)"}, lacks: []string{unfinished("a")}},
		{name: "half a finishes none of its tests", index: "1", fake: map[string]string{"cli-a-misses": "TestF"}, red: true, runs: part2,
			want: []string{cliOK, "half a, asked for and finished: the part cli-finished-a.txt is empty\n", unfinished("a"), cliOK, half("b", "passed"), cliFailed + "1)"}, lacks: []string{unfinished("b")}},
		{name: "half a's stream holds no JSON", index: "1", fake: map[string]string{"cli-a-garbled": ""}, red: true, runs: part2,
			want: []string{unfinished("a"), half("b", "passed"), cliFailed + "1)"}, lacks: []string{unfinished("b")}},
		{name: "a part with nothing beside it", index: "1", fake: map[string]string{"together": "cli-a cli-b"}, runs: part2,
			want: []string{cliOK, cliOK, cliPassed}, lacks: []string{"beside", "::error::"}},
		{name: "a part with nothing beside it fails", index: "1", fake: map[string]string{"cli-b-exit": "1"}, red: true,
			runs: part2, want: []string{cliOK, cliFail, cliFailed + "1)"}},
		{name: "the third part, with half of removal", index: "2", fake: map[string]string{"together": "removal cli-a cli-b"}, runs: part3,
			want: []string{cliOK, half("a", "passed"), cliOK, half("b", "passed"), "ok  \texample.com/niwa/internal/removal\t", "3 of 4: passed in ", cliPassed}, lacks: []string{"::error::"}},
		{name: "the fourth part, with the other half", index: "3", fake: map[string]string{"together": "removal cli-a cli-b"}, runs: part4,
			want: []string{cliOK, half("a", "passed"), cliOK, half("b", "passed"), "ok  \texample.com/niwa/internal/removal\t", "4 of 4: passed in ", cliPassed}, lacks: []string{"::error::"}},
		{name: "half of removal fails", index: "3", fake: map[string]string{"removal-exit": "1", "slow/cli-a": "", "slow/cli-b": ""}, red: true, runs: part4,
			want: []string{cliOK, cliOK, "FAIL\texample.com/niwa/internal/removal\t", removalFailed + "4 of 4: FAILED (exit 1)", cliPassed}},
		{name: "half of removal passes and leaves a test out", index: "2", fake: map[string]string{"removal-tests": "TestR"}, red: true, runs: part3,
			want: []string{cliOK, cliOK, "no part has these:\n  TestU\n", removalFailed + "3 of 4: FAILED (it didn't run the tests it was given)", cliPassed}},
		{name: "half of removal leaves no result", index: "2", fake: map[string]string{"kill": "removal"}, red: true, runs: part3,
			want: []string{cliOK, half("a", "passed"), cliOK, half("b", "passed"), removalFailed + "3 of 4: FAILED (exit unknown: the run left no status)", cliPassed}},
		{name: "a half of the part beside half of removal fails", index: "2", fake: map[string]string{"cli-a-exit": "1"}, red: true, runs: part3,
			want: []string{cliFail, half("a", "1)"), cliOK, half("b", "passed"), "3 of 4: passed in ", cliFailed + "1)"}, lacks: []string{removalFailed}},
		{name: "the job for one package", index: "own", fake: map[string]string{"beside": ownList},
			runs: []string{gate}, want: []string{"this shard runs example.com/niwa/internal/gate, with nothing beside it\n", gateOK + gatePassed[1:]}, lacks: []string{"::error::"}},
		{name: "the job for one package, and it fails", index: "own", fake: map[string]string{"beside": ownList, "package-exit": "1"}, red: true,
			runs: []string{gate}, want: []string{gateFail, gateFailed}, lacks: []string{gatePassed}},
		{name: "the job for one package, and none is named", index: "own", red: true,
			want: []string{"::error::this shard picked 0 packages, not one: []\n"}},
		{name: "the job for one package, and two are named", index: "own", fake: map[string]string{"beside": ownList + "own example.com/niwa/cmd\n"}, red: true,
			want: []string{"::error::this shard picked 2 packages, not one: [example.com/niwa/internal/gate example.com/niwa/cmd]\n"}},
		{name: "part 1 with no package beside it", index: "0", fake: map[string]string{"beside": ownList, "together": "cli-a cli-b"},
			runs: part1, want: []string{cliOK, cliOK, cliPassed}, lacks: []string{"beside", "::error::"}},
		{name: "the last job leaves the package with its own job out", index: "", fake: map[string]string{"beside": ownList},
			runs: []string{alone, others}, want: []string{"this shard runs 3 of 6 packages", alonePassed, othersPassed}, lacks: []string{"::error::"}},
		{name: "the last job, a new package in its second run", index: "", runs: []string{alone, others},
			want: []string{"this shard runs 3 of 6 packages", ", 1 of them first and alone\n", aloneOK, alonePassed, othersOK, othersPassed}, lacks: []string{"::error::"}},
		{name: "the last job's second run starts with the package named first", index: "",
			fake: map[string]string{"beside": "0 example.com/niwa/internal/gate\n2,3 example.com/niwa/internal/removal\nfirst example.com/niwa/internal/new\nalone example.com/niwa\n"},
			runs: []string{alone, "package example.com/niwa/internal/new example.com/niwa/cmd"}, want: []string{alonePassed, othersPassed}, lacks: []string{"::error::"}},
		{name: "no package is left for the last job's second run", index: "", red: true,
			fake: map[string]string{"beside": "0 example.com/niwa/cmd\n0 example.com/niwa/internal/gate\n1 example.com/niwa/internal/new\n2,3 example.com/niwa/internal/removal\nalone example.com/niwa\n"},
			want: []string{"::error::this shard picked no packages"}},
		{name: "no package is named to run alone", index: "", red: true,
			fake: map[string]string{"beside": "0 example.com/niwa/internal/gate\n2,3 example.com/niwa/internal/removal\n"},
			want: []string{"::error::this shard picked no packages"}},
		{name: "one of the other packages fails", index: "", fake: map[string]string{"package-exit": "1"}, red: true,
			runs: []string{alone, others}, want: []string{aloneOK, alonePassed, othersFail, othersFailed}, lacks: []string{aloneFailed}},
		{name: "the package alone fails", index: "", fake: map[string]string{"alone-exit": "1"}, red: true,
			runs: []string{alone, others}, want: []string{aloneFail, aloneFailed, othersOK, othersPassed}, lacks: []string{othersFailed}},
		{name: "both runs of the last job fail", index: "", fake: map[string]string{"alone-exit": "1", "package-exit": "1"}, red: true,
			runs: []string{alone, others}, want: []string{aloneFail, aloneFailed, othersFail, othersFailed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, runs, err := runMacOSUnitStep(t, tc.index, tc.fake)
			if (err != nil) != tc.red {
				t.Errorf("the step ended with %v; want it red: %v", err, tc.red)
			}
			if len(runs) != len(tc.runs) {
				t.Errorf("go test ran %q, want %q", runs, tc.runs)
			}
			for _, run := range tc.runs {
				if !strings.Contains("\n"+strings.Join(runs, "\n")+"\n", "\n"+run+"\n") {
					t.Errorf("go test ran %q, want %q among them", runs, run)
				}
			}
			rest := out
			for _, want := range tc.want {
				_, after, found := strings.Cut(rest, want)
				if !found {
					t.Errorf("the output lacks %q, or has it too early", want)
					continue
				}
				rest = after
			}
			for _, text := range tc.lacks {
				if strings.Contains(out, text) {
					t.Errorf("the output has %q", text)
				}
			}
			if t.Failed() {
				t.Logf("the output:\n%s", out)
			}
		})
	}
}
