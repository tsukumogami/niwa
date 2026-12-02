package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ListedRepo is one repository of a list-made workspace: its name, the group
// it is cloned under, and its clone URL.
type ListedRepo struct {
	Name  string
	Group string
	URL   string
}

// listNamePattern is the name grammar niwa workspace make holds a workspace
// name, a repository name and a group to.
var listNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidListName reports whether name fits the name grammar: letters, digits,
// '.', '_' and '-', starting with a letter or a digit, and never .git or
// .niwa in any case.
func ValidListName(name string) bool {
	if !listNamePattern.MatchString(name) {
		return false
	}
	switch strings.ToLower(name) {
	case ".git", ".niwa":
		return false
	}
	return true
}

// listConfigHeader opens every configuration ScaffoldFromList writes.
const listConfigHeader = "# Written by `niwa workspace make` from a repository list.\n" +
	"# Edit it like any other workspace configuration.\n" +
	"# setup_dir = \"\" keeps each repository's setup scripts from running;\n" +
	"# delete the line for a repository you trust to run them.\n"

// ScaffoldFromList writes dir/.niwa/workspace.toml for a workspace named name
// holding repos, in the order given: one group table per distinct group, in
// the order the groups first appear, and one repository table per repository
// with its url, its group and setup_dir = "". The .niwa directory must
// already exist; the caller claims it. A name or group outside the name
// grammar, or a duplicate repository name, is refused before anything is
// written.
func ScaffoldFromList(dir, name string, repos []ListedRepo) error {
	if !ValidListName(name) {
		return fmt.Errorf("workspace name %q breaks the name grammar", name)
	}
	seen := map[string]bool{}
	var groups []string
	groupSeen := map[string]bool{}
	for _, r := range repos {
		if !ValidListName(r.Name) {
			return fmt.Errorf("repository name %q breaks the name grammar", r.Name)
		}
		if !ValidListName(r.Group) {
			return fmt.Errorf("group %q breaks the name grammar", r.Group)
		}
		if seen[r.Name] {
			return fmt.Errorf("repository name %q is given twice", r.Name)
		}
		seen[r.Name] = true
		if !groupSeen[r.Group] {
			groupSeen[r.Group] = true
			groups = append(groups, r.Group)
		}
	}

	var b strings.Builder
	b.WriteString(listConfigHeader)
	b.WriteString("\n[workspace]\n")
	fmt.Fprintf(&b, "name = %s\n", tomlBasicString(name))
	for _, g := range groups {
		fmt.Fprintf(&b, "\n[groups.%s]\n", tomlKey(g))
	}
	for _, r := range repos {
		fmt.Fprintf(&b, "\n[repos.%s]\n", tomlKey(r.Name))
		fmt.Fprintf(&b, "url = %s\n", tomlBasicString(r.URL))
		fmt.Fprintf(&b, "group = %s\n", tomlBasicString(r.Group))
		b.WriteString("setup_dir = \"\"\n")
	}

	path := filepath.Join(dir, StateDir, WorkspaceConfigFile)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", WorkspaceConfigFile, err)
	}
	return nil
}

// tomlBareKey matches a key TOML reads bare. A dot isn't in it: a bare
// dotted key would be read as nested tables.
var tomlBareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// tomlKey returns k as a TOML key, quoted when it can't be bare.
func tomlKey(k string) string {
	if tomlBareKey.MatchString(k) {
		return k
	}
	return tomlBasicString(k)
}

// tomlBasicString returns s as a TOML basic string: a backslash, a double
// quote and every control character escaped, everything else as it is.
func tomlBasicString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
