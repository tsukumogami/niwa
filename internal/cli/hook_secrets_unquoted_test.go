package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A secret pasted without its quotes makes a TOML file unparseable, and the
// parser's error quotes where the value starts. niwa names the file and the
// line instead.

// unquotedValue is such a secret. Its words are letters only, which is how much
// of an unquoted value the parser quotes, and unquotedWords are what no output
// may hold.
const unquotedValue = "wombatgiraffe-fake-ocelot"

var unquotedWords = []string{"wombat", "giraffe", "ocelot"}

func placeUnquotedOverlay(t *testing.T, root string) {
	t.Helper()
	if err := workspace.SaveState(root, &workspace.InstanceState{OverlayURL: authorityOverlayURL}); err != nil {
		t.Fatal(err)
	}
	dir, err := config.OverlayDir(authorityOverlayURL)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "workspace-overlay.toml"), "[env.secrets]\nSTORE_ACCESS_KEY = "+unquotedValue+"\n")
}

func placeUnquotedProviderAuth(t *testing.T, _ string) {
	t.Helper()
	dir, err := workspace.NiwaConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "provider-auth.toml")
	writeTestFile(t, path, "[[providers]]\nkind = \"hooktwo\"\nclient_secret = "+unquotedValue+"\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func placeUnquotedWorkspaceConfig(t *testing.T, root string) {
	t.Helper()
	writeTestFile(t, workspaceConfigPath(root), "[workspace]\nname = \"ws\"\n\n[env.vars]\nSTORE_ACCESS_KEY = "+unquotedValue+"\n")
}

// placeUnquotedPersonalConfig replaces the personal config the test has.
func placeUnquotedPersonalConfig(t *testing.T, _ string) {
	t.Helper()
	dir, err := config.GlobalConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, workspace.GlobalConfigOverrideFile), "[global.env.secrets]\nSTORE_ACCESS_KEY = "+unquotedValue+"\n")
}

// unquotedFiles are the files a removal reads, each with an unquoted value, and
// what niwa says of it. The personal vault refuses a key beside the first two,
// so there is a missing secret to warn about. The others need no refusal: niwa
// stops at a workspace.toml it can't parse before it asks a vault, and an
// unquoted personal config leaves every listed secret without a value.
var unquotedFiles = []struct {
	name  string
	place func(t *testing.T, root string)
	says  []string
}{
	{"workspace overlay", placeUnquotedOverlay, []string{"workspace-overlay.toml", "line 2"}},
	{"provider-auth.toml", placeUnquotedProviderAuth, []string{"provider-auth.toml", "line 3"}},
	{"workspace.toml", placeUnquotedWorkspaceConfig, []string{"workspace.toml", "line 5"}},
	{"personal config", placeUnquotedPersonalConfig, []string{"the personal config", "line 2"}},
}

