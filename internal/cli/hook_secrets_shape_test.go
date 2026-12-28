package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/gitexclude"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// publishedNames are the secrets of the published config that a machine may
// have no value for.
var publishedNames = []string{"GH_TOKEN", "JEV_API_KEY", "KOTO_SESSION_CLOUD_ACCESS_KEY", "KOTO_SESSION_CLOUD_SECRET_KEY"}

// publishedMachine is a machine set up for a published workspace config, with
// its overlay fetched and a personal config registered. No file gives one of
// publishedNames a value.
type publishedMachine struct {
	*cleanupFixture
	overlay, personal, machine string
	// names is where the removal command lists the names of its environment.
	names string
}

func newPublishedMachine(t *testing.T) *publishedMachine {
	t.Helper()
	const source = "https://github.com/myorg/dot-niwa.git"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := &publishedMachine{cleanupFixture: newCleanupFixture(t)}
	m.seed(t, tgtAlpha)

	data, err := os.ReadFile(filepath.Join("testdata", "optional_secrets", "workspace.toml"))
	if err != nil {
		t.Fatal(err)
	}
	command, names := namesGate(t, "")
	m.names = names
	start := strings.Index(string(data), "\n[session.before_remove]\n")
	if start < 0 {
		t.Fatal("the published config has no [session.before_remove]")
	}
	head, tail := string(data[:start]), string(data[start:])
	tail = replaceFirst(t, tail, `(?ms)^command = ('''.*?'''|"true")\n`, command)
	tail = replaceFirst(t, tail, `(?m)^secrets = \[.*\]$`, `optional_secrets = ["`+strings.Join(publishedNames, `", "`)+`"]`)
	probeWriteFile(t, filepath.Join(m.root, config.ConfigDir, config.ConfigFile), head+tail)
	probeWriteFile(t, filepath.Join(m.root, config.ConfigDir, "env", "workspace.env"), "# KEY=value lines for every repo\nLOG_LEVEL=info\n")
	recordFetchedFrom(t, m.root, source)

	name := regexp.MustCompile(`(?m)^name = "(.*)"$`).FindStringSubmatch(head)[1]
	probeRegistry(t, strings.TrimSuffix(probeEntry(name, m.root), "\n")+
		fmt.Sprintf("source_url = %q\n\n[global_config]\nrepo = \"someone/niwa-config\"\n\n[env.vars]\nPAGER_NAME = \"less\"\n", source))
	if m.machine, err = config.GlobalConfigPath(); err != nil {
		t.Fatal(err)
	}
	if m.personal, err = config.GlobalConfigDir(); err != nil {
		t.Fatal(err)
	}
	probeWriteFile(t, filepath.Join(m.personal, workspace.GlobalConfigOverrideFile), "[global.env.vars]\nEDITOR_NAME = \"vi\"\n")
	if m.overlay, err = config.OverlayDir("myorg/dot-niwa-overlay"); err != nil {
		t.Fatal(err)
	}
	probeWriteFile(t, filepath.Join(m.overlay, config.OverlayConfigFile), "# GH_TOKEN comes from each person's own config.\n[env.vars]\nREGION_NAME = \"x\"\n")
	recordSource(t, m.overlay, "https://github.com/myorg/dot-niwa-overlay.git")
	return m
}

func replaceFirst(t *testing.T, text, pattern, with string) string {
	t.Helper()
	at := regexp.MustCompile(pattern).FindStringIndex(text)
	if at == nil {
		t.Fatalf("no %s in the published config", pattern)
	}
	return text[:at[0]] + with + text[at[1]:]
}

