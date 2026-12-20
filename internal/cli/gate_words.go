package cli

import (
	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/gate"
)

// The gate's parsed bind-root check reads niwa's subcommand words from the
// cobra tree itself, walked when the check runs, so every subcommand any
// file adds is in it and no hand-kept list can fall behind the tree.
func init() {
	gate.NiwaCommandWords = gateCommandWords
}

// gateCommandWords is the cobra tree's words as the gate reads them.
func gateCommandWords() gate.CommandWords {
	var w gate.CommandWords
	for _, c := range rootCmd.Commands() {
		if c == authorityCmd {
			continue
		}
		w.Top = append(w.Top, cobraWords(c)...)
	}
	w.Authority = cobraWords(authorityCmd)
	for _, c := range authorityCmd.Commands() {
		w.AuthoritySubs = append(w.AuthoritySubs, cobraWords(c)...)
	}
	return w
}

// cobraWords is c's name and aliases, the words cobra resolves to c.
func cobraWords(c *cobra.Command) []string {
	return append([]string{c.Name()}, c.Aliases...)
}
