package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// writePlugin makes a plugin directory under t's temp dir holding files, each
// path relative to the plugin, and returns it. A plugin always gets a
// manifest unless files names one.
func writePlugin(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if _, ok := files[launchplan.PluginManifestPath]; !ok {
		files[launchplan.PluginManifestPath] = `{"name":"p"}`
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// bunkiStyleHooks is a hooks.json laid out the way a desktop app that holds
// permission requests open writes its plugin: one PermissionRequest command
// hook for every tool.
const bunkiStyleHooks = `{
  "hooks": {
    "PermissionRequest": [
      {
        "matcher": "*",
        "hooks": [
          {"type": "command", "timeout": 2760, "command": "d='/data'; p=$(cat \"$d/hook-path\" 2>/dev/null) && [ -x \"$p\" ] && cd \"$d\" && \"$p\" hook; exit 0"}
        ]
      }
    ]
  }
}
`

const otherHooks = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"true"}]}]}}`

func TestPluginHoldsPermissionHook(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   map[string]string
		owned   bool
		wantErr bool
	}{
		{"hooks.json with a PermissionRequest hook", map[string]string{pluginHooksDefault: bunkiStyleHooks}, true, false},
		{"hooks.json with other hooks only", map[string]string{pluginHooksDefault: otherHooks}, false, false},
		{"no hooks at all", map[string]string{}, false, false},
		{"a manifest naming a hooks file", map[string]string{
			launchplan.PluginManifestPath: `{"name":"p","hooks":"./config/h.json"}`,
			"config/h.json":               bunkiStyleHooks,
		}, true, false},
		{"a manifest naming hooks files by the plugin root", map[string]string{
			launchplan.PluginManifestPath: `{"name":"p","hooks":["${CLAUDE_PLUGIN_ROOT}/a.json","./b.json"]}`,
			"a.json":                      otherHooks,
			"b.json":                      bunkiStyleHooks,
		}, true, false},
		{"an inline manifest hooks object", map[string]string{
			launchplan.PluginManifestPath: `{"name":"p","hooks":{"hooks":{"PermissionRequest":[]}}}`,
		}, true, false},
		{"an inline manifest event map", map[string]string{
			launchplan.PluginManifestPath: `{"name":"p","hooks":{"PermissionRequest":[]}}`,
		}, true, false},
		{"hooks.json beside a manifest naming another file", map[string]string{
			launchplan.PluginManifestPath: `{"name":"p","hooks":"./other.json"}`,
			"other.json":                  otherHooks,
			pluginHooksDefault:            bunkiStyleHooks,
		}, true, false},
		{"no manifest", map[string]string{launchplan.PluginManifestPath: ""}, false, true},
		{"a manifest that doesn't parse", map[string]string{launchplan.PluginManifestPath: `{`}, false, true},
		{"a hooks.json that doesn't parse", map[string]string{pluginHooksDefault: `[`}, false, true},
		{"a hooks value that isn't an object", map[string]string{pluginHooksDefault: `{"hooks":[]}`}, false, true},
		{"a manifest naming a missing file", map[string]string{launchplan.PluginManifestPath: `{"name":"p","hooks":"./gone.json"}`}, false, true},
		{"a manifest naming a file outside the plugin", map[string]string{launchplan.PluginManifestPath: `{"name":"p","hooks":"../x.json"}`}, false, true},
		{"a manifest naming an absolute file", map[string]string{launchplan.PluginManifestPath: `{"name":"p","hooks":"/etc/hosts"}`}, false, true},
		{"a manifest hooks value of an odd shape", map[string]string{launchplan.PluginManifestPath: `{"name":"p","hooks":3}`}, false, true},
		{"a manifest naming as many hooks paths as are read", map[string]string{
			launchplan.PluginManifestPath: `{"name":"p","hooks":["./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json"]}`,
			"h.json":                      bunkiStyleHooks,
		}, true, false},
		{"a manifest naming more hooks paths than are read", map[string]string{
			launchplan.PluginManifestPath: `{"name":"p","hooks":["./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json","./h.json"]}`,
			"h.json":                      bunkiStyleHooks,
		}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writePlugin(t, tc.files)
			if body, ok := tc.files[launchplan.PluginManifestPath]; ok && body == "" {
				if err := os.Remove(filepath.Join(dir, launchplan.PluginManifestPath)); err != nil {
					t.Fatal(err)
				}
			}
			owned, err := pluginHoldsPermissionHook(dir)
			if owned != tc.owned || (err != nil) != tc.wantErr {
				t.Fatalf("owned, err = %v, %v; want %v, error %v", owned, err, tc.owned, tc.wantErr)
			}
		})
	}
}

func TestPluginHoldsPermissionHookRefusesAFIFO(t *testing.T) {
	dir := writePlugin(t, map[string]string{})
	if err := os.MkdirAll(filepath.Join(dir, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, pluginHooksDefault), 0o600); err != nil {
		t.Skipf("no FIFO here: %v", err)
	}
	if owned, err := pluginHoldsPermissionHook(dir); owned || err == nil {
		t.Fatalf("owned, err = %v, %v; want an error", owned, err)
	}
}

func TestPluginDirsHoldPermissionHook(t *testing.T) {
	owned := writePlugin(t, map[string]string{pluginHooksDefault: bunkiStyleHooks})
	plain := writePlugin(t, map[string]string{})
	gone := filepath.Join(t.TempDir(), "gone")
	for _, tc := range []struct {
		name    string
		dirs    []string
		owned   bool
		wantErr bool
	}{
		{"none", nil, false, false},
		{"plain only", []string{plain}, false, false},
		{"an owner after a plain one", []string{plain, owned}, true, false},
		{"an owner beside one that's gone", []string{gone, owned}, true, false},
		{"one that's gone", []string{plain, gone}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pluginDirsHoldPermissionHook(tc.dirs)
			if got != tc.owned || (err != nil) != tc.wantErr {
				t.Fatalf("owned, err = %v, %v; want %v, error %v", got, err, tc.owned, tc.wantErr)
			}
		})
	}
}

// observerPromptOwner reads the plugin directories from the session's launch
// record, and fails safe when there is no record to read.
func TestObserverPromptOwnerReadsTheLaunchRecord(t *testing.T) {
	owned := writePlugin(t, map[string]string{pluginHooksDefault: bunkiStyleHooks})
	plain := writePlugin(t, map[string]string{})
	gone := filepath.Join(t.TempDir(), "gone")
	for _, tc := range []struct {
		name string
		env  *workspace.LaunchEnvironment
		want observe.PromptOwner
	}{
		{"no environment", nil, observe.PromptOwnerNone},
		{"plain plugin", &workspace.LaunchEnvironment{PluginDirs: []string{plain}}, observe.PromptOwnerNone},
		{"a PermissionRequest hook", &workspace.LaunchEnvironment{PluginDirs: []string{plain, owned}}, observe.PromptOwnerOther},
		{"a plugin directory that's gone", &workspace.LaunchEnvironment{PluginDirs: []string{gone}}, observe.PromptOwnerUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			rec := workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: resumeTestSessionID, Environment: tc.env}
			if err := workspace.WriteLaunchRecord(root, rec); err != nil {
				t.Fatal(err)
			}
			got := observerPromptOwner(observe.Marker{SessionID: resumeTestSessionID, WorkspaceRoot: root})
			if got != tc.want {
				t.Fatalf("owner = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("no launch record", func(t *testing.T) {
		got := observerPromptOwner(observe.Marker{SessionID: resumeTestSessionID, WorkspaceRoot: t.TempDir()})
		if got != observe.PromptOwnerUnreadable {
			t.Fatalf("owner = %v, want unreadable", got)
		}
	})
	t.Run("a launch record that doesn't parse", func(t *testing.T) {
		root := t.TempDir()
		if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: resumeTestSessionID}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workspace.LaunchDir(root), resumeTestDispatchID+".json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := observerPromptOwner(observe.Marker{SessionID: resumeTestSessionID, WorkspaceRoot: root})
		if got != observe.PromptOwnerUnreadable {
			t.Fatalf("owner = %v, want unreadable", got)
		}
	})
}

// withPromptOwner makes the act's re-read of the owner give owner.
func withPromptOwner(t *testing.T, owner observe.PromptOwner) {
	t.Helper()
	prev := observePromptOwnerNow
	observePromptOwnerNow = func(observe.Marker) observe.PromptOwner { return owner }
	t.Cleanup(func() { observePromptOwnerNow = prev })
}

// An act on a permission prompt whose owner reads as another, or can't be
// read, just before the stop is refused with the table's word and never stops
// the session.
func TestObserverUnstickRefusesAnOwnedPromptBeforeTheStop(t *testing.T) {
	for _, tc := range []struct {
		owner observe.PromptOwner
		want  observe.DecisionReason
	}{
		{observe.PromptOwnerOther, observe.WhyPromptOwned},
		{observe.PromptOwnerUnreadable, observe.WhyPromptOwnerUnreadable},
	} {
		t.Run(string(tc.want), func(t *testing.T) {
			rf := newRetaskFixture(t, permissionPrompt)
			withAuthority(t, rf, authority.Autonomous)
			rf.writeTranscriptLines(t, promptLines()...)
			withFacts(t, autoFacts)
			withPromptOwner(t, tc.owner)
			res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow})
			if res.Reason != string(tc.want) || res.State != string(tc.want) || res.Sent || res.Stopped {
				t.Fatalf("result = %+v, want a refusal with %s and no stop", res, tc.want)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
				t.Errorf("a refused act made %d stop and %d wake calls", stops, wakes)
			}
		})
	}
}

// The owner is the last read before the stop: an act the other pre-stop
// checks refuse never reads it.
func TestObserverUnstickReadsTheOwnerAfterTheOtherChecks(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	withAuthority(t, rf, authority.Autonomous)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	prev := observePromptOwnerNow
	read := 0
	observePromptOwnerNow = func(observe.Marker) observe.PromptOwner {
		read++
		return observe.PromptOwnerOther
	}
	t.Cleanup(func() { observePromptOwnerNow = prev })
	res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: func() bool { return false }})
	if res.Reason != string(observe.WhyDisarmed) || res.Stopped {
		t.Fatalf("result = %+v, want a disarmed refusal and no stop", res)
	}
	if read != 0 {
		t.Fatalf("the owner was read %d times before the other checks passed", read)
	}
}

// The owner covers a question dialog too, and only a finishing wake is
// exempt from it.
func TestPromptOwnerRefusalCoversEveryDialogButAFinishingWake(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	withAuthority(t, rf, authority.Autonomous)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	withPromptOwner(t, observe.PromptOwnerOther)
	var hr *retaskHookRefusal
	if err := promptOwnerRefusal(unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassQuestionDialog}); !errors.As(err, &hr) || hr.Reason != string(observe.WhyPromptOwned) {
		t.Fatalf("refusal for a question dialog = %v, want prompt-owned", err)
	}
	for _, class := range []observe.Class{observe.ClassPermissionPrompt, observe.ClassQuestionDialog} {
		if err := promptOwnerRefusal(unstickMarker(rf), observe.UnstickRequest{Class: class, Finish: true}); err != nil {
			t.Fatalf("a finishing wake on %s was refused: %v", class, err)
		}
	}
}
