package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/gitexclude"
	"github.com/tsukumogami/niwa/internal/secret"
)

// The pending marker is written once before anything else of the instance and
// once more when the instance is ready.
func TestCreateWith_PendingMarker(t *testing.T) {
	f := newTrustFixture(t)
	if err := os.RemoveAll(f.instanceRoot); err != nil {
		t.Fatal(err)
	}
	var seen []string
	_, err := createAfresh(t, f, CreateOptions{PendingMarker: func(root string) error {
		st, err := LoadState(root)
		if err != nil {
			return err
		}
		if seen = append(seen, st.Lifecycle); len(seen) == 1 {
			assertNoFile(t, filepath.Join(root, ".claude"))
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] != LifecycleProvisioning || seen[1] != LifecycleReady {
		t.Errorf("the marker was written with the instance %v, want provisioning and then ready", seen)
	}
}

// A create whose pending marker can't be written fails and leaves no folder.
func TestCreateWith_PendingMarkerFails(t *testing.T) {
	f := newTrustFixture(t)
	if err := os.RemoveAll(f.instanceRoot); err != nil {
		t.Fatal(err)
	}
	full := errors.New("no space")
	_, err := createAfresh(t, f, CreateOptions{PendingMarker: func(string) error { return full }})
	if !errors.Is(err, full) {
		t.Errorf("the create gave %v", err)
	}
	if _, err := os.Lstat(f.instanceRoot); !os.IsNotExist(err) {
		t.Errorf("looking for the folder gave %v", err)
	}
}

// createAfresh creates the fixture's instance with whatever is at its path now.
// The fixture's own create makes the folder first.
func createAfresh(t *testing.T, f *trustFixture, opts CreateOptions) (CreateOutcome, error) {
	t.Helper()
	f.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		return true, os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	}
	f.freshOutput()
	return f.applier.CreateWith(context.Background(), f.writeConfig(t, trustOn), f.niwaDir, f.workspaceRoot, "posture-ws", opts)
}

// A create whose folder can't be removed names it, and says why it failed. One
// where it can be removed doesn't.
func TestCreateWith_NamesWhatItLeft(t *testing.T) {
	for _, left := range []bool{true, false} {
		t.Run(fmt.Sprintf("left %v", left), func(t *testing.T) {
			if left && os.Geteuid() == 0 {
				t.Skip("root can empty any folder")
			}
			f := newTrustFixture(t)
			if err := os.RemoveAll(f.instanceRoot); err != nil {
				t.Fatal(err)
			}
			calls := 0
			_, err := createAfresh(t, f, CreateOptions{RemoveOnFailure: true, PendingMarker: func(root string) error {
				if calls++; calls == 1 {
					return nil
				}
				if left {
					closed := filepath.Join(root, "closed")
					if err := errors.Join(os.MkdirAll(filepath.Join(closed, "inside"), 0o700), os.Chmod(closed, 0o500)); err != nil {
						return err
					}
					t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
				}
				return context.Canceled
			}})
			var over *LeftoverError
			if !errors.Is(err, context.Canceled) || errors.As(err, &over) != left {
				t.Fatalf("the create gave %v", err)
			}
			if over != nil && over.Path != f.instanceRoot {
				t.Errorf("it names %s, want %s", over.Path, f.instanceRoot)
			}
			if _, err := os.Lstat(f.instanceRoot); os.IsNotExist(err) == left {
				t.Errorf("looking for the folder gave %v", err)
			}
		})
	}
}

// With RemoveOnFailure neither a failed state save nor a failed delivery
// outside the instance leaves a folder or a Claude Code trust entry.
// Without it a failed delivery leaves the folder, as it always has.
func TestCreateWith_RemoveOnFailure(t *testing.T) {
	// The delivery is niwa's own plugin, whose place in the instance is taken.
	taken := func(root string) error {
		return os.WriteFile(niwaPluginContentRoot(root), []byte("a file\n"), 0o644)
	}
	for name, marker := range map[string]func(string) error{"state save": nil, "delivery": taken} {
		for _, remove := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				f := newTrustFixture(t)
				if err := os.RemoveAll(f.instanceRoot); err != nil {
					t.Fatal(err)
				}
				if marker == nil {
					f.applier.saveState = func(string, *InstanceState) error { return errors.New("injected save failure") }
				}
				_, err := createAfresh(t, f, CreateOptions{PendingMarker: marker, RemoveOnFailure: remove})
				if err == nil || (marker != nil) != strings.Contains(err.Error(), "niwa plugin") {
					t.Fatalf("the create gave %v", err)
				}
				_, dirErr := os.Lstat(f.instanceRoot)
				// Every create removes a folder it made when the state save
				// fails; a failed delivery leaves it without the option.
				if gone := os.IsNotExist(dirErr); gone != (remove || marker == nil) {
					t.Errorf("RemoveOnFailure %v: the folder is gone: %v", remove, gone)
				}
				if _, statErr := os.Stat(f.claudeJSON); statErr == nil && remove {
					if text := string(mustRead(t, f.claudeJSON)); strings.Contains(text, f.instanceRoot) {
						t.Errorf("a trust entry is left:\n%s", text)
					}
				}
			})
		}
	}
}

