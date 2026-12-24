package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/reviewdraft"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// openFixture is a staged, finished review with a draft, and a caller at a
// plain terminal.
type openFixture struct {
	root, home, inst, jobs string
	rec                    watch.StagedRecord
	rows                   []removalpass.ClaudeSessionRow
	listErr                error
	account                string
	accountErr             error
	accountCalls           int
}

func goodDraft(body string) string {
	return fmt.Sprintf(`{"schema":"niwa.review-draft/v1","reviewed_commit":%q,"verdict":"APPROVE","body":%q,"comments":[{"path":"a.go","line":4,"side":"RIGHT","body":"One."}]}`, reviewRowHeadA, body)
}

func setupReviewOpen(t *testing.T) *openFixture {
	t.Helper()
	plainTerminalEnv(t)
	root := canonicalTempDir(t)
	f := &openFixture{root: root, home: canonicalTempDir(t), inst: filepath.Join(root, "ws-review"), account: "reviewer"}
	t.Setenv("HOME", f.home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	f.jobs = defaultJobsDir()
	if err := os.MkdirAll(f.inst, 0o755); err != nil {
		t.Fatal(err)
	}
	f.rec = reviewRowRecord(f.inst)
	f.rec.DraftEpochSHA = f.rec.DispatchedSHA
	f.save(t)
	f.draft(t, goodDraft("Looks good."))
	writeIdleJob(t, f.jobs, f.inst)
	chdirTo(t, f.root)

	prevHome, prevAuth, prevAnc := watchUserHomeDir, decideCallerAuthority, decideStagedAncestry
	prevList, prevProcs, prevAccount := removalpass.ListClaudeSessionsFunc, reviewProcessListingFunc, reviewAccountFunc
	t.Cleanup(func() {
		watchUserHomeDir, decideCallerAuthority, decideStagedAncestry = prevHome, prevAuth, prevAnc
		removalpass.ListClaudeSessionsFunc, reviewProcessListingFunc, reviewAccountFunc = prevList, prevProcs, prevAccount
	})
	watchUserHomeDir = func() (string, error) { return f.home, nil }
	decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
		return decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}, nil
	}
	decideStagedAncestry = func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	}
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return f.rows, f.listErr }
	reviewProcessListingFunc = func(context.Context, string) *removal.Listing { return &removal.Listing{} }
	reviewAccountFunc = func(context.Context) (string, error) { f.accountCalls++; return f.account, f.accountErr }
	return f
}

func (f *openFixture) save(t *testing.T) {
	t.Helper()
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
}

func (f *openFixture) draftPath() string { return filepath.Join(f.inst, reviewdraft.DraftFileName) }

func (f *openFixture) draft(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(f.draftPath(), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *openFixture) open(recapture bool) (clidoc.WatchReview, error) {
	return watchReviewOpen(context.Background(), []string{f.root}, f.rec.Handle, recapture)
}

func (f *openFixture) stored(t *testing.T) bool {
	t.Helper()
	_, err := os.Lstat(reviewdraft.FilePath(f.home, f.root, f.rec.Handle))
	return err == nil
}

// refused checks err's reason and that the detail holds every part of want.
func refused(t *testing.T, err error, reason string, want ...string) {
	t.Helper()
	var r interface{ RefusalReason() string }
	if !errors.As(err, &r) || r.RefusalReason() != reason {
		t.Fatalf("err = %v, want a refusal with reason %s", err, reason)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("the refusal %q doesn't say %q", err, w)
		}
	}
}

