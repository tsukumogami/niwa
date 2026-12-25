package workspace

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// cleanFixture is an instance folder and a link to it.
type cleanFixture struct {
	t        *testing.T
	base     string
	instance string
	link     string
}

func newCleanFixture(t *testing.T) *cleanFixture {
	t.Helper()
	base := realTempDir(t)
	f := &cleanFixture{t: t, base: base, instance: filepath.Join(base, "alpha", "work"), link: filepath.Join(base, "current", "work")}
	if err := os.MkdirAll(f.instance, 0o755); err != nil {
		t.Fatal(err)
	}
	linkTo(t, filepath.Dir(f.instance), filepath.Dir(f.link))
	return f
}

// clean runs the clean-up at root with recorded as the previous state's files
// and result as this run's, and returns what it printed.
func (f *cleanFixture) clean(root string, result *pipelineResult, recorded ...string) string {
	f.t.Helper()
	var out bytes.Buffer
	a := NewApplier(nil)
	a.Reporter = NewReporterWithTTY(&out, false)
	a.cleanRemovedFiles(root, &InstanceState{ManagedFiles: managed(recorded...)}, result)
	a.Reporter.FlushDeferred()
	return out.String()
}

func managed(paths ...string) []ManagedFile {
	var files []ManagedFile
	for _, p := range paths {
		files = append(files, ManagedFile{Path: p, ContentHash: "sha256:recorded"})
	}
	return files
}

func pathsOf(files []ManagedFile) []string {
	var paths []string
	for _, mf := range files {
		paths = append(paths, mf.Path)
	}
	return paths
}

func wantThere(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s is gone: %v", path, err)
	}
}

func wantGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !isMissing(err) {
		t.Errorf("%s is still there (%v)", path, err)
	}
}

// What the clean-up is for still happens, under every spelling: a file no
// longer produced goes, without a word, and so does the record of one that is
// already gone.
func TestCleanRemovedFilesDeletesAStaleFile(t *testing.T) {
	for _, tc := range []struct {
		name           string
		root, recorded func(f *cleanFixture) string
	}{
		{"at the real path", func(f *cleanFixture) string { return f.instance }, func(f *cleanFixture) string { return f.instance }},
		{"recorded through a link", func(f *cleanFixture) string { return f.instance }, func(f *cleanFixture) string { return f.link }},
		{"applied through a link", func(f *cleanFixture) string { return f.link }, func(f *cleanFixture) string { return f.instance }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanFixture(t)
			stale := filepath.Join("tools", "app", "stale.local")
			kept := filepath.Join("tools", "app", "kept.local")
			writeLinkedFile(t, filepath.Join(f.instance, stale), "old\n")
			writeLinkedFile(t, filepath.Join(f.instance, kept), "new\n")
			result := &pipelineResult{managedFiles: managed(filepath.Join(tc.root(f), kept))}
			before := pathsOf(result.managedFiles)

			out := f.clean(tc.root(f), result,
				filepath.Join(tc.recorded(f), stale),
				filepath.Join(tc.recorded(f), kept),
				filepath.Join(tc.recorded(f), "gone", "long", "ago.local"))
			wantGone(t, filepath.Join(f.instance, stale))
			wantThere(t, filepath.Join(f.instance, kept))
			if out != "" {
				t.Errorf("printed %q, want nothing", out)
			}
			if got := pathsOf(result.managedFiles); !slices.Equal(got, before) {
				t.Errorf("the new state records %v, want %v", got, before)
			}
		})
	}
}

// A managed file that is itself a link is removed as a link; what it leads to
// stays.
func TestCleanRemovedFilesRemovesALinkNotItsTarget(t *testing.T) {
	f := newCleanFixture(t)
	target := filepath.Join(f.base, "theirs")
	writeLinkedFile(t, target, "theirs\n")
	link := filepath.Join(f.instance, "stale.local")
	linkTo(t, target, link)
	if out := f.clean(f.instance, &pipelineResult{}, link); out != "" {
		t.Errorf("printed %q, want nothing", out)
	}
	wantGone(t, link)
	wantThere(t, target)
}

// A file this run refused to write stays, whichever spelling it is recorded
// under.
func TestCleanRemovedFilesKeepsARefusedFileUnderAnotherSpelling(t *testing.T) {
	f := newCleanFixture(t)
	own := filepath.Join(f.instance, "tools", "app", "AGENTS.override.md")
	writeLinkedFile(t, own, "theirs\n")
	f.clean(f.instance, &pipelineResult{exemptPaths: []string{own}},
		filepath.Join(f.link, "tools", "app", "AGENTS.override.md"))
	wantThere(t, own)
}

