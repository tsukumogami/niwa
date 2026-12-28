package removal

import (
	"strings"
	"testing"
)

func TestResolveJobsRootNamesTheVariableWithoutItsValue(t *testing.T) {
	for value, want := range map[string]string{
		"made-up-token":     "CLAUDE_CONFIG_DIR is set to a path that isn't absolute",
		"/a/../made-up-tok": "CLAUDE_CONFIG_DIR is set to a path that isn't clean",
	} {
		_, err := ResolveJobsRoot(func(string) (string, bool) { return value, true }, "/home/p")
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "made-up") {
			t.Errorf("the error is %v, want %q in it without the value", err, want)
		}
	}
}