func TestReviewOpenCapturesOnce(t *testing.T) {
	f := setupReviewOpen(t)
	first, err := f.open(false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Schema != clidoc.KindWatchReview || first.Owner != "acme" || first.Repository != "widget" || first.Number != 7 ||
		first.Commit != reviewRowHeadA || first.Account != "reviewer" || first.Verdict != "COMMENT" || first.SuggestedVerdict != "APPROVE" ||
		first.Body != "Looks good." || len(first.Comments) != 1 || first.InstanceDraft != clidoc.InstanceDraftCaptured {
		t.Fatalf("document = %+v", first)
	}
	if first.ReviewNeed.State != "unknown" || first.Posting.State != "unavailable" ||
		len(first.Posting.Exposures) != 1 || first.Posting.Exposures[0].Route != "probe" || first.Posting.Exposures[0].Detail != "no fence check recorded" {
		t.Fatalf("need %+v, posting %+v", first.ReviewNeed, first.Posting)
	}

	// The session rewrites its file: the copy and its digest stay.
	f.draft(t, goodDraft("Changed after the capture."))
	second, err := f.open(false)
	if err != nil {
		t.Fatal(err)
	}
	if second.Digest != first.Digest || second.Body != first.Body || second.InstanceDraft != clidoc.InstanceDraftNewer {
		t.Fatalf("second open = digest %s body %q instance_draft %s", second.Digest, second.Body, second.InstanceDraft)
	}
	if f.accountCalls != 2 {
		t.Fatalf("the account was read %d times in two opens, want one each", f.accountCalls)
	}

	third, err := f.open(true)
	if err != nil {
		t.Fatal(err)
	}
	if third.Digest == first.Digest || third.Body != "Changed after the capture." || third.InstanceDraft != clidoc.InstanceDraftCaptured {
		t.Fatalf("--recapture = digest %s body %q instance_draft %s", third.Digest, third.Body, third.InstanceDraft)
	}

	if err := os.Remove(f.draftPath()); err != nil {
		t.Fatal(err)
	}
	gone, err := f.open(false)
	if err != nil || gone.InstanceDraft != clidoc.InstanceDraftGone || gone.Digest != third.Digest {
		t.Fatalf("with the file gone: %s, %v", gone.InstanceDraft, err)
	}
}

// TestReviewOpenFollowsTheAccount: the digest is for the account of this
// open, and the store keeps it.
func TestReviewOpenFollowsTheAccount(t *testing.T) {
	f := setupReviewOpen(t)
	first, err := f.open(false)
	if err != nil {
		t.Fatal(err)
	}
	f.account = "someone-else"
	second, err := f.open(false)
	if err != nil || second.Account != "someone-else" || second.Digest == first.Digest {
		t.Fatalf("second open = %s %s (%v)", second.Account, second.Digest, err)
	}
	c, _, err := reviewdraft.Load(f.home, f.root, f.rec.Handle)
	if err != nil || c.Account != "someone-else" || c.Approval().Digest() != second.Digest {
		t.Fatalf("stored account %q (%v)", c.Account, err)
	}
}

func TestReviewOpenWritesNothingWithoutAnAccount(t *testing.T) {
	f := setupReviewOpen(t)
	f.accountErr = errors.New("GitHub said no")
	if _, err := f.open(false); err == nil || f.stored(t) {
		t.Fatalf("err %v, stored %v", err, f.stored(t))
	}
	f.accountErr, f.account = nil, "evil\x1b[2J"
	_, err := f.open(false)
	if err == nil || f.stored(t) || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("a login with an escape: err %q, stored %v", err, f.stored(t))
	}
}

