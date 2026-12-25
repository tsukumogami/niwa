package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// publishedNames are the secrets of the published config that a machine may
// have no value for.
var publishedNames = []string{"JEV_API_KEY", "KOTO_SESSION_CLOUD_ACCESS_KEY", "KOTO_SESSION_CLOUD_SECRET_KEY"}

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
	probeWriteFile(t, filepath.Join(m.overlay, config.OverlayConfigFile), "[env.vars]\nREGION_NAME = \"x\"\n")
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
// published config has them, and given a value nowhere: a removal by hand goes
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

// The same machine with one of the names given a value, in each place a person
// can put one: the session stays, and niwa names the place and not the value.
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
	const inEnvFile = "env/workspace.env, line 3"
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
		{"a repo's env file", inWorkspace("env/repos/niwa.env", "\ufeff"+name+"="+value+"\n"), "env/repos/niwa.env, line 1"},
		{"overlay", overlay("\n[claude.env.secrets]\n" + line), "the workspace overlay's workspace-overlay.toml, line 5"},
		{"overlay, a reference in the wrong table", overlay("\n[env.secrets.optional]\n" + name + " = \"vault://team/x\"\n"), "the workspace overlay's workspace-overlay.toml, line 5"},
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
// its instance, as `niwa create` writes it, has neither. An apply in the
// instance then reads the layer after all, so a value there keeps the session.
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
