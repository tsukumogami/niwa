package cli

import (
	"fmt"
	"strings"

	"github.com/tsukumogami/niwa/internal/removal"
)

// describeItems is a one-line account of items, for a test's failure message.
func describeItems(checks []removal.Check) string {
	var parts []string
	for _, c := range checks {
		parts = append(parts, fmt.Sprintf("%s(%t)", c.Name, c.Held()))
	}
	return strings.Join(parts, ",")
}