// TestReviewOpenRefusesTheFile: every file niwa must not copy, or can't, has
// its own answer, and none leaves a captured copy.
func TestReviewOpenRefusesTheFile(t *testing.T) {
	outside := func(t *testing.T) string {
		p := filepath.Join(canonicalTempDir(t), "outside.json")
		if err := os.WriteFile(p, []byte(goodDraft("OUTSIDE")), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, reason string
		put          func(t *testing.T, f *openFixture)
	}{
		{"no draft", clidoc.ReasonDraftMissing, func(t *testing.T, f *openFixture) {}},
		{"a symlink out of the instance", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			must(t, os.Symlink(outside(t), f.draftPath()))
		}},
		{"a symlink inside the instance", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			must(t, os.WriteFile(filepath.Join(f.inst, "real.json"), []byte(goodDraft("x")), 0o644))
			must(t, os.Symlink("real.json", f.draftPath()))
		}},
		{"a dangling symlink", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			must(t, os.Symlink("nowhere", f.draftPath()))
		}},
		{"a hard link", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			must(t, os.WriteFile(filepath.Join(f.root, "real.json"), []byte(goodDraft("x")), 0o644))
			must(t, os.Link(filepath.Join(f.root, "real.json"), f.draftPath()))
		}},
		{"a FIFO", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) { must(t, syscall.Mkfifo(f.draftPath(), 0o644)) }},
		{"a directory", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) { must(t, os.Mkdir(f.draftPath(), 0o755)) }},
		{"an instance that is a link", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			moved := filepath.Join(canonicalTempDir(t), "elsewhere")
			must(t, os.Rename(f.inst, moved))
			must(t, os.WriteFile(filepath.Join(moved, reviewdraft.DraftFileName), []byte(goodDraft("x")), 0o644))
			must(t, os.Symlink(moved, f.inst))
		}},
		{"an instance outside the workspace", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			f.inst = canonicalTempDir(t)
			f.rec.InstancePath = f.inst
			f.save(t)
			f.draft(t, goodDraft("x"))
		}},
		{"another user's file", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			f.draft(t, goodDraft("x"))
			prev := reviewDraftOwned
			reviewDraftOwned = func(os.FileInfo) bool { return false }
			t.Cleanup(func() { reviewDraftOwned = prev })
		}},
		{"a draft over the cap", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			f.draft(t, goodDraft(strings.Repeat("x", sessionlist.ReviewDraftReadLimit)))
		}},
		{"a draft that grows past the cap after the open", clidoc.ReasonDraftUnsafePath, func(t *testing.T, f *openFixture) {
			f.draft(t, goodDraft("x"))
			prev := sessionlist.ReviewDraftReader
			sessionlist.ReviewDraftReader = func(*os.File) io.Reader {
				return strings.NewReader(strings.Repeat("x", sessionlist.ReviewDraftReadLimit+10))
			}
			t.Cleanup(func() { sessionlist.ReviewDraftReader = prev })
		}},
		{"a read that fails after the open", clidoc.ReasonDraftUnreadable, func(t *testing.T, f *openFixture) {
			f.draft(t, goodDraft("x"))
			prev := sessionlist.ReviewDraftReader
			sessionlist.ReviewDraftReader = func(*os.File) io.Reader {
				return io.MultiReader(strings.NewReader("{"), errReader{syscall.EIO})
			}
			t.Cleanup(func() { sessionlist.ReviewDraftReader = prev })
		}},
		{"an empty file", clidoc.ReasonDraftInvalid, func(t *testing.T, f *openFixture) { f.draft(t, "") }},
		{"a Markdown draft", clidoc.ReasonDraftInvalid, func(t *testing.T, f *openFixture) { f.draft(t, "Looks good.") }},
		{"a draft for another commit", clidoc.ReasonDraftInvalid, func(t *testing.T, f *openFixture) {
			f.draft(t, strings.Replace(goodDraft("x"), reviewRowHeadA, reviewRowHeadB, 1))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupReviewOpen(t)
			if err := os.Remove(f.draftPath()); err != nil {
				t.Fatal(err)
			}
			tc.put(t, f)
			_, err := f.open(false)
			refused(t, err, tc.reason)
			if f.stored(t) {
				t.Fatal("a refused draft was captured")
			}
			if f.accountCalls != 0 {
				t.Fatal("GitHub was asked about a draft that was refused")
			}
			var coded *exitCodeError
			if tc.reason == clidoc.ReasonDraftUnreadable && (!errors.As(err, &coded) || coded.code != 8) {
				t.Fatalf("%v doesn't exit 8", err)
			}
		})
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// TestReviewOpenUnexpectedOpenFailure: a file niwa may not read is an error
// with its cause, not a missing or unsafe draft.
func TestReviewOpenUnexpectedOpenFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	f := setupReviewOpen(t)
	if err := os.Chmod(f.draftPath(), 0); err != nil {
		t.Fatal(err)
	}
	_, err := f.open(false)
	var r interface{ RefusalReason() string }
	if !errors.Is(err, unix.EACCES) || errors.As(err, &r) || f.stored(t) {
		t.Fatalf("err = %v, stored %v; want permission denied as an error", err, f.stored(t))
	}
}