// A create that removes what fails takes nothing it didn't make: whatever is at
// the instance's path, before the create starts or only once it has looked,
// stays as it was, and the error names it and says what it is. The same create
// with nothing there fails later and leaves no folder, and one that doesn't fail
// succeeds.
func TestCreateWith_RemoveOnFailureKeepsWhatWasThere(t *testing.T) {
	folder := func(path string) error {
		if err := os.MkdirAll(filepath.Join(path, StateDir), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(path, StateDir, StateFile), []byte("theirs\n"), 0o644)
	}
	for _, c := range []struct {
		name, found string
		put         func(path string) error
	}{
		{"a folder", "a folder", folder},
		{"an empty one", "a folder", func(path string) error { return os.Mkdir(path, 0o755) }},
		{"a file", "a file", func(path string) error { return os.WriteFile(path, []byte("theirs\n"), 0o644) }},
		{"a link to a folder", "a link", func(path string) error { return os.Symlink(".niwa", path) }},
		{"a dangling link", "a link", func(path string) error { return os.Symlink("nowhere", path) }},
		{"nothing", "", func(string) error { return nil }},
	} {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, late %v", c.name, late), func(t *testing.T) {
				f := newTrustFixture(t)
				f.applier.saveState = func(string, *InstanceState) error { return errors.New("injected save failure") }
				if err := os.RemoveAll(f.instanceRoot); err != nil {
					t.Fatal(err)
				}
				var before map[string]string
				put := func() {
					if err := c.put(f.instanceRoot); err != nil {
						t.Fatal(err)
					}
					before = everythingAt(t, f.instanceRoot)
				}
				if late {
					orig := createStepHook
					t.Cleanup(func() { createStepHook = orig })
					createStepHook = func(step string) error {
						if step == createStepLooked {
							put()
						}
						return nil
					}
				} else {
					put()
				}
				opts := CreateOptions{NiwaPath: "/opt/niwa", RemoveOnFailure: true}
				_, err := createAfresh(t, f, opts)
				after := everythingAt(t, f.instanceRoot)
				if !maps.Equal(before, after) {
					t.Errorf("the path held %v and holds %v", before, after)
				}
				if _, err := os.Lstat(HookNiwaLink(f.workspaceRoot, "posture-ws")); !os.IsNotExist(err) {
					t.Errorf("the failed create left a link: %v", err)
				}
				if c.found != "" {
					if err == nil || !strings.Contains(err.Error(), c.found+" is already at "+f.instanceRoot) {
						t.Errorf("the create gave %v, want a refusal that found %s at %s", err, c.found, f.instanceRoot)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), "injected save failure") {
					t.Errorf("a create of its own folder gave %v", err)
				}
				f.applier.saveState = nil
				if _, err := createAfresh(t, f, opts); err != nil {
					t.Errorf("a create that doesn't fail gave %v", err)
				}
			})
		}
	}
}

