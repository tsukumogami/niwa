package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/workspace"
	"golang.org/x/term"
)

// machineIdentity is this host's identity, as the binding and the machine
// config's [[instance_roles]] record it. A variable so a test can stub it.
var machineIdentity = authority.MachineID

// machineRoleReads are the reads a machine-role match makes. The identity
// goes through machineIdentity at call time, so a test's stub reaches the
// gate and dispatch alike.
var machineRoleReads = func() authority.MachineReads {
	return authority.MachineReads{
		Binding:  authority.ReadRootSession,
		Created:  authority.ReadInstanceCreated,
		Identity: func() (string, error) { return machineIdentity() },
	}
}

// bindRootIsTerminal reports whether a stream is a terminal: only an
// *os.File can be one.
var bindRootIsTerminal = func(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// bindRootPlace places the caller of bind-root against the workspace at
// root. A variable so a test can stub it.
var bindRootPlace = func(root string) attribution.Attribution { return callerplace.Place(root) }

func init() {
	authorityCmd.AddCommand(newAuthorityBindRootCmd())
}

func newAuthorityBindRootCmd() *cobra.Command {
	var sessionID string
	var clear bool
	cmd := &cobra.Command{
		Use:   "bind-root --session <id> | --clear",
		Short: "Bind the one session at this instance root that gets the machine config's roles",
		Long: `Bind a session at this instance root, so the machine config's
[[instance_roles]] entries for the root give it their roles' commands.

Run it from the instance root, at a terminal, naming the session by id. It
prints the id and binds it only once you type the same id back. niwa never
picks the session itself. The gate denies this command to every session,
and it refuses a caller it places as an agent (an agent's variables, or a
claude or codex process above it) even with a terminal, so only a person at
a terminal can bind one. --clear removes the binding.

The binding is .niwa/root-session.json; it records the session id, when it
was bound and this host's identity.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if clear && cmd.Flags().Changed("session") {
				return errors.New("bind-root: --clear takes no --session")
			}
			if !clear && !cmd.Flags().Changed("session") {
				return errors.New("bind-root: --session is required; niwa never picks the session to bind")
			}
			root, wsRoot, err := bindRootInstanceRoot()
			if err != nil {
				return err
			}
			// A terminal doesn't make the caller a person: script or a pty
			// gives one to whatever it runs. An agent's variables or a
			// claude or codex ancestor refuse it whatever the streams are,
			// so this holds even where the gate doesn't see the command.
			// Only a caller placed as a person goes on: one niwa can't
			// place, with an ancestor it couldn't read, say, is refused
			// too, since that ancestor could be an agent.
			switch p := bindRootPlace(wsRoot); {
			case p.Kind == attribution.Agent:
				return fmt.Errorf("bind-root: the caller is an agent session (%s); a person runs this from their own terminal, never a session", p.Evidence)
			case !p.IsPerson():
				return fmt.Errorf("bind-root: niwa can't place the caller as a person (%s); a person runs this from their own terminal, never a session", p.Evidence)
			}
			if !bindRootIsTerminal(cmd.InOrStdin()) || !bindRootIsTerminal(cmd.OutOrStdout()) {
				return errors.New("bind-root: standard input and output must be a terminal; a person runs this, never a session")
			}
			out := cmd.OutOrStdout()
			if clear {
				if err := authority.ClearRootSession(root); err != nil {
					return fmt.Errorf("bind-root: clearing the binding: %w", err)
				}
				fmt.Fprintf(out, "cleared the root binding at %s\n", root)
				return nil
			}
			if sessionID == "" {
				return errors.New("bind-root: --session names no session")
			}
			if !workspace.ValidSessionID(sessionID) {
				return fmt.Errorf("bind-root: %q is not a session id (a lowercase UUID)", sessionID)
			}
			host, err := machineIdentity()
			if err != nil || host == "" {
				if err == nil {
					err = errors.New("empty")
				}
				return fmt.Errorf("bind-root: reading this host's identity: %w", err)
			}
			fmt.Fprintf(out, "Binding session %s at %s.\nType the session id back to bind it: ", sessionID, root)
			line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			if strings.TrimSpace(line) != sessionID {
				fmt.Fprintln(out)
				return errors.New("bind-root: the typed id doesn't match; nothing was bound")
			}
			rs := authority.RootSession{
				Schema:    authority.RootSessionSchema,
				SessionID: sessionID,
				BoundAt:   time.Now().UTC(),
				Host:      host,
			}
			if err := authority.WriteRootSession(root, rs); err != nil {
				return fmt.Errorf("bind-root: writing the binding: %w", err)
			}
			fmt.Fprintf(out, "bound session %s at %s (host %s)\n", sessionID, root, host)
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "the id of the session to bind")
	cmd.Flags().BoolVar(&clear, "clear", false, "remove the binding")
	return cmd
}

// bindRootInstanceRoot is the instance root the working directory is, with
// its workspace root, or the refusal when it's anywhere else: a directory
// inside an instance, a workspace root, a directory in no workspace.
func bindRootInstanceRoot() (string, string, error) {
	refuse := errors.New("bind-root: run it from an instance root")
	cwd, err := os.Getwd()
	if err != nil {
		return "", "", refuse
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", "", refuse
	}
	found, ok, err := workspace.FindInstance(cwd)
	if err != nil || !ok {
		return "", "", refuse
	}
	inst, err := filepath.EvalSymlinks(found.Instance)
	if err != nil || inst != cwd {
		return "", "", refuse
	}
	return inst, found.WorkspaceRoot, nil
}