func TestClassifyDraftOpen(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string // empty: a plain error that keeps its cause
	}{
		{unix.ENOENT, clidoc.ReasonDraftMissing},
		{unix.ELOOP, clidoc.ReasonDraftUnsafePath},
		{unix.ENOTDIR, clidoc.ReasonDraftUnsafePath},
		{unix.EXDEV, clidoc.ReasonDraftUnsafePath},
		{unix.ENXIO, clidoc.ReasonDraftUnsafePath},
		{sessionlist.ErrDraftNotBeneath, clidoc.ReasonDraftUnsafePath},
		{fmt.Errorf("%w: %w", sessionlist.ErrInstanceDir, unix.ELOOP), clidoc.ReasonDraftUnsafePath},
		{fmt.Errorf("%w: %w", sessionlist.ErrDraftUnreadable, unix.EIO), clidoc.ReasonDraftUnreadable},
		{fmt.Errorf("%w: %w", sessionlist.ErrInstanceDir, unix.ENOENT), ""},
		{unix.EACCES, ""},
		{unix.EMFILE, ""},
		{unix.ENFILE, ""},
		{unix.EIO, ""},
	} {
		got := classifyDraftOpen("h", tc.err)
		var r interface{ RefusalReason() string }
		if tc.reason == "" {
			if errors.As(got, &r) || !errors.Is(got, tc.err) {
				t.Errorf("%v gives %v, want a plain error that keeps it", tc.err, got)
			}
			continue
		}
		if !errors.As(got, &r) || r.RefusalReason() != tc.reason {
			t.Errorf("%v gives %v, want %s", tc.err, got, tc.reason)
		}
	}
}

// TestReviewOpenRefusesAReviewThatMoved: a record whose draft may be for
// another commit refuses, before and after a capture, and never points at
// --recapture, which would refuse the same way.
func TestReviewOpenRefusesAReviewThatMoved(t *testing.T) {
	for name, change := range map[string]func(*watch.StagedRecord){
		"staged by an older niwa": func(r *watch.StagedRecord) { r.DraftEpochSHA = "" },
		"continued":               func(r *watch.StagedRecord) { r.DispatchedSHA = reviewRowHeadB },
		"a continuation pending":  func(r *watch.StagedRecord) { r.ContinuationHalted = "busy" },
	} {
		for _, captured := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, captured %v", name, captured), func(t *testing.T) {
				f := setupReviewOpen(t)
				if captured {
					if _, err := f.open(false); err != nil {
						t.Fatal(err)
					}
				}
				change(&f.rec)
				f.save(t)
				for _, recapture := range []bool{false, true} {
					_, err := f.open(recapture)
					refused(t, err, clidoc.ReasonDraftNotCurrent, "staged again")
					if strings.Contains(err.Error(), "--recapture") {
						t.Fatalf("%q suggests a --recapture that can't work", err)
					}
				}
				if f.stored(t) != captured {
					t.Fatalf("stored = %v, want %v", f.stored(t), captured)
				}
			})
		}
	}
}

// TestReviewOpenOldCopySuggestsRecapture: the review was staged again at a
// newer commit, so only the copy is old, and --recapture works.
func TestReviewOpenOldCopySuggestsRecapture(t *testing.T) {
	f := setupReviewOpen(t)
	if _, err := f.open(false); err != nil {
		t.Fatal(err)
	}
	f.rec.DispatchedSHA, f.rec.DraftEpochSHA = reviewRowHeadB, reviewRowHeadB
	f.save(t)
	f.draft(t, strings.Replace(goodDraft("For the new head."), reviewRowHeadA, reviewRowHeadB, 1))
	_, err := f.open(false)
	refused(t, err, clidoc.ReasonDraftNotCurrent, "--recapture")
	doc, err := f.open(true)
	if err != nil || doc.Commit != reviewRowHeadB || doc.Body != "For the new head." {
		t.Fatalf("--recapture = %+v, %v", doc, err)
	}
}

