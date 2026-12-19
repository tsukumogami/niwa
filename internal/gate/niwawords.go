package gate

// CommandWords is niwa's command tree as the parsed bind-root check reads
// it: the words cobra resolves to a subcommand, each a name or an alias.
type CommandWords struct {
	// Top is every top-level subcommand's words, the authority command's
	// left out.
	Top []string
	// Authority is the authority command's words.
	Authority []string
	// AuthoritySubs is every subcommand of authority's words, bind-root's
	// included; the check leaves bind-root out itself.
	AuthoritySubs []string
}

// NiwaCommandWords returns niwa's command tree. The cli package sets it to a
// walk of its cobra tree, read when it is called, so a subcommand added
// later is in it. Unset, or with a set left empty, the check knows no
// subcommand words and treats every word as it always has.
var NiwaCommandWords func() CommandWords
