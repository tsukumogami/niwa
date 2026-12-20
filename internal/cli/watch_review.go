package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/reviewdraft"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const verbWatchReviewOpen = "watch review open"

func init() {
	watchReviewOpenCmd.Flags().Bool("json", false, "print the captured draft as one niwa.watch.review/v1 JSON document")
	watchReviewOpenCmd.Flags().Bool("recapture", false, "replace the captured copy with the instance's current draft")
	watchReviewOpenCmd.SetFlagErrorFunc(usageFlagError(verbWatchReviewOpen, "json"))
	watchReviewCmd.AddCommand(watchReviewOpenCmd)
	watchCmd.AddCommand(watchReviewCmd)
}

var watchReviewCmd = &cobra.Command{
	Use:   "review",
	Short: "Read the draft of a staged review from a copy its session can't change",
}

var watchReviewOpenCmd = &cobra.Command{
	Use:   "open [--json] [--recapture] <name>",
	Short: "Capture a staged review's draft and show it",
	Long: `Copy a staged review's draft out of its instance, once, and show the copy
with its pull request, commit, account and digest.

The name is the review's handle, its Claude Code session id or its short
id. Every registered workspace is searched.

The draft is watch-review-draft.json in the review's instance, a
niwa.review-draft/v1 document. The first open copies it to
~/.niwa/w-<key>/review-drafts/<handle>.json, where the review session
can't change it. Later opens show that copy and say when the file in the
instance has changed since. --recapture replaces the copy.

The pull request and commit come from niwa's own staged record, never from
the draft. The account is the login of the token niwa finds in GITHUB_TOKEN,
GH_TOKEN or gh, read with one request to GitHub; the token isn't written
anywhere. The digest names this text, for this commit, as this account.

The draft isn't captured while the review session may still be writing it,
after the review was continued at a newer commit, or when it was staged by
an older niwa (draft-not-current). A draft that is a link, has a second
hard link, isn't a regular file of yours inside the instance, or is larger
than 1 MiB is refused (draft-unsafe-path), and so is one that isn't valid
(draft-invalid, naming the field). With no draft yet it says so
(draft-missing). Each of these exits 1. A draft that is there but can't be
read exits 8 (draft-unreadable). A staged session can't run it
(caller-in-staged-instance).

It changes nothing on GitHub.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(1)(cmd, args); err != nil {
			jsonOut, _ := cmd.Flags().GetBool("json")
			return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbWatchReviewOpen, watchDraftRequest(args),
				&usageRefusal{err: usageError("niwa: error: %s: %v", verbWatchReviewOpen, err)})
		}
		return nil
	},
	RunE: runWatchReviewOpen,
}

func runWatchReviewOpen(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool("json")
	recapture, _ := cmd.Flags().GetBool("recapture")
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	out := cmd.OutOrStdout()
	doc, err := watchReviewOpen(ctx, registeredReviewRoots(), args[0], recapture)
	if err != nil {
		return emitRefusalIfJSON(jsonOut, out, verbWatchReviewOpen, watchDraftRequest(args), err)
	}
	if jsonOut {
		return clidoc.Encode(out, doc)
	}
	return printWatchReview(out, doc)
}

// reviewAccountTimeout bounds the one GitHub read an open makes, since it
// holds the instance lock meanwhile.
const reviewAccountTimeout = 20 * time.Second

// reviewAccountFunc reads the login of the account the host's token belongs
// to. The token stays in this call. A seam, so a test needs no server.
var reviewAccountFunc = func(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, reviewAccountTimeout)
	defer cancel()
	token := resolveGitHubToken()
	if token == "" {
		return "", errors.New("no GitHub token was found in GITHUB_TOKEN, GH_TOKEN or gh")
	}
	return github.NewAPIClient(token).CurrentLogin(ctx)
}

// readReviewAccount is the account's login, checked to have the shape of one
// before anything stores or prints it.
func readReviewAccount(ctx context.Context) (string, error) {
	login, err := reviewAccountFunc(ctx)
	if err != nil {
		return "", fmt.Errorf("niwa: error: can't read which GitHub account this is: %w", err)
	}
	if !validLogin(login) {
		return "", errors.New("niwa: error: GitHub named an account with no valid login")
	}
	return login, nil
}

// validLogin reports whether s can be a GitHub login: letters, digits, '-'
// and '_', with the suffix an app's account carries.
func validLogin(s string) bool {
	s = strings.TrimSuffix(s, "[bot]")
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// watchReviewOpen captures the named review's draft if it isn't captured
// yet, or if recapture asks, and returns the document of the captured copy.
// Nothing is written unless every check passed and the account was read.
//
// The review's instance lock is held throughout, as a continuation holds it,
// and the staged record is read again under it, so the commit a draft is
// captured for can't move in between.
func watchReviewOpen(ctx context.Context, roots []string, name string, recapture bool) (clidoc.WatchReview, error) {
	none := clidoc.WatchReview{}
	cwd, err := os.Getwd()
	if err != nil {
		return none, fmt.Errorf("niwa: error: the working directory can't be read: %w", err)
	}
	if err := refuseStagedReviewCaller(roots, cwd); err != nil {
		return none, err
	}
	m, found, err := resolveReview(roots, verbWatchReviewOpen, name)
	if err != nil {
		return none, err
	}
	if !found {
		return none, unknownReviewRefusal(verbWatchReviewOpen, name)
	}
	home, err := watchHomeDir()
	if err != nil {
		return none, err
	}
	instance := reviewCandidate(m).InstancePath
	if instance == "" {
		return none, refuseReview(clidoc.ReasonDraftUnsafePath, "the staged record of %s names no instance directly under its workspace; nothing was captured", m.Record.Handle)
	}
	release, err := takeInstanceLock(instance, verbWatchReviewOpen)
	if errors.Is(err, workspace.ErrLockHeld) {
		return none, refuseReview(clidoc.ReasonInstanceLocked, "cannot open %s: %s; try again once it finishes", m.Record.Handle, instanceLockReason(err))
	}
	if err != nil {
		return none, fmt.Errorf("niwa: error: cannot open %s: %s", m.Record.Handle, instanceLockReason(err))
	}
	defer release()
	rec, err := watch.LoadStagedRecord(m.Root, m.Record.Handle)
	if errors.Is(err, fs.ErrNotExist) {
		// Discarded, or pruned by a pass, between the lookup and the lock.
		return none, unknownReviewRefusal(verbWatchReviewOpen, name)
	}
	if err != nil {
		return none, fmt.Errorf("niwa: error: the staged record of %s can't be read: %w", m.Record.Handle, err)
	}
	if rec.InstancePath != m.Record.InstancePath {
		return none, refuseReview(clidoc.ReasonDraftNotCurrent, "the review %s was staged again meanwhile; run this again", m.Record.Handle)
	}
	if !watch.ValidGitHubOwner(rec.Owner) || !watch.ValidGitHubRepo(rec.Repo) || rec.Number < 1 {
		return none, fmt.Errorf("niwa: error: the staged record of %s names no pull request", rec.Handle)
	}
	if err := checkReviewCurrent(rec); err != nil {
		return none, err
	}

	var c reviewdraft.Captured
	present := false
	if !recapture {
		c, present, err = reviewdraft.Load(home, m.Root, rec.Handle)
		if err != nil {
			return none, fmt.Errorf("niwa: error: the captured copy of %s can't be used; --recapture replaces it: %w", rec.Handle, err)
		}
		if present && !capturedFor(c, rec) {
			return none, refuseReview(clidoc.ReasonDraftNotCurrent, "the captured copy of %s is for an earlier commit or pull request; --recapture replaces it with the current draft", rec.Handle)
		}
	}
	if !present {
		if err := checkReviewQuiet(ctx, m.Root, defaultJobsDir(), instance, rec); err != nil {
			return none, err
		}
		d, src, err := captureReviewDraft(instance, rec)
		if err != nil {
			return none, err
		}
		c = reviewdraft.Captured{
			Handle: rec.Handle, Owner: rec.Owner, Repository: rec.Repo, Number: rec.Number,
			Commit: rec.DraftEpochSHA, Verdict: reviewdraft.VerdictComment, SuggestedVerdict: d.Verdict,
			Body: d.Body, Comments: d.Comments, CapturedAt: timeNow().UTC(), Source: src,
		}
	}
	account, err := readReviewAccount(ctx)
	if err != nil {
		return none, err
	}
	// The digest is for the account this open shows, so a host token that now
	// belongs to another account rewrites the copy's account, and the digest
	// changes with it.
	if !present || c.Account != account {
		c.Account = account
		if err := reviewdraft.Save(home, m.Root, c); err != nil {
			return none, fmt.Errorf("niwa: error: the captured draft of %s can't be written: %w", rec.Handle, err)
		}
	}
	return newWatchReviewDoc(rec, c, instanceDraftState(instance, c.Source)), nil
}

// capturedFor reports whether c was captured for the pull request and commit
// rec names now.
func capturedFor(c reviewdraft.Captured, rec watch.StagedRecord) bool {
	return c.Commit == rec.DraftEpochSHA && c.Number == rec.Number &&
		strings.EqualFold(c.Owner, rec.Owner) && strings.EqualFold(c.Repository, rec.Repo)
}

func newWatchReviewDoc(rec watch.StagedRecord, c reviewdraft.Captured, instanceDraft string) clidoc.WatchReview {
	comments := make([]clidoc.ReviewComment, 0, len(c.Comments))
	for _, cm := range c.Comments {
		comments = append(comments, clidoc.ReviewComment(cm))
	}
	return clidoc.WatchReview{
		Schema: clidoc.KindWatchReview, Handle: c.Handle,
		Owner: c.Owner, Repository: c.Repository, Number: c.Number,
		URL:   fmt.Sprintf("https://github.com/%s/%s/pull/%d", c.Owner, c.Repository, c.Number),
		Title: watch.CleanTitle(rec.Title), Commit: c.Commit, Account: c.Account,
		Verdict: c.Verdict, SuggestedVerdict: c.SuggestedVerdict,
		Body: c.Body, Comments: comments, Digest: c.Approval().Digest(),
		CapturedAt:    c.CapturedAt.UTC().Format(time.RFC3339),
		InstanceDraft: instanceDraft,
		ReviewNeed:    clidoc.ReviewNeed{State: clidoc.ReviewNeedUnknown},
		Posting: clidoc.ReviewPosting{
			State:     clidoc.ReviewPostingUnavailable,
			Exposures: []clidoc.ReviewExposure{{Route: clidoc.ExposureProbe, Detail: "no fence check recorded"}},
		},
	}
}

// printWatchReview prints doc for a person. The text was written by a session
// that read the pull request's own content, so it goes through
// watch.CleanDraft and sits behind a margin, where no line of it can pass for
// one of niwa's.
func printWatchReview(out io.Writer, doc clidoc.WatchReview) error {
	var b strings.Builder
	fmt.Fprintf(&b, "pull request: %s/%s#%d\n", doc.Owner, doc.Repository, doc.Number)
	if doc.Title != "" {
		fmt.Fprintf(&b, "title: %s\n", doc.Title)
	}
	fmt.Fprintf(&b, "commit: %s\naccount: %s\nverdict: %s (the draft suggests %s)\ndigest: %s\n",
		doc.Commit, doc.Account, doc.Verdict, doc.SuggestedVerdict, doc.Digest)
	switch doc.InstanceDraft {
	case clidoc.InstanceDraftNewer:
		b.WriteString("the instance draft is newer than the captured copy; --recapture replaces the copy\n")
	case clidoc.InstanceDraftGone:
		b.WriteString("the instance no longer holds a draft; this is the captured copy\n")
	case clidoc.InstanceDraftUnreadable:
		b.WriteString("the instance draft can't be checked now; this is the captured copy\n")
	}
	b.WriteString("body:\n")
	writeMargined(&b, doc.Body)
	for _, c := range doc.Comments {
		from := ""
		if c.StartLine != nil {
			side := ""
			if c.StartSide != nil {
				side = " " + *c.StartSide
			}
			from = fmt.Sprintf("%d%s to ", *c.StartLine, side)
		}
		fmt.Fprintf(&b, "comment on %s, line %s%d %s:\n", c.Path, from, c.Line, c.Side)
		writeMargined(&b, c.Body)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func writeMargined(b *strings.Builder, text string) {
	for _, line := range strings.Split(strings.TrimSuffix(watch.CleanDraft(text), "\n"), "\n") {
		b.WriteString("| " + line + "\n")
	}
}
