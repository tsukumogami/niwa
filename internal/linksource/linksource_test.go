package linksource

import (
	"maps"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/vocabcheck"
)

// TestKnownListsEveryConstant fails when a source constant is added to this
// package without being listed in Known, and when Known holds a value no
// constant declares, or holds one twice.
func TestKnownListsEveryConstant(t *testing.T) {
	consts := vocabcheck.StringConsts(t, ".", "")
	if len(consts) == 0 {
		t.Fatal("found no string constants in the package")
	}
	vocabcheck.SameSet(t, "Known", Known, "the package's constants", slices.Collect(maps.Values(consts)))
}

// TestDispatchLineageGuideTable fails when the dispatch lineage guide's
// source table names a value Known doesn't hold, or leaves a known source
// out.
func TestDispatchLineageGuideTable(t *testing.T) {
	doc := vocabcheck.ReadGuide(t, "dispatch-lineage.md")
	got := vocabcheck.TableFirstColumn(t, doc, "| Source | Meaning |")
	vocabcheck.SameSet(t, "Known", Known, "dispatch-lineage.md's source table", got)
}

// TestAuthorityGrantsGuideSourceRows fails when a row of the authority grants
// guide that lists a lineage link source names a value Known doesn't hold.
// Each row lists only the sources its field can carry, so the check runs one
// way.
func TestAuthorityGrantsGuideSourceRows(t *testing.T) {
	doc := vocabcheck.ReadGuide(t, "authority-grants.md")
	for _, field := range []string{"`parent_session_source`", "`dispatch_source`", "`session_source`"} {
		for _, v := range vocabcheck.RowValues(t, doc, field) {
			if !slices.Contains(Known, v) {
				t.Errorf("authority-grants.md's %s row names %q, which linksource.Known doesn't hold", field, v)
			}
		}
	}
}
