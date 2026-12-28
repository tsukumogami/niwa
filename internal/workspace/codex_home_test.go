package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
)

// These tests pin how the Codex trust writer and the MCP-name reader treat
// CODEX_HOME: unset (resolve under home), absolute (honored), and set to
// something that isn't absolute (refused with a reason, nothing read, written
// or removed). Each runs with CLAUDE_CONFIG_DIR both set and unset, since the
// Claude side of the same apply reads that one and neither may leak into the
// other.

// claudeConfigDirStates runs fn once with CLAUDE_CONFIG_DIR set to a scratch
// directory and once with it unset.
func claudeConfigDirStates(t *testing.T, fn func(t *testing.T)) {
	t.Helper()
	t.Run("CLAUDE_CONFIG_DIR set", func(t *testing.T) {
		t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
		fn(t)
	})
	t.Run("CLAUDE_CONFIG_DIR unset", func(t *testing.T) {
		unsetForTest(t, "CLAUDE_CONFIG_DIR")
		fn(t)
	})
}

// unsetForTest unsets name for the rest of the test; t.Setenv registers the
// restore of whatever the process had before.
func unsetForTest(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unsetting %s: %v", name, err)
	}
}

// snapshotTree records every path under root: "dir" for a directory, the
// contents for a file. Comparing two snapshots shows any file or directory
// created, removed or rewritten.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			snap[rel] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snap[rel] = "file:" + string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return snap
}

