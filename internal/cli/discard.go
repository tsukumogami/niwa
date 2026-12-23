package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbDiscard names niwa discard in its refusals and its lock holder
	// line.
	verbDiscard = "discard"

	discardPatchFlag     = "patch"
	discardWorkspaceFlag = "workspace"
)

func init() {
	rootCmd.AddCommand(newDiscardCmd())
}

// newDiscardCmd builds the niwa discard command. A function rather than a
// package variable so each test gets its own flags.
func newDiscardCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "discard [--workspace <root-or-name>] [--patch <file>] <instance> <path>...",
		Short: "Say a person is done with files that keep an instance from being removed",
		Long: `Record that a person is done with files in an instance, so they stop keeping
it from being removed. niwa discard deletes nothing itself. When niwa reap or
niwa retire later removes the instance, the discarded files that would have
kept it move into the workspace's kept set under discarded/ and stay there
until the restore window ends; niwa list --kept shows them.

Each path is relative to the instance, or to the session's job directory with
a job: prefix. It names one file, or a directory and every file under it that
would keep the instance: untracked files, files outside every repository, and
tracked files changed in the work tree. A staged change, an unpushed commit, a
stash, a link and a file with a second hard link still keep the instance.
Anything else under a discarded directory, such as ignored files, build output
and unchanged tracked files, is deleted with the instance and not moved.

A discard covers the paths, not what is in them now. Whatever is at them when
the instance is removed goes with it: changes made later, and files added
later to a directory, included.

--patch names a regular file in the instance that records what is being
discarded. It moves into the kept set with the discarded files, and the
instance is kept if the patch changes before then.

niwa discard is a person's decision. It refuses from inside any instance of
the workspace, from an agent session, and from a caller niwa can't place as a
person at a terminal. It shows the instance, every path with its size and when
the files leave the kept set on the controlling terminal, and asks for a code
typed there. No flag skips the code.

The workspace is the one the working directory is in, or the one --workspace
names by its root path or its registry name. Running niwa discard again adds
paths to the ones already recorded.`,
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          runDiscardCommand,
	}
	cmd.Flags().String(discardPatchFlag, "", "a regular file in the instance that records what is discarded, kept with it")
	cmd.Flags().StringP(discardWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	return cmd
}

// discardConfirmed runs between the confirmation and the write. A variable
// so a test can change the instance there.
var discardConfirmed = func() {}

// discardOwner is the name the record gives the person who confirmed: the
// operating-system user, from the account database or else $USER.
func discardOwner() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

func runDiscardCommand(cmd *cobra.Command, args []string) error {
	patch, _ := cmd.Flags().GetString(discardPatchFlag)
	wsValue, _ := cmd.Flags().GetString(discardWorkspaceFlag)
	wsSet := cmd.Flags().Changed(discardWorkspaceFlag)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	switch {
	case len(args) < 2:
		return usageError("niwa: error: %s needs an instance and one or more paths", verbDiscard)
	case wsSet && wsValue == "":
		return usageError("niwa: error: --%s needs a workspace root or name", discardWorkspaceFlag)
	case cmd.Flags().Changed(discardPatchFlag) && patch == "":
		return usageError("niwa: error: --%s needs a file", discardPatchFlag)
	}
	root, err := sessionWorkspaceRoot(verbDiscard, discardWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	return discardPaths(ctx, cmd.OutOrStdout(), root, args[0], args[1:], patch)
}

// discardTarget is the instance a discard names.
type discardTarget struct {
	name    string
	base    removal.Base
	created time.Time
}

// resolveDiscardTarget finds the instance arg names, by its directory name
// first and then as the session commands take a target, with the job
// directory of the session mapped to it and the creation time its state
// records.
func resolveDiscardTarget(root, arg string) (discardTarget, error) {
	dir, ok := instanceNamed(root, arg)
	if !ok {
		c, err := resolveSessionTarget(root, verbDiscard, arg)
		if err != nil {
			return discardTarget{}, err
		}
		if c.InstancePath == "" {
			return discardTarget{}, fmt.Errorf("niwa: cannot discard: %q names no instance in this workspace", arg)
		}
		dir = c.InstancePath
	}
	// arg may spell the name another way, through a link or in another letter
	// case. The record goes under the instance's own name, the one a reap
	// reads it by.
	dir, err := workspace.PathUnderRoot(root, dir)
	if err != nil {
		return discardTarget{}, fmt.Errorf("niwa: cannot discard: the instance %q names can't be resolved: %w", arg, err)
	}
	t := discardTarget{name: filepath.Base(dir), base: removal.Base{Instance: dir}}
	created, err := removal.InstanceCreated(dir)
	if err != nil {
		return discardTarget{}, fmt.Errorf("niwa: cannot discard for %s: its creation time can't be read, so a record can't be bound to it: %w", t.name, err)
	}
	t.created = created
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return discardTarget{}, fmt.Errorf("niwa: cannot discard for %s: the workspace's session records can't be read: %w", t.name, err)
	}
	if m, ok := firstEphemeral(mappingsByInstance(mappings)[filepath.Clean(dir)]); ok {
		jobsDir, err := oneUnitJobsRoot()
		if err != nil {
			return discardTarget{}, fmt.Errorf("niwa: cannot discard for %s: the jobs root can't be resolved: %w", t.name, err)
		}
		t.base.SessionID = m.SessionID
		t.base.JobDir, t.base.JobDirGone = removal.FindJobDir(jobsDir, m.SessionID)
	}
	return t, nil
}

