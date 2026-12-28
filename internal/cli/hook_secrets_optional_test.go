package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// absentDecls declares, beside the stand-in vault's keys, two secrets this
// machine has no value for.
const absentDecls = `
[env.secrets.optional]
SPARE_KEY = "a key some machines don't have"
SPARE_TOKEN = "a token some machines don't have"
`

// optionalWorkspace is a workspace this machine's niwa config registers, with
// machine as the rest of that config.
func optionalWorkspace(t *testing.T, machine string) string {
	t.Helper()
	root := setupHookWorkspace(t, true)
	t.Setenv("HOME", t.TempDir())
	probeRegistry(t, probeEntry("test-ws", root)+machine)
	return root
}

// recordFetchedFrom leaves the record niwa init --from does of its source.
func recordFetchedFrom(t *testing.T, root, source string) {
	t.Helper()
	recordSource(t, filepath.Join(root, config.ConfigDir), source)
}

func recordSource(t *testing.T, dir, source string) {
	t.Helper()
	if err := workspace.WriteProvenance(dir, workspace.Provenance{
		SourceURL: source, Owner: "myorg", Repo: "dot-niwa", ResolvedCommit: "abc",
		FetchedAt: time.Now(), FetchMechanism: workspace.FetchMechanismGitClone,
	}); err != nil {
		t.Fatal(err)
	}
}

// namesGate is a [session.before_remove] body that writes the names of its
// environment to the returned file and allows the removal.
func namesGate(t *testing.T, lists string) (body, names string) {
	t.Helper()
	names = filepath.Join(t.TempDir(), "names.txt")
	return fmt.Sprintf("command = \"env | cut -d= -f1 > '%s'\"\n%s", names, lists), names
}

// askGate asks root's gate about two paths, as a pass does, and returns the
// first answer and what was printed.
func askGate(t *testing.T, root string) (allowed bool, reason, out string) {
	t.Helper()
	var buf bytes.Buffer
	gate := removalpass.NewRemovalGate(root, "reap", &buf)
	allowed, reason = gate.Check(filepath.Join(root, "test-ws-1"), nil)
	if again, _ := gate.Check(filepath.Join(root, "test-ws-2"), nil); again != allowed {
		t.Errorf("the second path was answered %v, the first %v", again, allowed)
	}
	return allowed, reason, buf.String()
}

func assertNotStarted(t *testing.T, log string) {
	t.Helper()
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command was started (%v)", err)
	}
}

// The command runs, and its answer counts, without an optional secret nothing
// on this machine gives a value. niwa's own variable of that name doesn't
// reach it, and one line for the step names each key and why.
func TestRemovalGateRunsWithoutAnAbsentOptionalSecret(t *testing.T) {
	useHookStubVault(t)
	root := optionalWorkspace(t, "\n[env]\nunset = [\"SPARE_TOKEN\"]\n")
	appendHookSecretDecls(t, root)
	appendConfigText(t, root, absentDecls)
	body, names := namesGate(t, `secrets = ["STORE_ACCESS_KEY"]
optional_secrets = ["STORE_SECRET_KEY", "SPARE_KEY", "SPARE_TOKEN"]`)
	appendBeforeRemoveConfig(t, root, body)
	t.Setenv("SPARE_KEY", "fake-host-value")
	t.Setenv("SPARE_TOKEN", "fake-host-value")

	allowed, reason, out := askGate(t, root)
	if !allowed {
		t.Fatalf("the path was kept: %s\n%s", reason, out)
	}
	got := commandEnvNames(t, names)
	for name, want := range map[string]bool{"STORE_ACCESS_KEY": true, "STORE_SECRET_KEY": true, "SPARE_KEY": false, "SPARE_TOKEN": false} {
		if slices.Contains(got, name) != want {
			t.Errorf("%s in the command's environment: %v, want %v", name, !want, want)
		}
	}
	want := fmt.Sprintf("niwa: warning: before_remove: no value for optional secrets: SPARE_KEY (%s), SPARE_TOKEN (%s); the command runs without them, unless a file niwa checks in the instance gives one or can't be read\n",
		workspace.CauseSecretNoValue, workspace.CauseSecretLeftOut)
	if out != want {
		t.Errorf("printed\n  %s\nwant\n  %s", out, want)
	}
}

