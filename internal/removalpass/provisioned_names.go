package removalpass

import (
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
)

// ProvisionedNamesFromConfig is every path at an instance's top level (and
// each group's) that provisioning writes under the workspace configuration:
// the context files, the .claude directory, a group's context file and the
// files the configuration's [instance.files] put at the root. A name ending in
// "/" is a directory whose contents aren't read. Only a regular file or a real
// directory with such a name counts as provisioning output, and only where the
// directory has no managed-files record.
//
// This is the known limitation of reading a directory with no record: a file an
// older configuration wrote, or a file in a directory this list skips, isn't
// recognized here; the first keeps the root, the second isn't read.
func ProvisionedNamesFromConfig(cfg *config.WorkspaceConfig) []string {
	names := []string{
		"CLAUDE.md", "AGENTS.md",
		"workspace-context.md", "CLAUDE.overlay.md", "CLAUDE.global.md",
		".claude/",
	}
	if cfg == nil {
		return names
	}
	groups := make([]string, 0, len(cfg.Groups))
	for g := range cfg.Groups {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		if g == "" || strings.ContainsAny(g, `/\`) || g == "." || g == ".." {
			continue
		}
		names = append(names, g+"/CLAUDE.md", g+"/AGENTS.md")
	}
	dests := make([]string, 0, len(cfg.Instance.Files))
	for _, dest := range cfg.Instance.Files {
		dests = append(dests, dest)
	}
	sort.Strings(dests)
	for _, dest := range dests {
		clean := path.Clean(filepath.ToSlash(dest))
		if dest == "" || strings.HasSuffix(dest, "/") || path.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, "../") {
			continue
		}
		names = append(names, clean)
	}
	return names
}
