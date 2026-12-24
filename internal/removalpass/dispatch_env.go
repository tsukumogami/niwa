package removalpass

import (
	"regexp"
)

// The environment a launched worker starts with.
//
// Every launch niwa makes -- `niwa dispatch`, and `niwa watch`'s review and
// its continuation -- shapes the worker's environment the same way, through
// launchplan.ApplyEnv. Keeping it in one function is the point: a second launch
// path that built its own environment would be the one that leaks a removed
// variable or forgets the reap key.

// ReapKeyPattern is the only shape a reap key may have when niwa sets it,
// writes it, or hands it to the on-reap command. Dispatch ids and session ids
// match it; anything else is left unset.
var ReapKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ValidReapKey reports whether key may be used as a reap key.
func ValidReapKey(key string) bool {
	return ReapKeyPattern.MatchString(key)
}
