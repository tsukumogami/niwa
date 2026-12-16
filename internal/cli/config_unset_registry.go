package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
)

func init() {
	configUnsetCmd.AddCommand(configUnsetRegistryCmd)
}

var configUnsetRegistryCmd = &cobra.Command{
	Use:   "registry <name>",
	Short: "Remove a workspace's entry from the registry",
	Long: `Remove the [registry.<name>] entry from your personal niwa config.

Use it to clear an entry whose workspace is gone, such as one left by a
destroy from a niwa older than this one or a workspace directory removed by
hand. It removes the named entry only: the workspace directory, if it still
exists, is not touched, and every other entry and key in the config keeps
its bytes. An unknown name is an error and changes nothing.`,
	Args: cobra.ExactArgs(1),
	RunE: runConfigUnsetRegistry,
}

func runConfigUnsetRegistry(cmd *cobra.Command, args []string) error {
	name := args[0]
	cfgPath, err := config.GlobalConfigPath()
	if err != nil {
		return fmt.Errorf("determining global config path: %w", err)
	}

	var root string
	res, err := config.RemoveRegistryEntriesFrom(cfgPath, func(n string, e config.RegistryEntry) bool {
		if n != name {
			return false
		}
		root = e.Root
		return true
	})
	if err != nil {
		return fmt.Errorf("removing registry entry %q: %w", name, err)
	}
	if len(res.Removed) == 0 {
		return fmt.Errorf("no registry entry named %q in %s", name, cfgPath)
	}

	if root != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "Removed registry entry: %s (root %s)\n", name, root)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "Removed registry entry: %s\n", name)
	}
	if res.Reformatted {
		fmt.Fprintf(cmd.ErrOrStderr(), "note: %s was written again from its parsed keys, so its comments and layout were not kept\n", cfgPath)
	}
	return nil
}
