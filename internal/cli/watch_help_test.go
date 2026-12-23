package cli

import (
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// watch --once's help names watch_max_staged, its default, and what 0 means,
// and how to set it, so the cap can be found without reading the source.
func TestWatchHelpNamesWatchMaxStaged(t *testing.T) {
	help := strings.Join(strings.Fields(watchCmd.Long), " ")
	for _, want := range []string{
		"watch_max_staged",
		"0 (the default) means a cap of " + strconv.Itoa(watch.DefaultMaxStaged),
		"a negative value is refused",
		"niwa config set watch-max-staged",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("watch help doesn't say %q:\n%s", want, watchCmd.Long)
		}
	}
}
