package cli

import (
	"fmt"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/provision"
)

// dispatchThrowaway is --throwaway: the session exists only for a test, and
// its name says so.
var dispatchThrowaway bool

var dispatchThrowawayUsage = fmt.Sprintf("mark a session that exists only for a test and is removed afterwards, never one for real work: its name begins with %s, so a person who sees one of its permission prompts knows not to approve it. An agent with no display-name flag shows it in the instance's name only. With --name, that name follows the beginning, in at most %d characters; a longer one is refused before anything is created. Without --name, %s follows it. The flag only sets the name: it doesn't start, stop or remove anything. niwa sessions --json reports it as throwaway", clidoc.ThrowawayPrefix, provision.MaxThrowawayRunes, provision.ThrowawayDefault)

// dispatchSlug is the slug the dispatch's names are made from.
func dispatchSlug() (string, error) {
	if !dispatchThrowaway {
		return provision.Slug(dispatchName), nil
	}
	slug, err := provision.ThrowawaySlug(dispatchName)
	if err != nil {
		return "", fmt.Errorf("niwa: error: --throwaway: %w; nothing was started", err)
	}
	return slug, nil
}
