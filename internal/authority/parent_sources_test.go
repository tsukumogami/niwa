package authority

import (
	"maps"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/vocabcheck"
)

// TestParentSourcesListsEveryConstant fails when a parent_dispatch_source
// constant is added without being listed in ParentSources, the list
// ParseRecord reads, or when the list holds a value no constant declares.
func TestParentSourcesListsEveryConstant(t *testing.T) {
	consts := vocabcheck.StringConsts(t, ".", "ParentSource")
	if len(consts) == 0 {
		t.Fatal("found no ParentSource constants in the package")
	}
	vocabcheck.SameSet(t, "ParentSources", ParentSources, "the ParentSource constants", slices.Collect(maps.Values(consts)))
}

// TestParentSourcesGuide fails when the authority grants guide's
// parent_dispatch_source table or record row names a value ParentSources
// doesn't hold, or the table leaves one out.
func TestParentSourcesGuide(t *testing.T) {
	doc := vocabcheck.ReadGuide(t, "authority-grants.md")
	table := vocabcheck.TableFirstColumn(t, doc, "| Value | How the parent was found |")
	vocabcheck.SameSet(t, "ParentSources", ParentSources, "authority-grants.md's parent link table", table)
	row := vocabcheck.RowValues(t, doc, "`parent_dispatch_id`, `parent_dispatch_source`")
	vocabcheck.SameSet(t, "ParentSources", ParentSources, "authority-grants.md's parent_dispatch_source row", row)
}

// TestParseRecordKeepsEveryParentSource pins that ParseRecord keeps each
// listed value as stored, with its parent id, now that it reads the list.
// An unlisted value reading as none is TestParseRecord_UnknownParentDispatchSource.
func TestParseRecordKeepsEveryParentSource(t *testing.T) {
	const parent = "1c8d5b2f-3a4e-4f60-9bac-1d2e3f4a5b6c"
	for _, src := range ParentSources {
		r := mustParse(t, doc(t, map[string]any{"parent_dispatch_source": src, "parent_dispatch_id": parent}))
		if r.ParentDispatchSource != src || r.ParentDispatchID != parent {
			t.Errorf("%s: parent %q from %q, want %q from %s", src, r.ParentDispatchID, r.ParentDispatchSource, parent, src)
		}
	}
}