// Two names of one file on disk, as a file system that ignores letter case
// has them: the one just written isn't deleted through the other.
func TestCleanRemovedFilesKeepsAWrittenFileUnderAnotherName(t *testing.T) {
	f := newCleanFixture(t)
	written := filepath.Join(f.instance, "Notes.local")
	other := filepath.Join(f.instance, "notes.local")
	writeLinkedFile(t, written, "new\n")
	if err := os.Link(written, other); err != nil && !os.IsExist(err) {
		t.Skipf("no hard links here: %v", err)
	}
	f.clean(f.instance, &pipelineResult{managedFiles: managed(written)}, other)
	wantThere(t, written)
	wantThere(t, other)
}

// A person made one managed file a link to another. The write through the link
// changed the other file, so it isn't stale though its own name wasn't written.
func TestCleanRemovedFilesKeepsAFileWrittenThroughALink(t *testing.T) {
	f := newCleanFixture(t)
	target, written := filepath.Join(f.instance, "a.local"), filepath.Join(f.instance, "b.local")
	writeLinkedFile(t, target, "new\n")
	linkTo(t, target, written)
	f.clean(f.instance, &pipelineResult{managedFiles: managed(written)}, target)
	wantThere(t, target)
}

// A repository's folder that is itself a link to a place outside the instance
// holds files that aren't the instance's. They stay, are named, and aren't
// tracked any more.
func TestCleanRemovedFilesKeepsWhatLiesOutside(t *testing.T) {
	f := newCleanFixture(t)
	theirs := filepath.Join(f.base, "elsewhere", "app")
	writeLinkedFile(t, filepath.Join(theirs, "stale.local"), "old\n")
	linkTo(t, theirs, filepath.Join(f.instance, "tools", "app"))
	recorded := filepath.Join(f.instance, "tools", "app", "stale.local")
	gone := filepath.Join(f.instance, "tools", "app", "gone.local")

	result := &pipelineResult{}
	out := f.clean(f.instance, result, recorded, gone)
	wantThere(t, filepath.Join(theirs, "stale.local"))
	for _, want := range []string{"outside this instance", recorded, gone} {
		if !strings.Contains(out, want) {
			t.Errorf("printed %q, want it to hold %q", out, want)
		}
	}
	if len(result.managedFiles) != 0 {
		t.Errorf("the new state records %v, want nothing", pathsOf(result.managedFiles))
	}
}

// The files niwa still writes in such a repository aren't named, whichever
// spelling they are recorded under.
func TestCleanRemovedFilesSaysNothingOfAWrittenFileOutside(t *testing.T) {
	f := newCleanFixture(t)
	theirs := filepath.Join(f.base, "elsewhere", "app")
	writeLinkedFile(t, filepath.Join(theirs, "kept.local"), "new\n")
	linkTo(t, theirs, filepath.Join(f.instance, "tools", "app"))
	kept := filepath.Join("tools", "app", "kept.local")
	result := &pipelineResult{managedFiles: managed(filepath.Join(f.instance, kept))}
	if out := f.clean(f.instance, result, filepath.Join(f.link, kept)); out != "" {
		t.Errorf("printed %q, want nothing", out)
	}
	wantThere(t, filepath.Join(theirs, "kept.local"))
}