// The names described, listed for the commands and passed on to Claude, as a
// published config has them, one of them in a comment of the overlay too, and given
// a value nowhere: a removal by hand goes
// through with nothing about them in the machine's own config.
func TestCleanupGoesThroughWhereNobodyGaveAValue(t *testing.T) {
	m := newPublishedMachine(t)
	out, errOut, err := m.run(t, tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("the session was kept: %v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(m.inst); !os.IsNotExist(err) {
		t.Errorf("the instance is still there (%v)", err)
	}
	for _, n := range commandEnvNames(t, m.names) {
		if slices.Contains(publishedNames, n) {
			t.Errorf("%s reached the command", n)
		}
	}
	if want := strings.Join(publishedNames, ", ") + " (" + string(workspace.CauseSecretNoValue) + ")"; !strings.Contains(errOut, want) {
		t.Errorf("the warning lacks %q:\n%s", want, errOut)
	}
}

// The same machine with one of the names given a value, in each of the places
// listed here: the session stays, and niwa names the place and not the value.
func TestCleanupKeepsWhereSomebodyGaveAValue(t *testing.T) {
	const (
		name  = "KOTO_SESSION_CLOUD_ACCESS_KEY"
		value = "fake-given-value"
		line  = name + " = \"" + value + "\"\n"
	)
	add := func(t *testing.T, path, text string) {
		t.Helper()
		old, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		probeWriteFile(t, path, string(old)+text)
	}
	inWorkspace := func(rel, text string) func(*testing.T, *publishedMachine) {
		return func(t *testing.T, m *publishedMachine) {
			add(t, filepath.Join(m.root, config.ConfigDir, rel), text)
		}
	}
	personal := func(text string) func(*testing.T, *publishedMachine) {
		return func(t *testing.T, m *publishedMachine) {
			add(t, filepath.Join(m.personal, workspace.GlobalConfigOverrideFile), text)
		}
	}
	overlay := func(text string) func(*testing.T, *publishedMachine) {
		return func(t *testing.T, m *publishedMachine) {
			add(t, filepath.Join(m.overlay, config.OverlayConfigFile), text)
		}
	}
	machine := func(text string) func(*testing.T, *publishedMachine) {
		return func(t *testing.T, m *publishedMachine) { add(t, m.machine, text) }
	}
	remove := func(path func(*publishedMachine) string, link bool) func(*testing.T, *publishedMachine) {
		return func(t *testing.T, m *publishedMachine) {
			if err := os.RemoveAll(path(m)); err != nil {
				t.Fatal(err)
			}
			if link {
				if err := os.Symlink("nowhere", path(m)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	personalFile := func(m *publishedMachine) string {
		return filepath.Join(m.personal, workspace.GlobalConfigOverrideFile)
	}
	const inEnvFile = "an env file: "
	for _, c := range []struct {
		name  string
		set   func(*testing.T, *publishedMachine)
		where string
	}{
		{"workspace.toml", inWorkspace(config.ConfigFile, "\n[repos.app.env.secrets]\n"+line), "the workspace config's workspace.toml, line "},
		{"workspace.toml, Claude's", inWorkspace(config.ConfigFile, "\n[repos.app.claude.env.vars]\n"+line), "the workspace config's workspace.toml, line "},
		{"workspace.env", inWorkspace("env/workspace.env", name+"="+value+"\n"), inEnvFile},
		{"workspace.env, exported", inWorkspace("env/workspace.env", "export "+name+"="+value+"\n"), inEnvFile},
		{"workspace.env, spaced", inWorkspace("env/workspace.env", name+" = "+value+"\n"), inEnvFile},
		{"a repo's env file", inWorkspace("env/repos/niwa.env", "\ufeff"+name+"="+value+"\n"), inEnvFile},
		{"overlay", overlay("\n[claude.env.secrets]\n" + line), "the workspace overlay's workspace-overlay.toml, line 6"},
		{"overlay, a reference in the wrong table", overlay("\n[env.secrets.optional]\n" + name + " = \"vault://team/x\"\n"), "the workspace overlay's workspace-overlay.toml, line 6"},
		{"personal config", personal(line), "the personal config's niwa.toml, line 3"},
		{"personal config, another workspace", personal("\n[workspaces.other.env.secrets]\n" + line), "the personal config's niwa.toml, line 5"},
		{"personal config, misspelled", personal("\n[global.env.secret]\n" + line), "the personal config's niwa.toml, line 5"},
		{"machine config", machine(line), "niwa's own config.toml, line "},
		// These can hold a value niwa can't see from here.
		{"personal config without its file", remove(personalFile, false), "the personal config"},
		{"personal config, a link to nothing", remove(personalFile, true), "the personal config"},
		{"env directory, a link to nothing", remove(func(m *publishedMachine) string {
			return filepath.Join(m.root, config.ConfigDir, "env", "repos")
		}, true), "env files could not be looked for"},
		{"no overlay copy", remove(func(m *publishedMachine) string { return m.overlay }, false), "no copy of a workspace overlay"},
		{"another repository's overlay", func(t *testing.T, m *publishedMachine) {
			recordSource(t, m.overlay, "https://git.example.com/myorg/dot-niwa-overlay.git")
		}, "is of another repository"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newPublishedMachine(t)
			c.set(t, m)
			out, errOut, err := m.run(t, tgtAlpha.sessionID)
			if err == nil {
				t.Fatalf("the session was removed:\n%s%s", out, errOut)
			}
			assertCleanupKeptAll(t, m.cleanupFixture, tgtAlpha)
			assertNotStarted(t, m.names)
			all := out + errOut + err.Error()
			if !strings.Contains(all, name) || !strings.Contains(all, c.where) {
				t.Errorf("niwa names neither the key nor %q:\n%s", c.where, all)
			}
			if strings.Contains(all, value) {
				t.Errorf("the value was printed:\n%s", all)
			}
		})
	}
}

// The workspace was set up with --skip-global or --no-overlay, and the state of
// its instance has neither, as when it was made before `niwa create` recorded
// them. An apply in the instance then reads the layer after all, so a value
// there keeps the session.
func TestCleanupLooksPastTheLayersAWorkspaceLeftOut(t *testing.T) {
	const (
		name  = "KOTO_SESSION_CLOUD_ACCESS_KEY"
		value = "fake-given-value"
		text  = "[env.secrets]\n" + name + " = \"" + value + "\"\n"
	)
	skipGlobal := &workspace.InstanceState{SkipGlobal: true}
	noOverlay := &workspace.InstanceState{NoOverlay: true}
	dropOverlay := func(t *testing.T, m *publishedMachine) {
		if err := os.RemoveAll(m.overlay); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		root *workspace.InstanceState
		set  func(*testing.T, *publishedMachine)
		// where is the place the reason names, "" when the session goes.
		where string
	}{
		{"skip-global, a value", skipGlobal, func(t *testing.T, m *publishedMachine) {
			probeWriteFile(t, filepath.Join(m.personal, workspace.GlobalConfigOverrideFile), strings.Replace(text, "[env", "[global.env", 1))
		}, "the personal config's niwa.toml, line 2"},
		{"skip-global, none", skipGlobal, func(*testing.T, *publishedMachine) {}, ""},
		{"no-overlay, a value", noOverlay, func(t *testing.T, m *publishedMachine) {
			probeWriteFile(t, filepath.Join(m.overlay, config.OverlayConfigFile), text)
		}, "the workspace overlay's workspace-overlay.toml, line 2"},
		{"no-overlay, none", noOverlay, func(*testing.T, *publishedMachine) {}, ""},
		{"no-overlay, no copy", noOverlay, dropOverlay, ""},
		{"no-overlay, the instance's copy gone", noOverlay, func(t *testing.T, m *publishedMachine) {
			dropOverlay(t, m)
			state, err := workspace.LoadState(m.inst)
			if err != nil {
				t.Fatal(err)
			}
			state.OverlayURL = "myorg/dot-niwa-overlay"
			if err := workspace.SaveState(m.inst, state); err != nil {
				t.Fatal(err)
			}
		}, "was applied with an overlay"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newPublishedMachine(t)
			if err := workspace.SaveState(m.root, c.root); err != nil {
				t.Fatal(err)
			}
			c.set(t, m)
			out, errOut, err := m.run(t, tgtAlpha.sessionID)
			if c.where == "" {
				if err != nil {
					t.Fatalf("the session was kept: %v\n%s%s", err, out, errOut)
				}
				return
			}
			if err == nil {
				t.Fatalf("the session was removed:\n%s%s", out, errOut)
			}
			assertCleanupKeptAll(t, m.cleanupFixture, tgtAlpha)
			assertNotStarted(t, m.names)
			all := out + errOut + err.Error()
			if !strings.Contains(all, name) || !strings.Contains(all, c.where) {
				t.Errorf("niwa names neither the key nor %q:\n%s", c.where, all)
			}
			if strings.Contains(all, value) {
				t.Errorf("the value was printed:\n%s", all)
			}
		})
	}
}

const givenName = "KOTO_SESSION_CLOUD_ACCESS_KEY"

// checkKept runs a removal and checks that it went through, for an empty where,
// or that it kept the session and named the key and where, never the value.
func (m *publishedMachine) checkKept(t *testing.T, where string) {
	t.Helper()
	out, errOut, err := m.run(t, tgtAlpha.sessionID)
	all := out + errOut
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, "fake-given-value") {
		t.Errorf("the value was printed:\n%s", all)
	}
	if where == "" {
		if err != nil {
			t.Fatalf("the session was kept:\n%s", all)
		}
		return
	}
	if err == nil {
		t.Fatalf("the session was removed:\n%s", all)
	}
	assertCleanupKeptAll(t, m.cleanupFixture, tgtAlpha)
	assertNotStarted(t, m.names)
	if !strings.Contains(all, where) {
		t.Errorf("niwa doesn't say %q:\n%s", where, all)
	}
}

// `niwa apply`, at the root or in an instance, registers the workspace under
// whatever configuration it runs with, which then doesn't make that configuration
// the workspace's own.
func TestCleanupUnderAnotherConfigHome(t *testing.T) {
	m := newPublishedMachine(t)
	probeWriteFile(t, filepath.Join(m.personal, workspace.GlobalConfigOverrideFile), "[global.env.secrets]\n"+givenName+" = \"fake-given-value\"\n")
	if err := workspace.SaveState(m.root, &workspace.InstanceState{NoOverlay: true}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(m.root, config.ConfigDir)
	path := filepath.Join(dir, config.ConfigFile)
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	name, err := removalpass.ResolveEffectiveWorkspaceName(m.root, loaded.Config)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateRegistry(path, dir, name); err != nil {
		t.Fatal(err)
	}
	m.checkKept(t, "doesn't name the source its config was fetched from")
}

// recordFile writes text to a file of an instance and records it as niwa's.
func recordFile(t *testing.T, inst, rel, text string) string {
	t.Helper()
	path := filepath.Join(inst, rel)
	probeWriteFile(t, path, text)
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := workspace.HashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	state.ManagedFiles = append(state.ManagedFiles, workspace.ManagedFile{Path: path, ContentHash: hash})
	if err := workspace.SaveState(inst, state); err != nil {
		t.Fatal(err)
	}
	return path
}

// The configuration has no value for the key any more, and the files niwa wrote
// in the instance decide.
func TestCleanupLooksInTheInstancesOwnFiles(t *testing.T) {
	const env = "LOG_LEVEL=info\n" + givenName + "=fake-given-value\n"
	for _, c := range []struct {
		name  string
		set   func(*testing.T, *publishedMachine)
		where string
	}{
		{"env file with it", func(t *testing.T, m *publishedMachine) {
			recordFile(t, m.inst, "tools/app/.local.env", env)
		}, givenName + " (a file in the instance)"},
		{"a value that starts with a mark", func(t *testing.T, m *publishedMachine) {
			recordFile(t, m.inst, "tools/app/.local.env", givenName+"=;fake-given-value\n")
		}, givenName + " (a file in the instance)"},
		{"env file without it", func(t *testing.T, m *publishedMachine) {
			recordFile(t, m.inst, "tools/app/.local.env", "LOG_LEVEL=info\n")
		}, ""},
		{"file gone", func(t *testing.T, m *publishedMachine) {
			if err := os.Remove(recordFile(t, m.inst, "tools/app/.local.env", "LOG_LEVEL=info\n")); err != nil {
				t.Fatal(err)
			}
		}, "(a file in the instance could not be read: no such file"},
		{"not a file any more", func(t *testing.T, m *publishedMachine) {
			path := recordFile(t, m.inst, "tools/app/.local.env", "LOG_LEVEL=info\n")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}, "(a file in the instance could not be read: not a regular file"},
		{"removed worktree", func(t *testing.T, m *publishedMachine) {
			recordFile(t, m.inst, ".niwa/worktrees/app-1/.local.env", env)
			if err := os.RemoveAll(filepath.Join(m.inst, ".niwa", "worktrees", "app-1")); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"file gone from a worktree", func(t *testing.T, m *publishedMachine) {
			if err := os.Remove(recordFile(t, m.inst, ".niwa/worktrees/app-1/.local.env", env)); err != nil {
				t.Fatal(err)
			}
		}, "(a file in the instance could not be read: no such file"},
		{"documentation and a hook script", func(t *testing.T, m *publishedMachine) {
			recordFile(t, m.inst, "CLAUDE.md", env)
			recordFile(t, m.inst, "tools/app/.claude/hooks/stop/key.local.sh", env)
		}, ""},
		{"another instance's file", func(t *testing.T, m *publishedMachine) {
			other := filepath.Join(m.root, "other-instance")
			if err := workspace.SaveState(other, &workspace.InstanceState{InstanceName: "other-instance"}); err != nil {
				t.Fatal(err)
			}
			recordFile(t, other, "tools/app/.local.env", env)
		}, ""},
		{"left out by this machine", func(t *testing.T, m *publishedMachine) {
			recordFile(t, m.inst, "tools/app/.local.env", env)
			data, err := os.ReadFile(m.machine)
			if err != nil {
				t.Fatal(err)
			}
			probeWriteFile(t, m.machine, replaceFirst(t, string(data), `(?m)^\[env\.vars\]$`, "[env]\nunset = [\""+givenName+"\"]\n\n[env.vars]"))
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newPublishedMachine(t)
			c.set(t, m)
			m.checkKept(t, c.where)
		})
	}
}

// niwa records a new worktree's files when an apply of the instance refreshes the
// worktree. When the apply skips it, its env file can keep a key the clone's has
// lost, and no record names it.
func TestCleanupLooksInAWorktreeNothingRecorded(t *testing.T) {
	for _, c := range []struct{ name, env, where string }{
		{"with the key", "LOG_LEVEL=info\n" + givenName + "=fake-given-value\n", givenName + " (a file in the instance)"},
		{"without it", "LOG_LEVEL=info\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			const id = "aabbccdd"
			m := newPublishedMachine(t)
			wt := cleanupNiwaWorktree(t, m.inst, "app-"+id)
			measuredClaudeRm(m.cleanupFixture, wt)
			for _, dir := range []string{filepath.Join(m.inst, "app"), wt} {
				if err := gitexclude.EnsureRepoExclude(t.Context(), dir); err != nil {
					t.Fatal(err)
				}
			}
			recordFile(t, m.inst, "app/.local.env", "LOG_LEVEL=info\n")
			probeWriteFile(t, filepath.Join(wt, ".local.env"), c.env)

			// What `niwa worktree create` records about the worktree.
			sessions := filepath.Join(m.inst, workspace.StateDir, "sessions")
			if err := os.MkdirAll(sessions, 0o755); err != nil {
				t.Fatal(err)
			}
			state := worktree.NewSessionLifecycleState(id, "app", "ship", "", wt, "app-"+id+"-branch")
			if err := worktree.WriteSessionLifecycleState(sessions, state); err != nil {
				t.Fatal(err)
			}
			if err := worktree.RecordIgnoredBaseline(context.Background(), sessions, id, wt, worktree.StdGitInvoker{}); err != nil {
				t.Fatal(err)
			}

			m.checkKept(t, c.where)
		})
	}
}

// Where the overlay was never fetched, the line that says why the session was kept
// says that this machine has no copy, that an apply at an instance's root fetches
// it, and that unset does without. The warning above it explains more, and is cut
// when another problem stands beside it, so it isn't what a person has to rely on.
func TestCleanupNamesTheWaysOutWithNoOverlayCopy(t *testing.T) {
	for _, c := range []struct {
		name  string
		fault error
	}{
		{"alone", nil},
		{"beside a vault's problem", errors.New("the vault answered with status 503")},
		{"beside a long one", errors.New(strings.Repeat("the vault answered with status 503 ", 40))},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newPublishedMachine(t)
			if err := os.RemoveAll(m.overlay); err != nil {
				t.Fatal(err)
			}
			if c.fault != nil {
				useVault(t, failingVault{err: c.fault})
				probeWriteFile(t, filepath.Join(m.personal, workspace.GlobalConfigOverrideFile),
					"[global.env.secrets]\n"+givenName+" = \"vault://team/store-access\"\n\n[global.vault.providers.team]\nkind = \"hookfailing\"\n")
			}
			out, errOut, err := m.run(t, tgtAlpha.sessionID)
			if err == nil {
				t.Fatalf("the session was removed:\n%s%s", out, errOut)
			}
			t.Logf("%s%s%s", out, errOut, err)
			assertCleanupKeptAll(t, m.cleanupFixture, tgtAlpha)
			for _, want := range []string{
				"(" + workspace.LayerOverlay + ": this machine has no copy of one; if there is one, `niwa apply` at an instance's root fetches it)",
				"add it to unset under [env] in ", "config.toml",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the reason lacks %q:\n%s", want, err)
				}
			}
			if c.fault == nil && !strings.Contains(errOut, "unset under [env] in niwa's own config.toml does for single keys\n") {
				t.Errorf("the warning was cut:\n%s", errOut)
			}
		})
	}
}

