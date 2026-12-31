package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
)

const verbWatchDraft = "watch draft"

func init() {
	watchDraftCmd.Flags().Bool("json", false, "print the draft as one niwa.watch.draft/v1 JSON document")
	watchDraftCmd.SetFlagErrorFunc(usageFlagError(verbWatchDraft, "json"))
	watchCmd.AddCommand(watchDraftCmd)
}

// watchDraftCmd prints what a staged review drafted. It reads niwa's staged
// records and the draft file in the review's instance, nothing else: no koto
// call, no network call and no lock, so it works with GitHub unreachable and
// while a pass runs.
var watchDraftCmd = &cobra.Command{
	Use:   "draft [--json] <name>",
	Short: "Print the draft a staged review wrote",
	Long: `Print the draft a staged review wrote, without opening its instance.

The name is the review's handle (the one niwa watch printed when it
staged the review), its Claude Code session id, or its short id. Every
registered workspace is searched. A name that matches no review, or one
that matches reviews in more than one workspace, exits 2 and says so,
naming each candidate with its workspace.

The draft was written by a session that read pull-request author content,
so it is printed cleaned: every escape sequence and control character but
newline and tab is removed, and so are bidi marks and zero-width
characters. Only a regular file beneath the review's instance is read, with
no link followed at any part of its path, and only its first 1 MiB.

When the last watch pass saw the pull request's head move past the commit
the draft was written for, a line beginning "draft is out of date:" naming
both commits comes first. With no draft, or an empty one, it says the
review has no draft and exits 1. A draft that is there but can't be read
is refused with draft-unreadable and exits 8; nothing of it is printed, and
it is never reported as no draft or an empty one.

--json prints one niwa.watch.draft/v1 document with the request, its URL,
the title, the drafted and head commits, the state, has_draft and the
text; with no draft it prints the same fields with empty text and exits 1.
A draft that can't be read prints a niwa.refusal/v1 document with reason
draft-unreadable instead, and exits 8.

The command itself makes no network call and no koto call, and changes nothing.
` + watcherCheckHelp,
	Args: func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(1)(cmd, args); err != nil {
			jsonOut, _ := cmd.Flags().GetBool("json")
			return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbWatchDraft, watchDraftRequest(args),
				&usageRefusal{err: usageError("niwa: error: %s: %v", verbWatchDraft, err)})
		}
		return nil
	},
	RunE: runWatchDraft,
}

func watchDraftRequest(args []string) map[string]string {
	req := map[string]string{}
	if len(args) > 0 {
		req["name"] = args[0]
	}
	return req
}

func runWatchDraft(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool("json")
	out := cmd.OutOrStdout()
	err := watchDraftCommand(out, cmd.ErrOrStderr(), jsonOut, registeredReviewRoots(), args[0], time.Now())
	// No draft has printed its document already. Every other error, a
	// draft that can't be read (draft-unreadable) among them, prints its
	// refusal document under --json.
	if _, noDraft := err.(*watchExitError); noDraft {
		return err
	}
	return emitRefusalIfJSON(jsonOut, out, verbWatchDraft, watchDraftRequest(args), err)
}

// watchDraftCommand resolves name among the reviews staged under roots and
// prints its draft. A review with no draft returns a *watchExitError with
// code 1, after the document (--json) or the line saying so (text) is
// written, so the caller prints no refusal for it. A draft that is there but
// can't be read is a *draftUnreadableRefusal (draft-unreadable, exit 8),
// returned before anything is written, so the caller prints its refusal
// document under --json; it is never printed as no draft or an empty one.
func watchDraftCommand(out, errOut io.Writer, jsonOut bool, roots []string, name string, now time.Time) error {
	m, found, err := resolveReview(roots, verbWatchDraft, name)
	if err != nil {
		return err
	}
	if !found {
		return unknownReviewRefusal(verbWatchDraft, name)
	}
	doc, err := buildWatchDraft(m, now)
	if errors.Is(err, sessionlist.ErrDraftUnreadable) {
		return newDraftUnreadableRefusal(m.Record.Handle)
	}
	if err != nil {
		return err
	}
	if jsonOut {
		if err := clidoc.Encode(out, doc); err != nil {
			return err
		}
		if !doc.HasDraft {
			return &watchExitError{code: 1}
		}
		return nil
	}
	handle, _ := clidoc.Clean(m.Record.Handle)
	if !doc.HasDraft {
		return &watchExitError{code: 1, err: fmt.Errorf("niwa: the review %s has no draft yet", handle)}
	}
	// The commits decide, not the state word: a halted review whose head
	// moved is out of date too.
	if doc.DraftedCommit != doc.HeadCommit {
		fmt.Fprintf(out, "draft is out of date: it was written for %s, and the pull request's head is now %s as of the last watch pass\n",
			commitOrUnknown(doc.DraftedCommit), commitOrUnknown(doc.HeadCommit))
	}
	if doc.Cut {
		fmt.Fprintf(errOut, "niwa: the draft of %s is larger than %d MiB; only its first %d MiB is printed\n", handle, sessionlist.ReviewDraftReadLimit>>20, sessionlist.ReviewDraftReadLimit>>20)
	}
	text := doc.Text
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, err = io.WriteString(out, text)
	return err
}

// buildWatchDraft is the niwa.watch.draft/v1 document of the review m names.
// Every fact but the text is the review's listing row, built the same way, so
// the two never disagree; has_draft and the text come from one open of the
// draft. A draft that is there but can't be read is an error wrapping
// sessionlist.ErrDraftUnreadable and no document.
func buildWatchDraft(m reviewMatch, now time.Time) (clidoc.WatchDraft, error) {
	row := sessionlist.ReviewSessionRow(m.Root, m.Record, now, idleGraceWarning)
	r := row.Review
	doc := clidoc.WatchDraft{
		Schema:        clidoc.KindWatchDraft,
		Request:       r.Request,
		URL:           r.URL,
		Title:         r.Title,
		DraftedCommit: r.DraftedCommit,
		HeadCommit:    r.HeadCommit,
		State:         r.State,
	}
	d, err := sessionlist.OpenReviewDraft(m.Record, true)
	if err != nil {
		return clidoc.WatchDraft{}, err
	}
	if d.Present {
		doc.HasDraft = true
		doc.Text = watch.CleanDraft(string(d.Text))
		doc.Cut = d.Cut
	}
	return doc, nil
}

// draftUnreadableRefusal refuses a review whose draft is there but can't be
// read. It exits clidoc.ExitDraftUnreadable, and under --json its reason is
// the document's. Its message names the review's cleaned handle only: never
// the draft's bytes, its path or the read's error.
type draftUnreadableRefusal struct {
	err error
}

func (e *draftUnreadableRefusal) Error() string { return e.err.Error() }

// Unwrap hands Execute the exit code.
func (e *draftUnreadableRefusal) Unwrap() error {
	return &exitCodeError{code: clidoc.ExitDraftUnreadable, err: e.err}
}

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *draftUnreadableRefusal) RefusalReason() string { return clidoc.ReasonDraftUnreadable }

func newDraftUnreadableRefusal(handle string) error {
	if h, ok := clidoc.Clean(handle); ok && h != "" {
		return &draftUnreadableRefusal{
			err: fmt.Errorf("niwa: error: the review %s has a draft, but it can't be read; nothing of it is printed", h),
		}
	}
	return &draftUnreadableRefusal{
		err: errors.New("niwa: error: the review has a draft, but it can't be read; nothing of it is printed"),
	}
}

func commitOrUnknown(c string) string {
	if c == "" {
		return "an unknown commit"
	}
	return c
}
