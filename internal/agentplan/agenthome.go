package agentplan

import (
	"path/filepath"
	"strings"
)

// The agent-home rule: where an agent's own state directory is, given the
// developer's home and the agent's relocation variable.
//
// Every reader and writer of a file under an agent's own directory resolves
// it here, so the refusal below holds the same way for all of them -- the
// session-record and lock readers in removal, the Codex trust writer and the
// MCP-name reader in workspace.

// AgentDir resolves the agent's own state directory: the value of HomeEnv when
// it is set, otherwise the first component of HomePath under home.
//
// home and lookupEnv are parameters rather than direct reads so callers stay
// offline-testable. It returns "" when the directory can't be named: the
// agent declares no HomePath, home is empty and the variable is unset, or the
// variable is set to something that isn't an absolute path (see
// HomeOverrideRefused). Every caller reads "" as "can't tell", never as a
// path to try.
func (r SessionRecords) AgentDir(home string, lookupEnv func(string) string) string {
	if len(r.HomePath) == 0 {
		return ""
	}
	if override, set := r.homeOverride(lookupEnv); set {
		if !filepath.IsAbs(override) {
			return ""
		}
		return filepath.Join(override)
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, r.HomePath[0])
}

// HomeOverrideRefused reports whether HomeEnv is set, read through lookupEnv,
// to a value that isn't an absolute path. A value starting with "~" counts:
// nothing expands it.
//
// Such a value is refused rather than resolved. Taken as given it would
// resolve against niwa's own working directory, which names nothing the agent
// wrote or reads, and falling back to the default directory under home would
// be worse: a liveness reader would find no record there for a session living
// elsewhere and take it for gone, and a writer would edit a file the agent
// never loads.
func (r SessionRecords) HomeOverrideRefused(lookupEnv func(string) string) bool {
	override, set := r.homeOverride(lookupEnv)
	return set && !filepath.IsAbs(override)
}

// HomeOverride returns HomeEnv's value, trimmed, read through lookupEnv. It
// is for callers that name the refused value in a message; resolving a path
// goes through AgentDir.
func (r SessionRecords) HomeOverride(lookupEnv func(string) string) string {
	v, _ := r.homeOverride(lookupEnv)
	return v
}

// homeOverride is the agent's home override, trimmed, and whether it is set
// at all. A blank value is unset.
func (r SessionRecords) homeOverride(lookupEnv func(string) string) (string, bool) {
	if r.HomeEnv == "" || lookupEnv == nil {
		return "", false
	}
	v := strings.TrimSpace(lookupEnv(r.HomeEnv))
	return v, v != ""
}