// A fetch record damaged by hand can hold a sign-in where the TOML parser stops,
// and its error quotes the word it stopped at. niwa names the file and the line,
// and no piece of what stands there.
func TestCleanupQuotesNothingFromADamagedFetchRecord(t *testing.T) {
	const token = "fakeunquotedtoken"
	for _, c := range []struct {
		name, problem string
		dir           func(*publishedMachine) string
	}{
		{"the workspace config's", "where the workspace config came from could not be read", func(m *publishedMachine) string { return filepath.Join(m.root, config.ConfigDir) }},
		{"the overlay's", "where the workspace overlay came from could not be read", func(m *publishedMachine) string { return m.overlay }},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newPublishedMachine(t)
			probeWriteFile(t, filepath.Join(c.dir(m), workspace.ProvenanceFile), "host = \"github.com\"\nsource_url = "+token+"@github.com/myorg/dot-niwa.git\n")
			out, errOut, err := m.run(t, tgtAlpha.sessionID)
			if err == nil {
				t.Fatalf("the session was removed:\n%s%s", out, errOut)
			}
			assertCleanupKeptAll(t, m.cleanupFixture, tgtAlpha)
			all := out + errOut + err.Error()
			for _, want := range []string{c.problem, workspace.ProvenanceFile + " could not be parsed (line 2)"} {
				if !strings.Contains(errOut, want) {
					t.Errorf("the warning lacks %q:\n%s", want, all)
				}
			}
			if !strings.Contains(err.Error(), filepath.Base(m.inst)) {
				t.Errorf("the kept line doesn't name the instance:\n%s", all)
			}
			if strings.Contains(all, token[:6]) {
				t.Errorf("a piece of the token was printed:\n%s", all)
			}
		})
	}
}

