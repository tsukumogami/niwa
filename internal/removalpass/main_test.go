package removalpass

import (
	"os"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// TestMain gives the tests here no home. One that reads the agents' session
// records sets HOME to a folder of its own first (fixturews.Workspace.Use), and
// one that forgets fails here instead of reading whatever is there.
func TestMain(m *testing.M) {
	if err := os.Unsetenv("HOME"); err != nil {
		panic(err)
	}
	CallerRecordsHome = fixturews.RecordsHome
	os.Exit(m.Run())
}

// A test that forgets to set a home of its own can't read session records.
func TestSessionRecordsNeedAHomeOfTheTest(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("the records were looked up with no home set")
		}
	}()
	ResumedRunningID("11111111-1111-4111-8111-111111111111", t.TempDir(), t.TempDir())
}
