package removal

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// ConfigDirVar is the variable Claude Code reads its config directory from.
const ConfigDirVar = "CLAUDE_CONFIG_DIR"

// ResolveJobsRoot gives the jobs root as Claude Code resolves it: the jobs
// directory under $CLAUDE_CONFIG_DIR when the variable is set, and
// ~/.claude/jobs when it isn't. lookup reads the environment and home is the
// person's home directory.
//
// The variable's value is used only when it is an absolute path that, once
// any trailing separators are dropped, already equals its cleaned form, so
// the root is exactly the path Claude Code uses. A trailing separator is
// accepted because it names the same directory, and because claudeconfig.Dir
// accepts it: the observer reads transcripts through that helper and job
// entries through this function, and the two must agree on the same value. A
// relative value, or one holding a "..", a "." or a repeated separator inside
// it, is an error naming the variable, and so is a value starting with "~",
// which is never expanded. A pass that gets an error keeps every unit: it
// can't tell which sessions are live.
func ResolveJobsRoot(lookup func(string) (string, bool), home string) (string, error) {
	if v, ok := lookup(ConfigDirVar); ok && v != "" {
		if !filepath.IsAbs(v) {
			return "", fmt.Errorf("%s is set to a path that isn't absolute", ConfigDirVar)
		}
		trimmed := strings.TrimRight(v, string(filepath.Separator))
		if trimmed == "" {
			// The filesystem root, however many separators spell it.
			trimmed = string(filepath.Separator)
		}
		if filepath.Clean(trimmed) != trimmed {
			return "", fmt.Errorf("%s is set to a path that isn't clean: it holds a \"..\", a \".\" or a repeated separator", ConfigDirVar)
		}
		return filepath.Join(trimmed, "jobs"), nil
	}
	if home == "" || !filepath.IsAbs(home) {
		return "", errors.New("the home directory can't be resolved, so the jobs root is unknown")
	}
	// Not claudeconfig.Dir: that reads a relative CLAUDE_CONFIG_DIR as unset,
	// and a removal pass that fell back to ~/.claude/jobs would find no job
	// entry for a session living elsewhere and take it for gone. The checks
	// above refuse such a value instead.
	return filepath.Join(home, ".claude", "jobs"), nil
}
