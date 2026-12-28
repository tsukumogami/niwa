package removalpass

import (
	"strings"
	"testing"
)

// Both sources are written as every other message writes them: over ssh the
// account's name stays, and everywhere else the login goes.
func TestSourcesDifferShowsBothSources(t *testing.T) {
	for fetched, want := range map[string]string{
		"git@github.com:org/repo.git":                             "and git@github.com:org/repo.git where",
		"ssh://git:made-up-pw@github.com/org/repo.git":            "and ssh://git@github.com/org/repo.git where",
		"https://made-up-user:made-up-pw@github.com/org/repo.git": "and https://github.com/org/repo.git where",
	} {
		err := sourcesDiffer("org/repo:some/folder", fetched)
		if err == nil {
			t.Fatal("the sources are taken as one")
		}
		if text := err.Error(); strings.Contains(text, "made-up") || !strings.Contains(text, want) || !strings.Contains(text, "overlays: org/repo:some/folder as") {
			t.Errorf("the error is %q, want %q in it", text, want)
		}
	}
}
