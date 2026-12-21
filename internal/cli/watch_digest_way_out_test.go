package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Every continuation refusal over the review's settings names a way out, as
// the watch guide says: the settings files the session would load beside
// .claude/settings.json, and a digest that can't be taken or compared, as
// much as a digest that differs.
func TestSettingsFileRefusalsNameAWayOut(t *testing.T) {
	cases := map[string]struct {
		arrange func(t *testing.T, rec *watch.StagedRecord)
		want    []string
		not     []string
	}{
		"an .mcp.json": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) {
				writeReviewSettings(t, *rec, ".mcp.json", `{}`)
			},
			want: []string{".mcp.json exists in the review instance", "delete the file and a later pass tries the wake again", "to drop the review, delete the file first, then "},
		},
		"a settings.local.json added since staging": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) {
				p := filepath.Join(rec.InstancePath, filepath.FromSlash(otherSettings))
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				digest, err := watch.ReviewSettingsDigest(rec.InstancePath)
				if err != nil {
					t.Fatal(err)
				}
				rec.SettingsDigest = digest
				writeReviewSettings(t, *rec, otherSettings, `{"env":{}}`)
			},
			want: []string{otherSettings + " exists in the review instance", "discard keeps the review while " + digestPathList([]string{otherSettings}) + " is there: delete it, then "},
		},
		"a settings.local.json edited since staging": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) {
				writeReviewSettings(t, *rec, otherSettings, `{"env":{"A":"b"}}`)
			},
			want: []string{otherSettings + " exists in the review instance"},
			not:  []string{"keeps the review"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, rec, _ := settingsReview(t)
			c.arrange(t, &rec)
			err := checkReviewSettingsFiles(rec.InstancePath, rec, snapshotReviewSettings(rec.InstancePath))
			if err == nil {
				t.Fatal("the settings-file check let the review through")
			}
			got := err.Error()
			for _, w := range append(c.want, dismissReviewHint(rec)) {
				if !strings.Contains(got, w) {
					t.Errorf("the refusal lacks %q: %s", w, got)
				}
			}
			for _, n := range c.not {
				if strings.Contains(got, n) {
					t.Errorf("the refusal holds %q: %s", n, got)
				}
			}
		})
	}
}

func TestUnusableDigestRefusalsNameAWayOut(t *testing.T) {
	_, rec, _ := settingsReview(t)
	rerun := "delete the files it names and run it again"

	err := checkStagedDigest(rec, reviewSettingsSnapshot{err: errors.New("walk failed")})
	if err == nil || !strings.Contains(err.Error(), "can't be taken") {
		t.Fatalf("want a can't-be-taken refusal, got %v", err)
	}
	for _, w := range []string{dismissReviewHint(rec), rerun} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the can't-be-taken refusal lacks %q: %s", w, err)
		}
	}

	// A pre-wake digest that doesn't parse can't be compared with the
	// instance as it stands before the re-apply. The recorded digest and the
	// current one both read, and nothing changed between them, so the advice
	// is discard alone, with no file to delete first.
	_, _, err = runReviewWakeGate(io.Discard, rec.InstancePath, rec, false, nil, reviewSettingsSnapshot{digest: "{"})
	if err == nil || !strings.Contains(err.Error(), "can't be compared") {
		t.Fatalf("want a can't-be-compared refusal, got %v", err)
	}
	if !strings.Contains(err.Error(), dismissReviewHint(rec)) {
		t.Errorf("the can't-be-compared refusal lacks %q: %s", dismissReviewHint(rec), err)
	}
	if strings.Contains(err.Error(), "delete") {
		t.Errorf("the can't-be-compared refusal asks for a step discard doesn't need: %s", err)
	}
}

// A refusal names each changed path twice at most (the change and the way
// out), so a long file name is shortened rather than printed in full.
func TestDigestPathListShortensALongPath(t *testing.T) {
	short := ".claude/notes.md"
	if got := digestPathList([]string{short}); got != `".claude/notes.md"` {
		t.Errorf("a short path changed: %s", got)
	}
	for _, long := range []string{
		".claude/" + strings.Repeat("a", 250),
		".claude/" + strings.Repeat("\u00e9", 200),
	} {
		got := digestPathList([]string{long, short})
		first, rest, ok := strings.Cut(got, ", ")
		if !ok || rest != `".claude/notes.md"` {
			t.Fatalf("the list lost its second path: %s", got)
		}
		if len(first) > 100 || !strings.Contains(first, "...") {
			t.Errorf("a %d-byte path is named as %d bytes: %s", len(long), len(first), first)
		}
		if !strings.HasPrefix(first, `".claude/`) || !utf8.ValidString(first) {
			t.Errorf("the shortened path doesn't keep its start whole: %q", first)
		}
	}
}
