package removalpass

import (
	"errors"
	"slices"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
)

// LetGoNotIn returns the commits of letGo that listed doesn't hold for the
// same repository.
func LetGoNotIn(letGo, listed []release.LetGo) []release.LetGo {
	var out []release.LetGo
	for _, c := range letGo {
		if !slices.ContainsFunc(listed, func(l release.LetGo) bool { return l.Repo == c.Repo && l.Commit == c.Commit }) {
			out = append(out, c)
		}
	}
	return out
}

// A removal record is taken back only while everything it lists is still
// there. Once a removal step that could have deleted any of it has started, the
// record stays, whether or not the step succeeded: a record of something still
// there costs a line in the log, and a missing one hides a loss.
//
// A claude rm is such a step for everything a record can list. It deletes the
// session's job directory, and a worktree Claude Code made for the session,
// with its log and its branch, and it can fail after it deleted some of that.

// ClaudeRmNeverRan reports whether err, of RemoveClaudeSessionFunc, is niwa's
// own refusal to start claude rm. After any other error it may have run.
func ClaudeRmNeverRan(err error) bool {
	var vet *removal.VetError
	var refused *ClaudeRemovalRefusal
	return errors.As(err, &vet) || errors.As(err, &refused)
}
