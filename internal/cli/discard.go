package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbDiscard names niwa discard in its refusals and its lock holder
	// line.
	verbDiscard = "discard"

	discardPatchFlag     = "patch"
	discardWorkspaceFlag = "workspace"
	discardRepoFlag      = "repo"
	discardCommitFlag    = "commit"
)

func init() {
	rootCmd.AddCommand(newDiscardCmd())
}

// newDiscardCmd builds the niwa discard command. A function rather than a
// package variable so each test gets its own flags.
func newDiscardCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use: `discard [--workspace <root-or-name>] [--patch <file>] <instance> <path>...
  niwa discard [--workspace <root-or-name>] <instance> --repo <repo> --commit <id>`,
		Short: "Say a person is done with files or a commit that keep an instance from being removed",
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

--repo and --commit name one commit instead of paths: a commit no branch, tag,
stash or remote holds, which niwa reap and niwa list name when it keeps the
instance. --repo is the repository's path in the instance, and --commit the
commit's id or its first 4 characters or more. The lost commits in its history, and the
versions an amend or a rebase replaced, go with it; the prompt says how many there are and
names the newest. They then stop keeping the instance, and a commit that is
lost later still keeps it. Nothing moves to the kept set: the removal deletes
the commits for good, and niwa release log lists them for 30 days.

niwa discard is a person's decision. It refuses from inside any instance of
the workspace, from an agent session, and from a caller niwa can't place as a
person at a terminal. It shows the instance and every path with its size and
when the files leave the kept set, or the commit, on the controlling terminal,
and asks for a code typed there. No flag skips the code.