func TestReviewOpenUnreadableCopy(t *testing.T) {
	f := setupReviewOpen(t)
	if _, err := f.open(false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reviewdraft.FilePath(f.home, f.root, f.rec.Handle), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.open(false); !errors.Is(err, reviewdraft.ErrUnreadable) {
		t.Fatalf("err = %v, want the copy's read error", err)
	}
	if _, err := f.open(true); err != nil {
		t.Fatalf("--recapture over an unreadable copy: %v", err)
	}
}

// TestReviewOpenWaitsForTheSession: the draft is captured only when the
// session's turn is over or nothing of it runs, and the rest refuse.
func TestReviewOpenWaitsForTheSession(t *testing.T) {
	row := func(status string) removalpass.ClaudeSessionRow {
		return removalpass.ClaudeSessionRow{ID: testConvID[:8], SessionID: testConvID, PID: 4242, Status: status}
	}
	procs := func(l *removal.Listing) func(t *testing.T, f *openFixture) {
		return func(t *testing.T, f *openFixture) { stubReviewListing(t, l) }
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *openFixture)
		says  string // empty: the draft is captured
	}{
		{"turn over, process alive", func(t *testing.T, f *openFixture) { f.rows = []removalpass.ClaudeSessionRow{row("idle")} }, ""},
		{"turn over, not listed", func(t *testing.T, f *openFixture) {}, ""},
		{"turn over, listing failed", func(t *testing.T, f *openFixture) { f.listErr = errors.New("no claude") }, ""},
		{"mid-turn", func(t *testing.T, f *openFixture) {
			writeBusyJob(t, f.jobs, f.inst)
			f.rows = []removalpass.ClaudeSessionRow{row("busy")}
		}, "in the middle of a turn"},
		{"waiting on a prompt", func(t *testing.T, f *openFixture) { f.rows = []removalpass.ClaudeSessionRow{row("waiting")} }, "waiting on a person"},
		{"running in a status niwa doesn't know", func(t *testing.T, f *openFixture) { f.rows = []removalpass.ClaudeSessionRow{row("dreaming")} }, "can't tell"},
		{"stopped mid-turn, nothing runs", func(t *testing.T, f *openFixture) {
			writeBusyJob(t, f.jobs, f.inst)
			f.rows = []removalpass.ClaudeSessionRow{{ID: testConvID[:8], SessionID: testConvID}}
		}, ""},
		{"stopped mid-turn, not listed, nothing runs", func(t *testing.T, f *openFixture) { writeBusyJob(t, f.jobs, f.inst) }, ""},
		{"not listed, processes can't be read", func(t *testing.T, f *openFixture) {
			writeBusyJob(t, f.jobs, f.inst)
			procs(&removal.Listing{Err: errors.New("no ps")})(t, f)
		}, "can't tell"},
		{"not listed, a process still in the instance", func(t *testing.T, f *openFixture) {
			writeBusyJob(t, f.jobs, f.inst)
			procs(&removal.Listing{Procs: []removal.Process{{PID: 99, Cwd: f.inst}}})(t, f)
		}, "process 99"},
		{"not listed, another session in the instance", func(t *testing.T, f *openFixture) {
			writeBusyJob(t, f.jobs, f.inst)
			f.rows = []removalpass.ClaudeSessionRow{{SessionID: "other", Cwd: f.inst, PID: 7, Status: "idle"}}
		}, "another session"},
		{"no job state, listing failed", func(t *testing.T, f *openFixture) {
			if err := os.RemoveAll(f.jobs); err != nil {
				t.Fatal(err)
			}
			f.listErr = errors.New("no claude")
		}, "can't tell"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupReviewOpen(t)
			tc.setup(t, f)
			_, err := f.open(false)
			if tc.says == "" {
				if err != nil || !f.stored(t) {
					t.Fatalf("not captured: %v", err)
				}
				return
			}
			refused(t, err, clidoc.ReasonDraftNotCurrent, tc.says)
			if f.stored(t) {
				t.Fatal("captured while the session may still be writing")
			}
		})
	}
}

