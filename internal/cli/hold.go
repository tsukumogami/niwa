package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbHoldEnd names niwa hold end in its messages.
	verbHoldEnd = "hold end"

	holdWorkspaceFlag = "workspace"
)

func init() {
	rootCmd.AddCommand(newHoldCmd())
}

// newHoldCmd builds the niwa hold group. A function rather than a package
// variable so each test gets its own flags.
func newHoldCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hold",
		Short: "Act on the hold a program has on a session",
		Long: `Act on the hold a program that hosts Claude Code has on a session. While it
holds one, niwa keeps the session's instance and everything in it.`,
	}
	cmd.AddCommand(newHoldEndCmd())
	return cmd
}

func newHoldEndCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "end [--workspace <root-or-name>] <session-id>",
		Short: "End the hold of a program that is gone",
		Long: `End the hold a program that hosts Claude Code has on a session, for a person
whose program is gone or can't end the hold itself. niwa removes nothing here:
it then judges the session's instance by the ordinary rules, so a later
niwa reap may remove it.

The session id is the one niwa names when it keeps the instance. The command
ends a hold, a registration that never finished, and one whose record niwa
can't read, which would keep instances for good. It removes such a record.

It refuses while a process of the session runs or one works in its instance,
and when niwa can't tell.

Ending a hold is a person's decision. niwa refuses from inside any instance of
the workspace, from an agent session, and from a caller it can't place as a
person at a terminal. It shows what it would end on the controlling terminal
and asks for a code typed there. No flag skips the code.

The workspace is the one the working directory is in, or the one --workspace
names by its root path or its registry name.`,
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          runHoldEnd,
	}
	cmd.Flags().StringP(holdWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	return cmd
}

func runHoldEnd(cmd *cobra.Command, args []string) error {
	wsValue, _ := cmd.Flags().GetString(holdWorkspaceFlag)
	wsSet := cmd.Flags().Changed(holdWorkspaceFlag)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	switch {
	case len(args) != 1:
		return usageError("niwa: error: %s needs one session id", verbHoldEnd)
	case wsSet && wsValue == "":
		return usageError("niwa: error: --%s needs a workspace root or name", holdWorkspaceFlag)
	}
	root, err := sessionWorkspaceRoot(verbHoldEnd, holdWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	root = workspace.CanonicalPath(root)
	if !workspace.ValidSessionID(args[0]) {
		// A file named for no session is one nobody can name here.
		if err := reportStrayHolders(cmd.ErrOrStderr(), root); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa: warning: can't look for files that name no session: niwa can't use %s or the folder it is in; repair that, and keep the holder records in it: %s\n",
				holdersPath(root), removal.ScrubEvidence(err.Error(), 600))
		}
		return usageError("niwa: error: %q isn't a session id, which is a lowercase UUID", removal.ScrubEvidence(args[0], 80))
	}
	return endHoldByPerson(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), root, args[0])
}