// discardPaths records paths of the instance target names as discarded,
// after a person confirmed them at the terminal. The guard, the target and
// every path are checked before the terminal is opened. The confirmation is
// asked for without the instance's lock, so a person typing holds no pass
// back; under the lock everything confirmed is checked again before the
// write.
func discardPaths(ctx context.Context, out io.Writer, root, target string, args []string, patch string) error {
	if inside, why := insideInstanceStrict(ctx, root); inside {
		return fmt.Errorf("niwa: cannot discard from inside an instance; run it from a shell outside the workspace's instances (%s); nothing was written", why)
	}
	t, err := resolveDiscardTarget(root, target)
	if err != nil {
		return err
	}
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("niwa: cannot discard for %s: %w; nothing was written", t.name, fmt.Errorf(format, a...))
	}

	var paths []string
	for _, p := range args {
		if err := checkDiscardArg(t.base, p); err != nil {
			return refuse("%w", err)
		}
		paths = append(paths, strings.TrimSuffix(p, "/"))
	}
	var rec *removal.DiscardPatch
	var patchSize int64
	if patch != "" {
		if err := checkDiscardArg(t.base, patch); err != nil {
			return refuse("--%s: %w", discardPatchFlag, err)
		}
		sum, size, err := removal.HashDiscardPatch(t.base.Instance, patch)
		if err != nil {
			return refuse("--%s: %w", discardPatchFlag, err)
		}
		rec, patchSize = &removal.DiscardPatch{Path: patch, SHA256: sum}, size
	}

	// The check niwa kept clear makes before its prompt. No terminal is its
	// own message, the one a failed open gives below.
	switch place := keptClearPlace(root); {
	case place.Kind == attribution.Agent:
		return refuse("that is a person's decision, and this runs in an agent session (%s); ask a person", place.Evidence)
	case place.Kind == attribution.Unknown && place.Evidence == callerplace.EvidenceNoTerminal:
		return fmt.Errorf("niwa: cannot discard for %s: %w", t.name, errNoTerminal)
	case !place.IsPerson():
		return refuse("that is a person's decision, and niwa can't place this caller as a person at a terminal (%s)", place.Evidence)
	}

	show, err := discardNotice(t, paths, rec, patchSize, time.Now().Add(keptRestoreWindow()))
	if err != nil {
		return refuse("%w", err)
	}
	switch err := confirmOnTerminal(show, "confirm discarding from "+t.name); {
	case errors.Is(err, errNoTerminal):
		return fmt.Errorf("niwa: cannot discard for %s: %w", t.name, errNoTerminal)
	case errors.Is(err, errNotConfirmed):
		return refuse("the code typed didn't match")
	case err != nil:
		return refuse("%w", err)
	}
	discardConfirmed()

	release, err := instancelock.Take(t.base.Instance, verbDiscard)
	if err != nil {
		return refuse("%s; try again once it is done", instancelock.Reason(err))
	}
	defer release()
	if created, err := removal.InstanceCreated(t.base.Instance); err != nil || !created.Equal(t.created) {
		return refuse("the instance changed after the confirmation")
	}
	for _, p := range paths {
		if err := checkDiscardArg(t.base, p); err != nil {
			return refuse("it changed after the confirmation: %w", err)
		}
	}
	if rec != nil {
		if sum, _, err := removal.HashDiscardPatch(t.base.Instance, rec.Path); err != nil || sum != rec.SHA256 {
			return refuse("the patch %s changed after the confirmation", rec.Path)
		}
	}

	// A record already there that doesn't count confirmed nothing, so its
	// paths aren't carried over.
	ledger := removal.NewLedgerStore(enginebase.HomeDir(), root)
	now := time.Now()
	var next removal.DiscardRecord
	if have := removal.ReadDiscard(ledger, t.base); have.Record != nil {
		next = *have.Record
	}
	next.Paths = removal.NewDiscardPaths(next.Paths, paths, t.base.SessionID, discardOwner(), now)
	if rec != nil {
		next.Patch = rec
	}
	if err := removal.WriteDiscard(ledger, t.base.Instance, next, now); err != nil {
		return refuse("%w", err)
	}
	fmt.Fprintf(out, "niwa: recorded %d discarded %s for %s; whatever is there when the instance is removed goes with it, and the files that would have kept the instance move to the kept set first\n",
		len(paths), plural(len(paths), "path", "paths"), t.name)
	return nil
}

