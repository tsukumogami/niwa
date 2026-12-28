package provision

import (
	"fmt"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

const (
	// ThrowawayDefault follows the prefix when the dispatch has no name of its
	// own: a slug can't end in the prefix's underscore.
	ThrowawayDefault = "test"
	// MaxThrowawayRunes is what MaxSlugRunes leaves for the name after the
	// prefix.
	MaxThrowawayRunes = MaxSlugRunes - len(clidoc.ThrowawayPrefix)
)

// ThrowawaySlug is Slug for a throwaway session: raw's slug after
// clidoc.ThrowawayPrefix, which isn't added to a slug that already begins with
// it. Where Slug cuts a slug that is too long, ThrowawaySlug returns an error, so
// neither the prefix nor the name after it is ever shortened.
func ThrowawaySlug(raw string) (string, error) {
	own := uncutSlug(raw)
	if own+"_" == clidoc.ThrowawayPrefix {
		own = ""
	}
	own = strings.TrimPrefix(own, clidoc.ThrowawayPrefix)
	if own == "" {
		own = ThrowawayDefault
	}
	if len(own) > MaxThrowawayRunes {
		return "", fmt.Errorf("the name after %s may be at most %d characters, and %q has %d", clidoc.ThrowawayPrefix, MaxThrowawayRunes, own, len(own))
	}
	return clidoc.ThrowawayPrefix + own, nil
}
