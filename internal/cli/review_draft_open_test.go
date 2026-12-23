package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
)

// TestOpenReviewDraftReadsOnlyARegularFileBeneath: the draft is read only
// when it is a regular, non-empty file beneath the instance with no link at
// any component. A link to a file, a link in a parent directory, a FIFO, a
// directory and a path outside the instance all read as no draft, and none
// of them blocks.
func TestOpenReviewDraftReadsOnlyARegularFileBeneath(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("not the draft"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		setup   func(t *testing.T, inst string) watch.StagedRecord
		present bool
		text    string
	}{
		{
			name: "a regular file",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				writeReviewDraft(t, inst, "Looks good.\n", time.Now())
				return reviewRowRecord(inst)
			},
			present: true, text: "Looks good.\n",
		},
		{
			name: "a link to a file",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				symlinkOrFatal(t, outside, filepath.Join(inst, watch.DefaultDraftRelPath))
				return reviewRowRecord(inst)
			},
		},
		{
			name: "a link in a parent directory",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte("elsewhere"), 0o600); err != nil {
					t.Fatal(err)
				}
				symlinkOrFatal(t, dir, filepath.Join(inst, "sub"))
				rec := reviewRowRecord(inst)
				rec.DraftPath = filepath.Join(inst, "sub", "draft.md")
				return rec
			},
		},
		{
			name: "a FIFO",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				if err := unix.Mkfifo(filepath.Join(inst, watch.DefaultDraftRelPath), 0o600); err != nil {
					t.Fatal(err)
				}
				return reviewRowRecord(inst)
			},
		},
		{
			name: "a directory",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				if err := os.Mkdir(filepath.Join(inst, watch.DefaultDraftRelPath), 0o755); err != nil {
					t.Fatal(err)
				}
				return reviewRowRecord(inst)
			},
		},
		{
			name: "an empty file",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				writeReviewDraft(t, inst, "", time.Now())
				return reviewRowRecord(inst)
			},
		},
		{
			name: "a draft path outside the instance",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				rec := reviewRowRecord(inst)
				rec.DraftPath = outside
				return rec
			},
		},
		{
			name: "a draft path that climbs out",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				rec := reviewRowRecord(inst)
				rec.DraftPath = filepath.Join(inst, "..", filepath.Base(filepath.Dir(outside)), "secret")
				return rec
			},
		},
		{
			name: "an instance that is a link",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				real := t.TempDir()
				writeReviewDraft(t, real, "through a link", time.Now())
				link := filepath.Join(inst, "linked")
				symlinkOrFatal(t, real, link)
				return reviewRowRecord(link)
			},
		},
		{
			name: "no instance recorded",
			setup: func(t *testing.T, inst string) watch.StagedRecord {
				return reviewRowRecord("")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.setup(t, t.TempDir())
			type result struct {
				d   sessionlist.ReviewDraft
				err error
			}
			done := make(chan result, 1)
			go func() {
				d, err := sessionlist.OpenReviewDraft(rec, true)
				done <- result{d, err}
			}()
			var r result
			select {
			case r = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the open blocked")
			}
			d := r.d
			if r.err != nil {
				t.Fatalf("the open failed: %v; an open that finds nothing is no draft, not an error", r.err)
			}
			if d.Present != tc.present || string(d.Text) != tc.text {
				t.Fatalf("draft = present %v text %q, want present %v text %q", d.Present, d.Text, tc.present, tc.text)
			}
			if got := mustReadReviewDraft(t, rec).Present; got != tc.present {
				t.Fatalf("has_draft = %v, want %v: the listing and the command disagree", got, tc.present)
			}
		})
	}
}

// failDraftReads makes every read of an open draft fail, as an I/O error on
// the file would after a successful open, until the test ends.
func failDraftReads(t *testing.T) {
	t.Helper()
	prev := sessionlist.ReviewDraftReader
	sessionlist.ReviewDraftReader = func(*os.File) io.Reader { return iotest.ErrReader(syscall.EIO) }
	t.Cleanup(func() { sessionlist.ReviewDraftReader = prev })
}

func mustOpenReviewDraft(t *testing.T, rec watch.StagedRecord) sessionlist.ReviewDraft {
	t.Helper()
	d, err := sessionlist.OpenReviewDraft(rec, true)
	if err != nil {
		t.Fatalf("OpenReviewDraft: %v", err)
	}
	return d
}

func mustReadReviewDraft(t *testing.T, rec watch.StagedRecord) sessionlist.ReviewDraftInfo {
	t.Helper()
	d, err := sessionlist.ReadReviewDraft(rec)
	if err != nil {
		t.Fatalf("ReadReviewDraft: %v", err)
	}
	return d
}

