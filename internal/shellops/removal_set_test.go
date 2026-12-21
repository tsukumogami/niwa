package shellops

import "testing"

// A set that writes zsh's path array (set -A) or turns on an option the
// walker doesn't know to be harmless stops removal by name, as a PATH= word
// does, on its own and not only through the unresolved operation set leaves.
// One that only turns on errexit, nounset, xtrace or pipefail, or sets the
// positional parameters, doesn't.
func TestRemovalByNameSet(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"set -A path /tmp/x; rm -rf a/*", false},
		{"set +A path /tmp/x; rm -rf a/*", false},
		{"set -eA path /tmp/x; rm -rf a/*", false},
		{"command set -A path /tmp/x; rm -rf a/*", false},
		{"set -o globstarshort; rm -rf a/*", false},
		{"set -o chaselinks; rm -rf a/*", false},
		{"set +o nullglob; rm -rf a/*", false},
		{"set -eo chaselinks; rm -rf a/*", false},
		{"set -e -o chaselinks; rm -rf a/*", false},
		{`set -o "$x"; rm -rf a/*`, false},
		{`set "$x"; rm -rf a/*`, false},
		{"PATH=/tmp/x; rm -rf a/*", false},
		{"rm -rf a/*", true},
		{"set -e; rm -rf a/*", true},
		{"set -eux; rm -rf a/*", true},
		{"set -eo pipefail; rm -rf a/*", true},
		{"set -o errexit; rm -rf a/*", true},
		{"set -- a b; rm -rf a/*", true},
		{"set -- -A path; rm -rf a/*", true},
	} {
		if got := Classify(tc.line, Options{Cwd: "/w"}).RemovalByName; got != tc.want {
			t.Errorf("%s: RemovalByName %v, want %v", tc.line, got, tc.want)
		}
	}
}
