// Package removalpass decides whether an instance may go, and removes it when
// it may.
//
// Run is the pass that niwa reap and the reaps other commands make run
// through. Verdicts asks the same rule and removes nothing. The judgment
// niwa's destroy, reset and cleanup commands share with the pass is here too:
// the preflight, the instance scan, the linked-worktree scan and the question
// to the rule. What a command refuses, and in which words, is its own.
//
// Nothing here writes to a stream of the process. A pass prints to the writer
// its scope carries, so two passes at once each keep their own.
package removalpass
