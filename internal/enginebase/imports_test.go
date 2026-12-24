package enginebase

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const niwa = "github.com/tsukumogami/niwa/"

// mayImport is the packages of niwa's this one may import. None of them
// reaches internal/workspace, so an engine that needs none of a workspace's
// records doesn't bring it in.
var mayImport = []string{
	"internal/agent",
	"internal/agentplan",
	"internal/buildinfo",
	"internal/clidoc",
	"internal/config",
	"internal/filelock",
	"internal/jobstate",
	"internal/scrub",
}

func TestImportsStayBelowTheWorkspace(t *testing.T) {
	list := func(args ...string) []string {
		out, err := exec.Command("go", append([]string{"list"}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		var pkgs []string
		for _, p := range strings.Fields(string(out)) {
			if p, ok := strings.CutPrefix(p, niwa); ok {
				pkgs = append(pkgs, p)
			}
		}
		return pkgs
	}
	direct := list("-f", `{{join .Imports "\n"}}`, ".")
	if len(direct) == 0 {
		t.Fatal("go list names no import of niwa's")
	}
	for _, p := range direct {
		if !slices.Contains(mayImport, p) {
			t.Errorf("this package imports %s", p)
		}
	}
	all := list("-deps", ".")
	for _, above := range []string{"internal/workspace", "internal/removal", "internal/sessionlist", "internal/cli"} {
		if slices.Contains(all, above) {
			t.Errorf("this package reaches %s", above)
		}
	}
}
