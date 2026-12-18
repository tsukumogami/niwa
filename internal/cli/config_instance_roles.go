package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

// errInstanceRolesHandEdited is the refusal niwa config set instance-roles
// and niwa config unset instance-roles give. The [[instance_roles]] table
// gives roles to the session bound at an instance root, so niwa leaves
// writing it to a person editing the file; a command an agent could run
// would let a session give itself roles.
var errInstanceRolesHandEdited = errors.New("instance_roles is hand-edited in config.toml (~/.config/niwa/config.toml, or $XDG_CONFIG_HOME/niwa/config.toml); niwa config doesn't set or unset it")

// newConfigInstanceRolesRefusal is a subcommand that exists only to refuse,
// so niwa config set instance-roles says where the table is edited instead
// of reporting an unknown command. It writes nothing.
func newConfigInstanceRolesRefusal(verb string) *cobra.Command {
	return &cobra.Command{
		Use:           "instance-roles",
		Aliases:       []string{"instance_roles"},
		Short:         "Refuses: [[instance_roles]] is hand-edited in config.toml",
		Long:          "niwa config " + verb + " instance-roles only refuses. The [[instance_roles]] table in the machine config.toml is edited by hand.",
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(*cobra.Command, []string) error {
			return errInstanceRolesHandEdited
		},
	}
}

func init() {
	configSetCmd.AddCommand(newConfigInstanceRolesRefusal("set"))
	configUnsetCmd.AddCommand(newConfigInstanceRolesRefusal("unset"))
}
