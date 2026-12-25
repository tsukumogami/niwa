package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	repoSettingsRel = "public/app/.claude/settings.local.json"
	repoSettingsDoc = `{"env":{"NIWA_BIN":"/usr/bin/niwa","ANTHROPIC_API_KEY":"value-model-1","DEPLOY_KEY":"value-other-2"},"includeGitInstructions":false}`
)

// repoSettingsInstance is an instance with one repository, public/app, that
// has a first commit.
func repoSettingsInstance(t *testing.T) (inst, repo string) {
	t.Helper()
	inst = resolvedTempDir(t)
	repo = filepath.Join(inst, "public", "app")
	mkdirs(t, repo)
	gitIn(t, repo, false, "init", "-q")
	commitAll(t, repo, "readme.md", "x")
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	return inst, repo
}

// commitAll writes content at rel in repo and commits it.
func commitAll(t *testing.T, repo, rel, content string) {
	t.Helper()
	putAt(t, filepath.Join(repo, rel), content)
	gitIn(t, repo, false, "add", "-f", rel)
	gitIn(t, repo, false, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "add "+rel)
}

func putAt(t *testing.T, path, content string) {
	t.Helper()
	mkdirs(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// putManaged writes a settings file the way niwa apply does: with its record.
func putManaged(t *testing.T, inst, rel, content string) string {
	t.Helper()
	path := filepath.Join(inst, rel)
	putAt(t, path, content)
	if err := workspace.RecordManagedFile(inst, path, nil, false, []byte(content)); err != nil {
		t.Fatal(err)
	}
	return path
}

// A settings file niwa wrote in a repository keeps NIWA_BIN and nothing else
// in its env, the model credential included, and stays niwa's own. The
// instance root's keeps the model credential, which the session runs on.
func TestWithholdReviewSecrets_NiwasOwnFile(t *testing.T) {
	inst, _ := repoSettingsInstance(t)
	path := putManaged(t, inst, repoSettingsRel, repoSettingsDoc)
	putAt(t, filepath.Join(inst, ".claude", "settings.json"), `{"env":{"ANTHROPIC_API_KEY":"value-model-1"}}`)

	removed, err := WithholdReviewSecrets(inst)
	if err != nil {
		t.Fatal(err)
	}
	// The session keeps the model credential, so it isn't reported.
	if strings.Join(removed, ",") != "DEPLOY_KEY" {
		t.Errorf("removed = %v, want DEPLOY_KEY alone", removed)
	}
	got := fileText(t, path)
	for _, gone := range []string{"ANTHROPIC_API_KEY", "DEPLOY_KEY", "value-"} {
		if strings.Contains(got, gone) {
			t.Errorf("the repository's file still holds %s: %s", gone, got)
		}
	}
	for _, kept := range []string{"/usr/bin/niwa", "includeGitInstructions"} {
		if !strings.Contains(got, kept) {
			t.Errorf("the repository's file lost %s: %s", kept, got)
		}
	}
	if hits := filesHolding(t, inst, "value-"); strings.Join(hits, ",") != ".claude/settings.json" {
		t.Errorf("a value is in %v, want the root's settings file alone", hits)
	}
	if ok, err := workspace.HoldsManagedBytes(inst, path, []byte(got)); err != nil || !ok {
		t.Errorf("the rewritten file isn't niwa's own any more (%v)", err)
	}
	if err := CheckReviewSecrets(inst); err != nil {
		t.Errorf("the check after the stage: %v", err)
	}
}

// A committed settings file is the repository's content: it stays byte for
// byte the same and is no reason to refuse, whatever it holds. The same file
// in the pull request's clone is left alone too, committed or not.
func TestWithholdReviewSecrets_CommittedFileAndClone(t *testing.T) {
	for name, content := range map[string]string{"an env": repoSettingsDoc, "not JSON": "{ // a comment\n"} {
		t.Run(name, func(t *testing.T) {
			inst, repo := repoSettingsInstance(t)
			commitAll(t, repo, ".claude/settings.json", content)
			clone := filepath.Join(inst, DefaultCloneRelDir)
			mkdirs(t, clone)
			gitIn(t, clone, false, "init", "-q")
			commitAll(t, clone, ".claude/settings.json", content)
			putAt(t, filepath.Join(clone, "sub", ".claude", "settings.json"), content)

			removed, err := WithholdReviewSecrets(inst)
			if err != nil || len(removed) != 0 {
				t.Fatalf("WithholdReviewSecrets = %v, %v", removed, err)
			}
			if err := CheckReviewSecrets(inst); err != nil {
				t.Errorf("CheckReviewSecrets: %v", err)
			}
			for _, dir := range []string{repo, clone, filepath.Join(clone, "sub")} {
				if got := fileText(t, filepath.Join(dir, ".claude", "settings.json")); got != content {
					t.Errorf("the file in %s changed to %s", dir, got)
				}
			}
		})
	}
}

// Whether a file is committed is read without running a program the clone's
// configuration names.
func TestWithholdReviewSecrets_RunsNothingFromTheClone(t *testing.T) {
	inst, repo := repoSettingsInstance(t)
	commitAll(t, repo, ".claude/settings.json", repoSettingsDoc)
	ran := filepath.Join(inst, "ran")
	script := filepath.Join(inst, "run.sh")
	putAt(t, script, "#!/bin/sh\necho x >> '"+ran+"'\n")
	if err := os.Chmod(script, 0o700); err != nil {
		t.Fatal(err)
	}
	putAt(t, filepath.Join(repo, ".gitattributes"), "*.json filter=odd diff=odd\n")
	for _, key := range []string{"core.fsmonitor", "core.pager", "core.sshCommand", "filter.odd.clean", "filter.odd.smudge", "filter.odd.process", "diff.odd.textconv", "diff.external"} {
		gitIn(t, repo, false, "config", key, script)
	}
	if _, err := WithholdReviewSecrets(inst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a program the clone's configuration names ran")
	}
}

// Any other settings file with an env entry stops the stage, and so does one
// that can't be read as settings or can't be written. The refusal names the
// file and the entry, says what to do and never gives a value.
func TestWithholdReviewSecrets_Refuses(t *testing.T) {
	cases := []struct {
		name string
		put  func(t *testing.T, inst, repo string) string
		want []string
	}{
		{"a file niwa has no record of", func(t *testing.T, inst, _ string) string {
			path := filepath.Join(inst, repoSettingsRel)
			putAt(t, path, repoSettingsDoc)
			return path
		}, []string{repoSettingsRel, "ANTHROPIC_API_KEY, DEPLOY_KEY", "setup script", "stage again"}},
		{"niwa's file changed since", func(t *testing.T, inst, _ string) string {
			path := putManaged(t, inst, repoSettingsRel, `{}`)
			putAt(t, path, repoSettingsDoc)
			return path
		}, []string{repoSettingsRel, "DEPLOY_KEY", "setup script"}},
		{"a committed file changed since", func(t *testing.T, inst, repo string) string {
			commitAll(t, repo, ".claude/settings.local.json", `{}`)
			path := filepath.Join(inst, repoSettingsRel)
			putAt(t, path, repoSettingsDoc)
			return path
		}, []string{repoSettingsRel, "DEPLOY_KEY", "setup script"}},
		{"a file added but not committed", func(t *testing.T, inst, repo string) string {
			path := filepath.Join(inst, repoSettingsRel)
			putAt(t, path, repoSettingsDoc)
			gitIn(t, repo, false, "add", "-f", ".claude/settings.local.json")
			return path
		}, []string{repoSettingsRel, "DEPLOY_KEY"}},
		{"another file at the instance root", func(t *testing.T, inst, _ string) string {
			path := filepath.Join(inst, ".claude", "settings.local.json")
			putAt(t, path, repoSettingsDoc)
			return path
		}, []string{".claude/settings.local.json", "ANTHROPIC_API_KEY"}},
		{"a file committed in a repository around the instance", func(t *testing.T, inst, _ string) string {
			gitIn(t, inst, false, "init", "-q")
			commitAll(t, inst, ".claude/settings.local.json", repoSettingsDoc)
			return filepath.Join(inst, ".claude", "settings.local.json")
		}, []string{".claude/settings.local.json", "DEPLOY_KEY"}},
		{"a file a setup script wrote at the root", func(t *testing.T, inst, _ string) string {
			path := filepath.Join(inst, ".claude", "settings.local.json")
			putAt(t, path, repoSettingsDoc)
			if err := workspace.RecordProvisionedFiles(inst); err != nil {
				t.Fatal(err)
			}
			return path
		}, []string{".claude/settings.local.json", "DEPLOY_KEY", "setup script"}},
		{"a file that doesn't parse", func(t *testing.T, inst, _ string) string {
			return putManaged(t, inst, repoSettingsRel, repoSettingsDoc+"}")
		}, []string{repoSettingsRel, "parse"}},
		{"an env that isn't an object", func(t *testing.T, inst, _ string) string {
			return putManaged(t, inst, repoSettingsRel, `{"env":"value-odd-3"}`)
		}, []string{repoSettingsRel, "env"}},
		{"a file that can't be written", func(t *testing.T, inst, _ string) string {
			if os.Getuid() == 0 {
				t.Skip("root writes any file")
			}
			path := putManaged(t, inst, repoSettingsRel, repoSettingsDoc)
			if err := os.Chmod(path, 0o400); err != nil {
				t.Fatal(err)
			}
			return path
		}, []string{repoSettingsRel, "writing"}},
		{"a file that can't be read", func(t *testing.T, inst, _ string) string {
			if os.Getuid() == 0 {
				t.Skip("root reads any file")
			}
			path := putManaged(t, inst, repoSettingsRel, repoSettingsDoc)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
			return ""
		}, []string{repoSettingsRel, "reading"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inst, repo := repoSettingsInstance(t)
			path := c.put(t, inst, repo)
			before := ""
			if path != "" {
				before = fileText(t, path)
			}
			_, err := WithholdReviewSecrets(inst)
			if err == nil {
				t.Fatal("the stage went on")
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal lacks %q: %v", want, err)
				}
			}
			if strings.Contains(err.Error(), "value-") {
				t.Errorf("the refusal gives a value: %v", err)
			}
			if path != "" && fileText(t, path) != before {
				t.Error("a refused file was changed")
			}
		})
	}
}

// A wake refuses when the model credential is back in a repository's file,
// as niwa apply writes it, and passes over the root's.
func TestCheckReviewSecrets_ModelCredentialBack(t *testing.T) {
	inst, _ := repoSettingsInstance(t)
	putAt(t, filepath.Join(inst, ".claude", "settings.json"), `{"env":{"ANTHROPIC_API_KEY":"value-model-1"}}`)
	if err := CheckReviewSecrets(inst); err != nil {
		t.Fatalf("the root's model credential is refused: %v", err)
	}
	putManaged(t, inst, repoSettingsRel, `{"env":{"ANTHROPIC_API_KEY":"value-model-1"}}`)
	err := CheckReviewSecrets(inst)
	if err == nil || !strings.Contains(err.Error(), repoSettingsRel) || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("err = %v, want a refusal naming the file and the entry", err)
	}
	if strings.Contains(err.Error(), "value-") {
		t.Errorf("the refusal gives a value: %v", err)
	}
	putAt(t, filepath.Join(inst, repoSettingsRel), `{"env":["value-odd-3"]}`)
	if err := CheckReviewSecrets(inst); err == nil || strings.Contains(err.Error(), "value-") {
		t.Errorf("an env that isn't an object: err = %v", err)
	}
}