// everythingAt is each path at and below root with its kind, time and bytes,
// empty when nothing is there.
func everythingAt(t *testing.T, root string) map[string]string {
	t.Helper()
	held := map[string]string{}
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return held
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		held[path] = fmt.Sprint(fi.Mode(), fi.ModTime())
		if fi.Mode().IsRegular() {
			held[path] += string(mustRead(t, path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return held
}

// A create killed with everything written has recorded each file a finished one
// records, and is still being made. A file changed after its record keeps the
// hash niwa wrote it with. Without the option the killed create records nothing.
func TestCreateWith_RecordAsWritten(t *testing.T) {
	for _, record := range []bool{true, false} {
		t.Run(fmt.Sprint(record), func(t *testing.T) {
			f := newTrustFixture(t)
			opts := CreateOptions{RecordAsWritten: record}
			fresh := func() {
				if err := os.RemoveAll(f.instanceRoot); err != nil {
					t.Fatal(err)
				}
			}
			fresh()
			if _, err := createAfresh(t, f, opts); err != nil {
				t.Fatal(err)
			}
			finished, err := LoadState(f.instanceRoot)
			if err != nil {
				t.Fatal(err)
			}
			if len(finished.ManagedFiles) == 0 {
				t.Fatal("the finished create recorded no file")
			}

			fresh()
			orig := createStepHook
			t.Cleanup(func() { createStepHook = orig })
			edited, was := "", ""
			createStepHook = func(step string) error {
				switch step {
				case createStepRecorded:
					st, err := LoadState(f.instanceRoot)
					if err != nil {
						return err
					}
					if edited == "" && len(st.ManagedFiles) > 0 {
						edited, was = st.ManagedFiles[0].Path, st.ManagedFiles[0].ContentHash
						return os.WriteFile(edited, []byte("somebody's\n"), 0o644)
					}
				case createStepBeforeReady:
					return errSimulatedKill
				}
				return nil
			}
			if _, err := createAfresh(t, f, opts); !errors.Is(err, errSimulatedKill) {
				t.Fatalf("the create gave %v", err)
			}
			killed, err := LoadState(f.instanceRoot)
			if err != nil {
				t.Fatal(err)
			}
			if killed.EffectiveLifecycle() != LifecycleProvisioning {
				t.Errorf("the lifecycle is %q", killed.EffectiveLifecycle())
			}
			if !record {
				if len(killed.ManagedFiles) != 0 {
					t.Errorf("recorded without the option: %v", killed.ManagedFiles)
				}
				return
			}
			has := map[string]string{}
			for _, mf := range killed.ManagedFiles {
				has[mf.Path] = mf.ContentHash
			}
			for _, mf := range finished.ManagedFiles {
				if mf.Provisioned {
					// Recorded by the walk at the end of a create, not as written.
					continue
				}
				hash, ok := has[mf.Path]
				if !ok {
					t.Errorf("%s isn't recorded", mf.Path)
					continue
				}
				if now, err := HashFile(mf.Path); err != nil || (now == hash) != (mf.Path != edited) {
					t.Errorf("%s: recorded %s, holds %s, %v", mf.Path, hash, now, err)
				}
			}
			if edited == "" || has[edited] != was {
				t.Errorf("the edited file %q is recorded as %q, was %q", edited, has[edited], was)
			}
		})
	}
}

// A setup script that fails under Apart is a warning and a failure whose
// output is in neither; without the mark its output is printed as always.
func TestRunSetupScripts_OutputApart(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, "scripts", "setup")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "01-run.sh"), []byte("#!/bin/sh\necho planted-output a-registered-secret\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	red := secret.NewRedactor()
	red.Register([]byte("a-registered-secret"))
	r := NewCollectingReporter()
	res := runSetupScripts(childoutput.Apart(context.Background()), repo, "scripts/setup", r, red)
	if len(res.Scripts) != 1 || res.Scripts[0].Error == nil {
		t.Fatalf("scripts = %+v, want one that failed", res.Scripts)
	}
	r.DeferWarn("setup script failed: %v", res.Scripts[0].Error)
	kept := r.Collected()
	if len(kept.Warnings) != 1 || strings.Contains(kept.Warnings[0], "planted-output") {
		t.Errorf("warnings = %q", kept.Warnings)
	}
	if len(kept.Failures) != 1 {
		t.Fatalf("failures = %v, want one", kept.Failures)
	}
	if f := kept.Failures[0]; f.Program != "scripts/setup/01-run.sh" || f.ExitStatus != 3 || !strings.Contains(f.Output(), "planted-output") {
		t.Errorf("failure = %v with output %q", f, f.Output())
	} else if strings.Contains(f.Output(), "a-registered-secret") {
		t.Errorf("the output holds the secret: %q", f.Output())
	}

	out := &syncBuffer{}
	res = RunSetupScripts(repo, "scripts/setup", NewReporterWithTTY(out, false), red)
	if !strings.Contains(out.String(), "planted-output ***") {
		t.Errorf("without the mark the script's output isn't printed:\n%s", out.String())
	}
	if len(res.Scripts) != 1 || res.Scripts[0].Error == nil || res.Scripts[0].Error.Error() != "exit status 3" {
		t.Errorf("without the mark: %+v, want exit status 3", res.Scripts)
	}
}

// What git says about a clone it couldn't make is in the message of a marked
// run's error nowhere, and still decides whether niwa tries again.
func TestCloneWith_OutputApart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "planted-name")
	red := secret.NewRedactor()
	red.Register([]byte("planted-name"))
	ctx := secret.WithRedactor(context.Background(), red)
	clone := func(ctx context.Context) error {
		_, err := (&Cloner{}).CloneWith(ctx, "file://"+missing, filepath.Join(t.TempDir(), "x"), CloneOptions{}, NewCollectingReporter())
		return err
	}
	today := clone(ctx)
	apart := clone(childoutput.Apart(ctx))
	if today == nil || apart == nil {
		t.Fatalf("clones of nothing: %v, %v", today, apart)
	}
	if want := "cloning file://" + missing + ": exit status 128\nfatal: "; !strings.HasPrefix(today.Error(), want) {
		t.Errorf("without the mark the error is %q, want it to start with %q", today, want)
	}
	if want := "cloning file://" + missing + ": clone: git exited with status 128"; apart.Error() != want {
		t.Errorf("with the mark the error is %q, want %q", apart, want)
	}
	var f *childoutput.Failure
	if !errors.As(apart, &f) || !strings.Contains(f.Output(), "fatal:") || f.ExitStatus != 128 {
		t.Errorf("the failure is %v", f)
	} else if strings.Contains(f.Output(), "planted-name") {
		t.Errorf("the output holds the secret: %q", f.Output())
	}
	if isPermanentCloneError(today) != isPermanentCloneError(apart) || !isPermanentCloneError(apart) {
		t.Errorf("permanent: today %v, apart %v, want both", isPermanentCloneError(today), isPermanentCloneError(apart))
	}
	r1, _ := classifyCloneFailure(today)
	r2, detail := classifyCloneFailure(apart)
	if detail != apart.Error() {
		t.Errorf("with the mark the detail is %q, want the message", detail)
	}
	if r1 != r2 {
		t.Errorf("reasons: today %q, apart %q", r1, r2)
	}
}

