package removalpass

import (
	"os"
	"testing"
)

// Only GoneReviewHold may take a missing folder for an instance that is gone for
// good. A command that finds no folder where it saw one a moment ago, because
// somebody is moving it, still hears of a wake it may be owed.
func TestOwedWakeItems_OfAFolderThatIsMissing(t *testing.T) {
	f := goneReview(t)
	f.oweOther(t, "its mapping", f.otherFolder(t, false))
	if items := OwedWakeItems(f.root, f.instance); len(items) != 1 {
		t.Errorf("%d reasons, want one: %+v", len(items), items)
	}
	must(t, os.MkdirAll(f.otherFolder(t, true), 0o700))
	if items := OwedWakeItems(f.root, f.instance); len(items) != 0 {
		t.Errorf("a wake owed for work in a folder that is there: %+v", items)
	}
}