// The command's refusal keeps the path, whether or not a secret is absent.
func TestRemovalGateHoldsWithoutAnAbsentOptionalSecret(t *testing.T) {
	useHookStubVault(t)
	root := optionalWorkspace(t, "")
	appendConfigText(t, root, absentDecls)
	appendBeforeRemoveConfig(t, root, "command = \"echo still needed; exit 1\"\noptional_secrets = [\"SPARE_KEY\"]")
	if allowed, reason, _ := askGate(t, root); allowed || !strings.Contains(reason, "still needed") {
		t.Errorf("allowed %v, reason %q; want the command's own refusal", allowed, reason)
	}
}

// An optional secret that has a source and gave no value keeps the instance as
// a required one does, and the reason says how a machine that isn't meant to
// have it says so.
func TestCleanupKeepsWhenAnOptionalSecretCouldNotBeHad(t *testing.T) {
	for _, c := range missingSecretCases {
		t.Run(c.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			useFailingVaultOnFakeClock(t, c.vault, 300*time.Millisecond)
			if c.stored != nil {
				storeValues(t, time.Hour, c.stored)
			}
			body, log := lengthsGate(t)
			appendConfigText(t, f.root, failingVaultDecls)
			appendBeforeRemoveConfig(t, f.root, strings.Replace(body, "\nsecrets =", "\noptional_secrets =", 1))

			out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
			if doc.RemovalAnswer != clidoc.AnswerCouldNotCheck {
				t.Errorf("removal answer = %q, want %q", doc.RemovalAnswer, clidoc.AnswerCouldNotCheck)
			}
			for _, want := range []string{
				"[session.before_remove] was not started: its optional_secrets list names keys whose value could not be had: ",
				"STORE_ACCESS_KEY, STORE_SECRET_KEY (the workspace config: " + string(c.cause) + ")",
				"store a value (`niwa apply` at an instance's root does once the vault gives one)",
				"if this machine isn't meant to have a key, add it to unset under [env] in ",
			} {
				if !strings.Contains(doc.Detail, want) {
					t.Errorf("the reason lacks %q:\n%s", want, doc.Detail)
				}
			}
			if strings.Contains(doc.Detail+errOut, "without them") {
				t.Errorf("niwa says the command runs, and it doesn't:\n%s%s", doc.Detail, errOut)
			}
			assertNotStarted(t, log)
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertNoStoredValue(t, out, errOut, err.Error())
		})
	}
}

// The reason names the config file as a person types it, or the file
// XDG_CONFIG_HOME points at.
func TestOptionalSecretReasonNamesTheConfigFile(t *testing.T) {
	useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
	root := optionalWorkspace(t, "")
	body, log := lengthsGate(t)
	appendConfigText(t, root, failingVaultDecls)
	appendBeforeRemoveConfig(t, root, strings.Replace(body, "\nsecrets =", "\noptional_secrets =", 1))
	for xdg, file := range map[string]string{
		"":              "~/.config/niwa/config.toml",
		"/nowhere/conf": "/nowhere/conf/niwa/config.toml",
	} {
		t.Setenv("XDG_CONFIG_HOME", xdg)
		_, reason, _ := askGate(t, root)
		if want := "add it to unset under [env] in " + file; !strings.HasSuffix(reason, want) {
			t.Errorf("reason = %q, want it to end %q", reason, want)
		}
	}
	assertNotStarted(t, log)
}