// What niwa can't follow it doesn't delete: it names the path and the reason,
// and keeps the record, so that a later run can decide.
func TestCleanRemovedFilesKeepsWhatItCantFollow(t *testing.T) {
	for _, tc := range []struct {
		name string
		// breakIt makes the recorded path one niwa can't follow, and returns
		// what undoes that.
		breakIt func(t *testing.T, f *cleanFixture) func()
	}{
		{"a link that leads nowhere", func(t *testing.T, f *cleanFixture) func() {
			link, target := filepath.Dir(f.link), filepath.Dir(f.instance)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			linkTo(t, filepath.Join(f.base, "nowhere"), link)
			return func() {
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				linkTo(t, target, link)
			}
		}},
		{"a folder that can't be read", func(t *testing.T, f *cleanFixture) func() {
			if os.Geteuid() == 0 {
				t.Skip("root reads every folder")
			}
			dir := filepath.Join(f.instance, "tools", "app")
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			open := func() {
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(open)
			return open
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanFixture(t)
			stale := filepath.Join(f.instance, "tools", "app", "stale.local")
			writeLinkedFile(t, stale, "old\n")
			recorded := filepath.Join(f.link, "tools", "app", "stale.local")
			repair := tc.breakIt(t, f)

			result := &pipelineResult{}
			out := f.clean(f.instance, result, recorded)
			if !strings.Contains(out, "can't tell where") || !strings.Contains(out, recorded+" (") {
				t.Errorf("printed %q, want it to name %s with the reason", out, recorded)
			}
			if got := pathsOf(result.managedFiles); !slices.Equal(got, []string{recorded}) {
				t.Fatalf("the new state records %v, want %s kept", got, recorded)
			}

			repair()
			wantThere(t, stale)
			if out := f.clean(f.instance, &pipelineResult{}, pathsOf(result.managedFiles)...); out != "" {
				t.Errorf("once repaired it printed %q, want nothing", out)
			}
			wantGone(t, stale)
		})
	}
}

// With an instance root niwa can't resolve, no recorded file can be known to
// lie in it, so nothing is deleted.
func TestCleanRemovedFilesNeedsTheInstancesPlace(t *testing.T) {
	f := newCleanFixture(t)
	stale := filepath.Join(f.instance, "stale.local")
	writeLinkedFile(t, stale, "old\n")
	result := &pipelineResult{}
	f.clean(filepath.Join(f.base, "missing"), result, stale)
	wantThere(t, stale)
	if got := pathsOf(result.managedFiles); !slices.Equal(got, []string{stale}) {
		t.Errorf("the new state records %v, want %s kept", got, stale)
	}
}

// A worktree this run skipped keeps its files when they are recorded under
// another spelling of its path, and nothing of a neighbour's is carried.
func TestForwardCarryAcrossSpellings(t *testing.T) {
	f := newCleanFixture(t)
	worktrees := filepath.Join(StateDir, "worktrees")
	env := filepath.Join(worktrees, "app-1", ".local.env")
	neighbour := filepath.Join(worktrees, "app-10", ".local.env")
	writeLinkedFile(t, filepath.Join(f.instance, env), "KEY=value\n")
	writeLinkedFile(t, filepath.Join(f.instance, neighbour), "KEY=value\n")

	for _, tc := range []struct{ name, recorded, applied string }{
		{"recorded through a link", f.link, f.instance},
		{"applied through a link", f.instance, f.link},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorded := []string{filepath.Join(tc.recorded, env), filepath.Join(tc.recorded, neighbour)}
			carried := forwardCarry(managed(recorded...), filepath.Join(tc.applied, worktrees, "app-1"))
			if got := pathsOf(carried); !slices.Equal(got, recorded[:1]) {
				t.Fatalf("carried %v, want %v", got, recorded[:1])
			}
			f.clean(tc.applied, &pipelineResult{managedFiles: carried}, recorded[0])
			wantThere(t, filepath.Join(f.instance, env))
		})
	}
}

// The instance's own .claude/settings.local.json, recorded before records had
// a flag for provisioned files, is carried under another spelling too. A
// provisioned file's record that leads out of the instance isn't.
func TestCarryProvisionedFilesAcrossSpellings(t *testing.T) {
	f := newCleanFixture(t)
	const body = "{}\n"
	settings := filepath.FromSlash(ProvisionedLocalSettingsRel)
	writeLinkedFile(t, filepath.Join(f.instance, settings), body)
	theirs := filepath.Join(f.base, "beta", "setup.out")
	writeLinkedFile(t, theirs, body)

	recorded := filepath.Join(f.link, settings)
	existing := &InstanceState{ManagedFiles: []ManagedFile{
		{Path: recorded, ContentHash: HashBytes([]byte(body))},
		{Path: theirs, ContentHash: HashBytes([]byte(body)), Provisioned: true},
	}}
	result := &pipelineResult{}
	carryProvisionedFiles(f.instance, existing, result, nil)
	if got := pathsOf(result.managedFiles); !slices.Equal(got, []string{recorded}) {
		t.Errorf("carried %v, want %s", got, recorded)
	}
	out := f.clean(f.instance, result, pathsOf(existing.ManagedFiles)...)
	wantThere(t, filepath.Join(f.instance, settings))
	wantThere(t, theirs)
	if !strings.Contains(out, theirs) || strings.Contains(out, recorded) {
		t.Errorf("printed %q, want it to name %s alone", out, theirs)
	}
}

