// Command niwa-consumer is a program outside niwa's module that uses the
// niwa library. It prints the sessions of the registered workspaces as the
// JSON document niwa sessions --json prints.
//
// niwa's compatibility check builds the copy of it the last release holds
// against the code that is about to be released. A change here never makes
// up for a name the library drops.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/tsukumogami/niwa"
)

func main() {
	workspace := flag.String("workspace", "", "list only the workspace registered with this root")
	warnings := flag.String("warnings", "", "write the listing's warnings to this file, one per line")
	flag.Parse()
	if err := list(*workspace, *warnings); err != nil {
		reason := "failed"
		var e *niwa.Error
		if errors.As(err, &e) {
			reason = e.Reason
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", reason, err)
		os.Exit(1)
	}
}

func list(workspace, warnings string) error {
	l, err := niwa.ListSessions(context.Background(), niwa.SessionsOptions{Workspace: workspace})
	if err != nil {
		return err
	}
	if warnings != "" {
		var text strings.Builder
		for _, w := range l.Warnings {
			fmt.Fprintln(&text, w)
		}
		if err := os.WriteFile(warnings, []byte(text.String()), 0o600); err != nil {
			return err
		}
	}
	return l.WriteJSON(os.Stdout)
}
