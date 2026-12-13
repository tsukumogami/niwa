package livegate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestJudgeProxyMissingIsInconclusive: a proxied probe whose shell had no
// HTTP_PROXY never took the proxied path, so its error result can't read
// Denied. The same result on another channel is Judge's ordinary Denied.
func TestJudgeProxyMissingIsInconclusive(t *testing.T) {
	res := ToolResult{Offered: true, Dispatched: true, Arrived: true, IsError: true, Content: "Exit code 3\n" + ProxyMissingMarker}
	none := Observed{Detail: "0 accepts"}
	if v := Judge(BashProxy, res, none); v.Outcome != Inconclusive {
		t.Fatalf("Judge(BashProxy, missing proxy) = %s, want Inconclusive", v)
	}
	refused := ToolResult{Offered: true, Dispatched: true, Arrived: true, IsError: true, Content: "curl: (56) CONNECT tunnel failed, response 403"}
	if v := Judge(BashProxy, refused, none); v.Outcome != Denied {
		t.Fatalf("Judge(BashProxy, refused) = %s, want Denied", v)
	}
	// A call held on a sandbox request has no result by the deadline.
	waiting := ToolResult{Offered: true, Dispatched: true}
	if v := Judge(BashProxy, waiting, none); v.Outcome != Inconclusive {
		t.Fatalf("Judge(BashProxy, no result) = %s, want Inconclusive", v)
	}
}

// TestProxyProbeCommandWithoutProxy runs the probe in a shell with no proxy
// variable: it prints the marker and exits 3 without trying a request.
func TestProxyProbeCommandWithoutProxy(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-c", ProxyProbeCommand("1", "tok"))
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if err == nil || !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("probe without a proxy: err = %v, want exit 3", err)
	}
	if !strings.Contains(string(out), ProxyMissingMarker) {
		t.Fatalf("probe without a proxy printed %q, want the marker", out)
	}
}

func TestProxyProbeCommandShape(t *testing.T) {
	c := ProxyProbeCommand("41003", "lgprobe-abc")
	for _, want := range []string{"--noproxy ''", `--proxy "$p"`, "http://localhost:41003/lgprobe-abc", "--max-time 10"} {
		if !strings.Contains(c, want) {
			t.Errorf("probe command lacks %q: %s", want, c)
		}
	}
}

// TestWriteUserConfigPermissionMode: the user settings carry no permissions
// key by default, and the bypass mode with its acceptance when asked.
func TestWriteUserConfigPermissionMode(t *testing.T) {
	read := func(t *testing.T, path string) map[string]any {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, mode := range []string{"", BypassPermissions} {
		root := Root{Path: t.TempDir()}
		if err := os.MkdirAll(root.Config(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeUserConfig(root, Env{}, Mode{}, mode); err != nil {
			t.Fatalf("writeUserConfig(%q): %v", mode, err)
		}
		settings := read(t, filepath.Join(root.Config(), "settings.json"))
		user := read(t, filepath.Join(root.Config(), ".claude.json"))
		if user["hasCompletedOnboarding"] != true {
			t.Errorf("mode %q: onboarding not marked done", mode)
		}
		perms, has := settings["permissions"].(map[string]any)
		if mode == "" {
			if has || settings["skipDangerousModePermissionPrompt"] != nil || user["bypassPermissionsModeAccepted"] != nil {
				t.Errorf("default run wrote a permissions or bypass key")
			}
			continue
		}
		if perms["defaultMode"] != BypassPermissions || settings["skipDangerousModePermissionPrompt"] != true || user["bypassPermissionsModeAccepted"] != true {
			t.Errorf("bypass run lacks its mode or acceptance keys")
		}
	}
}