// A marked run's clone of a URL that holds a password shows it neither in the
// message nor in the output kept of a git that printed its arguments.
func TestClone_HidesTheURLsPassword(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"fatal: ran $*\"\nexit 128\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	const url = "https://app:made-up-password@host.invalid/o/r.git"
	ctx := childoutput.Apart(context.Background())
	for name, clone := range map[string]func() error{
		"repository": func() error {
			_, err := (&Cloner{}).CloneWith(ctx, url, filepath.Join(t.TempDir(), "x"), CloneOptions{}, NewCollectingReporter())
			return err
		},
		"configuration": func() error {
			_, _, err := shallowCloneToTemp(ctx, url, "")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := clone()
			var f *childoutput.Failure
			if !errors.As(err, &f) {
				t.Fatalf("the clone gave %v", err)
			}
			if !strings.Contains(err.Error(), "https://host.invalid/o/r.git") || strings.Contains(err.Error(), "made-up-password") {
				t.Errorf("the message is %q", err)
			}
			if !strings.Contains(f.Output(), "https://host.invalid/o/r.git") {
				t.Errorf("the output is %q", f.Output())
			}
		})
	}
}

// A marked create names the configuration's and the overlay's URLs in its
// notices and errors without their user information.
func TestCreateWith_HidesASourceURLsCredential(t *testing.T) {
	marked := childoutput.Apart(context.Background())
	create := func(t *testing.T, overlayURL string) (string, error) {
		t.Helper()
		f := newTrustFixture(t)
		if err := os.RemoveAll(f.instanceRoot); err != nil {
			t.Fatal(err)
		}
		f.withOverlay(t, "")
		if err := SaveState(f.workspaceRoot, &InstanceState{SchemaVersion: SchemaVersion, OverlayURL: overlayURL}); err != nil {
			t.Fatal(err)
		}
		sync := f.applier.cloneOrSync
		f.applier.cloneOrSync = func(ctx context.Context, url, dir string) (bool, int, error) {
			_, _, err := sync(ctx, url, dir)
			return false, 2, err
		}
		f.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
			return true, os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
		}
		f.applier.ConfigSourceURL = sourceWithCredential
		cfg := f.writeConfig(t, "")
		// A marker with no subpath is a snapshot of the older layout.
		mustWriteMarker(t, f.niwaDir, Provenance{
			SourceURL: sourceWithCredential, Owner: "org", Repo: "repo",
			ResolvedCommit: "oid", FetchedAt: time.Now(), FetchMechanism: FetchMechanismGitHubTarball,
		})
		_, err := f.applier.CreateWith(marked, cfg, f.niwaDir, f.workspaceRoot, "posture-ws", CreateOptions{})
		return f.out.String(), err
	}

	out, err := create(t, "https://made-up-user:made-up-pw@github.com/org/repo-overlay.git")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"source https://github.com/org/repo.git uses", "source https://github.com/org/repo-overlay.git uses"} {
		if !strings.Contains(out, want) {
			t.Errorf("no notice with %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "made-up") {
		t.Errorf("a notice holds the credential:\n%s", out)
	}

	_, err = create(t, "https://made-up-user:made-up-pw@host.invalid")
	if err == nil || !strings.Contains(err.Error(), "https://host.invalid") || strings.Contains(err.Error(), "made-up") {
		t.Errorf("error = %v", err)
	}
}

// The exact words of the notices and errors that name the configuration's and
// the overlay's URLs.
func TestApply_SourceURLs(t *testing.T) {
	const notice = "note: source %s uses the deprecated rank-2 layout (workspace.toml at repo root). Run /niwa:migrate-config to migrate the source to the rank-1 layout (.niwa/workspace.toml).\n"
	apply := func(t *testing.T, ctx context.Context, overlayURL string) (string, error) {
		t.Helper()
		f := newTrustFixture(t)
		f.withOverlay(t, "")
		sync := f.applier.cloneOrSync
		f.applier.cloneOrSync = func(ctx context.Context, url, dir string) (bool, int, error) {
			_, _, err := sync(ctx, url, dir)
			return false, 2, err
		}
		f.applier.ConfigSourceURL = "https://github.com/org/repo.git"
		if err := SaveState(f.instanceRoot, &InstanceState{SchemaVersion: SchemaVersion, InstanceName: "posture-ws", OverlayURL: overlayURL}); err != nil {
			t.Fatal(err)
		}
		cfg := f.writeConfig(t, "")
		mustWriteMarker(t, f.niwaDir, Provenance{
			SourceURL: "https://github.com/org/repo.git", Owner: "org", Repo: "repo",
			ResolvedCommit: "oid", FetchedAt: time.Now(), FetchMechanism: FetchMechanismGitHubTarball,
		})
		err := f.applier.Apply(ctx, cfg, f.niwaDir, f.instanceRoot)
		return f.out.String(), err
	}
	const overlay = "https://github.com/org/repo-overlay.git"

	out, err := apply(t, context.Background(), overlay)
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"https://github.com/org/repo.git", overlay} {
		if want := fmt.Sprintf(notice, url); !strings.Contains(out, want) {
			t.Errorf("the output doesn't hold %q:\n%s", want, out)
		}
	}

	_, err = apply(t, context.Background(), "https://host.invalid")
	if want := `resolving overlay directory: cannot parse overlay URL "https://host.invalid"`; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %s", err, want)
	}
	_, _, err = EnsureOverlaySnapshot(context.Background(), "https://host.invalid/org", filepath.Join(t.TempDir(), "x"), nil, nil)
	if want := `overlay: parse "https://host.invalid/org": URL "https://host.invalid/org" missing owner/repo`; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %s", err, want)
	}
}