// A machine whose vault never answers, with three names nothing gives a value:
// the command runs without the three and the vault isn't asked for the others.
// Once one of the three is referred to that vault, the path is kept for it.
func TestRemovalGateBesideAnUnreachableVault(t *testing.T) {
	for _, referred := range []bool{false, true} {
		t.Run(fmt.Sprintf("one referred %v", referred), func(t *testing.T) {
			useFailingVaultOnFakeClock(t, failingVault{answers: time.Minute, err: loggedOut()}, 300*time.Millisecond)
			root := optionalWorkspace(t, "")
			decls := failingVaultDecls
			if referred {
				decls += "SPARE_KEY = \"vault://team/spare\"\n"
			}
			appendConfigText(t, root, decls+absentDecls+"SPARE_SECRET = \"another one\"\n")
			body, names := namesGate(t, `optional_secrets = ["SPARE_KEY", "SPARE_SECRET", "SPARE_TOKEN"]`)
			appendBeforeRemoveConfig(t, root, body)

			allowed, reason, out := askGate(t, root)
			if !referred {
				if !allowed {
					t.Fatalf("the path was kept: %s\n%s", reason, out)
				}
				if want := "SPARE_KEY, SPARE_SECRET, SPARE_TOKEN (" + string(workspace.CauseSecretNoValue) + ")"; !strings.Contains(out, want) {
					t.Errorf("printed %q, want it to say %q", out, want)
				}
				return
			}
			if want := "could not be had: SPARE_KEY (the workspace config: " + string(workspace.CauseSecretTimedOut) + ")"; allowed || !strings.Contains(reason, want) {
				t.Errorf("allowed %v, reason %q, want %q", allowed, reason, want)
			}
			assertNotStarted(t, names)
		})
	}
}

// A path kept because the workspace overlay was never fetched says so, and
// prints each way out whole: someone without an overlay may not know the word.
func TestRemovalGateNamesTheWaysOutWithNoOverlayCopy(t *testing.T) {
	root := optionalWorkspace(t, "")
	probeRegistry(t, strings.TrimSuffix(probeEntry("test-ws", root), "\n")+"source_url = \"https://github.com/myorg/dot-niwa.git\"\n")
	recordFetchedFrom(t, root, "https://github.com/myorg/dot-niwa.git")
	appendConfigText(t, root, absentDecls)
	body, names := namesGate(t, `optional_secrets = ["SPARE_KEY"]`)
	appendBeforeRemoveConfig(t, root, body)

	allowed, reason, out := askGate(t, root)
	if allowed || !strings.Contains(reason, "SPARE_KEY") || !strings.Contains(reason, "add it to unset under [env]") {
		t.Errorf("allowed %v, reason %q", allowed, reason)
	}
	for _, want := range []string{"no copy of a workspace overlay", "`niwa apply` at an instance's root fetches it", "`niwa init --no-overlay`", "unset under [env] in niwa's own config.toml does for single keys"} {
		if !strings.Contains(out, want) {
			t.Errorf("printed %q, want it to say %q", out, want)
		}
	}
	assertNotStarted(t, names)
}