// TestReviewOpenReadsTheCopyWhileTheSessionWorks: the copy can't change, so
// a busy session doesn't stop anyone reading it.
func TestReviewOpenReadsTheCopyWhileTheSessionWorks(t *testing.T) {
	f := setupReviewOpen(t)
	if _, err := f.open(false); err != nil {
		t.Fatal(err)
	}
	writeBusyJob(t, f.jobs, f.inst)
	f.rows = []removalpass.ClaudeSessionRow{{ID: testConvID[:8], SessionID: testConvID, PID: 4242, Status: "busy"}}
	if _, err := f.open(false); err != nil {
		t.Fatal(err)
	}
	_, err := f.open(true)
	refused(t, err, clidoc.ReasonDraftNotCurrent, "in the middle of a turn")
}

func TestReviewOpenHeldInstance(t *testing.T) {
	f := setupReviewOpen(t)
	prev := instancelock.TryFunc
	instancelock.TryFunc = func(string, string) (func(), error) { return nil, workspace.ErrLockHeld }
	t.Cleanup(func() { instancelock.TryFunc = prev })
	_, err := f.open(false)
	refused(t, err, clidoc.ReasonInstanceLocked)
}

// TestReviewOpenRecordGoneUnderTheLock: a review discarded between the lookup
// and the lock is refused as unknown, and nothing is captured.
func TestReviewOpenRecordGoneUnderTheLock(t *testing.T) {
	f := setupReviewOpen(t)
	prev := instancelock.TryFunc
	instancelock.TryFunc = func(string, string) (func(), error) {
		return func() {}, watch.DeleteStagedRecord(f.root, f.rec.Handle)
	}
	t.Cleanup(func() { instancelock.TryFunc = prev })
	_, err := f.open(false)
	refused(t, err, retaskUnknownTarget, f.rec.Handle)
	if f.stored(t) {
		t.Fatal("captured a review that is gone")
	}
}

// TestReviewOpenRefusesStagedCallers: each part of the shared caller check
// refuses, what can't be read included, and so does a review's own session
// wherever it runs.
func TestReviewOpenRefusesStagedCallers(t *testing.T) {
	answer := func(a decideCallerAnswer, err error) func(t *testing.T, f *openFixture) {
		return func(*testing.T, *openFixture) {
			decideCallerAuthority = func(string, string) (decideCallerAnswer, error) { return a, err }
		}
	}
	ancestry := func(v callerplace.AncestryVerdict) func(t *testing.T, f *openFixture) {
		return func(*testing.T, *openFixture) { decideStagedAncestry = func() callerplace.AncestryVerdict { return v } }
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *openFixture)
		says  string // empty: let through
	}{
		{"the staged-session variable", func(t *testing.T, f *openFixture) { t.Setenv(config.StagedSessionEnv, "1") }, config.StagedSessionEnv},
		{"a staged ancestor", ancestry(callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "process 12"}), "process 12"},
		{"ancestors that can't be read", ancestry(callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "no /proc"}), "can't read"},
		{"a working directory in the instance", func(t *testing.T, f *openFixture) { chdirTo(t, f.inst) }, "inside the staged instance"},
		{"a staged record that can't be read", func(t *testing.T, f *openFixture) {
			if err := os.WriteFile(filepath.Join(f.root, ".niwa", "watch", "watch_acme_other_1.json"), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "can't be read"},
		{"a review's own session", answer(decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonWatchMapping}, nil), "review's own session"},
		{"a dispatched session", answer(decideCallerAnswer{State: authority.StateBound}, nil), ""},
		{"a hook-provisioned session", answer(decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonHookMapping}, nil), ""},
		{"an authority that can't be read", answer(decideCallerAnswer{}, errors.New("no record")), "no record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupReviewOpen(t)
			tc.setup(t, f)
			_, err := f.open(false)
			if tc.says == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			word := clidoc.ReasonCallerInStagedInstance
			if tc.says == "no record" { // the caller check's own error
				word = clidoc.ReasonCallerUnplaced
			}
			refused(t, err, word, tc.says)
			if f.stored(t) {
				t.Fatal("captured for a staged caller")
			}
		})
	}
}

