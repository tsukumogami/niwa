package fixturews

import (
	"os"
	"slices"
	"testing"
)

// Use leaves CI as the caller has it, set or not, and nothing else of the
// caller's environment.
func TestUseKeepsCIAlone(t *testing.T) {
	const callers = "NIWA_FIXTUREWS_TEST_OF_THE_CALLER"
	for name, set := range map[string][]string{"true": {"CI=true"}, "empty": {"CI="}, "unset": nil} {
		t.Run(name, func(t *testing.T) {
			// Setenv first, so that the test's end puts the variable back.
			t.Setenv("CI", "true")
			if set == nil {
				must(t, os.Unsetenv("CI"))
			} else {
				t.Setenv("CI", set[0][len("CI="):])
			}
			t.Setenv(callers, "x")
			t.Setenv("GITHUB_TOKEN", "x")
			w := &Workspace{Home: t.TempDir()}
			want := append(w.Env(), set...)
			w.Use(t)
			got := os.Environ()
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("after Use the environment is %q, want %q", got, want)
			}
		})
	}
}