func mustReviewDraftDigest(t *testing.T, rec watch.StagedRecord) string {
	t.Helper()
	d, err := reviewDraftDigest(rec)
	if err != nil {
		t.Fatalf("reviewDraftDigest: %v", err)
	}
	return d
}

// TestOpenReviewDraftFailedReadIsUnreadable: a read that fails after the open
// is sessionlist.ErrDraftUnreadable, never a present draft with empty text, for the
// command's read, the listing's look and the pass's digest alike. With no
// draft the failing reader is never reached and the answer is still no draft.
func TestOpenReviewDraftFailedReadIsUnreadable(t *testing.T) {
	inst := t.TempDir()
	rec := reviewRowRecord(inst)
	failDraftReads(t)

	if d, err := sessionlist.OpenReviewDraft(rec, true); err != nil || d.Present {
		t.Fatalf("no draft: present %v err %v, want no draft and no error", d.Present, err)
	}
	if d, err := reviewDraftDigest(rec); err != nil || d != "" {
		t.Fatalf("no draft: digest %q err %v, want none", d, err)
	}

	writeReviewDraft(t, inst, "Looks good.\n", time.Now())
	for _, read := range []bool{true, false} {
		d, err := sessionlist.OpenReviewDraft(rec, read)
		if !errors.Is(err, sessionlist.ErrDraftUnreadable) {
			t.Fatalf("read %v: err = %v, want ErrDraftUnreadable", read, err)
		}
		if !errors.Is(err, syscall.EIO) {
			t.Errorf("read %v: err = %v doesn't wrap the read's cause", read, err)
		}
		if d.Present || len(d.Text) != 0 || d.Cut {
			t.Fatalf("read %v: draft = present %v text %q cut %v, want nothing", read, d.Present, d.Text, d.Cut)
		}
	}
	if info, err := sessionlist.ReadReviewDraft(rec); !errors.Is(err, sessionlist.ErrDraftUnreadable) || info.Present {
		t.Fatalf("ReadReviewDraft = present %v err %v, want ErrDraftUnreadable", info.Present, err)
	}
	if d, err := reviewDraftDigest(rec); !errors.Is(err, sessionlist.ErrDraftUnreadable) || d != "" {
		t.Fatalf("reviewDraftDigest = %q, %v; want \"\" and ErrDraftUnreadable", d, err)
	}
}

