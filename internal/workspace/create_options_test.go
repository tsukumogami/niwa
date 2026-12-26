package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
)

// createWith runs CreateWith for the named instance.
func (f *trustFixture) createWith(t *testing.T, cfg *config.WorkspaceConfig, name string, opts CreateOptions) (CreateOutcome, error) {
	t.Helper()
	f.instance(t, name)
	f.freshOutput()
	return f.applier.CreateWith(context.Background(), cfg, f.niwaDir, f.workspaceRoot, name, opts)
}

// A create given a niwa path writes the pending marker and the link before any
// hook, and every hook and NIWA_BIN name the link. A create given none names
// the running executable and makes no link.
func TestCreateWith_NiwaPathAndPendingMarker(t *testing.T) {
	f := newTrustFixture(t)
	// The temp folder can be behind a symlink; the callers resolve the root.
	f.workspaceRoot = CanonicalPath(f.workspaceRoot)
	f.applier.Harness = &HarnessSupport{WorktreeHooks: true}
	cfg := f.writeConfig(t, trustOn)
	niwa := filepath.Join(t.TempDir(), "niwa")
	if err := os.WriteFile(niwa, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	link := HookNiwaLink(f.workspaceRoot, "prepared")
	marked := 0
	_, err := f.createWith(t, cfg, "prepared", CreateOptions{
		NiwaPath: niwa,
		PendingMarker: func(root string) error {
			marked++
			st, err := LoadState(root)
			if err != nil {
				t.Fatal(err)
			}
			if marked > 1 {
				if st.Lifecycle != LifecycleReady {
					t.Errorf("the marker is written again with the instance %s, want it ready", st.Lifecycle)
				}
				return nil
			}
			if st.Lifecycle != LifecycleProvisioning {
				t.Errorf("at the pending marker the instance is %s; want it provisioning", st.Lifecycle)
			}
			assertNoFile(t, filepath.Join(root, ".claude"))
			assertNoFile(t, link)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if marked != 2 {
		t.Errorf("the pending marker was written %d times, want at the start and at the end", marked)
	}
	if target, err := os.Readlink(link); err != nil || target != niwa {
		t.Errorf("the link leads to %q, %v; want %s", target, err, niwa)
	}
	if got, err := PreparedHookNiwa(f.instance(t, "prepared")); err != nil || got != link {
		t.Errorf("PreparedHookNiwa = %q, %v; want %s", got, err, link)
	}
	if _, err := f.createWith(t, cfg, "plain", CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, err := PreparedHookNiwa(f.instance(t, "plain")); err != nil || got != "" {
		t.Errorf("PreparedHookNiwa of a plain instance = %q, %v; want none", got, err)
	}

	self := rootContextNiwaPath()
	for _, rel := range []string{".claude/settings.json", "default/app/.claude/settings.local.json"} {
		prepared := string(mustRead(t, filepath.Join(f.workspaceRoot, "prepared", rel)))
		plain := string(mustRead(t, filepath.Join(f.workspaceRoot, "plain", rel)))
		if !strings.Contains(prepared, link) || strings.Contains(prepared, self) || strings.Contains(prepared, niwa+"'") {
			t.Errorf("%s names something other than the link:\n%s", rel, prepared)
		}
		if strings.Count(plain, self) < 2 {
			t.Errorf("a plain instance's %s names its niwa %d times:\n%s", rel, strings.Count(plain, self), plain)
		}
		prepared = strings.ReplaceAll(strings.ReplaceAll(prepared, link, self), "/prepared/", "/plain/")
		if rel == ".claude/settings.json" {
			if prepared != plain {
				t.Errorf("%s differs in more than the niwa path:\n%s\n%s", rel, prepared, plain)
			}
			continue
		}
		// A clone has the start hook as well, and an instance nobody prepared
		// has it at its root alone.
		if n := contextHooks(t, plain, self); n != 0 {
			t.Errorf("a plain instance's clone has the start hook %d times", n)
		}
		if n := contextHooks(t, prepared, self); n != 1 {
			t.Errorf("a prepared instance's clone has the start hook %d times, want once:\n%s", n, prepared)
		}
		if got, want := withoutContextHook(t, prepared, self), withoutContextHook(t, plain, self); !reflect.DeepEqual(got, want) {
			t.Errorf("%s differs in more than the niwa path and the start hook:\n%v\n%v", rel, got, want)
		}
	}
}

// startEntries is a settings document's SessionStart entries, and the document.
func startEntries(t *testing.T, doc string) (map[string]any, []any) {
	t.Helper()
	var settings map[string]any
	if err := json.Unmarshal([]byte(doc), &settings); err != nil {
		t.Fatal(err)
	}
	hooks, _ := settings["hooks"].(map[string]any)
	entries, _ := hooks["SessionStart"].([]any)
	return settings, entries
}

func isContextHook(t *testing.T, entry any, niwa string) bool {
	t.Helper()
	want := map[string]any{
		"matcher": EveryStartMatcher,
		"hooks": []any{map[string]any{
			"type": "command", "command": guardedNiwaContextCommand(niwa), "timeout": float64(rootContextTimeoutSeconds),
		}},
	}
	return reflect.DeepEqual(entry, want)
}

// contextHooks counts the start hook's entries, falling back to niwa.
func contextHooks(t *testing.T, doc, niwa string) (n int) {
	t.Helper()
	_, entries := startEntries(t, doc)
	for _, e := range entries {
		if isContextHook(t, e, niwa) {
			n++
		}
	}
	return n
}

func withoutContextHook(t *testing.T, doc, niwa string) map[string]any {
	t.Helper()
	settings, entries := startEntries(t, doc)
	var rest []any
	for _, e := range entries {
		if !isContextHook(t, e, niwa) {
			rest = append(rest, e)
		}
	}
	if hooks, ok := settings["hooks"].(map[string]any); ok {
		if hooks["SessionStart"] = rest; rest == nil {
			delete(hooks, "SessionStart")
		}
	}
	return settings
}

// The link's folder counts only for the instance it was made for.
func TestPreparedHookNiwa_LaterInstanceOfTheSameName(t *testing.T) {
	root := canonicalTempDir(t)
	dir := filepath.Join(root, "ws+a")
	created := time.Now()
	if err := MarkProvisioning(dir, created); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteHookNiwa(root, "ws+a", "/opt/niwa", created); err != nil {
		t.Fatal(err)
	}
	if got, err := PreparedHookNiwa(dir); err != nil || got != HookNiwaLink(root, "ws+a") {
		t.Errorf("PreparedHookNiwa = %q, %v; want the link", got, err)
	}
	if err := MarkProvisioning(dir, created.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, err := PreparedHookNiwa(dir); err != nil || got != "" {
		t.Errorf("PreparedHookNiwa of a later instance = %q, %v; want none", got, err)
	}
	if _, err := WriteHookNiwa(root, "../elsewhere", "/opt/niwa", created); err == nil {
		t.Error("WriteHookNiwa took a name that leads out of its folder")
	}
}

// An instance no program prepared isn't stopped by what else is wrong with the
// launch store.
func TestPreparedHookNiwa_NoFolder(t *testing.T) {
	for name, make := range map[string]func(root string) error{
		"no store":     func(string) error { return nil },
		"a file":       func(root string) error { return os.WriteFile(LaunchDir(root), nil, 0o600) },
		"a broken one": func(root string) error { return os.Symlink(filepath.Join(root, "nowhere"), LaunchDir(root)) },
		"another instance's folder": func(root string) error {
			_, err := WriteHookNiwa(root, "ws+b", "/opt/niwa", time.Now())
			return err
		},
	} {
		root := t.TempDir()
		if err := make(root); err != nil {
			t.Fatal(err)
		}
		if got, err := hookNiwaToKeep(filepath.Join(root, "ws+a")); err != nil || got != "" {
			t.Errorf("%s: %q, %v; want none", name, got, err)
		}
	}
}

// A repository may commit its own .claude folder, so having one doesn't say that
// a worktree has niwa's hooks.
func TestWorktreeHookNiwa_ACommittedFolderHasNoHooks(t *testing.T) {
	root, worktree := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(LaunchDir(root), HookNiwaDirName, "ws+a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(worktree, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".claude", "settings.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := worktreeHookNiwa(filepath.Join(root, "ws+a"), worktree); err == nil || !strings.Contains(err.Error(), worktree+" has none of niwa's hooks") {
		t.Errorf("worktreeHookNiwa = %v, want it to say the worktree has no hooks", err)
	}
}

// A folder of the store that's a link is refused, and nothing is written
// through it.
func TestWriteHookNiwa_RefusesALink(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(LaunchDir(root), HookNiwaDirName)); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteHookNiwa(root, "ws+a", "/opt/niwa", time.Now()); !errors.Is(err, ErrLaunchStoreRefused) {
		t.Errorf("WriteHookNiwa through a link = %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("something was written through the link: %v", entries)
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

// A create whose folder or link can't be removed names it, and says why it
// failed. One where both can be removed names neither.
func TestCreateWith_NamesWhatItLeft(t *testing.T) {
	for _, left := range []string{"folder", "link", ""} {
		t.Run("left="+left, func(t *testing.T) {
			f := newTrustFixture(t)
			if err := os.RemoveAll(f.instanceRoot); err != nil {
				t.Fatal(err)
			}
			link := HookNiwaLink(f.workspaceRoot, "posture-ws")
			calls := 0
			_, err := createAfresh(t, f, CreateOptions{NiwaPath: "/opt/niwa", RemoveOnFailure: true, PendingMarker: func(root string) error {
				if calls++; calls == 1 {
					return nil
				}
				// The last thing of the create, so the folder and the link are there.
				closed := map[string]string{"folder": filepath.Join(root, "closed"), "link": filepath.Dir(link)}[left]
				if closed != "" {
					if err := errors.Join(os.MkdirAll(filepath.Join(closed, "inside"), 0o700), os.Chmod(closed, 0o500)); err != nil {
						return err
					}
					t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
				}
				return context.Canceled
			}})
			var over *LeftoverError
			if !errors.Is(err, context.Canceled) || errors.As(err, &over) != (left != "") {
				t.Fatalf("the create gave %v", err)
			}
			if want := map[string]string{"folder": f.instanceRoot, "link": link}[left]; over != nil && (over.What != left || over.Path != want) {
				t.Errorf("it names the %s %s, want the %s %s", over.What, over.Path, left, want)
			}
			if _, err := os.Lstat(f.instanceRoot); os.IsNotExist(err) == (left == "folder") {
				t.Errorf("looking for the folder gave %v", err)
			}
		})
	}
}

// With RemoveOnFailure neither a failed state save nor a failed delivery
// outside the instance leaves a folder, a link or a Claude Code trust entry.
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
				_, err := createAfresh(t, f, CreateOptions{NiwaPath: "/opt/niwa", PendingMarker: marker, RemoveOnFailure: remove})
				if err == nil || (marker != nil) != strings.Contains(err.Error(), "niwa plugin") {
					t.Fatalf("the create gave %v", err)
				}
				_, dirErr := os.Lstat(f.instanceRoot)
				_, linkErr := os.Lstat(HookNiwaLink(f.workspaceRoot, "posture-ws"))
				// Every create removes a folder it made when the state save
				// fails; a failed delivery leaves it without the option.
				if gone := os.IsNotExist(dirErr); gone != (remove || marker == nil) {
					t.Errorf("RemoveOnFailure %v: the folder is gone: %v", remove, gone)
				}
				if gone := os.IsNotExist(linkErr); gone != remove {
					t.Errorf("RemoveOnFailure %v: the link is gone: %v", remove, gone)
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
	if err := os.WriteFile(filepath.Join(dir, "01-run.sh"), []byte("#!/bin/sh\necho planted-output\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := NewCollectingReporter()
	res := runSetupScripts(childoutput.Apart(context.Background()), repo, "scripts/setup", r, nil)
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
	}

	out := &syncBuffer{}
	RunSetupScripts(repo, "scripts/setup", NewReporterWithTTY(out, false), nil)
	if !strings.Contains(out.String(), "planted-output") {
		t.Errorf("without the mark the script's output isn't printed:\n%s", out.String())
	}
}

// What git says about a clone it couldn't make is in the message of a marked
// run's error nowhere, and still decides whether niwa tries again.
func TestCloneWith_OutputApart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "planted-name")
	clone := func(ctx context.Context) error {
		_, err := (&Cloner{}).CloneWith(ctx, "file://"+missing, filepath.Join(t.TempDir(), "x"), CloneOptions{}, NewCollectingReporter())
		return err
	}
	today := clone(context.Background())
	apart := clone(childoutput.Apart(context.Background()))
	if today == nil || apart == nil {
		t.Fatalf("clones of nothing: %v, %v", today, apart)
	}
	if !strings.Contains(today.Error(), "fatal:") || strings.Contains(apart.Error(), "fatal:") {
		t.Errorf("messages: today %q, apart %q", today, apart)
	}
	var f *childoutput.Failure
	if !errors.As(apart, &f) || !strings.Contains(f.Output(), "fatal:") || f.ExitStatus != 128 {
		t.Errorf("the failure is %v", f)
	}
	if isPermanentCloneError(today) != isPermanentCloneError(apart) || !isPermanentCloneError(apart) {
		t.Errorf("permanent: today %v, apart %v, want both", isPermanentCloneError(today), isPermanentCloneError(apart))
	}
	r1, _ := classifyCloneFailure(today)
	r2, _ := classifyCloneFailure(apart)
	if r1 != r2 {
		t.Errorf("reasons: today %q, apart %q", r1, r2)
	}
}
