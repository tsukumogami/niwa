package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	editedSettings = ".claude/settings.json"
	otherSettings  = ".claude/settings.local.json"
)

// settingsReview stages one review whose instance holds two settings files,
// both recorded in its settings digest.
func settingsReview(t *testing.T) (*discardEnv, watch.StagedRecord, string) {
	t.Helper()
	d, rec, jobDir := judgeFirstReview(t)
	d.destroyForReal()
	for _, f := range []string{editedSettings, otherSettings} {
		writeReviewSettings(t, rec, f, `{"env":{}}`)
	}
	digest, err := watch.ReviewSettingsDigest(rec.InstancePath)
	if err != nil {
		t.Fatal(err)
	}
	rec.SettingsDigest = digest
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	// What was there at the stage is niwa's; only an edit makes it unique.
	recordManaged(t, rec, editedSettings, otherSettings)
	return d, rec, jobDir
}

// recordManaged records the files in the instance's state as niwa's own, with
// the content they hold now.
func recordManaged(t *testing.T, rec watch.StagedRecord, files ...string) {
	t.Helper()
	st, err := workspace.LoadState(rec.InstancePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		p := filepath.Join(rec.InstancePath, filepath.FromSlash(f))
		hash, err := workspace.HashFile(p)
		if err != nil {
			t.Fatal(err)
		}
		st.ManagedFiles = append(st.ManagedFiles, workspace.ManagedFile{Path: p, ContentHash: hash})
	}
	if err := workspace.SaveState(rec.InstancePath, st); err != nil {
		t.Fatal(err)
	}
}

// TestWatchDiscard_EditedSettingsAreNamedBeforeTheStop: with nobody asked,
// every edited file is named in full before the session is stopped. Under
// --json that is on standard error.
func TestWatchDiscard_EditedSettingsAreNamedBeforeTheStop(t *testing.T) {
	var files []string
	for i := range 12 {
		files = append(files, fmt.Sprintf(".claude/rules/rule-%02d.md", i))
	}
	for form, run := range discardForms {
		for _, jsonOut := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, json %v", form, jsonOut), func(t *testing.T) {
				d, rec, _ := settingsReview(t)
				for _, f := range files {
					writeReviewSettings(t, rec, f, "as staged\n")
				}
				recordManaged(t, rec, files...)
				digest, err := watch.ReviewSettingsDigest(rec.InstancePath)
				if err != nil {
					t.Fatal(err)
				}
				rec.SettingsDigest = digest
				if err := watch.SaveStagedRecord(d.root, rec); err != nil {
					t.Fatal(err)
				}
				for _, f := range files {
					writeReviewSettings(t, rec, f, "edited\n")
				}

				cmd, out, errOut := newWatchCharCmd()
				r := &discardRun{cmd: cmd, out: out, yes: !jsonOut, jsonOut: jsonOut}
				if jsonOut {
					r.out = errOut
				}
				var atStop string
				afterStop(func() { atStop = r.out.(*bytes.Buffer).String() })
				if err := run(r, d, rec); err != nil || len(d.claude.stops) != 1 || len(d.stagedNumbers(t)) != 0 {
					t.Fatalf("%v: stops %v, staged %v\n%s%s", err, d.claude.stops, d.stagedNumbers(t), out, errOut)
				}
				if want := "go with it: " + strings.Join(files, ", "); !strings.Contains(atStop, want) {
					t.Errorf("before the stop, the lines lack %q:\n%s", want, atStop)
				}
				if jsonOut {
					if got := decodeDiscard(t, out.String()).Reviews[0].EditedFiles; !slices.Equal(got, files) {
						t.Errorf("edited files %v, want %v", got, files)
					}
				}
			})
		}
	}
}

func writeReviewSettings(t *testing.T, rec watch.StagedRecord, rel, body string) {
	t.Helper()
	writeTestFile(t, filepath.Join(rec.InstancePath, filepath.FromSlash(rel)), body)
}

