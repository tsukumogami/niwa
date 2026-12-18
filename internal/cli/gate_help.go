package cli

import (
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tsukumogami/niwa/internal/gate"
)

// dryRunSafeAnnotation marks a niwa command whose --dry-run writes nothing
// and installs nothing, so the gate lets that dry run through unasked.
// "Writes nothing" is about the command's own run. A marked dry run still
// goes through the root's pre-run, which starts the session watcher (niwa
// observe run, detached) when a dispatched session's marker has none
// running, and may print the watch failure notice. It may also read and
// probe whatever the command reads before its dry-run return; each marked
// command's comment and the gate-policy guide say exactly what. dryRunUnsafeAnnotation
// marks one whose dry run isn't trusted. TestDryRunCommandsAreMarked fails
// for a command that defines --dry-run with neither, and
// TestMarkedDryRunsChangeNothing runs every safe one against a temporary
// home and workspace.
const (
	dryRunSafeAnnotation   = "niwa.dry-run-safe"
	dryRunUnsafeAnnotation = "niwa.dry-run-unsafe"
)

var (
	flagTableOnce sync.Once
	flagTable     gate.FlagTable
)

// niwaFlagTable is niwa's command tree as the gate's help-form check reads
// it, built once from the cobra root: each subcommand path (and each alias
// path), every flag the command accepts with whether it takes a value, the
// words that mean help, and whether its dry run is marked safe.
func niwaFlagTable() gate.FlagTable {
	flagTableOnce.Do(func() {
		flagTable = gate.FlagTable{}
		var walk func(c *cobra.Command, paths []string)
		walk = func(c *cobra.Command, paths []string) {
			spec := flagSpec(c)
			for _, p := range paths {
				flagTable[p] = spec
			}
			for _, sub := range c.Commands() {
				var subPaths []string
				for _, p := range paths {
					for _, name := range append([]string{sub.Name()}, sub.Aliases...) {
						if p == "" {
							subPaths = append(subPaths, name)
						} else {
							subPaths = append(subPaths, p+" "+name)
						}
					}
				}
				walk(sub, subPaths)
			}
		}
		walk(rootCmd, []string{""})
	})
	return flagTable
}

// flagSpec reads one command's flags as cobra parses them: its own and the
// persistent flags it inherits, with the help flag cobra adds. It changes
// nothing on the command: cobra adds its help flag only when the command
// runs, so one not yet added is read as cobra would add it (--help, with -h
// unless another flag holds that shorthand).
func flagSpec(c *cobra.Command) gate.FlagSpec {
	spec := gate.FlagSpec{
		TakesValue: map[string]bool{},
		Help:       map[string]bool{},
		RawArgs:    c.DisableFlagParsing,
	}
	add := func(f *pflag.Flag) {
		// A flag with a default for its bare form takes a value only
		// after "=".
		takes := f.NoOptDefVal == ""
		spec.TakesValue["--"+f.Name] = takes
		if f.Shorthand != "" {
			spec.TakesValue["-"+f.Shorthand] = takes
		}
	}
	// LocalFlags and InheritedFlags merge the parents' persistent flags into
	// the command, so the sets are read one by one up the parent chain.
	var h *pflag.Flag
	visit := func(fs *pflag.FlagSet) {
		fs.VisitAll(add)
		if f := fs.Lookup("help"); f != nil && h == nil {
			h = f
		}
	}
	visit(c.Flags())
	visit(c.PersistentFlags())
	for p := c.Parent(); p != nil; p = p.Parent() {
		visit(p.PersistentFlags())
	}
	if h != nil {
		if h.Value.Type() == "bool" {
			spec.Help["--help"] = true
			if h.Shorthand == "h" {
				spec.Help["-h"] = true
			}
		}
	} else {
		spec.Help["--help"] = true
		spec.TakesValue["--help"] = false
		if _, taken := spec.TakesValue["-h"]; !taken {
			spec.Help["-h"] = true
			spec.TakesValue["-h"] = false
		}
	}
	spec.DryRun = c.Annotations[dryRunSafeAnnotation] == "true" && (c.Flags().Lookup("dry-run") != nil || c.PersistentFlags().Lookup("dry-run") != nil)
	return spec
}
