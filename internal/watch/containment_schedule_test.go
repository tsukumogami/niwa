package watch

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// Scheduling adds places a review session could try to persist through: the
// install record and outcome record under ~/.niwa, the systemd user unit
// directory, the launchd agent directory and the user crontab. These tests
// back the claim that the review settings a staged session gets deny each.

// scheduleTargets are the writes a review session could use to change what a
// schedule runs.
func scheduleTargets(home string) map[string]string {
	return map[string]string{
		"install record":  filepath.Join(home, ".niwa", "w-0123", "watch-schedule.json"),
		"pass lock":       filepath.Join(home, ".niwa", "locks", "w-0123.lock"),
		"systemd service": filepath.Join(home, ".config", "systemd", "user", "niwa-watch-x.service"),
		"systemd timer":   filepath.Join(home, ".config", "systemd", "user", "niwa-watch-x.timer"),
		"launchd agent":   filepath.Join(home, "Library", "LaunchAgents", "dev.niwa.watch.x.plist"),
	}
}

// TestReviewSettings_DenyScheduleFileWrites: the file tools' writes to
// ~/.niwa and the two unit directories are denied in the hard-deny posture
// and become a prompt to the developer, never an allow, in the ask posture.
func TestReviewSettings_DenyScheduleFileWrites(t *testing.T) {
	inst := t.TempDir()
	home := t.TempDir()
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatal(err)
	}
	if err := VerifyReviewSettings(readSettings(t, inst), inst, true, testReadPlaces(inst)); err != nil {
		t.Fatalf("review settings don't verify: %v", err)
	}
	for name, target := range scheduleTargets(home) {
		for _, tool := range []string{"Write", "Edit", "MultiEdit"} {
			payload := `{"tool_name":"` + tool + `","tool_input":{"file_path":"` + target + `"}}`
			t.Run(name+"/"+tool, func(t *testing.T) {
				if got := decide(t, inst, payload); got != 2 {
					t.Errorf("a %s to %s exited %d, want 2 (denied)", tool, target, got)
				}
				code, out := decideAsk(t, inst, payload)
				if code == 0 && decisionOf(t, out) == "allow" {
					t.Errorf("the ask posture allowed a %s to %s", tool, target)
				}
				if code == 0 && decisionOf(t, out) != "ask" {
					t.Errorf("the ask posture gave %q for a %s to %s, want ask", decisionOf(t, out), tool, target)
				}
			})
		}
	}
}

// TestReviewSettings_CrontabRunsSandboxed: a Bash `crontab -` in a sandboxed
// review runs inside the no-egress sandbox with no way out of it, so it can't
// install a crontab. The sandbox is required (failIfUnavailable), there is no
// unsandboxed escape, no command is excluded from it, no unix socket is
// allowed, and no permission rule lets crontab run.
func TestReviewSettings_CrontabRunsSandboxed(t *testing.T) {
	inst := t.TempDir()
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, inst)

	sb, ok := got["sandbox"].(map[string]any)
	if !ok {
		t.Fatal("no sandbox stanza")
	}
	if sb["enabled"] != true {
		t.Error("sandbox not enabled")
	}
	if sb["failIfUnavailable"] != true {
		t.Error("sandbox doesn't refuse to run without the sandbox")
	}
	if sb["allowUnsandboxedCommands"] != false {
		t.Error("sandbox leaves the unsandboxed escape open")
	}
	if _, ok := sb["excludedCommands"]; ok {
		t.Errorf("sandbox excludes commands: %v", sb["excludedCommands"])
	}
	net, _ := sb["network"].(map[string]any)
	for key := range net {
		if strings.Contains(strings.ToLower(key), "unix") {
			t.Errorf("sandbox network allows unix sockets through %q", key)
		}
	}
	if domains, _ := net["allowedDomains"].([]any); len(domains) != 0 {
		t.Errorf("sandbox network allows domains %v", domains)
	}

	perms, _ := got["permissions"].(map[string]any)
	allow, _ := perms["allow"].([]any)
	for _, rule := range allow {
		s, _ := rule.(string)
		if strings.Contains(s, "crontab") || s == "Bash" || s == "Bash(*)" {
			t.Errorf("a permission rule lets crontab run outside review: %q", s)
		}
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "crontab") {
		t.Errorf("review settings name crontab: %s", raw)
	}
}
