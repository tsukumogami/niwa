package wake

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// nameShape is the shape a need identity or a session name must have before
// it is copied into a turn.
var nameShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

// TurnText is the turn a wake sends for waitID with the met items met. It is
// built from validated values only: the wait id (ValidWaitID), a time that
// parses as RFC 3339, and need identities and session names of a checked
// shape. An item whose target fails a check is left out of the list and
// counted instead, so nothing the waits command printed reaches the session
// unchecked. Each need item adds a line saying the need is settled.
func TurnText(waitID string, met []Item) string {
	if !ValidWaitID(waitID) {
		waitID = "(unnamed)"
	}
	var shown, needs []string
	unshown := 0
	for _, it := range met {
		label, ok := itemLabel(it)
		if !ok {
			unshown++
			continue
		}
		shown = append(shown, label)
		if it.Kind == "need" {
			needs = append(needs, it.Needs...)
		}
	}
	if unshown > 0 {
		word := "items"
		if unshown == 1 {
			word = "item"
		}
		shown = append(shown, fmt.Sprintf("%d %s met", unshown, word))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "niwa wake: wait %s has a met item.\nMet: %s", waitID, strings.Join(shown, ", "))
	for _, n := range needs {
		fmt.Fprintf(&b, "\nNeed %s is settled.", n)
	}
	if len(needs) > 0 {
		b.WriteString("\nRead its answer the way you read your own needs before you go on.")
	}
	return b.String()
}

// itemLabel is an item's kind and target, or false when its target fails a
// check.
func itemLabel(it Item) (string, bool) {
	switch it.Kind {
	case "time":
		if _, err := time.Parse(time.RFC3339, it.At); err != nil {
			return "", false
		}
		return "time " + it.At, true
	case "need":
		return namedLabel("need", it.Needs)
	case "session":
		return namedLabel("session", it.Sessions)
	}
	return "", false
}

func namedLabel(kind string, names []string) (string, bool) {
	if len(names) == 0 || len(names) > 8 {
		return "", false
	}
	for _, n := range names {
		if !nameShape.MatchString(n) {
			return "", false
		}
	}
	return kind + " " + strings.Join(names, " "), true
}
