package cli

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/linksource"
)

// TestAuthorityCheckHelpNamesKnownSources fails when the source list in
// `niwa authority check --help` names a value internal/linksource doesn't
// know, so a source renamed there can't leave the help behind. It checks one
// way on purpose: the help lists only the sources a link with an id carries,
// so stripped and none are rightly absent from it.
func TestAuthorityCheckHelpNamesKnownSources(t *testing.T) {
	long := strings.Join(strings.Fields(newAuthorityCheckCmd().Long), " ")
	m := regexp.MustCompile(`the source its link recorded \(([^)]*)\)`).FindStringSubmatch(long)
	if m == nil {
		t.Fatal("the help no longer lists the link sources the way this test reads them")
	}
	values := strings.FieldsFunc(strings.ReplaceAll(m[1], " or ", ","), func(r rune) bool { return r == ',' || r == ' ' })
	if len(values) == 0 {
		t.Fatalf("the help's source list %q names no value", m[1])
	}
	for _, v := range values {
		if !slices.Contains(linksource.Known, v) {
			t.Errorf("the help names source %q, which linksource.Known doesn't hold", v)
		}
	}
}