// Once the stage has been through the files, a search at a repository's root
// goes through, whether its settings file is niwa's or committed. The instance
// root's own is never read, and a folder that holds it is searched only while
// it holds no env entry but NIWA_BIN and can be read as settings.
func TestGuardReadSettingsFiles(t *testing.T) {
	f := newReadGuardFixture(t)
	clone := filepath.Join(f.inst, DefaultCloneRelDir)
	f.places.Search = clone
	niwas, committed := filepath.Join(f.inst, "public", "app"), filepath.Join(f.inst, "public", "lib")
	putAt(t, filepath.Join(niwas, ".claude", "settings.local.json"), `{"env":{"NIWA_BIN":"/n"}}`)
	putAt(t, filepath.Join(committed, ".claude", "settings.json"), repoSettingsDoc)
	root := filepath.Join(f.inst, ".claude", "settings.json")
	for _, c := range []struct {
		name, content string
		search        int
	}{
		{"no file", "", 0},
		{"no env", `{"hooks":{}}`, 0},
		{"an empty env", `{"env":{}}`, 0},
		{"NIWA_BIN alone", `{"env":{"NIWA_BIN":"/n"}}`, 0},
		{"the model credential", `{"env":{"ANTHROPIC_API_KEY":"value-model-1"}}`, 2},
		{"any other entry", `{"env":{"NIWA_BIN":"/n","PLAIN":"value-other-2"}}`, 2},
		{"an env that isn't an object", `{"env":"value-odd-3"}`, 2},
		{"not JSON", `{"env":`, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			_ = os.Remove(root)
			if c.content != "" {
				putAt(t, root, c.content)
			}
			for _, path := range []string{f.inst, filepath.Dir(root), ""} {
				if path == filepath.Dir(root) && c.content == "" {
					continue
				}
				input := map[string]any{"pattern": "k"}
				if path != "" {
					input["path"] = path
				}
				code, stderr := f.call(t, "Grep", input)
				if code != c.search {
					t.Errorf("Grep of %q = %d, want %d\n%s", path, code, c.search, stderr)
				}
				if code == 2 && (!strings.Contains(stderr, clone) || strings.Contains(stderr, "value-")) {
					t.Errorf("the refusal must name %s and give no value: %s", clone, stderr)
				}
			}
			for _, repo := range []string{niwas, committed} {
				if code, stderr := f.call(t, "Grep", map[string]any{"pattern": "k", "path": repo}); code != 0 {
					t.Errorf("Grep of %s = %d\n%s", repo, code, stderr)
				}
			}
			for tool, input := range map[string]map[string]any{
				"Read": {"file_path": root},
				"Grep": {"pattern": "k", "path": root},
			} {
				if code, _ := f.call(t, tool, input); code != 2 {
					t.Errorf("%s of the root's settings file = %d, want 2", tool, code)
				}
			}
		})
	}
	t.Run("it can't be read", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root reads any file")
		}
		putAt(t, root, `{}`)
		if err := os.Chmod(root, 0); err != nil {
			t.Fatal(err)
		}
		if code, _ := f.call(t, "Grep", map[string]any{"pattern": "k", "path": f.inst}); code != 2 {
			t.Errorf("Grep = %d, want 2", code)
		}
	})
}