// checkDiscardArg refuses a path a discard can't name: one the record's
// reader would refuse, or one with nothing there.
func checkDiscardArg(base removal.Base, p string) error {
	return removal.CheckRecordedPath(base, p)
}

// discardNotice is what the person reads before typing the code: the
// instance, every path with its size, that the paths are confirmed and not
// their content, what moves and what is deleted, and when the moved files
// leave the kept set. The sizes count everything at a path, so the text says
// which of it is deleted rather than moved. The window is read again when the
// instance is removed, so the date is the one for a removal now.
func discardNotice(t discardTarget, paths []string, patch *removal.DiscardPatch, patchSize int64, leaves time.Time) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "niwa: discard from %s (%s):\n", t.name, t.base.Instance)
	for _, p := range paths {
		files, err := removal.ListDiscard(t.base, p)
		if err != nil {
			return "", err
		}
		var size int64
		for _, f := range files {
			size += f.Bytes
		}
		if len(files) == 1 && files[0].Path == p {
			fmt.Fprintf(&b, "  %s %s\n", keptScrub(p), formatSize(size))
			continue
		}
		fmt.Fprintf(&b, "  %s/ %s in %d %s\n", keptScrub(p), formatSize(size), len(files), plural(len(files), "file", "files"))
	}
	if patch != nil {
		fmt.Fprintf(&b, "  %s %s (the patch)\n", keptScrub(patch.Path), formatSize(patchSize))
	}
	fmt.Fprintf(&b, `This covers the paths, not what is in them now: whatever is there when the
instance is removed goes with it, later changes and files added later to a
directory included.
Files named above, and files under a directory that would keep the instance,
move to the kept set first. If it is removed today, they leave the kept set after %s.
Anything else under a directory, such as ignored files, build output and
unchanged tracked files, is deleted with the instance.
`, leaves.UTC().Format("2006-01-02"))
	if patch != nil {
		b.WriteString("The patch is the exception: if it changes, the instance is kept.\n")
	}
	return b.String(), nil
}

// discardPolicy is what lets the rule release a unit's discarded paths. Only
// a pass that moves them into the kept set before it removes the instance
// sets it on its policy.
func discardPolicy(workspaceRoot string, cfg *config.WorkspaceConfig) *removal.DiscardPolicy {
	return &removal.DiscardPolicy{
		Ledger: removal.NewLedgerStore(enginebase.HomeDir(), workspaceRoot),
		PatchHeld: func(u removal.Unit, patch removal.DiscardPatch) bool {
			created, err := removal.InstanceCreated(u.InstancePath)
			if err != nil {
				return false
			}
			entry, err := workspaceKeptSet(workspaceRoot, cfg, "reap").HeldDiscard(filepath.Base(u.InstancePath), created, func(f removal.KeptEntryFile) bool {
				return f.Path == patch.Path && strings.EqualFold(f.SHA256, patch.SHA256)
			})
			return err == nil && entry != ""
		},
	}
}
