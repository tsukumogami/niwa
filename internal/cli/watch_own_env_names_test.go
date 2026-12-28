package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// The credential-shaped names in the env of the person's Claude Code settings
// and of the host's managed ones are on a sandboxed session's list, so its tool
// hook lets it work with them set. No value from those files is in a message,
// a file niwa writes or the launch.
func TestStageListsTheNamesInOwnSettings(t *testing.T) {
	const value = "made-up-own-value-q4"
	root, home := setupWatchCharEnv(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	_, managed := useSandboxedHostCheck(t, "2.1.290 (Claude Code)", nil)
	reviewHomeDir = func() (string, error) { return home, nil }
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubDispatchRand(t, constByteReader(0xab))
	writeTestFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"env":{"TEAM_TOKEN":"`+value+`","PLAIN_WORD":"`+value+`","my.api_key":"`+value+`","ANTHROPIC_API_KEY":"`+value+`"}}`)
	writeTestFile(t, filepath.Join(managed, "managed-settings.json"), `{"env":{"HOST_SECRET":"`+value+`"}}`)
	writeTestFile(t, filepath.Join(managed, "managed-settings.d", "10-x.json"), `{"env":{"DROP_IN_KEY":"`+value+`"}}`)

	cmd, stdout, stderr := newWatchCharCmd()
	if err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{sandbox: true}); err != nil {
		t.Fatalf("stageReview: %v", err)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(fakes.launches))
	}
	launch := fakes.launches[0]
	text := launchedSettings(t, launch.Passthrough)
	listed, _ := settingsEnv(t, launch.Passthrough)[watch.WithheldNamesEnv].(string)
	names := strings.Fields(listed)
	for _, n := range []string{"TEAM_TOKEN", "HOST_SECRET", "DROP_IN_KEY"} {
		if !slices.Contains(names, n) || !strings.Contains(text, `"name":"`+n+`"`) {
			t.Errorf("%s isn't on the hook's list and in the sandbox block", n)
		}
	}
	for _, n := range []string{"PLAIN_WORD", "my.api_key", "ANTHROPIC_API_KEY"} {
		if slices.Contains(names, n) {
			t.Errorf("%s is on the hook's list", n)
		}
	}
	for what, s := range map[string]string{
		"the messages": stdout.String() + stderr.String(), "the launch's file": text,
		"the launch": strings.Join(launch.Env, "\n") + strings.Join(launch.Passthrough, "\n") + launch.Body,
	} {
		if strings.Contains(s, value) {
			t.Errorf("a value from the settings is in %s", what)
		}
	}
	// The staged record is under the root.
	if recs, err := filepath.Glob(filepath.Join(root, ".niwa", "watch", "*.json")); err != nil || len(recs) == 0 {
		t.Fatalf("no staged record (err %v), so the next check shows nothing", err)
	}
	if hits := instanceFilesHolding(t, root, value); len(hits) > 0 {
		t.Errorf("a value from the settings is in %v", hits)
	}

	h := newGuardHost(t)
	t.Setenv(watch.AttachmentsOffEnv, "1")
	t.Setenv(watch.WithheldNamesEnv, listed)
	for _, n := range []string{"TEAM_TOKEN", "HOST_SECRET", "DROP_IN_KEY"} {
		t.Setenv(n, value)
	}
	if run := runNiwaCommand(t, h.home, h.inst, h.payload(t, "TaskList", nil), "watch", "guard-tools"); run.code != 0 || strings.Contains(run.stdout+run.stderr, value) {
		t.Errorf("the hook: exit %d, want the tool allowed and no value printed", run.code)
	}
}

// Claude Code sets CLAUDE_CODE_MESSAGING_TOKEN for the sessions it starts, and
// the pass that stages a review mostly doesn't have it. The review writes its
// draft either way, and the variable is kept from the commands it runs.
func TestStagedReviewWritesItsDraftWithAMessagingToken(t *testing.T) {
	const name, value = "CLAUDE_CODE_MESSAGING_TOKEN", "made-up-messaging-value-t7"
	for when, inPass := range map[string]bool{"the pass has it": true, "the pass doesn't have it": false} {
		t.Run(when, func(t *testing.T) {
			root, home := setupWatchCharEnv(t)
			fakes := installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			stubDispatchRand(t, constByteReader(0xab))
			t.Setenv(name, value)
			if !inPass {
				if err := os.Unsetenv(name); err != nil {
					t.Fatal(err)
				}
			}
			cmd, _, _ := newWatchCharCmd()
			if err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{sandbox: true}); err != nil {
				t.Fatalf("stageReview: %v", err)
			}
			if len(fakes.launches) != 1 {
				t.Fatalf("launches = %d, want 1", len(fakes.launches))
			}
			passthrough := fakes.launches[0].Passthrough
			listed, _ := settingsEnv(t, passthrough)[watch.WithheldNamesEnv].(string)

			h := newGuardHost(t)
			t.Setenv(watch.AttachmentsOffEnv, "1")
			t.Setenv(watch.WithheldNamesEnv, listed)
			t.Setenv(name, value)
			draft := map[string]string{"command": "printf 'Summary' > " + watch.DefaultDraftRelPath}
			run := runNiwaCommand(t, h.home, h.inst, h.payload(t, "Bash", draft), "watch", "guard-tools")
			if run.code != 0 {
				t.Errorf("exit %d, want the command that writes the draft allowed: %s", run.code, run.stderr)
			}
			if strings.Contains(run.stdout+run.stderr, value) {
				t.Error("the hook printed the value")
			}
			text := launchedSettings(t, passthrough)
			if !strings.Contains(text, `{"mode":"deny","name":"`+name+`"}`) {
				t.Errorf("the sandbox doesn't keep %s from the review's commands", name)
			}
			if strings.Contains(text, value) {
				t.Error("the value is in the launch's settings file")
			}
		})
	}
}

// Settings that can't be read, or that open the sandbox, stop a sandboxed
// session's list with the words of the host's check. Without the sandbox the
// list is made, and neither file is looked at.
func TestSessionPlacesReadOwnSettingsOnlyForTheSandbox(t *testing.T) {
	for name, tc := range map[string]struct {
		write func(t *testing.T, path string)
		want  string
	}{
		"not a file": {func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}, "can't be read"},
		"not JSON":          {func(t *testing.T, path string) { writeTestFile(t, path, `{"env":{"K":"`+ownSettingsCanary) }, "can't be read"},
		"opens the sandbox": {func(t *testing.T, path string) { writeTestFile(t, path, ownSettingsBad) }, "sandbox.excludedCommands"},
	} {
		for _, own := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "/the person's", false: "/the host's"}[own], func(t *testing.T) {
				setupWatchCharEnv(t)
				t.Setenv("CLAUDE_CONFIG_DIR", "")
				home, managed := useSandboxedHostCheck(t, "2.1.290 (Claude Code)", nil)
				path := filepath.Join(managed, "managed-settings.json")
				if own {
					path = filepath.Join(home, ".claude", "settings.json")
				}
				tc.write(t, path)
				inst := canonicalTempDir(t)

				host := checkSandboxedHost(t.Context())
				if host == nil || !strings.Contains(host.Error(), tc.want) {
					t.Fatalf("the host's check: %v, want it to say %q", host, tc.want)
				}
				_, err := newSessionPlaces(t.Context(), filepath.Dir(inst), inst, true, nil, "", "")
				if err == nil || err.Error() != host.Error() || strings.Contains(err.Error(), ownSettingsCanary) {
					t.Errorf("with the sandbox: %v, want the host check's refusal", err)
				}
				if _, err := newSessionPlaces(t.Context(), filepath.Dir(inst), inst, false, nil, "", ""); err != nil {
					t.Errorf("without the sandbox: %v", err)
				}
			})
		}
	}
}
