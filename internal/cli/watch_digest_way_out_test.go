package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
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
			want: []string{".mcp.json exists in the review instance", "delete the file, and a later pass tries the wake again", "to drop the review, delete it first, then "},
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

// createReviewInstance runs a real review Create (Applier.ReviewInstance) for
// the workspace at root, naming the instance name, and returns its path.
func createReviewInstance(t *testing.T, root, name string) string {
	t.Helper()
	loaded, err := config.Load(filepath.Join(root, config.ConfigDir, config.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, name, "default", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	applier := workspace.NewApplier(&stubRepoLister{
		repos: map[string][]github.Repo{
			"testorg": {{Name: "app", SSHURL: "git@github.com:testorg/app.git"}},
		},
	})
	applier.Reporter = workspace.NewReporterWithTTY(io.Discard, false)
	applier.Cloner = &workspace.Cloner{}
	applier.ReviewInstance = true
	inst, err := applier.Create(context.Background(), loaded.Config, filepath.Join(root, config.ConfigDir), root, name)
	if err != nil {
		t.Fatalf("review Create: %v", err)
	}
	return inst
}

// An .mcp.json the workspace's [instance.files] copies is in every review,
// and a real review Create records the copy with no source to name, so the
// one refusal line says both cases in fixed text: move the servers under
// [mcp.servers], which a review doesn't get, and take the entry out and
// apply, or delete the file. Following it lets this review and a later one through.
func TestMCPConfigFromTheFileTableNamesTheEntry(t *testing.T) {
	root := setupDeclaredDispatchWorkspace(t, "\n[instance.files]\n\"mcp.json\" = \".mcp.json\"\n")
	writeTestFile(t, filepath.Join(root, config.ConfigDir, "mcp.json"), `{"mcpServers":{}}`)
	inst := createReviewInstance(t, root, "review-1")
	mcp := filepath.Join(inst, ".mcp.json")
	if _, err := os.Lstat(mcp); err != nil {
		t.Fatalf("the review Create didn't copy the file table's .mcp.json: %v", err)
	}
	rec := watch.StagedRecord{InstancePath: inst, Handle: "review-1"}

	err := checkReviewSettingsFiles(inst, rec, snapshotReviewSettings(inst))
	if err == nil {
		t.Fatal("the settings-file check let the review through")
	}
	got := err.Error()
	for _, w := range []string{
		".mcp.json exists in the review instance",
		"if the workspace's [instance.files] copies .mcp.json, every review gets it",
		"declare those servers under [mcp.servers] instead",
		"take the entry out and apply;",
		"delete the file, and a later pass tries the wake again",
		dismissReviewHint(rec),
	} {
		if !strings.Contains(got, w) {
			t.Errorf("the refusal lacks %q: %s", w, got)
		}
	}

	// Follow the line: take the entry out, apply, delete the file.
	writeTestFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), declaredWorkspaceTOML)
	loaded, err := config.Load(filepath.Join(root, config.ConfigDir, config.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	applier := workspace.NewApplier(&stubRepoLister{
		repos: map[string][]github.Repo{
			"testorg": {{Name: "app", SSHURL: "git@github.com:testorg/app.git"}},
		},
	})
	applier.Reporter = workspace.NewReporterWithTTY(io.Discard, false)
	applier.Cloner = &workspace.Cloner{}
	if err := applier.Apply(context.Background(), loaded.Config, filepath.Join(root, config.ConfigDir), inst); err != nil {
		t.Fatalf("apply after taking the entry out: %v", err)
	}
	if err := os.Remove(mcp); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := checkReviewSettingsFiles(inst, rec, snapshotReviewSettings(inst)); err != nil {
		t.Errorf("this review is still refused after the line was followed: %v", err)
	}

	later := createReviewInstance(t, root, "review-2")
	laterRec := watch.StagedRecord{InstancePath: later, Handle: "review-2"}
	if err := checkReviewSettingsFiles(later, laterRec, snapshotReviewSettings(later)); err != nil {
		t.Errorf("a later review is refused after the entry was taken out: %v", err)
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
		// The cut is by the quoted length: a control byte and a byte
		// that isn't UTF-8 each quote as four bytes.
		".claude/" + strings.Repeat("\x01", 200),
		".claude/" + strings.Repeat("\xff", 200),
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
