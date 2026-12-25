package cli

import (
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/watch"
)

// watchGuardCmds are the `niwa watch guard-*` commands, the PreToolUse hooks of
// review and document sessions. The root's hook skips its setup for them (see
// isWatchGuardCommand), so each is registered with addWatchGuards.
var watchGuardCmds []*cobra.Command

// addWatchGuards registers cmds under `niwa watch` as guards.
func addWatchGuards(cmds ...*cobra.Command) {
	watchGuardCmds = append(watchGuardCmds, cmds...)
	watchCmd.AddCommand(cmds...)
}

// isWatchGuardCommand reports whether cmd is one of the guards.
func isWatchGuardCommand(cmd *cobra.Command) bool {
	return slices.Contains(watchGuardCmds, cmd)
}

// guardFsRoot is the instance root the review-session hook bakes in via --root;
// it is the authoritative containment root the guard confines writes to.
var guardFsRoot string

// guardFsAskOutside selects the operator-approval posture: when set, an
// out-of-instance write is surfaced as an "ask" (approve/deny in the agents view)
// rather than hard-denied, and an in-instance write is emitted as an explicit
// "allow". The settings niwa writes pass --approve instead.
var guardFsAskOutside bool

// guardFsStore is the koto store live/ directory a staged document session may
// write besides its instance, or "" for a review.
var guardFsStore string

// guardFsApprove is which writes the guard approves (watch.ApproveInside or
// watch.ApproveDraft); it is what the settings niwa writes pass. Without it the
// guard takes the two postures --ask-outside selects.
var guardFsApprove string

// guardFsCmd is the PreToolUse filesystem guard for contained review sessions.
// It is not a user-facing verb: the review-session settings wire it as the
// Write/Edit/MultiEdit/NotebookEdit PreToolUse hook (`niwa watch guard-fs --root
// <instance>`). It reads the hook payload from stdin. Without --ask-outside it exits
// 0 to allow an in-instance write or 2 to block a write that resolves outside --root
// (the hard-deny posture). With --ask-outside it prints a PreToolUse allow/ask
// decision on stdout and exits 0 (the operator-approval posture). With --approve
// it prints an allow for the writes that value covers and exits 2 for every
// other. It is hidden from help.
var guardFsCmd = &cobra.Command{
	Use:           "guard-fs",
	Short:         "internal: PreToolUse filesystem guard for contained review sessions",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(cmd *cobra.Command, _ []string) {
		if cmd.Flags().Changed("approve") {
			os.Exit(watch.GuardFSApprove(os.Stdin, os.Stdout, os.Stderr, guardFsRoot, guardFsStore, guardFsApprove))
		}
		os.Exit(watch.GuardFSDecisionStore(os.Stdin, os.Stdout, os.Stderr, guardFsRoot, guardFsStore, guardFsAskOutside))
	},
}

func init() {
	guardFsCmd.Flags().StringVar(&guardFsRoot, "root", "",
		"instance root the write must stay within (baked in by the review-session hook)")
	guardFsCmd.Flags().StringVar(&guardFsStore, "store", "",
		"a document session's koto store live/ directory, the one path outside the instance it may write (baked in by the document-session hook)")
	guardFsCmd.Flags().BoolVar(&guardFsAskOutside, "ask-outside", false,
		"surface an out-of-instance write as an operator approval (ask) instead of a hard deny")
	guardFsCmd.Flags().StringVar(&guardFsApprove, "approve", "",
		"the writes to approve, every other one being denied: inside (the instance) or draft (the review's draft files)")
	guardFsCmd.MarkFlagsMutuallyExclusive("approve", "ask-outside")
	addWatchGuards(guardFsCmd)
}

// guardToolsDocument selects a document session's tool list.
var guardToolsDocument bool

// guardToolsNoBash takes Bash off the list, for a session with no sandbox.
var guardToolsNoBash bool