// What a marked create's setup script and plugin step print of a repository's
// URL is scrubbed, with no redactor in the context the create was given.
func TestCreateWith_HidesACloneURLsPassword(t *testing.T) {
	f := newTrustFixture(t)
	if err := os.RemoveAll(f.instanceRoot); err != nil {
		t.Fatal(err)
	}
	f.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		scripts := filepath.Join(dir, "scripts", "setup")
		if err := errors.Join(os.MkdirAll(filepath.Join(dir, ".git"), 0o755), os.MkdirAll(scripts, 0o755)); err != nil {
			return false, err
		}
		return true, os.WriteFile(filepath.Join(scripts, "01-run.sh"), []byte("#!/bin/sh\necho said made-up-password\nexit 3\n"), 0o755)
	}
	f.applier.Reporter = NewCollectingReporter()
	f.applier.PrewarmDeclaredPlugins = func(ctx context.Context, _ string, r *Reporter, _ bool) {
		r.Warn("plugins: %v", childoutput.Error(ctx, childoutput.Child{
			Step: childoutput.StepPlugins, Program: "claude", ExitStatus: 5, Output: "said made-up-password\n",
		}, nil))
	}
	cfg := f.writeConfig(t, "\n[repos.app]\nurl = \"https://app:made-up-password@host.invalid/o/app.git\"\n")
	if _, err := f.applier.CreateWith(childoutput.Apart(context.Background()), cfg, f.niwaDir, f.workspaceRoot, "posture-ws", CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	kept := f.applier.Reporter.Collected()
	said := map[string]string{}
	for _, failure := range kept.Failures {
		said[failure.Step] = failure.Output()
	}
	for _, step := range []string{childoutput.StepSetup, childoutput.StepPlugins} {
		if said[step] != "said ***\n" {
			t.Errorf("%s: the output is %q, the warnings %q", step, said[step], kept.Warnings)
		}
	}
}

