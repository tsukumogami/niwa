package gate

import "strings"

// niwaFiles are the names niwa's own code reads or writes in the .niwa
// directory of an instance or a worktree, and rootFiles the ones it does only
// in a workspace root's, whose .niwa is its configuration. They count there
// before the file exists: a write of one is niwa's file, whatever the
// directory holds. TestNiwaFilesListed reads the names out of the code and
// fails on one that is missing from both.
var niwaFiles = foldedSet(
	"attach.lock",
	"attach.state",
	"attach.state.tmp",
	"authority.json",
	"capture-pending.json",
	"cleanup-aside.json",
	"discard.json",
	"dispatch-pending",
	"dispatch-prompts",
	"dispatch-retain",
	"first-read.done",
	"first-read.json",
	"instance.json",
	"keep.json",
	"launch-plugins.json",
	"launch-settings.json",
	"marketplaces",
	"pids",
	"plugin",
	"retired.json",
	"root-session.json",
	"sessions",
	"unit.json",
	"workspace.toml",
)

var rootFiles = foldedSet(
	".git",
	".niwa-snapshot-manifest",
	".niwa-snapshot.toml",
	"claude",
	"env",
	"hooks",
	"provider-auth.toml",
	"watch",
	"watch-document-failures.json",
	"watch-handled",
	"watch-launch-failures.json",
	"worktree-hooks",
)

func foldedSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[foldKey(n)] = true
	}
	return set
}

// isNiwaFile reports whether name, folded (foldKey), is one of niwaFiles or,
// in a workspace root's .niwa, of rootFiles, or one of the files whose name
// niwa makes up: what a dispatch captures of its agent's output,
// dispatch-<program>.out and .err, and the temporary file beside
// instance.json.
func isNiwaFile(name string, root bool) bool {
	return niwaFiles[name] || root && rootFiles[name] ||
		strings.HasPrefix(name, foldKey("dispatch-")) && (strings.HasSuffix(name, foldKey(".out")) || strings.HasSuffix(name, foldKey(".err"))) ||
		strings.HasPrefix(name, foldKey("instance.json.tmp-"))
}