func assertTreeUnchanged(t *testing.T, what, root string, before map[string]string) {
	t.Helper()
	after := snapshotTree(t, root)
	for path, was := range before {
		now, ok := after[path]
		switch {
		case !ok:
			t.Errorf("%s: %s was removed", what, path)
		case now != was:
			t.Errorf("%s: %s was rewritten", what, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s: %s was created", what, path)
		}
	}
}

// trustEntryBytes returns the config bytes the writer produces for one fresh
// key, so a test can plant exactly what niwa would have written.
func trustEntryBytes(t *testing.T, repoDir string) string {
	t.Helper()
	unsetForTest(t, codexHomeEnv)
	home := t.TempDir()
	if _, err := EnsureCodexTrust(t.Context(), CodexTrustRequest{DeveloperHome: home, RepoRoots: []string{repoDir}}); err != nil {
		t.Fatalf("EnsureCodexTrust: %v", err)
	}
	return readTrustConfig(t, filepath.Join(home, ".codex", "config.toml"))
}

func warningsNaming(warnings []string, words ...string) bool {
	for _, w := range warnings {
		all := true
		for _, word := range words {
			if !strings.Contains(w, word) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// TestCodexTrustRefusesANonAbsoluteCodexHome is the issue's case: a relative
// or "~"-prefixed CODEX_HOME would resolve against niwa's working directory.
// Trust setup and trust removal both run with the working directory set to a
// scratch directory, and that directory -- along with the developer's home,
// where the lock would go -- must come out exactly as it went in, with the
// reason printed and the record carried forward.
func TestCodexTrustRefusesANonAbsoluteCodexHome(t *testing.T) {
	for _, value := range []string{"codex-home", "./codex", "~/.codex"} {
		t.Run(value, func(t *testing.T) {
			claudeConfigDirStates(t, func(t *testing.T) {
				repoDir, repoKey := trustRepo(t, t.TempDir(), "alpha")
				planted := trustEntryBytes(t, repoDir)

				t.Run("setup", func(t *testing.T) {
					cwd := t.TempDir()
					home := t.TempDir()
					t.Chdir(cwd)
					t.Setenv(codexHomeEnv, value)
					cwdBefore, homeBefore := snapshotTree(t, cwd), snapshotTree(t, home)

					res, err := EnsureCodexTrust(t.Context(), CodexTrustRequest{DeveloperHome: home, RepoRoots: []string{repoDir}})
					if err != nil {
						t.Fatalf("EnsureCodexTrust failed instead of skipping: %v", err)
					}
					assertTreeUnchanged(t, "working directory", cwd, cwdBefore)
					assertTreeUnchanged(t, "home", home, homeBefore)
					if len(res.Added) != 0 || len(res.Recorded) != 0 {
						t.Errorf("added %v, recorded %v; a refused CODEX_HOME writes and records nothing", res.Added, res.Recorded)
					}
					if !warningsNaming(res.Warnings, "CODEX_HOME is set to a path that isn't absolute") || warningsNaming(res.Warnings, value) {
						t.Errorf("want a reason naming CODEX_HOME without its value: %q", res.Warnings)
					}
				})

				t.Run("removal", func(t *testing.T) {
					cwd := t.TempDir()
					home := t.TempDir()
					// Plant the entry niwa recorded writing at the path the
					// relative value would name, so a removal that resolved it
					// would have something to take out.
					target := filepath.Join(cwd, value, "config.toml")
					if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(target, []byte(planted), 0o600); err != nil {
						t.Fatal(err)
					}
					t.Chdir(cwd)
					t.Setenv(codexHomeEnv, value)
					cwdBefore, homeBefore := snapshotTree(t, cwd), snapshotTree(t, home)

					res, err := EnsureCodexTrust(t.Context(), CodexTrustRequest{
						DeveloperHome: home,
						Recorded:      []string{repoKey},
						Conflicted:    []string{repoDir},
					})
					if err != nil {
						t.Fatalf("EnsureCodexTrust failed instead of skipping: %v", err)
					}
					assertTreeUnchanged(t, "working directory", cwd, cwdBefore)
					assertTreeUnchanged(t, "home", home, homeBefore)
					if len(res.Removed) != 0 {
						t.Errorf("removed %v under a refused CODEX_HOME", res.Removed)
					}
					if len(res.Recorded) != 1 || res.Recorded[0] != repoKey {
						t.Errorf("record = %v, want [%s] carried forward for a later apply to retract", res.Recorded, repoKey)
					}
					if !warningsNaming(res.Warnings, "CODEX_HOME is set to a path that isn't absolute") || warningsNaming(res.Warnings, value) {
						t.Errorf("want a reason naming CODEX_HOME without its value: %q", res.Warnings)
					}
				})
			})
		})
	}
}

// TestCodexTrustUnderUnsetAndAbsoluteCodexHome covers the cases that resolve:
// unset falls back to .codex under home, absolute is honored. Setup writes the
// entry and removal takes it out again, with nothing landing in the working
// directory. Unset with no home resolves nothing, and says so.
func TestCodexTrustUnderUnsetAndAbsoluteCodexHome(t *testing.T) {
	claudeConfigDirStates(t, func(t *testing.T) {
		cases := []struct {
			name   string
			env    func(t *testing.T) (configPath string)
			noHome bool
		}{
			{name: "unset", env: func(t *testing.T) string {
				unsetForTest(t, codexHomeEnv)
				return ""
			}},
			{name: "absolute", env: func(t *testing.T) string {
				dir := filepath.Join(t.TempDir(), "codex")
				t.Setenv(codexHomeEnv, dir)
				return filepath.Join(dir, "config.toml")
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cwd := t.TempDir()
				t.Chdir(cwd)
				home := t.TempDir()
				configPath := tc.env(t)
				if configPath == "" {
					configPath = filepath.Join(home, ".codex", "config.toml")
				}
				repoDir, repoKey := trustRepo(t, t.TempDir(), "alpha")
				cwdBefore := snapshotTree(t, cwd)

				res, err := EnsureCodexTrust(t.Context(), CodexTrustRequest{DeveloperHome: home, RepoRoots: []string{repoDir}})
				if err != nil {
					t.Fatalf("setup: %v", err)
				}
				if warningsNaming(res.Warnings, "CODEX_HOME") {
					t.Errorf("setup reported a CODEX_HOME problem: %q", res.Warnings)
				}
				if countTrustBlocks(readTrustConfig(t, configPath), repoKey) != 1 {
					t.Fatalf("setup wrote no entry at %s", configPath)
				}

				res, err = EnsureCodexTrust(t.Context(), CodexTrustRequest{
					DeveloperHome: home,
					Recorded:      res.Recorded,
					Conflicted:    []string{repoDir},
				})
				if err != nil {
					t.Fatalf("removal: %v", err)
				}
				if len(res.Removed) != 1 || countTrustBlocks(readTrustConfig(t, configPath), repoKey) != 0 {
					t.Errorf("removal removed %v and left the entry in %s", res.Removed, configPath)
				}
				assertTreeUnchanged(t, "working directory", cwd, cwdBefore)
			})
		}

		t.Run("unset with no home", func(t *testing.T) {
			cwd := t.TempDir()
			t.Chdir(cwd)
			unsetForTest(t, codexHomeEnv)
			repoDir, _ := trustRepo(t, t.TempDir(), "alpha")
			cwdBefore := snapshotTree(t, cwd)

			res, err := EnsureCodexTrust(t.Context(), CodexTrustRequest{RepoRoots: []string{repoDir}})
			if err != nil {
				t.Fatalf("EnsureCodexTrust failed instead of skipping: %v", err)
			}
			if len(res.Added) != 0 {
				t.Errorf("added %v with no home to resolve under", res.Added)
			}
			if !warningsNaming(res.Warnings, "CODEX_HOME", "no home directory") {
				t.Errorf("no reason naming CODEX_HOME was printed: %q", res.Warnings)
			}
			assertTreeUnchanged(t, "working directory", cwd, cwdBefore)
		})
	})
}

// TestDeclaredMCPNamesUnderCodexHome is the read side: the collision check
// reads the file CODEX_HOME names when it is absolute, the one under home when
// it is unset, and nothing -- with a reason naming the variable -- when it is
// set to something that isn't absolute, even though a file sits at the path
// the value would name relative to the working directory.
func TestDeclaredMCPNamesUnderCodexHome(t *testing.T) {
	spec := agentplan.For(agent.AgentCodex).MCPCollisionSpec()
	writeNames := func(t *testing.T, dir, name string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := "[mcp_servers." + name + "]\ncommand = \"mine\"\n"
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	claudeConfigDirStates(t, func(t *testing.T) {
		t.Run("unset reads under home", func(t *testing.T) {
			unsetForTest(t, codexHomeEnv)
			home := t.TempDir()
			writeNames(t, filepath.Join(home, ".codex"), "from-home")
			names, warning := ReadDeclaredMCPNames(t.Context(), home, spec)
			if warning != "" || len(names) != 1 || names[0] != "from-home" {
				t.Errorf("names = %v, warning = %q; want [from-home]", names, warning)
			}
		})

		t.Run("absolute is honored", func(t *testing.T) {
			home := t.TempDir()
			writeNames(t, filepath.Join(home, ".codex"), "from-home")
			override := t.TempDir()
			writeNames(t, override, "from-override")
			t.Setenv(codexHomeEnv, override)
			names, warning := ReadDeclaredMCPNames(t.Context(), home, spec)
			if warning != "" || len(names) != 1 || names[0] != "from-override" {
				t.Errorf("names = %v, warning = %q; want [from-override]", names, warning)
			}
		})

		for _, value := range []string{"codex-home", "~/.codex"} {
			t.Run("refused "+value, func(t *testing.T) {
				home := t.TempDir()
				writeNames(t, filepath.Join(home, ".codex"), "from-home")
				cwd := t.TempDir()
				writeNames(t, filepath.Join(cwd, value), "from-working-directory")
				t.Chdir(cwd)
				t.Setenv(codexHomeEnv, value)

				names, warning := ReadDeclaredMCPNames(t.Context(), home, spec)
				if len(names) != 0 {
					t.Errorf("names = %v; a refused CODEX_HOME reads neither the working directory nor home", names)
				}
				if !strings.Contains(warning, "CODEX_HOME is set to a path that isn't absolute") || strings.Contains(warning, value) {
					t.Errorf("want the skip reported with the variable and without its value: %q", warning)
				}
			})
		}

		t.Run("unset with no home reads nothing quietly", func(t *testing.T) {
			unsetForTest(t, codexHomeEnv)
			cwd := t.TempDir()
			writeNames(t, filepath.Join(cwd, ".codex"), "from-working-directory")
			t.Chdir(cwd)
			names, warning := ReadDeclaredMCPNames(t.Context(), "", spec)
			if len(names) != 0 || warning != "" {
				t.Errorf("names = %v, warning = %q; an unwired caller reads and reports nothing", names, warning)
			}
		})
	})
}