The workspace is the one the working directory is in, or the one --workspace
names by its root path or its registry name. Running niwa discard again adds
paths to the ones already recorded.`,
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          runDiscardCommand,
	}
	cmd.Flags().String(discardPatchFlag, "", "a regular file in the instance that records what is discarded, kept with it")
	cmd.Flags().String(discardRepoFlag, "", "with --commit, the repository's path in the instance")
	cmd.Flags().String(discardCommitFlag, "", "discard one commit that no branch, tag, stash or remote holds")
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
	repo, _ := cmd.Flags().GetString(discardRepoFlag)
	commit, _ := cmd.Flags().GetString(discardCommitFlag)
	byCommit := cmd.Flags().Changed(discardRepoFlag) || cmd.Flags().Changed(discardCommitFlag)
	switch {
	case byCommit && (repo == "" || commit == ""):
		return usageError("niwa: error: --%s and --%s go together, each with a value", discardRepoFlag, discardCommitFlag)
	case byCommit && (len(args) != 1 || cmd.Flags().Changed(discardPatchFlag)):
		return usageError("niwa: error: --%s takes one instance, and no path or --%s", discardCommitFlag, discardPatchFlag)
	case byCommit:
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
	if byCommit {
		return discardCommit(ctx, cmd.OutOrStdout(), root, args[0], repo, commit)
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
	refuse := t.refuse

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

	if err := discardByPerson(root, t); err != nil {
		return err
	}

	show, err := discardNotice(t, paths, rec, patchSize, time.Now().Add(keptRestoreWindow()))
	if err != nil {
		return refuse("%w", err)
	}
	release, err := confirmDiscard(t, show)
	if err != nil {
		return err
	}
	defer release()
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
	ledger := removal.NewLedgerStore(userHomeDir(), root)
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

// refuse is a refusal that wrote nothing.
func (t discardTarget) refuse(format string, a ...any) error {
	return fmt.Errorf("niwa: cannot discard for %s: %w; nothing was written", t.name, fmt.Errorf(format, a...))
}

// discardByPerson refuses a caller that isn't a person at a terminal: the
// check niwa kept clear makes before its prompt. No terminal is its own
// message, the one a failed open gives in confirmDiscard.
func discardByPerson(root string, t discardTarget) error {
	switch place := keptClearPlace(root); {
	case place.Kind == attribution.Agent:
		return t.refuse("that is a person's decision, and this runs in an agent session (%s); ask a person", place.Evidence)
	case place.Kind == attribution.Unknown && place.Evidence == callerplace.EvidenceNoTerminal:
		return fmt.Errorf("niwa: cannot discard for %s: %w", t.name, errNoTerminal)
	case !place.IsPerson():
		return t.refuse("that is a person's decision, and niwa can't place this caller as a person at a terminal (%s)", place.Evidence)
	}
	return nil
}

// confirmDiscard shows show at the terminal and asks for the code, then takes
// the instance's lock and checks it is still the instance shown. The caller
// releases the lock.
func confirmDiscard(t discardTarget, show string) (release func(), err error) {
	switch err := confirmOnTerminal(show, "confirm discarding from "+t.name); {
	case errors.Is(err, errNoTerminal):
		return nil, fmt.Errorf("niwa: cannot discard for %s: %w", t.name, errNoTerminal)
	case errors.Is(err, errNotConfirmed):
		return nil, t.refuse("the code typed didn't match")
	case err != nil:
		return nil, t.refuse("%w", err)
	}
	discardConfirmed()

	release, err = takeInstanceLock(t.base.Instance, verbDiscard)
	if err != nil {
		return nil, t.refuse("%s; try again once it is done", instanceLockReason(err))
	}
	if created, err := removal.InstanceCreated(t.base.Instance); err != nil || !created.Equal(t.created) {
		release()
		return nil, t.refuse("the instance changed after the confirmation")
	}
	return release, nil
}

// discardCommit records one lost commit of the instance target names as
// discarded, after a person confirmed it at the terminal. The removal rule
// finds the commit first: only one it names as keeping the instance can be
// discarded, so a mistyped id or a commit a branch holds is refused.
func discardCommit(ctx context.Context, out io.Writer, root, target, repo, commit string) error {
	if inside, why := insideInstanceStrict(ctx, root); inside {
		return fmt.Errorf("niwa: cannot discard from inside an instance; run it from a shell outside the workspace's instances (%s); nothing was written", why)
	}
	t, err := resolveDiscardTarget(root, target)
	if err != nil {
		return err
	}
	if err := discardByPerson(root, t); err != nil {
		return err
	}
	if len(commit) < discardCommitMin {
		return t.refuse("%s is too short for a commit; give at least %d characters of its id", keptScrub(commit), discardCommitMin)
	}
	repo = filepath.ToSlash(filepath.Clean(repo))
	env := newRemovalEnv(root, userHomeDir(), os.Getenv("PATH"))
	defer env.Close()
	releases := release.Load(userHomeDir(), root, t.name, t.created)
	verdict := handVerdict(ctx, env, root, t.base.Instance, t.created, releases, nil, nil)
	named := func(c removal.LostCommit) bool {
		return c.Repo == repo && strings.HasPrefix(c.Commit, strings.ToLower(commit))
	}
	var found []removal.LostCommit
	under := ""
	for _, c := range verdict.Lost {
		if named(c) {
			found = append(found, c)
		} else if slices.ContainsFunc(c.With, named) {
			under = c.Commit
		}
	}
	switch {
	case len(found) == 0 && under != "":
		return t.refuse("commit %s goes only with a newer one; discard %s to let both go", keptScrub(commit), under)
	case len(found) == 0:
		for _, c := range verdict.Checks {
			if c.Class == removal.KeepCouldNotCheck {
				return t.refuse("%s has no commit %s known to keep the instance, and something couldn't be checked: %s", keptScrub(repo), keptScrub(commit), keptScrub(c.Evidence))
			}
		}
		return t.refuse("%s holds no commit %s that only its logs hold and that keeps the instance", keptScrub(repo), keptScrub(commit))
	case len(found) > 1:
		return t.refuse("more than one lost commit starts with %s; give more of its id", keptScrub(commit))
	}
	c := found[0]
	ledger := removal.NewLedgerStore(userHomeDir(), root)
	next := func(now time.Time) removal.DiscardRecord {
		var r removal.DiscardRecord
		if have := removal.ReadDiscard(ledger, t.base); have.Record != nil {
			r = *have.Record
		}
		for _, one := range append([]removal.LostCommit{c}, c.With...) {
			r.Commits = removal.AddDiscardCommit(r.Commits, one.Repo, one.Commit, discardOwner(), now)
		}
		return r
	}
	if err := removal.CheckDiscard(t.base.Instance, next(time.Now())); err != nil {
		return t.refuse("%w", err)
	}
	unlock, err := confirmDiscard(t, discardCommitNotice(t, c))
	if err != nil {
		return err
	}
	defer unlock()

	now := time.Now()
	if err := removal.WriteDiscard(ledger, t.base.Instance, next(now), now); err != nil {
		return t.refuse("%w", err)
	}
	and, goes := "", "it goes"
	if n := len(c.With); n > 0 {
		and, goes = fmt.Sprintf(" and %d more", n), "they go"
	}
	fmt.Fprintf(out, "niwa: recorded commit %s%s in %s as discarded for %s; %s when the instance is removed\n", c.Commit, and, keptScrub(c.Repo), t.name, goes)
	return nil
}

// discardCommitMin is how much of a commit's id discard takes at least.
const discardCommitMin = 4

// discardShows is how many of the commits that go with the one named the
// prompt lists.
const discardShows = 10

// discardCommitNotice is what the person reads before typing the code for a
// commit: the commit, how many other lost commits go with it, and the newest
// of those.
func discardCommitNotice(t discardTarget, c removal.LostCommit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "niwa: discard from %s (%s):\n  commit %s %q in %s\n", t.name, t.base.Instance, c.Commit, keptScrub(c.Subject), keptScrub(c.Repo))
	if n := len(c.With); n > 0 {
		fmt.Fprintf(&b, "and %d more lost %s, in its history or replaced by an amend or a rebase:\n", n, plural(n, "commit", "commits"))
		for _, w := range c.With[:min(n, discardShows)] {
			fmt.Fprintf(&b, "  commit %s %q\n", w.Commit[:min(len(w.Commit), 12)], keptScrub(w.Subject))
		}
		if n > discardShows {
			fmt.Fprintf(&b, "  and %d older\n", n-discardShows)
		}
	}
	holds := "No branch, tag, stash or remote holds"
	if c.Unasked {
		b.WriteString("A remote couldn't be read, so niwa can't tell whether it holds the work.\n")
		holds = "No branch, tag or stash holds"
	}
	fmt.Fprintf(&b, `%s %s when the
instance is removed. Nothing is moved to the kept set, and nothing brings %s back.
`, holds, plural(1+len(c.With), "this commit. It goes", "these commits. They go"), plural(1+len(c.With), "it", "them"))
	return b.String()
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
		Ledger: removal.NewLedgerStore(userHomeDir(), workspaceRoot),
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