// TestReviewRowReportsAnUnreadableDraft: the listing row of a review whose
// draft can't be read says has_draft false and draft_unreadable true; a
// readable draft's row leaves draft_unreadable out.
func TestReviewRowReportsAnUnreadableDraft(t *testing.T) {
	inst := t.TempDir()
	rec := reviewRowRecord(inst)
	writeReviewDraft(t, inst, "Looks good.\n", time.Now())

	row := sessionlist.ReviewSessionRow(t.TempDir(), rec, time.Now(), idleGraceWarning)
	if !row.Review.HasDraft || row.Review.DraftUnreadable {
		t.Fatalf("readable: has_draft %v draft_unreadable %v", row.Review.HasDraft, row.Review.DraftUnreadable)
	}
	if b, err := json.Marshal(row.Review); err != nil || strings.Contains(string(b), "draft_unreadable") {
		t.Fatalf("a readable draft's review object carries draft_unreadable: %s (%v)", b, err)
	}

	failDraftReads(t)
	row = sessionlist.ReviewSessionRow(t.TempDir(), rec, time.Now(), idleGraceWarning)
	if row.Review.HasDraft || !row.Review.DraftUnreadable {
		t.Fatalf("unreadable: has_draft %v draft_unreadable %v, want false and true", row.Review.HasDraft, row.Review.DraftUnreadable)
	}
	b, err := json.Marshal(row.Review)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"has_draft":false`) || !strings.Contains(string(b), `"draft_unreadable":true`) {
		t.Fatalf("review object = %s", b)
	}
}

// TestReviewFactsUnreadableDraftIsNotFinished: a draft that would finish the
// review, but can't be read, is no finished draft: the need stays none, koto
// isn't asked and the drafted commit doesn't move.
func TestReviewFactsUnreadableDraftIsNotFinished(t *testing.T) {
	delivered := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		mutate func(*watch.StagedRecord)
	}{
		{name: "first turn"},
		{name: "resumed turn", mutate: func(r *watch.StagedRecord) {
			r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
			r.DeliveredAt = delivered.Format(time.RFC3339Nano)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobsDir, inst := t.TempDir(), t.TempDir()
			kotoCalls := stubReviewKoto(t, false)
			stubReviewListing(t, &removal.Listing{Err: os.ErrInvalid})
			writeIdleJob(t, jobsDir, inst)
			rec := reviewRowRecord(inst)
			if tc.mutate != nil {
				tc.mutate(&rec)
			}
			writeReviewDraft(t, inst, "LGTM", delivered.Add(time.Minute))
			failDraftReads(t)

			got := newReviewFactsPass(context.Background(), t.TempDir(), jobsDir).apply(rec, "")
			if need, reason := watch.RecordNeed(got); need != watch.NeedNone || reason != "" {
				t.Fatalf("need %q/%q, want none: an unreadable draft isn't finished", need, reason)
			}
			if got.DraftedCommit != reviewRowHeadA {
				t.Fatalf("drafted = %q, want it kept at %q", got.DraftedCommit, reviewRowHeadA)
			}
			if *kotoCalls != 0 {
				t.Fatalf("koto asked %d times for an unfinished draft", *kotoCalls)
			}
		})
	}
}

// TestDraftWrittenSinceDeliveryFallsToTheClock: when the digest's read fails,
// the draft's modification time decides, strictly after the delivery.
func TestDraftWrittenSinceDeliveryFallsToTheClock(t *testing.T) {
	delivered := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	inst := t.TempDir()
	rec := reviewRowRecord(inst)
	rec.DeliveredAt = delivered.Format(time.RFC3339Nano)
	rec.DeliveredDraftDigest = digestOf("LGTM")
	writeReviewDraft(t, inst, "LGTM, changed", delivered)
	failDraftReads(t)
	for _, tc := range []struct {
		mtime time.Time
		want  bool
	}{
		{delivered.Add(time.Second), true},
		{delivered, false},
		{delivered.Add(-time.Second), false},
	} {
		if got := draftWrittenSinceDelivery(rec, sessionlist.ReviewDraftInfo{Present: true, ModTime: tc.mtime}); got != tc.want {
			t.Errorf("mtime %v: written since delivery = %v, want %v", tc.mtime, got, tc.want)
		}
	}
}

// TestOpenReviewDraftReadsAtMostTheLimit: a draft larger than the read limit
// is read to the limit and marked cut.
func TestOpenReviewDraftReadsAtMostTheLimit(t *testing.T) {
	inst := t.TempDir()
	writeReviewDraft(t, inst, strings.Repeat("x", sessionlist.ReviewDraftReadLimit+10), time.Now())
	d := mustOpenReviewDraft(t, reviewRowRecord(inst))
	if !d.Present || len(d.Text) != sessionlist.ReviewDraftReadLimit || !d.Cut {
		t.Fatalf("draft = present %v, %d bytes, cut %v; want %d bytes, cut", d.Present, len(d.Text), d.Cut, sessionlist.ReviewDraftReadLimit)
	}
	writeReviewDraft(t, inst, strings.Repeat("x", sessionlist.ReviewDraftReadLimit), time.Now())
	d = mustOpenReviewDraft(t, reviewRowRecord(inst))
	if len(d.Text) != sessionlist.ReviewDraftReadLimit || d.Cut {
		t.Fatalf("a draft of exactly the limit: %d bytes, cut %v", len(d.Text), d.Cut)
	}
}

// TestOpenDraftWalkRefusesALinkAtAnyComponent: the walk, the open where
// openat2 is missing, refuses a link at a middle or the last component and a
// climbing component, and opens a plain nested file.
func TestOpenDraftWalkRefusesALinkAtAnyComponent(t *testing.T) {
	inst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(inst, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inst, "a", "b", "draft.md"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkOrFatal(t, filepath.Join(inst, "a"), filepath.Join(inst, "la"))
	symlinkOrFatal(t, filepath.Join(inst, "a", "b", "draft.md"), filepath.Join(inst, "a", "b", "ld.md"))
	dirfd, err := unix.Open(inst, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dirfd)

	fd, err := sessionlist.OpenDraftWalk(dirfd, filepath.Join("a", "b", "draft.md"))
	if err != nil {
		t.Fatalf("a plain nested file: %v", err)
	}
	buf := make([]byte, 8)
	n, _ := unix.Read(fd, buf)
	unix.Close(fd)
	if !bytes.Equal(buf[:n], []byte("ok")) {
		t.Fatalf("read %q", buf[:n])
	}
	// Written out, not joined: filepath.Join would clean the climb away.
	const climb = "a/../a/b/draft.md"
	for _, rel := range []string{
		filepath.Join("la", "b", "draft.md"),
		filepath.Join("a", "b", "ld.md"),
		climb,
	} {
		if fd, err := sessionlist.OpenDraftWalk(dirfd, rel); err == nil {
			unix.Close(fd)
			t.Errorf("the walk opened %s", rel)
		} else if rel != climb && !isLinkRefusal(err) {
			t.Errorf("the walk refused %s with %v, want a link refusal", rel, err)
		}
	}
}

func isLinkRefusal(err error) bool {
	return err == syscall.ELOOP || err == syscall.ENOTDIR
}

func symlinkOrFatal(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
