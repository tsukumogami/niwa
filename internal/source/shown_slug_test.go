package source

import (
	"strings"
	"testing"
)

// A URL given in a slug's place is refused, and quoted without its login.
func TestParseErrorsShowNoLogin(t *testing.T) {
	for slug, want := range map[string]string{
		"https://made-up:pw@host/org/repo":      `source slug "https://host/org/repo" `,
		"made-up:pw@host/org/repo":              `source slug "host/org/repo" `,
		"made-up-token@host/org/repo":           `source slug "host/org/repo" `,
		"https://made-up:org/repo@v1":           `source slug "the configured source" `,
		"https://host/org/repo?token=made-up@x": `source slug "https://host/org/repo" `,
		"https://made-up token@host/org/repo":   `source slug "https://host/org/repo" contains whitespace`,
		"org/repo@v1:.niwa":                     `source slug "org/repo@v1:.niwa" has separator`,
		" https://app:made-up@host/org/repo":    `source slug "the configured source" contains whitespace`,
		"org/repo?token=made-up x":              `source slug "org/repo" contains whitespace`,
		" org/repo":                             `source slug " org/repo" contains whitespace`,
		"ssh:/app:made-up@host/repo":            `source slug "the configured source" `,
		"https//app:made-up@host/org/repo":      `source slug "the configured source" `,
	} {
		_, err := Parse(slug)
		if err == nil {
			t.Errorf("%q is taken", slug)
			continue
		}
		if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "made-up") {
			t.Errorf("the error is %q, want %q in it and nothing of the login", err, want)
		}
	}
}