// TestWatchDiscard_EditedSettings: both forms discard a review whose settings
// files were edited since it was staged, naming them, and keep one for
// anything else the rule finds.
func TestWatchDiscard_EditedSettings(t *testing.T) {
	const edit = `{"env":{"A":"b"}}`
	cases := map[string]struct {
		arrange func(t *testing.T, d *discardEnv, rec watch.StagedRecord)
		kept    string
		edited  []string
		stops   int
	}{
		"an edited file": {edited: []string{editedSettings}, stops: 1},
		"a file added since": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				writeReviewSettings(t, rec, ".claude/notes.md", "mine")
			},
			kept: ".claude/notes.md", edited: []string{editedSettings},
		},
		"a file nobody recorded, outside .claude": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				writeReviewSettings(t, rec, "notes.md", "mine")
			},
			kept: "notes.md", edited: []string{editedSettings},
		},
		"a file in the directory the digest skips while it is empty": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				writeReviewSettings(t, rec, ".claude/.cc-writes/settings.json", edit)
			},
			kept: ".claude/.cc-writes", edited: []string{editedSettings},
		},
		"an edited file niwa recorded that the digest doesn't hold": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				const rel = "tools.md"
				writeReviewSettings(t, rec, rel, "niwa wrote this")
				recordManaged(t, rec, rel)
				writeReviewSettings(t, rec, rel, "someone changed it")
			},
			kept: "tools.md", edited: []string{editedSettings},
		},
		"an edited file replaced by a link": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				p := filepath.Join(rec.InstancePath, filepath.FromSlash(editedSettings))
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(t.TempDir(), "settings.json")
				writeTestFile(t, target, edit)
				if err := os.Symlink(target, p); err != nil {
					t.Fatal(err)
				}
			},
			kept: editedSettings,
		},
		"unpushed work beside it": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				unpushedRepo(t, filepath.Join(d.jobsDir, rec.ShortID, "scratch"))
			},
			kept: "repository check: job:scratch: ", edited: []string{editedSettings},
		},
		"no recorded digest": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				rec.SettingsDigest = ""
				if err := watch.SaveStagedRecord(d.root, rec); err != nil {
					t.Fatal(err)
				}
			},
			kept: editedSettings,
		},
		"an unreadable recorded digest": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				rec.SettingsDigest = "{"
				if err := watch.SaveStagedRecord(d.root, rec); err != nil {
					t.Fatal(err)
				}
			},
			kept: editedSettings,
		},
		"another file edited while the session stops": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				afterStop(func() { writeReviewSettings(t, rec, otherSettings, edit) })
			},
			kept: otherSettings, edited: []string{editedSettings}, stops: 1,
		},
	}
	forms := map[string]func(*discardEnv, watch.StagedRecord) func(*discardRun) error{
		"by name": func(d *discardEnv, rec watch.StagedRecord) func(*discardRun) error {
			return func(r *discardRun) error { return r.named([]string{d.root}, rec.Handle) }
		},
		"by source": func(*discardEnv, watch.StagedRecord) func(*discardRun) error {
			return func(r *discardRun) error { return r.source(watch.SourceGitHub) }
		},
	}
	for name, c := range cases {
		for form, do := range forms {
			t.Run(name+"/"+form, func(t *testing.T) {
				d, rec, jobDir := settingsReview(t)
				writeReviewSettings(t, rec, editedSettings, edit)
				if c.arrange != nil {
					c.arrange(t, d, rec)
				}
				out, errOut, err := runDiscardWith(t, discardOpts{jsonOut: true}, do(d, rec))
				doc := decodeDiscard(t, out)
				if len(doc.Reviews) != 1 {
					t.Fatalf("reviews %+v\n%s", doc.Reviews, errOut)
				}
				got := doc.Reviews[0]
				if !slices.Equal(got.EditedFiles, c.edited) {
					t.Errorf("edited files %v, want %v", got.EditedFiles, c.edited)
				}
				if len(d.claude.stops) != c.stops {
					t.Errorf("claude stop ran for %v, want %d", d.claude.stops, c.stops)
				}
				if c.kept == "" {
					if err != nil || len(d.stagedNumbers(t)) != 0 {
						t.Errorf("not discarded: %v\n%s", err, errOut)
					}
					if want := "removed edited settings files " + editedSettings; !strings.Contains(errOut, want) {
						t.Errorf("the result lacks %q:\n%s", want, errOut)
					}
					return
				}
				if discardExit(err) != 1 || !strings.Contains(got.Reason, c.kept) {
					t.Errorf("exit %d, reason %q, want 1 and %q", discardExit(err), got.Reason, c.kept)
				}
				assertReviewWhole(t, d, rec, jobDir, errOut)
			})
		}
	}
}

// editOnRead answers yes, and edits a settings file as the answer is read.
type editOnRead struct {
	edit   func()
	answer *strings.Reader
}

func (e *editOnRead) Read(p []byte) (int, error) {
	if e.edit != nil {
		e.edit()
		e.edit = nil
	}
	return e.answer.Read(p)
}

// TestWatchDiscard_EditedSettingsAreNamedInTheQuestion: the question names the
// edited files, and one edited while the person answers keeps the review until
// discard is run again.
func TestWatchDiscard_EditedSettingsAreNamedInTheQuestion(t *testing.T) {
	for _, bySource := range []bool{false, true} {
		d, rec, jobDir := settingsReview(t)
		IsStdinTTY = func() bool { return true }
		IsStderrTTY = func() bool { return true }
		writeReviewSettings(t, rec, editedSettings, `{"env":{"A":"b"}}`)
		ask := func(edit func()) (string, error) {
			cmd, out, errOut := newWatchCharCmd()
			cmd.SetIn(&editOnRead{edit: edit, answer: strings.NewReader("yes\n")})
			r := &discardRun{cmd: cmd, out: out}
			var err error
			if bySource {
				err = r.source(watch.SourceGitHub)
			} else {
				err = r.named([]string{d.root}, rec.Handle)
			}
			return out.String() + errOut.String(), err
		}
		out, err := ask(func() { writeReviewSettings(t, rec, otherSettings, `{"env":{"A":"b"}}`) })
		if want := "go with it: " + editedSettings; !strings.Contains(out, want) {
			t.Errorf("by source %v: lacks %q:\n%s", bySource, want, out)
		}
		if want := "edited after discard listed what goes: " + otherSettings; err == nil || !strings.Contains(out, want) {
			t.Errorf("by source %v: %v, lacks %q:\n%s", bySource, err, want, out)
		}
		if len(d.claude.stops) != 0 {
			t.Errorf("claude stop ran for %v", d.claude.stops)
		}
		assertReviewWhole(t, d, rec, jobDir, out)

		if out, err := ask(nil); err != nil || len(d.stagedNumbers(t)) != 0 || !strings.Contains(out, editedSettings+", "+otherSettings) {
			t.Errorf("by source %v: the second run: %v\n%s", bySource, err, out)
		}
	}
}
