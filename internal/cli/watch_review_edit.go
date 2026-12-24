package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/reviewdraft"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

const verbWatchReviewEdit = "watch review edit"

func init() {
	watchReviewEditCmd.Flags().Bool("json", false, "print the edited draft as one niwa.watch.review/v1 JSON document")
	watchReviewEditCmd.Flags().String("verdict", "", "set the verdict that would be sent: APPROVE, REQUEST_CHANGES or COMMENT; without --editor it reads no text, so a document on stdin is ignored")
	watchReviewEditCmd.Flags().Bool("editor", false, "edit the text in $EDITOR even when standard input isn't a terminal")
	watchReviewEditCmd.SetFlagErrorFunc(usageFlagError(verbWatchReviewEdit, "json"))
	watchReviewCmd.AddCommand(watchReviewEditCmd)
}

var watchReviewEditCmd = &cobra.Command{
	Use:   "edit [--json] [--verdict <verdict>] [--editor] <name>",
	Short: "Replace a captured draft's text, or the verdict that would be sent",
	Long: `Replace the text of a review's captured draft, or the verdict that would
be sent with it, and show the result with its new digest.

The name is the review's handle, its Claude Code session id or its short
id. The draft must have been captured with niwa watch review open first;
edit changes only that copy in niwa's host store and never reads the
review's instance again.

The new text is a niwa.review-draft/v1 document. When standard input isn't
a terminal, edit reads it from there. When it is, or with --editor, edit
writes the current text to a temporary file in a private directory under
niwa's host store, opens $EDITOR on it, and reads back what the editor
saved. Either way the document's reviewed_commit must be the commit the
draft was captured for, and its verdict is kept as the draft's suggestion.

--verdict sets the verdict that would be sent: APPROVE, REQUEST_CHANGES or
COMMENT. On its own it changes only the verdict and reads no text; with
--editor it does both. The digest covers this verdict, never the draft's
suggestion, so it changes with it.

The text may hold letters, marks, numbers, punctuation, symbols, spaces,
newlines and tabs. Anything else (control characters, bidirectional
overrides, zero-width and other format characters, tag characters,
variation selectors) is refused with draft-invalid, naming the field, the
line and the column, and so is a body or comment over 65536 characters or
a draft with more than 100 comments. The output's "check before sending"
block lists every link and image host, mention, cross-reference, hidden
block, suggestion block, line starting with a slash command and long
high-entropy run in the text.

With no captured draft it says so (draft-missing). A captured copy for an
earlier commit, or one that changed while the editor was open, is refused
(draft-not-current). A staged session can't run it
(caller-in-staged-instance), nor can an agent session niwa can't identify
(caller-unplaced). Each of these exits 1, and nothing is written. It works
from a plain terminal outside any agent session.

It reads which GitHub account the host's token belongs to, as open does,
and changes nothing on GitHub.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(1)(cmd, args); err != nil {
			jsonOut, _ := cmd.Flags().GetBool("json")
			return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbWatchReviewEdit, watchDraftRequest(args),
				&usageRefusal{err: usageError("niwa: error: %s: %v", verbWatchReviewEdit, err)})
		}
		return nil
	},
	RunE: runWatchReviewEdit,
}

// reviewEdit is what one niwa watch review edit asks for and the streams it
// works with.
type reviewEdit struct {
	// Verdict is the verdict to set, or empty to leave it.
	Verdict string
	// Editor opens $EDITOR on the text; with neither it nor Verdict, the
	// text is read from Stdin.
	Editor bool
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// reviewEditStdinIsTerminal reports whether standard input is a terminal. A
// seam, so a test can say either.
var reviewEditStdinIsTerminal = func(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func runWatchReviewEdit(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool("json")
	verdict, _ := cmd.Flags().GetString("verdict")
	editor, _ := cmd.Flags().GetBool("editor")
	out := cmd.OutOrStdout()
	refuse := func(err error) error {
		return emitRefusalIfJSON(jsonOut, out, verbWatchReviewEdit, watchDraftRequest(args), err)
	}
	if cmd.Flags().Changed("verdict") && !reviewdraft.ValidVerdict(verdict) {
		return refuse(&usageRefusal{err: usageError("niwa: error: %s: --verdict is %q; it takes %s, %s or %s",
			verbWatchReviewEdit, verdict, reviewdraft.VerdictApprove, reviewdraft.VerdictRequestChanges, reviewdraft.VerdictComment)})
	}
	req := reviewEdit{
		Verdict: verdict, Editor: editor,
		Stdin: cmd.InOrStdin(), Stdout: out, Stderr: cmd.ErrOrStderr(),
	}
	if req.Verdict == "" && !req.Editor && reviewEditStdinIsTerminal(req.Stdin) {
		req.Editor = true
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	doc, err := watchReviewEdit(ctx, registeredReviewRoots(), args[0], req)
	if err != nil {
		return refuse(err)
	}
	if jsonOut {
		return clidoc.Encode(out, doc)
	}
	return printWatchReview(out, doc)
}

// watchReviewEdit replaces the captured text of the named review, its
// verdict, or both, and returns the document of the result. The new text is
// read, and the editor run, before the instance lock is taken, so a person
// in an editor never holds up a watch pass; under the lock the captured copy
// is read again, and an editor's text is applied only when the copy is still
// the one the editor opened. It never reads the review's instance file. Nothing
// is written unless every check passed and the account was read.
func watchReviewEdit(ctx context.Context, roots []string, name string, req reviewEdit) (clidoc.WatchReview, error) {
	none := clidoc.WatchReview{}
	t, err := findReview(roots, verbWatchReviewEdit, name)
	if err != nil {
		return none, err
	}
	handle := t.match.Record.Handle
	var text *reviewdraft.Draft
	opened := ""
	switch {
	case req.Editor:
		c, err := loadCapturedForEdit(t.home, t.match.Root, handle)
		if err != nil {
			return none, err
		}
		d, err := editCapturedText(t.home, t.match.Root, c, req)
		if err != nil {
			return none, err
		}
		text, opened = &d, c.Approval().Digest()
	case req.Verdict == "":
		d, err := readEditedDraft(req.Stdin, handle)
		if err != nil {
			return none, err
		}
		text = &d
	}

	l, err := t.lock(verbWatchReviewEdit, name)
	if err != nil {
		return none, err
	}
	defer l.release()
	rec := l.rec
	c, err := loadCapturedForEdit(t.home, t.match.Root, rec.Handle)
	if err != nil {
		return none, err
	}
	if !capturedFor(c, rec) {
		return none, refuseReview(clidoc.ReasonDraftNotCurrent, "the captured copy of %s is for an earlier commit or pull request; niwa watch review open --recapture replaces it with the current draft, and nothing was written", rec.Handle)
	}
	if opened != "" && c.Approval().Digest() != opened {
		return none, refuseReview(clidoc.ReasonDraftNotCurrent, "the captured copy of %s changed while the editor was open; nothing was written, so run edit again", rec.Handle)
	}
	if text != nil {
		if text.ReviewedCommit != c.Commit {
			return none, refuseReview(clidoc.ReasonDraftInvalid, "the edited draft of %s can't be used: reviewed_commit: it is %s, and the draft was captured at %s; nothing was written", rec.Handle, text.ReviewedCommit, c.Commit)
		}
		c.SuggestedVerdict = text.Verdict
		c.Body = text.Body
		c.Comments = text.Comments
	}
	if req.Verdict != "" {
		c.Verdict = req.Verdict
	}
	account, err := readReviewAccount(ctx)
	if err != nil {
		return none, err
	}
	c.Account = account
	if err := reviewdraft.Save(t.home, t.match.Root, c); err != nil {
		return none, fmt.Errorf("niwa: error: the captured draft of %s can't be written: %w", rec.Handle, err)
	}
	return newWatchReviewDoc(rec, c, instanceDraftState(t.instance, c.Source)), nil
}

// loadCapturedForEdit reads the captured copy an edit starts from, refusing
// draft-missing when there is none: an edit never captures.
func loadCapturedForEdit(home, root, handle string) (reviewdraft.Captured, error) {
	c, present, err := reviewdraft.Load(home, root, handle)
	if err != nil {
		return c, fmt.Errorf("niwa: error: the captured copy of %s can't be used; niwa watch review open --recapture replaces it: %w", handle, err)
	}
	if !present {
		return c, refuseReview(clidoc.ReasonDraftMissing, "no draft of %s has been captured; niwa watch review open captures it, and nothing was written", handle)
	}
	return c, nil
}

// readEditedDraft reads and parses a niwa.review-draft/v1 document of at most
// sessionlist.ReviewDraftReadLimit bytes from r.
func readEditedDraft(r io.Reader, handle string) (reviewdraft.Draft, error) {
	data, err := io.ReadAll(io.LimitReader(r, sessionlist.ReviewDraftReadLimit+1))
	if err != nil {
		return reviewdraft.Draft{}, fmt.Errorf("niwa: error: the edited draft of %s can't be read from standard input: %w", handle, err)
	}
	return parseEditedDraft(data, handle)
}

func parseEditedDraft(data []byte, handle string) (reviewdraft.Draft, error) {
	if len(data) > sessionlist.ReviewDraftReadLimit {
		return reviewdraft.Draft{}, refuseReview(clidoc.ReasonDraftInvalid, "the edited draft of %s can't be used: draft: it is larger than %d MiB; nothing was written", handle, sessionlist.ReviewDraftReadLimit>>20)
	}
	d, err := reviewdraft.Parse(data)
	if err != nil {
		return reviewdraft.Draft{}, refuseReview(clidoc.ReasonDraftInvalid, "the edited draft of %s can't be used: %v; nothing was written", handle, err)
	}
	return d, nil
}

// editCapturedText writes c's text to a temporary file in a 0700 directory
// under the host store, outside every instance, runs $EDITOR on it, and
// reads back what the editor saved. The directory is removed either way.
// The saved file is read without following a link, and only when it is a
// regular file of the user's with one link, at most sessionlist.ReviewDraftReadLimit
// bytes, judged on the open handle.
func editCapturedText(home, root string, c reviewdraft.Captured, req reviewEdit) (reviewdraft.Draft, error) {
	fail := func(err error) (reviewdraft.Draft, error) { return reviewdraft.Draft{}, err }
	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		return fail(&usageRefusal{err: usageError("niwa: error: %s: $EDITOR isn't set; set it, or pass the draft on standard input", verbWatchReviewEdit)})
	}
	data, err := c.DraftDocument()
	if err != nil {
		return fail(err)
	}
	store := hostdir.ReviewDraftsDir(home, root)
	if err := hostdir.EnsurePrivateDir(store); err != nil {
		return fail(fmt.Errorf("niwa: error: the host store can't hold the copy to edit: %w", err))
	}
	dir, err := os.MkdirTemp(store, ".edit-"+c.Handle+"-")
	if err != nil {
		return fail(fmt.Errorf("niwa: error: the copy to edit can't be made: %w", err))
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, reviewdraft.DraftFileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fail(fmt.Errorf("niwa: error: the copy to edit can't be written: %w", err))
	}
	// The editor is a shell command, as git runs it, so EDITOR may carry
	// its own arguments; the file is passed as an argument, never spliced in.
	cmd := exec.Command("/bin/sh", "-c", editor+` "$@"`, editor, path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = req.Stdin, req.Stderr, req.Stderr
	if f, ok := req.Stdout.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		cmd.Stdout = req.Stdout
	}
	if err := cmd.Run(); err != nil {
		return fail(fmt.Errorf("niwa: error: the editor didn't finish (%v); nothing was written", err))
	}
	saved, err := readEditorFile(path, c.Handle)
	if err != nil {
		return fail(err)
	}
	return parseEditedDraft(saved, c.Handle)
}

func readEditorFile(path, handle string) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, refuseReview(clidoc.ReasonDraftUnsafePath, "the editor left a link in place of the draft of %s; nothing was written", handle)
		}
		return nil, fmt.Errorf("niwa: error: the edited draft of %s can't be opened: %w", handle, err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("niwa: error: the edited draft of %s can't be read: %w", handle, err)
	}
	unsafe := ""
	switch {
	case !fi.Mode().IsRegular():
		unsafe = "isn't a regular file"
	case !hostdir.SingleLink(fi):
		unsafe = "has more than one hard link"
	case !reviewDraftOwned(fi):
		unsafe = "belongs to another user"
	}
	if unsafe != "" {
		return nil, refuseReview(clidoc.ReasonDraftUnsafePath, "the edited draft of %s %s; nothing was written", handle, unsafe)
	}
	data, err := io.ReadAll(io.LimitReader(f, sessionlist.ReviewDraftReadLimit+1))
	if err != nil {
		return nil, fmt.Errorf("niwa: error: the edited draft of %s can't be read: %w", handle, err)
	}
	return data, nil
}
