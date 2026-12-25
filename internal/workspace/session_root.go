package workspace

// SessionRootNames are the entries at an instance's root that Claude Code, or
// the git it runs, loads outside the sandbox for a session started there. A
// session niwa watch stages can't write them.
var SessionRootNames = []string{".claude", "CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", ".git"}

// SessionPlaceholderName reports whether an empty regular file called name at
// an instance's root may be the sandbox's own: one of SessionRootNames but
// .claude, which niwa always writes. Claude Code's Linux sandbox denies a
// write to a path that doesn't exist by mounting a placeholder over it, and
// the empty file it mounts on can stay behind.
func SessionPlaceholderName(name string) bool {
	switch name {
	case "CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", ".git":
		return true
	}
	return false
}
