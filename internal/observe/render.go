package observe

import (
	"fmt"
	"strings"
)

// The class table and the reason table are written out in two places beside
// the code: `niwa observe` help prints RenderClassTable, and the session
// watcher guide holds both markdown renderings between marker comments. Each
// place's test fails when its copy differs from these, so the tables are
// written once, here, and cited everywhere else.

// RenderClassTable is the class table as plain text for help: one line per
// class with its koto-derived state and its would-have action.
func RenderClassTable() string {
	classW, stateW := len("CLASS"), len("STATE")
	for _, r := range classTable {
		classW = max(classW, len(r.class))
		stateW = max(stateW, len(r.state.String()))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  %-*s  %-*s  %s\n", classW, "CLASS", stateW, "STATE", "WOULD")
	for _, r := range classTable {
		fmt.Fprintf(&b, "  %-*s  %-*s  %s\n", classW, r.class, stateW, r.state.String(), r.would)
	}
	return b.String()
}

// RenderClassMarkdown is the class table as a markdown table, for the guide.
func RenderClassMarkdown() string {
	var b strings.Builder
	b.WriteString("| Class | State | Would have |\n")
	b.WriteString("|-------|-------|------------|\n")
	for _, r := range classTable {
		fmt.Fprintf(&b, "| %s | %s | `%s` |\n", r.class, r.state.String(), r.would)
	}
	return b.String()
}

// RenderReasonMarkdown is the reason table as a markdown table, for the
// guide, in the order Classify checks the reasons.
func RenderReasonMarkdown() string {
	var b strings.Builder
	b.WriteString("| Reason | Class | Meaning |\n")
	b.WriteString("|--------|-------|---------|\n")
	for _, r := range reasonTable {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", r.reason, r.class, r.meaning)
	}
	return b.String()
}

// RenderDecisionMarkdown is the decision words as a markdown table, for the
// guide.
func RenderDecisionMarkdown() string {
	var b strings.Builder
	b.WriteString("| Decision | Meaning |\n")
	b.WriteString("|----------|---------|\n")
	for _, r := range decisionWords {
		fmt.Fprintf(&b, "| `%s` | %s |\n", r.decision, r.meaning)
	}
	return b.String()
}

// RenderCauseMarkdown is the causes of a stop or stall as a markdown table,
// for the guide.
func RenderCauseMarkdown() string {
	var b strings.Builder
	b.WriteString("| Cause | Would be brought back | Meaning |\n")
	b.WriteString("|-------|-----------------------|---------|\n")
	for _, r := range causeTable {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", r.cause, r.back, r.meaning)
	}
	return b.String()
}

// RenderDecisionReasonMarkdown is the decision lines' reason words as a
// markdown table, for the guide: the decision table's rows in the order it
// checks them, then the words written outside it.
func RenderDecisionReasonMarkdown() string {
	var b strings.Builder
	b.WriteString("| Reason | Decision | Meaning |\n")
	b.WriteString("|--------|----------|---------|\n")
	for _, r := range decisionReasons {
		fmt.Fprintf(&b, "| `%s` | `%s` | %s |\n", r.reason, r.decision, r.meaning)
	}
	return b.String()
}