// assertUnquotedNowhere fails when a part of the unquoted value is in one of
// texts, or in a file under dirs other than the TOML files it was written to.
func assertUnquotedNowhere(t *testing.T, texts []string, dirs ...string) {
	t.Helper()
	check := func(where, text string) {
		for _, w := range unquotedWords {
			if strings.Contains(text, w) {
				t.Errorf("%s holds %q, a part of the unquoted value:\n%s", where, w, text)
			}
		}
	}
	for _, text := range texts {
		check("niwa's output", text)
		// A line cut short can end before the value, so the parser's own
		// wording counts too.
		if strings.Contains(text, "toml: line") {
			t.Errorf("niwa's output repeats the parser's message:\n%s", text)
		}
	}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || filepath.Ext(path) == ".toml" {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			check(path, string(data))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func assertSaysWhere(t *testing.T, text string, says []string) {
	t.Helper()
	for _, want := range says {
		if !strings.Contains(text, want) {
			t.Errorf("niwa doesn't say %q:\n%s", want, text)
		}
	}
}

func TestCleanupNeverQuotesAnUnquotedValue(t *testing.T) {
	for _, c := range unquotedFiles {
		for _, args := range [][]string{{"--json"}, nil} {
			t.Run(fmt.Sprint(c.name, args), func(t *testing.T) {
				f := newCleanupFixture(t)
				f.seed(t, tgtAlpha)
				useTwoVaults(t, refusedPersonalConfig)
				body, log := lengthsGate(t)
				appendConfigText(t, f.root, teamVaultDecls)
				appendBeforeRemoveConfig(t, f.root, body)
				c.place(t, f.root)

				out, errOut, err := f.run(t, append(args, tgtAlpha.sessionID)...)
				if err == nil {
					t.Fatalf("cleanup removed the instance:\n%s%s", out, errOut)
				}
				assertCommandNotStarted(t, log)
				assertSaysWhere(t, out+errOut+err.Error(), c.says)
				assertUnquotedNowhere(t, []string{out, errOut, err.Error()}, f.root, os.Getenv("HOME"), os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_STATE_HOME"))
			})
		}
	}
}

func TestReapNeverQuotesAnUnquotedValue(t *testing.T) {
	for _, c := range unquotedFiles {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			f := newPassFixture(t)
			t.Setenv("HOME", filepath.Dir(f.jobsDir))
			useTwoVaults(t, refusedPersonalConfig)
			body, log := lengthsGate(t)
			appendConfigText(t, f.root, teamVaultDecls)
			appendBeforeRemoveConfig(t, f.root, body)
			c.place(t, f.root)

			var texts []string
			for _, args := range [][]string{{"--verdict-only"}, {"--verdict-only", "--json"}, nil} {
				f.stderr.Reset()
				out, errOut, err := runReapCommand(t, f.root, args...)
				run := []string{out, errOut, f.stderr.String()}
				if err != nil {
					run = append(run, err.Error())
				}
				// Each run says it by itself: joined, one that is silent
				// would hide behind the others.
				assertSaysWhere(t, strings.Join(run, "\n"), c.says)
				texts = append(texts, run...)
			}
			assertCommandNotStarted(t, log)
			if len(*f.destroyed) != 0 {
				t.Errorf("destroyed %v; a gate that couldn't check removes nothing", *f.destroyed)
			}
			assertUnquotedNowhere(t, texts, f.root, os.Getenv("HOME"), os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_STATE_HOME"))
		})
	}
}

// niwa destroy and niwa reset load workspace.toml themselves too: destroy for
// the workspace's name, and a forced reset, which skips the removal check, for
// the instance it makes anew.
func TestDestroyAndResetNeverQuoteAnUnquotedValue(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T) string
		run   func(t *testing.T, root string) (error, string)
	}{
		{"destroy an instance", func(t *testing.T) string {
			root, _ := destroyScanInstance(t, nil)
			return root
		}, func(t *testing.T, _ string) (error, string) {
			stderr := quietDestroyCmd()
			return runDestroy(destroyCmd, []string{"alpha"}), stderr.String()
		}},
		{"destroy the workspace", func(t *testing.T) string {
			root, _ := destroyScanInstance(t, nil)
			return root
		}, func(t *testing.T, root string) (error, string) {
			stderr := quietDestroyCmd()
			return runDestroyWorkspace(destroyCmd, root, "ws"), stderr.String()
		}},
		{"reset", func(t *testing.T) string {
			root, _, _ := resetCheckInstance(t, nil)
			return root
		}, func(t *testing.T, _ string) (error, string) {
			return runResetCheck(t)
		}},
		{"reset --force", func(t *testing.T) string {
			root, _, _ := resetCheckInstance(t, nil)
			resetForce = true
			return root
		}, func(t *testing.T, _ string) (error, string) {
			return runResetCheck(t)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := c.setup(t)
			placeUnquotedWorkspaceConfig(t, root)
			err, stderr := c.run(t, root)
			if err == nil || errors.Is(err, errResetSeam) {
				t.Fatalf("it went on with a workspace.toml that doesn't parse: %v\n%s", err, stderr)
			}
			assertInstancesExist(t, root, "alpha")
			assertSaysWhere(t, stderr+err.Error(), []string{"workspace.toml", "line 5"})
			assertUnquotedNowhere(t, []string{stderr, err.Error()}, filepath.Join(root, ".niwa"), filepath.Join(root, "alpha", ".niwa"))
		})
	}
}

func TestOnReapNeverQuotesAnUnquotedValue(t *testing.T) {
	for _, c := range unquotedFiles {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			root := setupHookWorkspace(t, true)
			useTwoVaults(t, refusedPersonalConfig)
			appendConfigText(t, root, teamVaultDecls)
			appendOnReapConfig(t, root, `command = "true"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`)
			c.place(t, root)

			var buf bytes.Buffer
			newOnReapStep(root, &buf).run(removedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID})
			assertSaysWhere(t, buf.String(), c.says)
			assertUnquotedNowhere(t, []string{buf.String()})
		})
	}
}
