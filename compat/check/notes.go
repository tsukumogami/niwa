package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tsukumogami/niwa/internal/checkrun"
	"github.com/tsukumogami/niwa/internal/modserve"
)

// breakingHeading is the heading the notes name the declared breaks under.
const breakingHeading = "## Breaking changes"

// releaseNotes checks that the draft notes in the file at notes name every
// break the checkout at root declares and the last release hasn't shipped.
func releaseNotes(ctx context.Context, out io.Writer, root, notes string) error {
	unshipped, err := unshippedBreaks(ctx, root)
	if err != nil {
		return err
	}
	text, err := os.ReadFile(notes)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	section := breakingSection(string(text))
	var left strings.Builder
	for _, name := range unshipped {
		if !names(section, name) {
			fmt.Fprintf(&left, "\n  %s", name)
		}
	}
	if left.Len() > 0 {
		if missing {
			notes += ", which doesn't exist,"
		}
		return fmt.Errorf("%s has to name under %q each break %s declares, written as it is there. It leaves out:%s", notes, breakingHeading, ledgerFile, left.String())
	}
	fmt.Fprintf(out, "the notes name every break declared since the last release (%d)\n", len(unshipped))
	return nil
}

// declaredBreaks prints the names releaseNotes looks for, one to a line.
func declaredBreaks(ctx context.Context, out io.Writer, root string) error {
	unshipped, err := unshippedBreaks(ctx, root)
	if err != nil {
		return err
	}
	for _, name := range unshipped {
		fmt.Fprintln(out, name)
	}
	return nil
}

// unshippedBreaks is the names of the checkout's live declarations, each with
// its import path. With no earlier release that holds the outside program, no
// release has shipped a line and every one is live.
func unshippedBreaks(ctx context.Context, root string) ([]string, error) {
	tag, why, err := earlierRelease(ctx, root, consumerModule)
	if err != nil {
		return nil, err
	}
	// compatibility answers such a clone with a did-not-run line, which outside
	// CI is no failure. This runs just before a tag, by hand too, so it fails.
	if why != "" && why != checkrun.NoEarlierRelease {
		return nil, errors.New("this clone can't say which breaks the last release shipped: fetch the full history and the release tags")
	}
	module, err := modserve.ModulePath(ctx, root)
	if err != nil {
		return nil, err
	}
	var declared []declaration
	if tag == "" {
		declared, err = readLedger(root, module)
	} else {
		declared, err = declaredSince(ctx, root, module, tag)
	}
	if err != nil {
		return nil, err
	}
	var all []string
	for _, d := range declared {
		all = append(all, module+"."+d.Name)
	}
	return all, nil
}

// declaredSince is the live declarations of the checkout at root, whose module
// is module, against the release tag.
func declaredSince(ctx context.Context, root, module, tag string) ([]declaration, error) {
	work, err := os.MkdirTemp("", "compat-check-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	tree := filepath.Join(work, "tree")
	if err := extract(ctx, root, tag, tree); err != nil {
		return nil, fmt.Errorf("taking out %s: %w", tag, err)
	}
	was, err := modserve.ModulePath(ctx, tree)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", tag, err)
	}
	declared, _, err := ledgers(root, module, tag, tree, was)
	return declared, err
}

var (
	heading = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t](.*))?$`)
	// A block may open on the line of a list item or a quote.
	fence = regexp.MustCompile("^((?:[ \t>]|[-*+][ \t]|[0-9]{1,9}[.)][ \t])*)(`{3,}|~{3,})(.*)$")
)

// breakingSection is the text of notes, which is Markdown, under each
// breakingHeading: up to the next heading of its level or a higher one. A
// heading here is a line that starts with #. In a fenced block such a line is
// a comment or an example, and no heading.
func breakingSection(notes string) string {
	var section strings.Builder
	inside, open := false, ""
	for line := range strings.Lines(notes) {
		line = strings.TrimRight(line, "\r\n")
		if m := fence.FindStringSubmatch(line); m != nil {
			switch {
			case open == "":
				// Backquotes after the opening ones make it code in a line of text.
				if m[2][0] == '~' || !strings.Contains(m[3], "`") {
					open = m[2]
				}
			// After a list marker the marks are the block's text, and don't end it.
			case strings.Trim(m[1], " \t>") == "" && strings.HasPrefix(m[2], open) && strings.TrimSpace(m[3]) == "":
				open = ""
			}
		} else if m := heading.FindStringSubmatch(line); m != nil && open == "" && len(m[1]) <= 2 {
			// A heading may end in more of the same marks.
			inside = m[1]+" "+strings.TrimSpace(strings.TrimRight(m[2], "# \t")) == breakingHeading
		}
		if inside {
			section.WriteString(line + "\n")
		}
	}
	return section.String()
}

// names reports whether text holds name, an import path and an exported name,
// and not only as part of a longer one: another path, name or member.
func names(text, name string) bool {
	return regexp.MustCompile(`(?:^|[^\pL\pN_./~-])` + regexp.QuoteMeta(name) + `(?:$|[^\pL\pN_.]|\.(?:$|[^\pL_]))`).MatchString(text)
}
