package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// TestDigestRefusalAdviceLetsDiscardThrough feeds each settings-digest
// refusal's own advice to niwa watch discard: a person who does what the
// refusal says ends with the review discarded, never with a discard that
// holds on every run. A change other than an edit to a file present at
// staging keeps the review in discard, so the refusal names those paths and
// says to delete them first.
func TestDigestRefusalAdviceLetsDiscardThrough(t *testing.T) {
	const edit = `{"env":{"A":"b"}}`
	cases := map[string]struct {
		arrange func(t *testing.T, rec *watch.StagedRecord)
		// remove is what the refusal must tell the person to delete before
		// discard; none means discard works as it stands.
		remove []string
		// rerun says the refusal can't name the paths (no digest to compare
		// with), so it says to delete what discard names and run it again.
		rerun bool
	}{
		"an edit only": {},
		"a file removed since": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) {
				if err := os.Remove(filepath.Join(rec.InstancePath, filepath.FromSlash(otherSettings))); err != nil {
					t.Fatal(err)
				}
			},
		},
		"a file added since": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) {
				writeReviewSettings(t, *rec, ".claude/notes.md", "mine")
			},
			remove: []string{".claude/notes.md"},
		},
		"an edited file replaced by a link": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) {
				p := filepath.Join(rec.InstancePath, filepath.FromSlash(otherSettings))
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(t.TempDir(), "settings.json")
				writeTestFile(t, target, edit)
				if err := os.Symlink(target, p); err != nil {
					t.Fatal(err)
				}
			},
			remove: []string{otherSettings},
		},
		"no recorded digest": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) { rec.SettingsDigest = "" },
			rerun:   true,
		},
		"an unreadable recorded digest": {
			arrange: func(t *testing.T, rec *watch.StagedRecord) { rec.SettingsDigest = "{" },
			rerun:   true,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d, rec, _ := settingsReview(t)
			writeReviewSettings(t, rec, editedSettings, edit)
			if c.arrange != nil {
				c.arrange(t, &rec)
			}
			if err := watch.SaveStagedRecord(d.root, rec); err != nil {
				t.Fatal(err)
			}

			err := checkStagedDigest(rec, snapshotReviewSettings(rec.InstancePath))
			if err == nil {
				t.Fatal("the digest check let a changed review through")
			}
			advice := err.Error()
			if !strings.Contains(advice, dismissReviewHint(rec)) {
				t.Errorf("the refusal doesn't name discard: %s", advice)
			}
			switch {
			case len(c.remove) > 0:
				if want := "discard keeps the review while " + digestPathList(c.remove); !strings.Contains(advice, want) {
					t.Errorf("the refusal lacks %q: %s", want, advice)
				}
				if !strings.Contains(advice, "delete ") {
					t.Errorf("the refusal doesn't say to delete them: %s", advice)
				}
			case c.rerun:
				if want := "delete the files it names and run it again"; !strings.Contains(advice, want) {
					t.Errorf("the refusal lacks %q: %s", want, advice)
				}
			default:
				if strings.Contains(advice, "keeps the review") || strings.Contains(advice, "delete") {
					t.Errorf("the refusal asks for a step discard doesn't need: %s", advice)
				}
			}

			for _, p := range c.remove {
				if err := os.RemoveAll(filepath.Join(rec.InstancePath, filepath.FromSlash(p))); err != nil {
					t.Fatal(err)
				}
			}
			byName := func(r *discardRun) error { return r.named([]string{d.root}, rec.Handle) }
			out, errOut, err := runDiscardWith(t, discardOpts{jsonOut: true}, byName)
			if c.rerun {
				doc := decodeDiscard(t, out)
				if err == nil || len(doc.Reviews) != 1 || !strings.Contains(doc.Reviews[0].Reason, editedSettings) {
					t.Fatalf("discard didn't hold naming %s: %v %+v\n%s", editedSettings, err, doc.Reviews, errOut)
				}
				if err := os.Remove(filepath.Join(rec.InstancePath, filepath.FromSlash(editedSettings))); err != nil {
					t.Fatal(err)
				}
				out, errOut, err = runDiscardWith(t, discardOpts{jsonOut: true}, byName)
			}
			if err != nil || len(d.stagedNumbers(t)) != 0 {
				t.Errorf("discard after following the advice: %v, staged %v\n%s\n%s", err, d.stagedNumbers(t), out, errOut)
			}
		})
	}
}

// The refusal for a change made while a wake was prepared gives the same
// advice, judged against the digest taken at staging, which is what discard
// compares with.
func TestDigestWindowRefusalNamesWhatKeepsTheReview(t *testing.T) {
	_, rec, _ := settingsReview(t)
	writeReviewSettings(t, rec, ".claude/notes.md", "mine")
	cur := snapshotReviewSettings(rec.InstancePath)
	text := digestWindowRefusalText([]string{".claude/notes.md"}, rec, cur.digest)
	for _, want := range []string{
		"discard keeps the review while " + digestPathList([]string{".claude/notes.md"}),
		"delete it, then " + dismissReviewHint(rec),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the window refusal lacks %q: %s", want, text)
		}
	}
}