// A worktree's file that niwa could write but not read back has no new record.
// The one it had stays, so the clean-up doesn't delete the file just written.
func TestCleanRemovedFilesKeepsAWorktreeFileItCouldNotHash(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	a, in, _, worktreePath, printed := worktreeRefreshFixture(t, "FOO=v2\n")
	env := filepath.Join(worktreePath, ".local.env")
	if err := os.WriteFile(env, []byte("FOO=v1\n"), 0o200); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "worktree")
	linkTo(t, worktreePath, link)
	for _, recorded := range []string{env, filepath.Join(link, ".local.env")} {
		in.existingState = &InstanceState{ManagedFiles: managed(recorded)}
		files, err := a.refreshWorktreeEnvs(in)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(pathsOf(files), recorded) {
			t.Errorf("the record %s isn't among %v", recorded, pathsOf(files))
		}
		a.cleanRemovedFiles(in.instanceRoot, in.existingState, &pipelineResult{managedFiles: files})
		a.Reporter.FlushDeferred()
		if !strings.Contains(printed.String(), "could not hash") {
			t.Fatalf("the file was hashed after all; printed %q", printed)
		}
		wantThere(t, env)
	}
}

// With one file recorded under both spellings, the record that still matches
// it is carried, whichever comes first.
func TestCarryProvisionedFilesPrefersTheMatchingRecord(t *testing.T) {
	f := newCleanFixture(t)
	const body = "made by a setup script\n"
	made, linked := filepath.Join(f.instance, "setup.out"), filepath.Join(f.link, "setup.out")
	writeLinkedFile(t, made, body)
	old := ManagedFile{Path: linked, ContentHash: HashBytes([]byte("earlier\n")), Provisioned: true}
	current := ManagedFile{Path: made, ContentHash: HashBytes([]byte(body)), Provisioned: true}
	for _, recorded := range [][]ManagedFile{{old, current}, {current, old}} {
		result := &pipelineResult{}
		carryProvisionedFiles(f.instance, &InstanceState{ManagedFiles: recorded}, result, nil)
		if got := pathsOf(result.managedFiles); !slices.Equal(got, []string{made}) {
			t.Errorf("of %v carried %v, want %s", pathsOf(recorded), got, made)
		}
		f.clean(f.instance, result, pathsOf(recorded)...)
		wantThere(t, made)
	}
}

// A .claude that leads nowhere hides the settings' own place. The other
// provisioned files are carried all the same.
func TestCarryProvisionedFilesWithoutTheSettingsPlace(t *testing.T) {
	f := newCleanFixture(t)
	const body = "made by a setup script\n"
	made := filepath.Join(f.instance, "setup.out")
	writeLinkedFile(t, made, body)
	linkTo(t, filepath.Join(f.base, "nowhere"), filepath.Join(f.instance, ".claude"))
	existing := &InstanceState{ManagedFiles: []ManagedFile{{Path: made, ContentHash: HashBytes([]byte(body)), Provisioned: true}}}
	result := &pipelineResult{}
	carryProvisionedFiles(f.instance, existing, result, nil)
	f.clean(f.instance, result, made)
	wantThere(t, made)
	if got := pathsOf(result.managedFiles); !slices.Equal(got, []string{made}) {
		t.Errorf("carried %v, want %s", got, made)
	}
}

func TestRecordedPlace(t *testing.T) {
	f := newCleanFixture(t)
	linkTo(t, filepath.Join(f.base, "nowhere"), filepath.Join(f.base, "dangling"))
	linkTo(t, filepath.Join(f.base, "loop"), filepath.Join(f.base, "loop"))
	writeLinkedFile(t, filepath.Join(f.instance, "file"), "")
	for path, want := range map[string]string{
		filepath.Join(f.instance, "a"):               filepath.Join(f.instance, "a"),
		filepath.Join(f.link, "a"):                   filepath.Join(f.instance, "a"),
		filepath.Join(f.link, "no", "such", "a"):     filepath.Join(f.instance, "no", "such", "a"),
		filepath.Join(f.link, "file", "a"):           filepath.Join(f.instance, "file", "a"),
		filepath.Join(f.base, "dangling"):            filepath.Join(f.base, "dangling"),
		filepath.Join(f.base, "dangling", "a"):       "",
		filepath.Join(f.base, "dangling", "no", "a"): "",
		filepath.Join(f.base, "loop", "a"):           "",
	} {
		got, err := recordedPlace(path)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("recordedPlace(%s) = %q, %v; want %q", path, got, err, want)
		}
	}
	if isMissing(nil) || isMissing(fs.ErrPermission) {
		t.Error("isMissing takes a file that is there, or one that can't be read, for a missing one")
	}
}