// useVault makes v the stand-in for every vault. Only the vault is one: the
// layers are looked for as always.
func useVault(t *testing.T, v failingVault) {
	t.Helper()
	reg := vault.NewRegistry()
	if err := reg.Register(v); err != nil {
		t.Fatal(err)
	}
	prev := removalpass.ResolveHookSecrets
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		req.Registry = reg
		return workspace.ResolveHookSecrets(ctx, req)
	}
}

// A person on a machine that is meant to be without the keys reads one line and
// has to know what to change: it names the key and the layer that has a source
// for it before any advice, and gives neither the value nor that source's path.
func TestCleanupNamesTheLayerOfAKeptKey(t *testing.T) {
	const reference = " = \"vault://team/store-access\"\n"
	provider := func(table string) string {
		return "\n[" + table + ".providers.team]\nkind = \"hookfailing\"\n"
	}
	for _, c := range []struct {
		name, layer string
		// set gives the key a source and returns its file.
		set func(*testing.T, *publishedMachine) string
	}{
		{"overlay, no sign-in", workspace.LayerOverlay + ": the vault sign-in is missing or expired", func(t *testing.T, m *publishedMachine) string {
			path := filepath.Join(m.overlay, config.OverlayConfigFile)
			probeWriteFile(t, path, "[env.secrets]\n"+givenName+reference+provider("vault"))
			return path
		}},
		{"personal config, no sign-in", workspace.LayerPersonal + ": the vault sign-in is missing or expired", func(t *testing.T, m *publishedMachine) string {
			path := filepath.Join(m.personal, workspace.GlobalConfigOverrideFile)
			probeWriteFile(t, path, "[global.env.secrets]\n"+givenName+reference+provider("global.vault"))
			return path
		}},
		{"personal config, a value", workspace.LayerPersonal + "'s niwa.toml, line 2: ", func(t *testing.T, m *publishedMachine) string {
			path := filepath.Join(m.personal, workspace.GlobalConfigOverrideFile)
			probeWriteFile(t, path, "[global.env.vars]\n"+givenName+" = \"fake-given-value\"\n")
			return path
		}},
		{"the instance's own file", workspace.LayerInstance + ")", func(t *testing.T, m *publishedMachine) string {
			return recordFile(t, m.inst, "tools/app/.local.env", givenName+"=fake-given-value\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newPublishedMachine(t)
			useVault(t, failingVault{err: loggedOut()})
			path := c.set(t, m)
			out, errOut, err := m.run(t, tgtAlpha.sessionID)
			if err == nil {
				t.Fatalf("the session was removed:\n%s%s", out, errOut)
			}
			assertCleanupKeptAll(t, m.cleanupFixture, tgtAlpha)
			if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
				t.Errorf("the answer is %q, want %q", got, clidoc.AnswerCouldNotCheck)
			}
			all := out + errOut + err.Error()
			_, line, _ := strings.Cut(all, "[session.before_remove] was not started: ")
			line, _, _ = strings.Cut(line, "\n")
			t.Log(line)
			key, advice := strings.Index(line, givenName+" ("+c.layer), strings.Index(line, "Either ")
			if key < 0 || advice < key {
				t.Errorf("the line doesn't name the key and %q before the advice:\n%s", c.layer, all)
			}
			for _, not := range []string{"fake-given-value", path, filepath.Dir(path), ".local.env"} {
				if strings.Contains(all, not) {
					t.Errorf("%q was printed:\n%s", not, all)
				}
			}
		})
	}
}
