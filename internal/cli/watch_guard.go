package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"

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

// guardToolsDocument selects a document session's tool list.
var guardToolsDocument bool

// guardToolsNoBash takes Bash off the list, for a session with no sandbox. No
// session is started that way (errSandboxOff); if one ran, it could run no
// command.
var guardToolsNoBash bool

// guardToolsCmd is the PreToolUse hook that holds a review or document session
// to its tool list (see watch.GuardToolsDecision). It reads the hook payload
// from stdin and exits 2 for a tool off the list, and for every tool when the
// session has attachments on or an unlisted credential. It is hidden from help.
var guardToolsCmd = &cobra.Command{
	Use:           "guard-tools",
	Short:         "internal: PreToolUse tool list for review and document sessions",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(_ *cobra.Command, _ []string) {
		if !watch.AttachmentsOff(os.Getenv(watch.AttachmentsOffEnv)) {
			fmt.Fprintln(os.Stderr, "niwa watch: this session runs without "+watch.AttachmentsOffEnv+", so it may use no tool. Say so and stop.")
			os.Exit(2)
		}
		names := unlistedCredentials(os.Environ(), os.Getenv(watch.WithheldNamesEnv))
		if len(names) > 0 && !guardToolsNoBash {
			again := freshReviewAfterDiscard
			if guardToolsDocument {
				again = "a later pass stages the document again once it has left Accepted and is accepted again in a new commit"
			}
			fmt.Fprintf(os.Stderr, "niwa watch: this session has variables that weren't set where niwa staged it (%s), so it may use no tool. Stop, and tell the person to discard this session (%s) and to set each one for the passes from now on, empty is enough: %s= niwa watch --once\n",
				strings.Join(names, ", "), again, strings.Join(names, "= "))
			os.Exit(2)
		}
		os.Exit(watch.GuardToolsDecision(os.Stdin, os.Stderr, guardToolsDocument, !guardToolsNoBash))
	},
}

// unlistedCredentials returns the credential-shaped names in env that aren't
// in listed, the names a session's sandbox keeps from its commands. With no
// list every one is returned.
func unlistedCredentials(env []string, listed string) []string {
	kept := strings.Fields(listed)
	return slices.DeleteFunc(withheldEnvNames(env), func(n string) bool { return slices.Contains(kept, n) })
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