// TestReviewCallerWithAnUnresolvableDirectory: a working directory that can't
// be resolved is refused, not taken for one outside every instance.
func TestReviewCallerWithAnUnresolvableDirectory(t *testing.T) {
	f := setupReviewOpen(t)
	err := refuseStagedReviewCaller([]string{f.root}, filepath.Join(t.TempDir(), "gone"))
	refused(t, err, clidoc.ReasonCallerInStagedInstance, "working directory can't be resolved")
}

// TestReviewOpenRefusesAReviewSessionOutsideItsInstance runs the real
// authority check: a session whose mapping niwa watch wrote, calling from the
// workspace root with none of the staged-session variables, is refused.
func TestReviewOpenRefusesAReviewSessionOutsideItsInstance(t *testing.T) {
	f := setupReviewOpen(t)
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID: testConvID, InstanceName: "ws-review", InstancePath: f.inst, Origin: workspace.MappingOriginWatch,
	}); err != nil {
		t.Fatal(err)
	}
	decideCallerAuthority = realDecideCallerAuthority
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_JOB_DIR", callerRecordDir(t, testConvID, f.root))
	_, err := f.open(false)
	refused(t, err, clidoc.ReasonCallerInStagedInstance, "review's own session")
}

func TestReviewOpenUnknownName(t *testing.T) {
	f := setupReviewOpen(t)
	_, err := watchReviewOpen(context.Background(), []string{f.root}, "watch_acme_widget_8", false)
	refused(t, err, "unknown-target")
}

