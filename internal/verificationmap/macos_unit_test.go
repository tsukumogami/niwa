package verificationmap

import (
	"fmt"
	"strings"
	"testing"
)

// unit-suite.sh checks that the three parts cli-shard.sh picks hold every
// internal/cli test once. The matrix gives each macOS job one of the three
// indexes, and macOSUnitLines are the lines that turn it into the tests the job
// runs: the index, the full list, the part picked from it, and go test over it.
const macOSUnitMatrix = `      matrix:
        include:
          - part: internal/cli 1 of 3
            cli_index: '0'
          - part: internal/cli 2 of 3
            cli_index: '1'
          - part: internal/cli 3 of 3
            cli_index: '2'
          - part: other packages
            cli_index: ''
`

var macOSUnitLines = []string{
	`          CLI_INDEX: ${{ matrix.cli_index }}`,
	`            go test -race -list '.*' ./internal/cli > "$RUNNER_TEMP/cli-list.txt"`,
	`            grep -E '^(Test|Example|Fuzz)' "$RUNNER_TEMP/cli-list.txt" | LC_ALL=C sort > "$RUNNER_TEMP/cli-all.txt"`,
	`            scripts/ci/cli-shard.sh "$CLI_INDEX" "$RUNNER_TEMP/cli-all.txt" scripts/ci/cli-pinned-tests.txt > "$RUNNER_TEMP/cli-mine.txt"`,
	`            go test -race -timeout 30m -json -run "^($(paste -s -d '|' "$RUNNER_TEMP/cli-mine.txt"))\$" ./internal/cli > "$RUNNER_TEMP/cli-test.json" || status=$?`,
}

func TestTheMacOSUnitJobsRunEveryPart(t *testing.T) {
	workflow := readRepo(t, testsYML)
	if err := checkMacOSUnitJobs(workflow); err != nil {
		t.Error(err)
	}
	for what, edit := range map[string][2]string{
		"a part is left out":    {"          - part: internal/cli 3 of 3\n            cli_index: '2'\n", ""},
		"a part runs twice":     {"cli_index: '2'", "cli_index: '1'"},
		"every job gets part 1": {"CLI_INDEX: ${{ matrix.cli_index }}", "CLI_INDEX: '0'"},
		"the list is cut":       {"go test -race -list '.*'", "go test -race -list 'TestA.*'"},
		"examples are dropped":  {"grep -E '^(Test|Example|Fuzz)'", "grep -E '^(Test|Fuzz)'"},
		"another list is used":  {`cli-shard.sh "$CLI_INDEX" "$RUNNER_TEMP/cli-all.txt"`, `cli-shard.sh "$CLI_INDEX" "$RUNNER_TEMP/cli-some.txt"`},
		"tests are skipped":     {"go test -race -timeout 30m -json -run", "go test -race -timeout 30m -json -skip TestReap -run"},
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
// internal/cli's tests once, or nil when their matrix and macOSUnitLines are as
// they are here. It doesn't see a line added between those.
func checkMacOSUnitJobs(workflow string) error {
	job := block(strings.SplitAfter(withoutComments(workflow), "\n"), "  macos-unit:\n")
	if got := block(strings.SplitAfter(job, "\n"), "      matrix:\n"); got != macOSUnitMatrix {
		return fmt.Errorf("the matrix of macos-unit in %s changed. Check that its jobs still run each part cli-shard.sh picks once and that prepare-release.yml names each job, then update the text here.\ngot:\n%s\nwant:\n%s", testsYML, got, macOSUnitMatrix)
	}
	for _, line := range macOSUnitLines {
		if strings.Count(job, line+"\n") != 1 {
			return fmt.Errorf("macos-unit in %s doesn't have this line once. Check that its jobs still run each part cli-shard.sh picks once, then update it here: %s", testsYML, line)
		}
	}
	return nil
}
