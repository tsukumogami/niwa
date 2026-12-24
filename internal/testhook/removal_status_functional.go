//go:build niwa_functional

package testhook

import (
	"os"
	"os/exec"
)

// removalPlantAtEnv names the stage the plant command runs at, StageRule,
// StageReread or StageScan, and removalPlantCmdEnv the command.
const (
	removalPlantAtEnv  = "NIWA_TEST_REMOVAL_PLANT_AT"
	removalPlantCmdEnv = "NIWA_TEST_REMOVAL_PLANT_CMD"
)

// RemovalBeforeStatus runs the command NIWA_TEST_REMOVAL_PLANT_CMD names,
// with /bin/sh, when NIWA_TEST_REMOVAL_PLANT_AT names stage: only in the test
// build. The removal path calls it between a repository's configuration read
// and the git status after it, so a scenario can write a key into the
// repository's configuration in that window, as a process still alive in
// the instance could. The command gets the repository as
// NIWA_PLANT_GIT_DIR and NIWA_PLANT_WORK_TREE and runs once per call; what
// it prints and how it exits are ignored.
func RemovalBeforeStatus(stage, gitDir, workTree string) {
	cmdText := os.Getenv(removalPlantCmdEnv)
	if cmdText == "" || os.Getenv(removalPlantAtEnv) != stage {
		return
	}
	cmd := exec.Command("/bin/sh", "-c", cmdText)
	cmd.Env = append(os.Environ(), "NIWA_PLANT_GIT_DIR="+gitDir, "NIWA_PLANT_WORK_TREE="+workTree)
	_ = cmd.Run()
}

// RemovalBeforeRule lets a unit's scan finish before its rule starts when the
// plant command is set for StageRule: only in the test build. niwa reap
// --verdict-only runs the two at once, so a key planted at the rule's point
// could otherwise land between the scan's own check and its status.
func RemovalBeforeRule(waitForScan func()) {
	if os.Getenv(removalPlantCmdEnv) == "" || os.Getenv(removalPlantAtEnv) != StageRule {
		return
	}
	waitForScan()
}

// RemovalAtTombstoneLock runs the plant command when NIWA_TEST_REMOVAL_PLANT_AT
// names StageTombstoneLock: only in the test build. The name is the stage a
// functional scenario plants a command at, kept from when the pass renamed an
// instance to a tombstone. The pass calls it after the re-read and before the
// flip of the marker to removing, so a scenario can stand in for a writer
// that lands in that window.
func RemovalAtTombstoneLock(instancePath string) {
	cmdText := os.Getenv(removalPlantCmdEnv)
	if cmdText == "" || os.Getenv(removalPlantAtEnv) != StageTombstoneLock {
		return
	}
	cmd := exec.Command("/bin/sh", "-c", cmdText)
	cmd.Env = append(os.Environ(), "NIWA_PLANT_INSTANCE_PATH="+instancePath)
	_ = cmd.Run()
}

// RemovalBeforeDelete runs the plant command when NIWA_TEST_REMOVAL_PLANT_AT
// names StageBeforeDelete: only in the test build. Cleanup, destroy and watch
// discard call it right before they delete the instance's directory, so a scenario can make
// that deletion fail partway, as a read-only directory would.
func RemovalBeforeDelete(instancePath string) {
	cmdText := os.Getenv(removalPlantCmdEnv)
	if cmdText == "" || os.Getenv(removalPlantAtEnv) != StageBeforeDelete {
		return
	}
	cmd := exec.Command("/bin/sh", "-c", cmdText)
	cmd.Env = append(os.Environ(), "NIWA_PLANT_INSTANCE_PATH="+instancePath)
	_ = cmd.Run()
}

// RemovalAfterRecord runs the plant command when NIWA_TEST_REMOVAL_PLANT_AT
// names StageRemovalRecord: only in the test build. Every removal path calls
// it right after it wrote a removal record and before it removes anything,
// so a scenario can make a later step keep the unit. A command that exits
// non-zero forces the record write to fail: it returns true, and the caller
// takes the record back and keeps the instance as for a write that failed.
func RemovalAfterRecord(path string) (failed bool) {
	cmdText := os.Getenv(removalPlantCmdEnv)
	if cmdText == "" || os.Getenv(removalPlantAtEnv) != StageRemovalRecord {
		return false
	}
	cmd := exec.Command("/bin/sh", "-c", cmdText)
	cmd.Env = append(os.Environ(), "NIWA_PLANT_INSTANCE_PATH="+path)
	return cmd.Run() != nil
}
