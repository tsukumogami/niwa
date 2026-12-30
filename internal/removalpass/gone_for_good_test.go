package removalpass

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// No permission to look at a path isn't an answer, even where the folder it is in
// can be listed.
func TestGoneForGood_WithoutPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		return // root looks at every path
	}
	parent := filepath.Join(t.TempDir(), "disk")
	must(t, os.MkdirAll(filepath.Join(parent, "there"), 0o700))
	must(t, os.Chmod(parent, 0o400))
	t.Cleanup(func() { must(t, os.Chmod(parent, 0o700)) })
	if _, err := os.ReadDir(parent); err != nil {
		t.Fatalf("the folder above can't be listed, so this shows nothing: %v", err)
	}
	for _, name := range []string{"there", "gone"} {
		if there, err := goneForGood(filepath.Join(parent, name)); there || err == nil {
			t.Errorf("%s: there %v, error %v; want an error", name, there, err)
		}
	}
}

// Only the caller's word that the instance is gone leaves out a wake for work in
// another folder that is gone. A path left empty by mistake doesn't.
func TestOwedWakeItems_AnEmptyPathIsNotGone(t *testing.T) {
	f := goneReview(t)
	f.oweOther(t, "its mapping", f.otherFolder(t, false))
	mappings, _, err := workspace.ReadSessionStore(f.root)
	must(t, err)
	if items := owedWakeItems(f.root, mappings, f.instance, "", false); len(items) != 1 {
		t.Errorf("%d reasons with an empty path, want one: %+v", len(items), items)
	}
	if items := owedWakeItems(f.root, mappings, f.instance, "", true); len(items) != 0 {
		t.Errorf("reasons for an instance that is gone: %+v", items)
	}
}

// A launch record niwa can't read keeps the review's record, since it may be of a
// session that worked in the review's instance. It does even where the lineage
// entry of the same dispatch gives another instance.
func TestGoneReviewHold_AnUnreadableLaunchRecord(t *testing.T) {
	for name, instance := range map[string]string{
		"with no lineage entry":            "",
		"of the review's instance":         "ws+a-aaaaaaaa",
		"of another instance that is gone": "ws+other",
	} {
		t.Run(name, func(t *testing.T) {
			f := goneReview(t)
			f.oweOther(t, "its mapping", f.otherFolder(t, false))
			wantFree(t, f.askGone())

			if instance != "" {
				must(t, workspace.CreateLineageEntry(f.root, lineage.Entry{
					DispatchID: thirdDispatch, Instance: instance, Agent: "claude", Origin: lineage.OriginDispatch,
					WrittenAt:      f.made.UTC().Format(time.RFC3339),
					ParentSession:  lineage.Link{Source: lineage.SourceNone},
					ParentDispatch: lineage.Link{Source: lineage.SourceNone},
					Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
				}))
			}
			must(t, os.WriteFile(f.launchRecord(thirdDispatch), []byte("{"), 0o600))
			wantUntold(t, f.askGone(), "launch record "+thirdDispatch+".json")
		})
	}
}
