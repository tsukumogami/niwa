package removalpass

import (
	"regexp"
)

// ReapKeyPattern is the only shape a reap key may have when niwa sets it,
// writes it, or hands it to the on-reap command. Dispatch ids and session ids
// match it; anything else is left unset.
var ReapKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ValidReapKey reports whether key may be used as a reap key.
func ValidReapKey(key string) bool {
	return ReapKeyPattern.MatchString(key)
}