// An overlay the workspace's state doesn't name is looked for by the source the
// registry holds, which can be another workspace's: niwa apply takes over an entry
// of the same name with the source it had. An optional key may be missing only
// when that source is shown to be this workspace's own, however it is written, or
// when nothing names one.
func TestRemovalGateChecksWhoseSourceTheRegistryHolds(t *testing.T) {
	const (
		own     = "https://github.com/myorg/dot-niwa.git"
		differs = "doesn't name the source its config was fetched from"
		onlyOne = "its config has no record of being fetched from one"
		twoWays = "written in two ways that lead niwa to different overlays: "
	)
	clone := func(t *testing.T, root string) {
		if err := os.Mkdir(filepath.Join(root, config.ConfigDir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	state := func(change func(*workspace.InstanceState)) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			s, err := workspace.LoadState(root)
			if err != nil {
				t.Fatal(err)
			}
			change(s)
			if err := workspace.SaveState(root, s); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name, registered, fetched string
		setup                     func(t *testing.T, root string)
		// problem is what is printed of a path that is kept, "" for one let go.
		problem string
	}{
		{name: "same text", registered: own, fetched: own},
		{name: "ssh", registered: "git@github.com:myorg/dot-niwa.git", fetched: own},
		{name: "no .git", registered: "https://github.com/myorg/dot-niwa", fetched: own},
		{name: "short form", registered: "myorg/dot-niwa", fetched: own},
		{name: "other case", registered: "MyOrg/dot-niwa", fetched: own},
		{name: "another repository", registered: "other/dot-niwa", fetched: own, problem: differs},
		{name: "another host", registered: "https://git.example.com/myorg/dot-niwa.git", fetched: own, problem: differs},
		{name: "one repository, two overlays", registered: "ssh://someone:fake-password@github.com/myorg/dot-niwa.git", fetched: "https://other:fake-token@github.com/myorg/dot-niwa.git",
			problem: twoWays + "ssh://github.com/myorg/dot-niwa.git as source_url in niwa's own configuration"},
		{name: "one repository on another host, two overlays", registered: "git.example.com/myorg/dot-niwa", fetched: "https://git.example.com/myorg/dot-niwa.git",
			problem: "and https://git.example.com/myorg/dot-niwa.git where its config was fetched from"},
		{name: "none registered", fetched: own, problem: differs},
		{name: "another one, and no overlay wanted", registered: "other/dot-niwa", fetched: own, problem: differs,
			setup: state(func(s *workspace.InstanceState) { s.NoOverlay = true })},
		{name: "no record, one registered", registered: own, problem: onlyOne},
		{name: "no record, a clone", setup: clone, problem: "is a git repository with no record"},
		{name: "no record, the state names an overlay", problem: onlyOne,
			setup: state(func(s *workspace.InstanceState) { s.OverlayURL = "myorg/dot-niwa-overlay" })},
		{name: "no record, the state names a source", problem: onlyOne,
			setup: state(func(s *workspace.InstanceState) { s.ConfigSource = &workspace.ConfigSource{URL: own} })},
		{name: "no record and nothing names one"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := optionalWorkspace(t, "")
			probeRegistry(t, strings.TrimSuffix(probeEntry("test-ws", root), "\n")+fmt.Sprintf("source_url = %q\n", c.registered))
			// Every overlay asked for is here, and none names the key.
			for _, u := range []string{"myorg/dot-niwa-overlay", "MyOrg/dot-niwa-overlay", "other/dot-niwa-overlay"} {
				dir, err := config.OverlayDir(u)
				if err != nil {
					t.Fatal(err)
				}
				probeWriteFile(t, filepath.Join(dir, "workspace-overlay.toml"), "[env.vars]\nOTHER_KEY = \"x\"\n")
				recordSource(t, dir, u)
			}
			if c.fetched != "" {
				recordFetchedFrom(t, root, c.fetched)
			}
			if c.setup != nil {
				c.setup(t, root)
			}
			appendConfigText(t, root, absentDecls)
			body, names := namesGate(t, `optional_secrets = ["SPARE_KEY"]`)
			appendBeforeRemoveConfig(t, root, body)

			allowed, reason, out := askGate(t, root)
			if allowed != (c.problem == "") {
				t.Fatalf("allowed %v: %s\n%s", allowed, reason, out)
			}
			if c.problem != "" {
				for _, want := range []string{c.problem, "unset under [env] in niwa's own config.toml leaves out single keys"} {
					if !strings.Contains(out, want) {
						t.Errorf("printed %q, want it to say %q", out, want)
					}
				}
				for _, secret := range []string{"someone", "fake-password", "fake-token"} {
					if strings.Contains(out+reason, secret) {
						t.Errorf("printed a source's sign-in: %q", out+reason)
					}
				}
				assertNotStarted(t, names)
			}
		})
	}
}

// A workspace made with a plain niwa init has no source anywhere, so after its
// first niwa apply its key may be missing with nothing in the machine's config
// about it.
func TestRemovalGateRunsInAWorkspaceMadeLocally(t *testing.T) {
	resetInitFlags(t)
	t.Setenv("HOME", t.TempDir())
	probeRegistry(t, "")
	root := canonicalTempDir(t)
	t.Chdir(root)
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := runInit(cmd, nil); err != nil {
		t.Fatal(err)
	}
	// What the first niwa apply adds. Neither this init nor niwa create does.
	configDir := filepath.Join(root, config.ConfigDir)
	configPath := filepath.Join(configDir, config.ConfigFile)
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateRegistry(configPath, configDir, loaded.Config.Workspace.Name); err != nil {
		t.Fatal(err)
	}
	appendConfigText(t, root, absentDecls)
	body, _ := namesGate(t, `optional_secrets = ["SPARE_KEY"]`)
	appendBeforeRemoveConfig(t, root, body)
	if allowed, reason, out := askGate(t, root); !allowed {
		t.Errorf("the path was kept: %s\n%s", reason, out)
	}
}

// A name on secrets keeps the path as before, whatever the machine's config
// leaves out, and its reason is unchanged.
func TestRemovalGateStillNeedsARequiredSecretTheMachineLeavesOut(t *testing.T) {
	useHookStubVault(t)
	root := optionalWorkspace(t, "\n[env]\nunset = [\"SPARE_KEY\"]\n")
	appendConfigText(t, root, absentDecls)
	body, log := namesGate(t, "secrets = [\"SPARE_KEY\"]\noptional_secrets = [\"SPARE_TOKEN\"]")
	appendBeforeRemoveConfig(t, root, body)
	allowed, reason, _ := askGate(t, root)
	want := "[session.before_remove] was not started: its secrets list names keys with no value: SPARE_KEY (" + string(workspace.CauseSecretNoValue) +
		"). Either store a value (`niwa apply` does once the vault gives one) or take the key off that list"
	if allowed || reason != want {
		t.Errorf("allowed %v, reason\n  %s\nwant\n  %s", allowed, reason, want)
	}
	assertNotStarted(t, log)
}

// Adding the keys to unset under [env] is what lets the command run, on a
// config that has no [env] table, one that has, and one whose list names
// another key already.
func TestMachineConfigLetsAnOptionalSecretBeMissing(t *testing.T) {
	const added = `"STORE_ACCESS_KEY", "STORE_SECRET_KEY", "STORE_THIRD_KEY"`
	for _, c := range []struct{ name, before, after string }{
		{"no env table", "", "\n[env]\nunset = [" + added + "]\n"},
		{"env table", "\n[env]\n[env.vars]\nPAGER_NAME = \"less\"\n", "\n[env]\nunset = [" + added + "]\n[env.vars]\nPAGER_NAME = \"less\"\n"},
		{"unset list", "\n[env]\nunset = [\"PAGER_NAME\"]\n", "\n[env]\nunset = [\"PAGER_NAME\", " + added + "]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
			root := optionalWorkspace(t, c.before)
			appendConfigText(t, root, failingVaultDecls+"STORE_THIRD_KEY = \"vault://team/store-third\"\n")
			body, names := namesGate(t, "optional_secrets = ["+added+"]")
			appendBeforeRemoveConfig(t, root, body)

			if allowed, _, _ := askGate(t, root); allowed {
				t.Fatal("the path was let go before the machine's config named the keys")
			}
			assertNotStarted(t, names)

			probeRegistry(t, probeEntry("test-ws", root)+c.after)
			allowed, reason, out := askGate(t, root)
			if !allowed {
				t.Fatalf("the path was kept: %s\n%s", reason, out)
			}
			for _, n := range commandEnvNames(t, names) {
				if strings.HasPrefix(n, "STORE_") {
					t.Errorf("%s reached the command", n)
				}
			}
			if want := "STORE_ACCESS_KEY, STORE_SECRET_KEY, STORE_THIRD_KEY (" + string(workspace.CauseSecretLeftOut) + ")"; !strings.Contains(out, want) {
				t.Errorf("the warning lacks %q:\n%s", want, out)
			}
		})
	}
}