// endHoldByPerson ends the hold on a session of the workspace at root after a
// person confirmed it. The confirmation is asked for without the instance's
// lock. The record is read again under it.
func endHoldByPerson(ctx context.Context, out, errOut io.Writer, root, sessionID string) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("niwa: cannot end the hold on session %s: %w; the hold stands", sessionID, fmt.Errorf(format, a...))
	}
	if inside, why := insideInstanceStrict(ctx, root); inside {
		return refuse("this runs inside an instance (%s); run it from a shell outside the workspace's instances", why)
	}
	_ = reportStrayHolders(errOut, root) // the read of the session's own record says what stops this

	h, err := launchreg.ReadHolder(root, sessionID)
	var show, instance string
	var folder *launchreg.FolderError
	switch {
	case errors.As(err, &folder):
		// Nothing can be written or removed there, so nothing is asked. Whether
		// there is a hold isn't known either.
		return fmt.Errorf("niwa: cannot tell whether a program holds session %s, and nothing was changed: niwa can't use %s or the folder it is in; repair that first, and keep the holder records in it: %s",
			sessionID, holdersPath(root), removal.ScrubEvidence(err.Error(), 600))
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("niwa: cannot end the hold on session %s: no program holds it in this workspace", sessionID)
	case err != nil:
		show, instance = unreadHoldNotice(root, sessionID, err)
	case h.ReleasedAt != nil:
		fmt.Fprintf(out, "niwa: the hold on session %s has ended already\n", sessionID)
		return nil
	default:
		instance = h.Instance
		what := "holds"
		if !h.Holds() {
			what = "began to register"
		}
		show = fmt.Sprintf("Program %s (copy %s) %s session %s\nin %s.\nOnce its hold ends, niwa may remove that instance by its ordinary rules.\n",
			removal.ScrubEvidence(h.Program, 80), removal.ScrubEvidence(h.CopyID, 80), what, sessionID, removal.ScrubEvidence(instance, 400))
	}

	claudeDir := ""
	if !claudeconfig.IgnoredRelative(os.Getenv) {
		claudeDir = claudeconfig.Dir(enginebase.HomeDir(), os.Getenv)
	}
	// Before the person is asked, and again once the lock is held.
	if err := launchreg.RefuseRunning(ctx, root, instance, sessionID, claudeDir); err != nil {
		return refuse("%w", err)
	}
	switch place := keptClearPlace(root); {
	case place.Kind == attribution.Agent:
		return refuse("that is a person's decision, and this runs in an agent session (%s); ask a person", place.Evidence)
	case place.Kind == attribution.Unknown && place.Evidence == callerplace.EvidenceNoTerminal:
		return refuse("%w", errNoTerminal)
	case !place.IsPerson():
		return refuse("that is a person's decision, and niwa can't place this caller as a person at a terminal (%s)", place.Evidence)
	}
	switch err := confirmOnTerminal(show, "end the hold on session "+sessionID); {
	case errors.Is(err, errNotConfirmed):
		return refuse("the code typed didn't match")
	case err != nil:
		return refuse("%w", err)
	}
	if err := launchreg.EndAnyHold(ctx, root, instance, sessionID, claudeDir); err != nil {
		if h, readErr := launchreg.ReadHolder(root, sessionID); errors.Is(readErr, fs.ErrNotExist) || readErr == nil && h.ReleasedAt != nil {
			return fmt.Errorf("niwa: ending the hold on session %s: %w; no hold is there now", sessionID, err)
		}
		return refuse("%w", err)
	}
	fmt.Fprintf(out, "niwa: ended the hold on session %s; niwa now judges its instance by the ordinary rules\n", sessionID)
	return nil
}

// unreadHoldNotice is what a person is shown before a record that can't be read
// is removed, and the instance the session's own record names, "" when it names
// none directly under root.
func unreadHoldNotice(root, sessionID string, cause error) (show, instance string) {
	where := "niwa can't tell which instance it is in"
	if m, err := workspace.ReadSessionMapping(root, sessionID); err == nil && m.InstancePath != "" {
		if path := workspace.CanonicalPath(m.InstancePath); filepath.Dir(path) == root {
			instance = path
			where = "Its session record names " + removal.ScrubEvidence(path, 400)
		}
	}
	return fmt.Sprintf("niwa can't read the holder record of session %s,\n%s:\n%s\n%s.\nEnding the hold removes that record. Make sure no program uses the session.\n",
		sessionID, filepath.Join(holdersPath(root), sessionID+".json"), removal.ScrubEvidence(cause.Error(), 600), where), instance
}

// holdersPath is the folder of the holder records. It is printed as it is: what
// a person has to repair, move or delete there needs its whole path, and
// scrubbing can mask a long folder name.
func holdersPath(root string) string {
	return filepath.Join(workspace.LaunchDir(root), launchreg.HolderDirName)
}

// reportStrayHolders names each file among the holder records whose name is no
// session id. It counts as a hold like any record niwa can't read, and no
// session id ends it. The error is of the folder, and nothing is named then.
func reportStrayHolders(errOut io.Writer, root string) error {
	_, unread, err := launchreg.ListHolders(root)
	if err != nil {
		return err
	}
	for _, u := range unread {
		if u.SessionID == "" {
			fmt.Fprintf(errOut, "niwa: warning: a file among the holder records names no session and keeps instances until it is moved away or deleted by hand: %s\n",
				filepath.Join(holdersPath(root), removal.ScrubEvidence(u.File, 200)))
		}
	}
	return nil
}
