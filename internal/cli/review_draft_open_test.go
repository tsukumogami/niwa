package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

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
			done := make(chan reviewDraft, 1)
			go func() { done <- openReviewDraft(rec, true) }()
			var d reviewDraft
			select {
			case d = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the open blocked")
			}
			if d.Present != tc.present || string(d.Text) != tc.text {
				t.Fatalf("draft = present %v text %q, want present %v text %q", d.Present, d.Text, tc.present, tc.text)
			}
			if got := readReviewDraft(rec).Present; got != tc.present {
				t.Fatalf("has_draft = %v, want %v: the listing and the command disagree", got, tc.present)
			}
		})
	}
}

// TestOpenReviewDraftReadsAtMostTheLimit: a draft larger than the read limit
// is read to the limit and marked cut.
func TestOpenReviewDraftReadsAtMostTheLimit(t *testing.T) {
	inst := t.TempDir()
	writeReviewDraft(t, inst, strings.Repeat("x", reviewDraftReadLimit+10), time.Now())
	d := openReviewDraft(reviewRowRecord(inst), true)
	if !d.Present || len(d.Text) != reviewDraftReadLimit || !d.Cut {
		t.Fatalf("draft = present %v, %d bytes, cut %v; want %d bytes, cut", d.Present, len(d.Text), d.Cut, reviewDraftReadLimit)
	}
	writeReviewDraft(t, inst, strings.Repeat("x", reviewDraftReadLimit), time.Now())
	d = openReviewDraft(reviewRowRecord(inst), true)
	if len(d.Text) != reviewDraftReadLimit || d.Cut {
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

	fd, err := openDraftWalk(dirfd, filepath.Join("a", "b", "draft.md"))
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
		if fd, err := openDraftWalk(dirfd, rel); err == nil {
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