// When niwa's own config can't be read, doesn't know the workspace, or names a
// personal config that isn't there, a value may exist that niwa can't see.
func TestRemovalGateKeepsWhenTheMachinesConfigIsUnclear(t *testing.T) {
	for _, c := range []struct {
		name, problem, layer string
		config               func(root string) string
	}{
		{"broken", "niwa's own configuration could not be read", workspace.LayerMachine, func(root string) string {
			return probeEntry("test-ws", root) + "\n[env]\nunset = [\"SPARE_KEY\"\n"
		}},
		{"contradictory", "niwa's own configuration could not be read", workspace.LayerMachine, func(root string) string {
			return probeEntry("test-ws", root) + "\n[env]\nunset = [\"SPARE_KEY\"]\n[env.vars]\nSPARE_KEY = \"x\"\n"
		}},
		{"workspace unknown", "has no entry for this workspace", workspace.LayerMachine, func(string) string { return "" }},
		// Another workspace of the same name took the entry, so the source it
		// gives, or gives none of, isn't this workspace's.
		{"entry of another root", "is for another directory", workspace.LayerMachine, func(string) string { return probeEntry("test-ws", t.TempDir()) }},
		{"personal config gone", "the personal config registered on this machine could not be looked at", workspace.LayerPersonal, func(root string) string {
			return probeEntry("test-ws", root) + "\n[global_config]\nrepo = \"myorg/dot-niwa\"\n"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			root := optionalWorkspace(t, "")
			probeRegistry(t, c.config(root))
			appendConfigText(t, root, absentDecls)
			body, log := namesGate(t, "optional_secrets = [\"SPARE_KEY\"]")
			appendBeforeRemoveConfig(t, root, body)

			allowed, reason, out := askGate(t, root)
			if allowed || !strings.Contains(reason, "SPARE_KEY ("+c.layer+": "+string(workspace.CauseSecretUnreadable)+")") {
				t.Errorf("allowed %v, reason %q", allowed, reason)
			}
			if strings.Count(out, "\n") != 1 || !strings.Contains(out, c.problem) {
				t.Errorf("printed %q, want one line saying %q", out, c.problem)
			}
			assertNotStarted(t, log)
		})
	}
}