// guardToolsCmd is the PreToolUse hook that holds a review or document session
// to its tool list (see watch.GuardToolsDecision). It reads the hook payload
// from stdin and exits 2 for a tool off the list. It is hidden from help.
var guardToolsCmd = &cobra.Command{
	Use:           "guard-tools",
	Short:         "internal: PreToolUse tool list for review and document sessions",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(_ *cobra.Command, _ []string) {
		os.Exit(watch.GuardToolsDecision(os.Stdin, os.Stderr, guardToolsDocument, !guardToolsNoBash))
	},
}

// The skill guard's instance root and plugin, baked in by the
// document-session hook.
var guardSkillRoot, guardSkillPlugin string

// guardSkillCmd is the PreToolUse hook that judges a document session's Skill
// calls (see watch.GuardSkillDecision). It is hidden from help.
var guardSkillCmd = &cobra.Command{
	Use:           "guard-skill",
	Short:         "internal: PreToolUse skill guard for staged document sessions",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(_ *cobra.Command, _ []string) {
		os.Exit(watch.GuardSkillDecision(os.Stdin, os.Stdout, os.Stderr, guardSkillRoot, guardSkillPlugin))
	},
}

func init() {
	guardToolsCmd.Flags().BoolVar(&guardToolsDocument, "document", false,
		"use a document session's tool list")
	guardToolsCmd.Flags().BoolVar(&guardToolsNoBash, "no-bash", false,
		"take Bash off the list: the session has no sandbox")
	guardSkillCmd.Flags().StringVar(&guardSkillRoot, "root", "",
		"the session's instance root")
	guardSkillCmd.Flags().StringVar(&guardSkillPlugin, "plugin", "",
		"the plugin whose skills the session may run")
	addWatchGuards(guardToolsCmd, guardSkillCmd)
}

// guardReadPlaces is the session's list of places, baked in by its hook.
var guardReadPlaces watch.ReadPlaces

// guardReadCmd is the PreToolUse read guard of review and document sessions.
// It is not a user-facing verb: the settings niwa writes wire it as the
// Read/Glob/Grep PreToolUse hook. It reads the hook payload from stdin, prints
// an allow decision for a read inside the session's places and exits 2 for
// every other (watch.GuardReadDecision). It is hidden from help.
var guardReadCmd = &cobra.Command{
	Use:           "guard-read",
	Short:         "internal: PreToolUse read guard for review and document sessions",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(_ *cobra.Command, _ []string) {
		os.Exit(watch.GuardReadDecision(os.Stdin, os.Stdout, os.Stderr, guardReadPlaces))
	},
}

func init() {
	guardReadCmd.Flags().StringArrayVar(&guardReadPlaces.Allow, "allow", nil,
		"a folder or file the session may read, with everything under it (repeatable)")
	guardReadCmd.Flags().StringArrayVar(&guardReadPlaces.Refuse, "refuse", nil,
		"a file inside those the session may not read (repeatable)")
	guardReadCmd.Flags().StringVar(&guardReadPlaces.Search, "search", "",
		"the folder a refused search is pointed to")
	addWatchGuards(guardReadCmd)
}

// guardBashCmd is the session-command deny for contained review sessions. It is not
// a user-facing verb: the review-session settings wire it as a Bash PreToolUse hook
// (`niwa watch guard-bash`). It reads the hook payload from stdin and exits 2 for a
// command that runs niwa retask, resume or dispatch, or claude --resume, -r, attach,
// stop or rm, and 0 otherwise. It is a string match that supplements the OS
// sandbox, not a boundary. It is hidden from help.
var guardBashCmd = &cobra.Command{
	Use:           "guard-bash",
	Short:         "internal: PreToolUse session-command deny for contained review sessions",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(_ *cobra.Command, _ []string) {
		os.Exit(watch.GuardBashDecision(os.Stdin, os.Stderr))
	},
}

func init() {
	addWatchGuards(guardBashCmd)
}
