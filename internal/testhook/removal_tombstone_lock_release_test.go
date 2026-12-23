//go:build !niwa_functional

package testhook

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRelease_RemovalAtTombstoneLockRunsNothing checks the untagged build never
// runs the plant command at the tombstone lock, whatever the environment says.
func TestRelease_RemovalAtTombstoneLockRunsNothing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "planted")
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_CMD", "touch "+marker)
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_AT", StageTombstoneLock)
	RemovalAtTombstoneLock("/workspace/instance")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a release build ran the plant command at the tombstone lock")
	}
}

// TestRelease_RemovalAfterRecordRunsNothing checks the untagged build never
// runs the plant command after the removal record, whatever the environment
// says.
func TestRelease_RemovalAfterRecordRunsNothing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "planted")
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_CMD", "touch "+marker)
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_AT", StageRemovalRecord)
	if RemovalAfterRecord("/workspace/instance") {
		t.Error("a release build forced the record write to fail")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a release build ran the plant command after the removal record")
	}
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_CMD", "exit 1")
	if RemovalAfterRecord("/workspace/instance") {
		t.Error("a release build forced the record write to fail on a failing plant command")
	}
}

// TestRelease_RemovalBeforeDeleteRunsNothing checks the untagged build never
// runs the plant command before the instance's directory is deleted.
func TestRelease_RemovalBeforeDeleteRunsNothing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "planted")
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_CMD", "touch "+marker)
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_AT", StageBeforeDelete)
	RemovalBeforeDelete("/workspace/instance")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a release build ran the plant command before the delete")
	}
}