// Every other place where a create runs git keeps git's words out of a marked
// run's message, and in an unmarked run's as always.
func TestGitCalls_OutputApart(t *testing.T) {
	// A repository whose configuration git can't read makes rev-parse fail with
	// something other than "not a git repository".
	broken := t.TempDir()
	initGitRepo(t, broken)
	if err := os.WriteFile(filepath.Join(broken, ".git", "config"), []byte("[broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := "file://" + filepath.Join(t.TempDir(), "missing")
	calls := map[string]func(ctx context.Context) error{
		"marketplace": func(ctx context.Context) error {
			_, err := managedGit(ctx, "", "clone", missing, filepath.Join(t.TempDir(), "x"))
			return err
		},
		"configuration": func(ctx context.Context) error {
			_, _, err := shallowCloneToTemp(ctx, missing, "")
			return err
		},
		"fetch": func(ctx context.Context) error {
			return FetchRepo(ctx, broken, NewCollectingReporter())
		},
		"exclude": func(ctx context.Context) error {
			return childoutput.For(ctx, gitexclude.EnsureRepoExclude(ctx, broken))
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			today, apart := call(context.Background()), call(childoutput.Apart(context.Background()))
			if today == nil || !strings.Contains(today.Error(), "fatal:") {
				t.Errorf("without the mark the error is %v, want git's words in it", today)
			}
			var f *childoutput.Failure
			if !errors.As(apart, &f) || strings.Contains(apart.Error(), "fatal:") || !strings.Contains(f.Output(), "fatal:") {
				t.Errorf("with the mark the error is %v", apart)
			}
		})
	}
}

// Where git fails while a marked create covers a file it is about to write,
// git's words are kept apart from the error, whichever step writes the file.
// With no value to write, they stay out of the warning.
func TestCreateWith_IgnoreEntriesOutputApart(t *testing.T) {
	const head = "[workspace]\nname = \"work\"\n[[sources]]\norg = \"testorg\"\n[groups.tools]\nvisibility = \"public\"\n"
	for name, tt := range map[string]struct{ toml, file string }{
		"generated configuration": {stepsTOML, ".codex/config.toml"},
		"settings":                {head + "[claude.env.vars]\nTOKEN = \"" + stepsValue + "\"\n", ".claude/settings.local.json"},
		"environment":             {head + "[env.vars]\nTOKEN = \"" + stepsValue + "\"\n", ".local.env"},
		"files":                   {head + "[files]\n\"files/notes\" = \"sub/notes\"\n", "sub/notes"},
		"nothing to cover":        {head, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newStepsWorkspace(t, t.TempDir(), tt.toml)
			w.watch = false
			initGitRepo(t, w.clone)
			w.write(filepath.Join(w.clone, ".git", "config"), "[broken\n")
			a := w.applier()
			a.Reporter = NewCollectingReporter()
			_, err := a.CreateWith(childoutput.Apart(context.Background()), w.config(), w.niwaDir, w.root, "work", CreateOptions{})
			warnings := strings.Join(a.Reporter.Collected().Warnings, "\n")
			if strings.Contains(warnings, "fatal:") {
				t.Errorf("git's words are in a warning:\n%s", warnings)
			}
			if tt.file == "" {
				if err != nil || !strings.Contains(warnings, "git can't be told to ignore niwa's files") {
					t.Errorf("error = %v, warnings:\n%s", err, warnings)
				}
				return
			}
			var f *childoutput.Failure
			if !errors.As(err, &f) || !strings.Contains(f.Output(), "fatal:") {
				t.Fatalf("the error is %v, want git's failure with its words kept apart", err)
			}
			if msg := err.Error(); strings.Contains(msg, "fatal:") || !strings.Contains(msg, tt.file) {
				t.Errorf("the error is %q, want %s named and none of git's words", msg, tt.file)
			}
		})
	}
}
