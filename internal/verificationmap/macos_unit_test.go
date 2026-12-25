package verificationmap

import (
	"fmt"
	"strings"
	"testing"
)

// unit-suite.sh checks that the three parts cli-shard.sh picks hold every
// internal/cli test once. These two texts are what makes the macOS jobs run
// those three parts: each index once, given to the same script and list.
const (
	macOSUnitMatrix = `      matrix:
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

	macOSUnitPick = `scripts/ci/cli-shard.sh "$CLI_INDEX" "$RUNNER_TEMP/cli-all.txt" scripts/ci/cli-pinned-tests.txt > "$RUNNER_TEMP/cli-mine.txt"` + "\n"
)

func TestTheMacOSUnitJobsRunEveryPart(t *testing.T) {
	workflow := readRepo(t, testsYML)
	if err := checkMacOSUnitJobs(workflow); err != nil {
		t.Error(err)
	}
	for what, edit := range map[string][2]string{
		"a part is left out":   {"          - part: internal/cli 3 of 3\n            cli_index: '2'\n", ""},
		"a part runs twice":    {"cli_index: '2'", "cli_index: '1'"},
		"another list is used": {`cli-shard.sh "$CLI_INDEX" "$RUNNER_TEMP/cli-all.txt"`, `cli-shard.sh "$CLI_INDEX" "$RUNNER_TEMP/cli-some.txt"`},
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
// internal/cli's tests once, or nil when they do.
func checkMacOSUnitJobs(workflow string) error {
	job := block(strings.SplitAfter(withoutComments(workflow), "\n"), "  macos-unit:\n")
	if got := block(strings.SplitAfter(job, "\n"), "      matrix:\n"); got != macOSUnitMatrix {
		return fmt.Errorf("the matrix of macos-unit in %s changed. Check that its jobs still run each part cli-shard.sh picks once, then update the text here.\ngot:\n%s\nwant:\n%s", testsYML, got, macOSUnitMatrix)
	}
	if !strings.Contains(job, macOSUnitPick) {
		return fmt.Errorf("macos-unit in %s no longer picks its tests with this line: %s", testsYML, macOSUnitPick)
	}
	return nil
}