// TestReviewAccountKeepsTheTokenInMemory reads the account from a local
// server with a sentinel token: one GET of /user carries it, and neither the
// document, the printed text nor any file under the home or the workspace
// holds it, on success and on failure.
func TestReviewAccountKeepsTheTokenInMemory(t *testing.T) {
	const sentinel = "SENTINEL-TOKEN-93ac"
	real := reviewAccountFunc
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := setupReviewOpen(t)
			reviewAccountFunc = real
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.Method+" "+r.URL.Path)
				if !strings.Contains(r.Header.Get("Authorization"), sentinel) {
					t.Error("the request carries no token, so this test shows nothing")
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"login":"reviewer"}`)
			}))
			defer srv.Close()
			t.Setenv("NIWA_GITHUB_API_URL", srv.URL)
			t.Setenv("GITHUB_TOKEN", sentinel)

			doc, err := f.open(false)
			if (err == nil) != (status == http.StatusOK) {
				t.Fatalf("status %d: err %v", status, err)
			}
			if len(asked) != 1 || asked[0] != "GET /user" {
				t.Fatalf("GitHub was asked %v, want one GET /user", asked)
			}
			var out bytes.Buffer
			if err := clidoc.Encode(&out, doc); err != nil {
				t.Fatal(err)
			}
			if err := printWatchReview(&out, doc); err != nil {
				t.Fatal(err)
			}
			fmt.Fprint(&out, err)
			if strings.Contains(out.String(), sentinel) {
				t.Fatal("the token was printed")
			}
			files := 0
			for _, dir := range []string{f.home, f.root} {
				if err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
					if err != nil || !d.Type().IsRegular() {
						return err
					}
					files++
					data, err := os.ReadFile(p)
					if strings.Contains(string(data), sentinel) {
						t.Errorf("%s holds the token", p)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			if files == 0 || f.stored(t) != (status == http.StatusOK) {
				t.Fatalf("searched %d files, stored %v", files, f.stored(t))
			}
		})
	}
}

// TestPrintWatchReviewMargin: no line of a draft can pass for one of niwa's,
// and what a terminal would act on is gone.
func TestPrintWatchReviewMargin(t *testing.T) {
	two := 2
	doc := clidoc.WatchReview{
		Owner: "acme", Repository: "widget", Number: 7, Title: "Fix", Commit: reviewRowHeadA, Account: "reviewer",
		Verdict: "COMMENT", SuggestedVerdict: "APPROVE", Digest: "abc", InstanceDraft: clidoc.InstanceDraftNewer,
		Body:     "Fine.\ndigest: forged\n\x1b[2Jbody:\n",
		Comments: []clidoc.ReviewComment{{Path: "a.go", Line: 4, Side: "RIGHT", StartLine: &two, Body: "One.\naccount: forged"}},
	}
	var out bytes.Buffer
	if err := printWatchReview(&out, doc); err != nil {
		t.Fatal(err)
	}
	want := "pull request: acme/widget#7\ntitle: Fix\ncommit: " + reviewRowHeadA + "\naccount: reviewer\n" +
		"verdict: COMMENT (the draft suggests APPROVE)\ndigest: abc\n" +
		"the instance draft is newer than the captured copy; --recapture replaces the copy\n" +
		"body:\n| Fine.\n| digest: forged\n| body:\n" +
		"comment on a.go, line 2 to 4 RIGHT:\n| One.\n| account: forged\n" +
		"check before sending:\n  nothing to check\n"
	if out.String() != want {
		t.Fatalf("printed:\n%s\nwant:\n%s", out.String(), want)
	}
}

// TestWatchReviewOpenRefusalDocument: under --json a refusal is the document,
// with the command and the name asked for.
func TestWatchReviewOpenRefusalDocument(t *testing.T) {
	var out bytes.Buffer
	err := emitRefusalIfJSON(true, &out, verbWatchReviewOpen, watchDraftRequest([]string{"h"}),
		refuseReview(clidoc.ReasonDraftMissing, "the review h has no draft yet"))
	if err == nil {
		t.Fatal("the refusal was lost")
	}
	var doc struct{ Command, Reason, Detail string }
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil || doc.Command != verbWatchReviewOpen || doc.Reason != "draft-missing" || doc.Detail == "" {
		t.Fatalf("%v: %s", jerr, out.String())
	}
}

// TestStageReviewRecordsTheDraftEpoch: a first stage records the commit its
// draft is for, equal to the commit under review.
func TestStageReviewRecordsTheDraftEpoch(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	cmd, _, _ := newWatchCharCmd()
	stubDispatchRand(t, constByteReader(0xab))
	if err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{}); err != nil {
		t.Fatal(err)
	}
	handles, err := watch.ListStagedHandles(root)
	if err != nil || len(handles) != 1 {
		t.Fatalf("staged handles = %v (%v), want one", handles, err)
	}
	rec, err := watch.LoadStagedRecord(root, handles[0])
	if err != nil || rec.DraftEpochSHA != watchCharHeadSHA || rec.DraftEpochSHA != rec.DispatchedSHA {
		t.Fatalf("draft epoch %q, dispatched %q (%v), want %s", rec.DraftEpochSHA, rec.DispatchedSHA, err, watchCharHeadSHA)
	}
}

// TestInstanceDraftStateUnreadable: a file niwa can't open now is said to be
// so, not reported gone.
func TestInstanceDraftStateUnreadable(t *testing.T) {
	inst := canonicalTempDir(t)
	if err := os.Symlink("x", filepath.Join(inst, reviewdraft.DraftFileName)); err != nil {
		t.Fatal(err)
	}
	if got := instanceDraftState(inst, reviewdraft.Source{}); got != clidoc.InstanceDraftUnreadable {
		t.Fatalf("a symlink reads as %s", got)
	}
	if got := instanceDraftState(filepath.Join(inst, "gone"), reviewdraft.Source{ModTime: time.Now()}); got != clidoc.InstanceDraftUnreadable {
		t.Fatalf("a missing instance reads as %s", got)
	}
}