// What the command prints of an optional secret is redacted.
func TestRemovalGateRedactsAnOptionalSecret(t *testing.T) {
	useHookStubVault(t)
	root := optionalWorkspace(t, "")
	appendHookSecretDecls(t, root)
	appendBeforeRemoveConfig(t, root, `command = "echo got $STORE_ACCESS_KEY; exit 1"
optional_secrets = ["STORE_ACCESS_KEY"]`)
	_, reason, out := askGate(t, root)
	if !strings.Contains(reason, "got ***") {
		t.Errorf("reason = %q, want the redacted line", reason)
	}
	assertNoSecretValue(t, "niwa's output", reason+out)
}

// The on-reap command runs without any optional secret that has no value,
// whatever the cause, and one line of its own names them.
func TestOnReapRunsWithoutOptionalSecrets(t *testing.T) {
	useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
	root := optionalWorkspace(t, "")
	appendConfigText(t, root, failingVaultDecls+absentDecls)
	names := filepath.Join(t.TempDir(), "names.txt")
	appendOnReapConfig(t, root, fmt.Sprintf(`command = "env | cut -d= -f1 > '%s'"
secrets = ["STORE_ACCESS_KEY"]
optional_secrets = ["STORE_SECRET_KEY", "SPARE_KEY"]`, names))
	t.Setenv("SPARE_KEY", "fake-host-value")

	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	for _, id := range []string{reapDeadSessionID, reapLiveSessionID} {
		if got := step.Run(removalpass.RemovedSession{SessionID: id, ReapKey: id}); got != removalpass.OnReapSucceeded {
			t.Fatalf("the run did not succeed: %s", buf.String())
		}
	}
	for _, n := range commandEnvNames(t, names) {
		if n == "SPARE_KEY" || strings.HasPrefix(n, "STORE_") {
			t.Errorf("%s reached the command", n)
		}
	}
	want := fmt.Sprintf("niwa: warning: on-reap: no value for STORE_ACCESS_KEY from the workspace's secrets (%s); the command runs without them\n"+
		"niwa: warning: on-reap: no value for optional secrets: STORE_SECRET_KEY (the workspace config: %s), SPARE_KEY (%s); the command runs without them\n",
		workspace.CauseSecretLoggedOut, workspace.CauseSecretLoggedOut, workspace.CauseSecretNoValue)
	if got := buf.String(); got != want {
		t.Errorf("printed\n  %s\nwant\n  %s", got, want)
	}
}
