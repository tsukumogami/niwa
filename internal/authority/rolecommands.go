package authority

import "strings"

// RoleLayerBase names the base workspace config as the layer a role was
// declared in.
const RoleLayerBase = "base"

// SourceLaunchRecord is the source of a role a dispatched session holds
// because its launch record names it.
const SourceLaunchRecord = "launch record"

// ResolvedRole is one declared role as policy load resolved it: its
// authorities, its command entries, each entry split on whitespace, and its
// writes entries, each a path pattern relative to the instance root.
type ResolvedRole struct {
	Name        string
	Layer       string
	Authorities []Authority
	Commands    [][]string
	Writes      []string
	// GlobWrites are the role's glob_writes entries, each a directory
	// pattern relative to the instance root (CheckGlobWritePattern).
	GlobWrites []string
}

// RoleWrite is one writes entry of a role: a path pattern, relative to the
// instance root, naming writes under a repository's .niwa directory that the
// role lets past gate-write (see CheckWritePattern for what an entry may
// name).
type RoleWrite struct {
	Role    string
	Pattern string
	Source  string
}

// RoleCommand is one command entry of a role a session holds: the exact
// command line, as words, that the role lets pass an ask command rule.
type RoleCommand struct {
	Role   string
	Words  []string
	Source string
}

// Text is the entry as it is reported, its words joined by one space.
func (c RoleCommand) Text() string { return strings.Join(c.Words, " ") }

// RoleCommandsFor returns the command entries of the named roles as p
// declares them now, in role-name order and each role's entries in declared
// order, with source as their source. A role p doesn't declare gives
// nothing, so a role removed from the config stops lifting at once.
func RoleCommandsFor(p Policy, roles []string, source string) []RoleCommand {
	var out []RoleCommand
	for _, name := range dedupSorted(roles) {
		r, ok := p.ResolvedRoles[name]
		if !ok {
			continue
		}
		for _, words := range r.Commands {
			out = append(out, RoleCommand{Role: name, Words: append([]string{}, words...), Source: source})
		}
	}
	return out
}

// roleCommands validates a role's optional commands key: a list of command
// lines, each split on whitespace into its words. An absent key gives no
// entries; a value that isn't a list of strings is an invalid value naming
// the key, and an entry with no words is skipped.
func (v *validator) roleCommands(raw any, roleKey string) [][]string {
	if raw == nil {
		return nil
	}
	key := roleKey + " commands"
	const accepted = "a list of command lines"
	items, ok := asList(raw)
	if !ok {
		v.invalid(key, render(raw), accepted)
		return nil
	}
	var out [][]string
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			v.invalid(key, render(item), accepted)
			continue
		}
		if words := strings.Fields(s); len(words) > 0 {
			out = append(out, words)
		}
	}
	return out
}
