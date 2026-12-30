package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The resume tests run `niwa resume` against a scratch workspace whose one
// repository is a local bare repository, with a stub `claude` first on PATH.
// HOME, the XDG directories and CLAUDE_CONFIG_DIR all point into the test's
// temp directory, so nothing reaches the developer's own workspace, Claude
// Code jobs directory or trust file, and Claude Code's session listing is a
// seam the tests answer.

const (
	resumeTestDispatchID = "0b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
	resumeTestSessionID  = "11111111-2222-4333-8444-555555555555"
	resumeTestInstance   = "rs+work-0123abcd"
	resumeTestName       = "work-0123abcd"
	resumeTestPassName   = "RESUME_TEST_ANCHOR"
)

// resumeStubScript is the stub `claude`. Every call appends one line per
// argument to $RESUME_STUB_LOG, closing with "--end--", and records whether
// the session mapping already existed. A resume launch also writes the job
// record dispatch's capture reads, under $HOME/.claude/jobs. The wake
// variables are logged ahead of the arguments: a line after an "arg:" line
// that no other prefix claims is read as more of that argument, so lines
// logged after the arguments would join the prompt lastResumePrompt returns.
const resumeStubScript = `#!/bin/sh
[ "$*" = --version ] && exit 1
{
  echo "wake:${KOTO_WAKE_WATCHER-unset}"
  echo "wake-on:${KOTO_WAKE_WATCHER_ON-unset}"
  for a in "$@"; do printf 'arg:%s\n' "$a"; done
  if [ -f "$RESUME_STUB_MAPPING" ]; then echo mapping:yes; else echo mapping:no; fi
  echo "env:$RESUME_TEST_ANCHOR"
  echo --end--
} >> "$RESUME_STUB_LOG"
sid=""
prev=""
for a in "$@"; do
  [ "$prev" = --resume ] && sid="$a"
  prev="$a"
done
if [ -n "$sid" ]; then
  short=$(printf '%s' "$sid" | cut -c1-8)
  mkdir -p "$HOME/.claude/jobs/$short"
  printf '{"cwd":"%s","sessionId":"%s"}' "$(pwd -P)" "$sid" > "$HOME/.claude/jobs/$short/state.json"
fi
exit 0
`

type resumeFixture struct {
	root     string
	home     string
	trust    string
	log      string
	bareHead string
	sessions []removalpass.ClaudeSessionRow
	listErr  error
}

func newResumeFixture(t *testing.T, extraTOML string) *resumeFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	f := &resumeFixture{}
	f.home = canonicalTempDir(t)
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.home, "xdg-config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(f.home, "xdg-state"))
	claudeConfig := filepath.Join(f.home, "claude-config")
	if err := os.MkdirAll(claudeConfig, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeConfig)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GITHUB_TOKEN", "test-token-not-used")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("NIWA_REAP_KEY", "")
	f.trust = filepath.Join(claudeConfig, ".claude.json")

	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return f.home }
	prevList := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return f.sessions, f.listErr }
	prevTimeout := resumeCaptureTimeout
	resumeCaptureTimeout = 2 * time.Second
	t.Cleanup(func() {
		enginebase.HomeDir = prevHome
		removalpass.ListClaudeSessionsFunc = prevList
		resumeCaptureTimeout = prevTimeout
	})

	// The stub claude, first on PATH.
	stubDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubDir, "claude"), []byte(resumeStubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.log = filepath.Join(t.TempDir(), "claude.log")
	t.Setenv("RESUME_STUB_LOG", f.log)
	t.Setenv(resumeTestPassName, "anchor-from-shell")

	// One repository, served from a local bare repository.
	src := filepath.Join(canonicalTempDir(t), "app")
	f.bareHead = scanInitGitRepoForCLITest(t, src)

	f.root = canonicalTempDir(t)
	toml := "[workspace]\nname = \"rs\"\n\n[groups.tools]\n\n[repos.app]\nurl = \"file://" + src + ".bare\"\ngroup = \"tools\"\n\n[claude]\ntrust_instances = true\n\n[session.dispatch_env]\npassthrough = [\"" + resumeTestPassName + "\"]\n" + extraTOML
	if err := os.MkdirAll(filepath.Join(f.root, config.ConfigDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, config.ConfigDir, config.ConfigFile), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	mapping := filepath.Join(f.root, workspace.StateDir, "sessions", resumeTestSessionID+".json")
	t.Setenv("RESUME_STUB_MAPPING", mapping)
	chdir(t, f.root)
	return f
}

// record is a launch record as a dispatch into resumeTestInstance writes it.
func (f *resumeFixture) record() workspace.LaunchRecord {
	return workspace.LaunchRecord{
		DispatchID:     resumeTestDispatchID,
		SessionID:      resumeTestSessionID,
		Agent:          string(agent.AgentClaude),
		InstanceName:   resumeTestInstance,
		PermissionMode: "default",
		SessionName:    resumeTestName,
		Model:          "opus",
		Settings:       `{"enabledMcpjsonServers":["docs"],"env":{"NIWA_REAP_KEY":"` + resumeTestDispatchID + `","` + resumeTestPassName + `":"anchor-recorded"}}`,
		Env:            map[string]string{config.ReapKeyEnv: resumeTestDispatchID, resumeTestPassName: "anchor-recorded"},
		WrittenAt:      time.Now().UTC().Add(-time.Hour),
	}
}

func (f *resumeFixture) writeRecord(t *testing.T, rec workspace.LaunchRecord) {
	t.Helper()
	if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
}

func (f *resumeFixture) instancePath() string { return filepath.Join(f.root, resumeTestInstance) }

// writeTranscript gives the session the transcript Claude Code keeps for it.
func (f *resumeFixture) writeTranscript(t *testing.T, sessionID string) {
	t.Helper()
	p := sessionattach.TranscriptPath(f.home, f.instancePath(), sessionID)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// presentInstance puts a minimal instance at the record's path.
func (f *resumeFixture) presentInstance(t *testing.T) {
	t.Helper()
	if err := writeMinimalInstanceState(f.instancePath()); err != nil {
		t.Fatal(err)
	}
}

func (f *resumeFixture) setHostMode(t *testing.T, mode string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[global]\ndispatch_permission_mode = \"" + mode + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// calls returns the stub's recorded calls, each its argument list plus the
// mapping and env lines.
func (f *resumeFixture) calls(t *testing.T) [][]string {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	var cur []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line == "--end--" {
			out = append(out, cur)
			cur = nil
			continue
		}
		cur = append(cur, line)
	}
	return out
}

func runResumeCmd(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())
	runErr := runResume(cmd, args)
	return outBuf.String(), errBuf.String(), runErr
}

func trustHolds(t *testing.T, trustFile, path string) bool {
	t.Helper()
	data, err := os.ReadFile(trustFile)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Projects map[string]json.RawMessage `json:"projects"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("trust file does not parse: %v\n%s", err, data)
	}
	_, ok := doc.Projects[path]
	return ok
}

func argsOf(call []string) []string {
	var args []string
	for _, l := range call {
		if a, ok := strings.CutPrefix(l, "arg:"); ok {
			args = append(args, a)
		}
	}
	return args
}

func TestResumeRestoresDestroyedInstance(t *testing.T) {
	f := newResumeFixture(t, "")
	rec := f.record()
	f.writeRecord(t, rec)
	f.writeTranscript(t, resumeTestSessionID)

	stdout, stderr, err := runResumeCmd(t, resumeTestInstance, "-carry on")
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}

	// The directory is back at its original path, holding the repository.
	if _, err := os.Stat(filepath.Join(f.instancePath(), "tools", "app", "README.md")); err != nil {
		t.Fatalf("instance not restored at %s: %v", f.instancePath(), err)
	}
	if !trustHolds(t, f.trust, f.instancePath()) {
		t.Errorf("no Claude trust entry for %s in %s", f.instancePath(), f.trust)
	}

	calls := f.calls(t)
	var launches [][]string
	for _, c := range calls {
		if len(argsOf(c)) > 0 && argsOf(c)[0] == "--bg" {
			launches = append(launches, c)
		}
	}
	if len(launches) != 1 {
		t.Fatalf("stub claude launched %d times, want 1: %q", len(launches), calls)
	}
	want := []string{"--bg", "--resume", resumeTestSessionID,
		"--permission-mode", "default",
		"--name=" + resumeTestName,
		"--model=opus",
		"--settings", rec.Settings,
		"--", "-carry on"}
	if got := argsOf(launches[0]); strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("launch argv\n got %q\nwant %q", got, want)
	}
	if !listHas(launches[0], "mapping:yes") {
		t.Errorf("the session mapping was not written before the launch: %q", launches[0])
	}
	if !listHas(launches[0], "env:anchor-recorded") {
		t.Errorf("the worker did not get the recorded environment value: %q", launches[0])
	}

	for _, w := range []string{
		"Resumed session " + resumeTestSessionID,
		"permission mode: default",
		"tools/app at " + f.bareHead,
		"unpushed work",
	} {
		if !strings.Contains(stdout, w) {
			t.Errorf("stdout lacks %q:\n%s", w, stdout)
		}
	}

	m, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID)
	if err != nil {
		t.Fatalf("no session mapping: %v", err)
	}
	if m.DispatchID != resumeTestDispatchID || m.InstancePath != f.instancePath() || m.Origin != workspace.MappingOriginDispatch {
		t.Errorf("mapping = %+v", m)
	}
}

func TestResumeBySessionIDAndNameWithPresentDirectory(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)

	for _, arg := range []string{resumeTestSessionID, resumeTestName} {
		stdout, stderr, err := runResumeCmd(t, arg)
		if err != nil {
			t.Fatalf("resume %s: %v\nstderr:\n%s", arg, err, stderr)
		}
		if strings.Contains(stdout, "Restored") {
			t.Errorf("resume %s restored a present instance:\n%s", arg, stdout)
		}
		if !strings.Contains(stdout, "Resumed session "+resumeTestSessionID) {
			t.Errorf("resume %s: stdout lacks the session id:\n%s", arg, stdout)
		}
	}
	if _, err := os.Stat(f.trust); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a trust entry was written for a present instance (%v)", err)
	}
	calls := f.calls(t)
	if len(calls) != 2 {
		t.Fatalf("stub claude called %d times, want 2: %q", len(calls), calls)
	}
	for _, c := range calls {
		args := argsOf(c)
		if len(args) < 3 || args[1] != "--resume" || args[2] != resumeTestSessionID {
			t.Errorf("call did not resume %s: %q", resumeTestSessionID, args)
		}
		if listHas(args, "--") {
			t.Errorf("a resume with no prompt passed a separator: %q", args)
		}
	}
}

func TestResumePermissionModeIsTheStricter(t *testing.T) {
	cases := []struct {
		recorded, current string
		want              string
		notice            bool
	}{
		{"bypassPermissions", "default", "default", true},
		{"acceptEdits", "plan", "plan", true},
		{"acceptEdits", "bypassPermissions", "acceptEdits", false},
		{"default", "default", "default", false},
		// No current mode at all: the downgrade spells "default" out rather
		// than leaving the mode to the agent's own settings.
		{"bypassPermissions", "", "default", true},
	}
	for _, c := range cases {
		t.Run(c.recorded+"_then_"+c.current, func(t *testing.T) {
			f := newResumeFixture(t, "")
			rec := f.record()
			rec.PermissionMode = c.recorded
			f.writeRecord(t, rec)
			f.writeTranscript(t, resumeTestSessionID)
			f.presentInstance(t)
			if c.current != "" {
				f.setHostMode(t, c.current)
			}

			stdout, stderr, err := runResumeCmd(t, resumeTestInstance)
			if err != nil {
				t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
			}
			calls := f.calls(t)
			if len(calls) != 1 {
				t.Fatalf("stub claude called %d times: %q", len(calls), calls)
			}
			args := argsOf(calls[0])
			i := indexOf(args, "--permission-mode")
			if i < 0 || i+1 >= len(args) || args[i+1] != c.want {
				t.Errorf("launched %q, want --permission-mode %s", args, c.want)
			}
			if !strings.Contains(stdout, "permission mode: "+c.want) {
				t.Errorf("stdout lacks the mode %s:\n%s", c.want, stdout)
			}
			hasNotice := strings.Contains(stderr, "instead of the recorded")
			if hasNotice != c.notice {
				t.Errorf("notice printed = %v, want %v:\n%s", hasNotice, c.notice, stderr)
			}
			if c.notice && !(strings.Contains(stderr, c.recorded) && strings.Contains(stderr, c.want)) {
				t.Errorf("notice does not name both modes:\n%s", stderr)
			}
			// The launch record now holds the mode the worker runs in, so
			// `niwa authority check` never reports the wider recorded one.
			after, err := workspace.ReadLaunchRecord(f.root, rec.DispatchID)
			if err != nil {
				t.Fatal(err)
			}
			wantRecorded := c.recorded
			if c.notice {
				wantRecorded = c.want
			}
			if after.PermissionMode != wantRecorded {
				t.Errorf("launch record permission_mode = %q after resume, want %q", after.PermissionMode, wantRecorded)
			}
		})
	}
}

// TestResumeRecordsDowngradedModeBeforeLaunch: a downgraded mode is in the
// launch record before the worker starts, so a session-start hook the
// relaunch runs never reads the wider recorded mode; a launch that fails
// puts the recorded mode back, since no worker runs in the narrower one.
func TestResumeRecordsDowngradedModeBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		launchErr error
		wantAfter string
	}{
		{"launched", nil, "default"},
		{"launch fails", errors.New("the launcher exited 1"), "bypassPermissions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			rec := f.record()
			rec.PermissionMode = "bypassPermissions"
			f.writeRecord(t, rec)
			f.writeTranscript(t, resumeTestSessionID)
			f.presentInstance(t)
			f.setHostMode(t, "default")

			atLaunch := ""
			prevLaunch := resumeLaunchFunc
			resumeLaunchFunc = func(ctx context.Context, bin string, args []string, dir string, env []string) error {
				got, err := workspace.ReadLaunchRecord(f.root, rec.DispatchID)
				if err != nil {
					t.Errorf("reading the launch record at launch: %v", err)
				}
				atLaunch = got.PermissionMode
				if tc.launchErr != nil {
					return tc.launchErr
				}
				return prevLaunch(ctx, bin, args, dir, env)
			}
			t.Cleanup(func() { resumeLaunchFunc = prevLaunch })

			_, stderr, err := runResumeCmd(t, resumeTestInstance)
			if (err != nil) != (tc.launchErr != nil) {
				t.Fatalf("resume error %v, want an error %v\nstderr:\n%s", err, tc.launchErr != nil, stderr)
			}
			if atLaunch != "default" {
				t.Errorf("launch record permission_mode = %q when the worker launched, want the downgraded default", atLaunch)
			}
			after, err := workspace.ReadLaunchRecord(f.root, rec.DispatchID)
			if err != nil {
				t.Fatal(err)
			}
			if after.PermissionMode != tc.wantAfter {
				t.Errorf("launch record permission_mode = %q after the resume, want %q", after.PermissionMode, tc.wantAfter)
			}
		})
	}
}

// A launch record whose settings carry disabledMcpjsonServers, the servers a
// dispatch's share left out, resumes, and the list is checked like the
// approval list.
func TestResumeDisabledMCPServers(t *testing.T) {
	withDisabled := func(list string) workspace.LaunchRecord {
		f := (&resumeFixture{}).record()
		f.Settings = strings.Replace(f.Settings, `{"enabledMcpjsonServers":["docs"],`, `{"disabledMcpjsonServers":`+list+`,"enabledMcpjsonServers":["docs"],`, 1)
		return f
	}
	t.Run("accepted", func(t *testing.T) {
		f := newResumeFixture(t, "")
		f.writeRecord(t, withDisabled(`["s2"]`))
		f.writeTranscript(t, resumeTestSessionID)
		f.presentInstance(t)
		if _, stderr, err := runResumeCmd(t, resumeTestSessionID); err != nil {
			t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
		}
		if calls := f.calls(t); len(calls) != 1 {
			t.Fatalf("stub claude called %d times, want 1", len(calls))
		}
	})
	for name, list := range map[string]string{"not a list": `"s2"`, "bad name": `["bad name"]`} {
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			f.writeRecord(t, withDisabled(list))
			f.writeTranscript(t, resumeTestSessionID)
			f.presentInstance(t)
			_, _, err := runResumeCmd(t, resumeTestSessionID)
			if err == nil || !strings.Contains(err.Error(), config.DisabledMcpjsonServersKey) {
				t.Fatalf("resume err = %v, want a refusal naming %s", err, config.DisabledMcpjsonServersKey)
			}
			if calls := f.calls(t); len(calls) != 0 {
				t.Errorf("stub claude called %d times on a refused record", len(calls))
			}
		})
	}
}

func TestResumeRefusals(t *testing.T) {
	cases := []struct {
		name     string
		arg      string
		present  bool
		setup    func(t *testing.T, f *resumeFixture)
		want     string
		alsoWant string
	}{
		{
			name: "no launch record",
			arg:  "rs+other-89abcdef",
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
			},
			want: "no launch record",
		},
		{
			name: "two matching records",
			arg:  resumeTestName,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
				other := f.record()
				other.DispatchID = "9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
				other.SessionID = "99999999-2222-4333-8444-555555555555"
				other.InstanceName = "rs+work-89abcdef"
				f.writeRecord(t, other)
			},
			want:     "rs+work-89abcdef",
			alsoWant: resumeTestInstance,
		},
		{
			name: "gone transcript",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
			},
			want: "transcript",
		},
		{
			name: "running session",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
				f.writeTranscript(t, resumeTestSessionID)
				f.sessions = []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: resumeTestSessionID, PID: 4242}}
			},
			want: "still running",
		},
		{
			name: "file at the original path",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
				f.writeTranscript(t, resumeTestSessionID)
				if err := os.WriteFile(f.instancePath(), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			present: true,
			want:    "occupies",
		},
		{
			name: "directory without the instance's state",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
				f.writeTranscript(t, resumeTestSessionID)
				if err := os.MkdirAll(f.instancePath(), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			present: true,
			want:    "occupies",
		},
		{
			name: "symlink at the original path",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
				f.writeTranscript(t, resumeTestSessionID)
				target := t.TempDir()
				if err := writeMinimalInstanceState(target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, f.instancePath()); err != nil {
					t.Fatal(err)
				}
			},
			present: true,
			want:    "occupies",
		},
		{
			name: "environment name no longer passed",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				rec := f.record()
				rec.Env["RESUME_DROPPED_NAME"] = "x"
				f.writeRecord(t, rec)
				f.writeTranscript(t, resumeTestSessionID)
			},
			want: "RESUME_DROPPED_NAME",
		},
		{
			name: "settings key dispatch never emits",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				rec := f.record()
				rec.Settings = `{"hooks":{"Stop":[]}}`
				f.writeRecord(t, rec)
				f.writeTranscript(t, resumeTestSessionID)
			},
			want: `"hooks"`,
		},
		{
			name: "model not starting with a letter or digit",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				rec := f.record()
				rec.Model = "--dangerously-skip-permissions"
				f.writeRecord(t, rec)
				f.writeTranscript(t, resumeTestSessionID)
			},
			want: "model",
		},
		{
			name: "session name not starting with a letter or digit",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				rec := f.record()
				rec.SessionName = "-x"
				f.writeRecord(t, rec)
				f.writeTranscript(t, resumeTestSessionID)
			},
			want: "session name",
		},
		{
			name: "recorded mode Claude Code doesn't have",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				rec := f.record()
				rec.PermissionMode = "yolo"
				f.writeRecord(t, rec)
				f.writeTranscript(t, resumeTestSessionID)
			},
			want: "yolo",
		},
		{
			name: "record not mode 0600",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
				f.writeTranscript(t, resumeTestSessionID)
				p := filepath.Join(workspace.LaunchDir(f.root), resumeTestDispatchID+".json")
				if err := os.Chmod(p, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "mode",
		},
		{
			// The listing reads neither record, so resume can't tell which
			// one the argument names; it names both rather than saying no
			// record names it.
			name: "two records that fail their file checks",
			arg:  "rs+no-such-instance",
			setup: func(t *testing.T, f *resumeFixture) {
				second := f.record()
				second.DispatchID = "7b1c2d3e-4f50-4a6b-8c7d-9e0f1a2b3c4d"
				second.InstanceName = "rs+other-0123abcd"
				for _, rec := range []workspace.LaunchRecord{f.record(), second} {
					f.writeRecord(t, rec)
					p := filepath.Join(workspace.LaunchDir(f.root), rec.DispatchID+".json")
					if err := os.Chmod(p, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			},
			want: "2 launch records fail them",
		},
		{
			name: "record that is a symlink",
			arg:  resumeTestInstance,
			setup: func(t *testing.T, f *resumeFixture) {
				f.writeRecord(t, f.record())
				f.writeTranscript(t, resumeTestSessionID)
				p := filepath.Join(workspace.LaunchDir(f.root), resumeTestDispatchID+".json")
				moved := filepath.Join(t.TempDir(), "rec.json")
				if err := os.Rename(p, moved); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(moved, p); err != nil {
					t.Fatal(err)
				}
			},
			want: "launch record",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			c.setup(t, f)
			_, stderr, err := runResumeCmd(t, c.arg)
			if err == nil {
				t.Fatalf("resume succeeded; want a refusal\nstderr:\n%s", stderr)
			}
			msg := err.Error()
			if !strings.Contains(msg, `"`+c.arg+`"`) {
				t.Errorf("refusal does not name the argument %q: %v", c.arg, msg)
			}
			if !strings.Contains(msg, c.want) {
				t.Errorf("refusal lacks %q: %v", c.want, msg)
			}
			if c.alsoWant != "" && !strings.Contains(msg, c.alsoWant) {
				t.Errorf("refusal lacks %q: %v", c.alsoWant, msg)
			}
			if calls := f.calls(t); len(calls) != 0 {
				t.Errorf("stub claude was called: %q", calls)
			}
			if !c.present {
				if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("something was created at %s (%v)", f.instancePath(), err)
				}
			}
			if _, err := os.Stat(f.trust); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a trust entry was written (%v)", err)
			}
			if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
				t.Errorf("a session mapping was written")
			}
		})
	}
}

// TestResumeRefusesStoppedWithJobEntry is the #461 repro: a worker whose job
// entry Claude Code still lists, stopped (its row has no pid and no status),
// in an instance that is still there. A resume that replays the recorded
// flags makes Claude Code start a copy of it, so resume refuses and points at
// niwa retask, which continues the same session.
func TestResumeRefusesStoppedWithJobEntry(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	f.listJob(t, "stopped", 0)
	mapping := filepath.Join(f.root, workspace.StateDir, "sessions", resumeTestSessionID+".json")
	before, err := os.ReadFile(mapping)
	if err != nil {
		t.Fatal(err)
	}

	_, stderr, err := runResumeCmd(t, resumeTestInstance, "BRAVO")
	for _, c := range f.calls(t) {
		if args := argsOf(c); len(args) > 0 && args[0] == "--bg" {
			t.Errorf("niwa resume launched a stopped worker whose job entry Claude Code still lists, which starts a copy: %q", args)
		}
	}
	if err == nil {
		t.Fatalf("niwa resume succeeded on a stopped worker whose job entry is still listed; want a refusal naming niwa retask\nstderr:\n%s", stderr)
	}
	msg := err.Error()
	if !strings.Contains(msg, "cannot resume") || !strings.Contains(msg, "with niwa retask "+resumeTestInstance) {
		t.Errorf("refusal does not say cannot resume and name niwa retask: %v", msg)
	}
	if after, err := os.ReadFile(mapping); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the session mapping changed (%v):\n%s\nwant\n%s", err, after, before)
	}
}

// TestResumeRunningRefusalNamesRetask: a resume of a running worker points at
// both ways to reach it, attaching and handing it a task in place.
func TestResumeRunningRefusalNamesRetask(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	f.listJob(t, "done", 4242)

	_, _, err := runResumeCmd(t, resumeTestInstance)
	if err == nil {
		t.Fatal("resume succeeded on a running worker")
	}
	for _, w := range []string{"still running", "niwa sessions rs+work-0123abcd --last-message", "with niwa retask rs+work-0123abcd <prompt> once its turn ends"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("refusal lacks %q: %v", w, err)
		}
	}
	if calls := f.calls(t); len(calls) != 0 {
		t.Errorf("stub claude was called: %q", calls)
	}
}

// TestResumeRefusalNamesVerb: the preamble resume and retask share words a
// refusal for the verb that asked.
func TestResumeRefusalNamesVerb(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	const arg = "rs+other-89abcdef"

	_, _, err := runResumeCmd(t, arg)
	if err == nil || !strings.HasPrefix(err.Error(), `niwa: error: cannot resume "`) {
		t.Errorf("resume refusal = %v, want it to start with cannot resume", err)
	}
	for verb, prefix := range map[string]string{
		verbResume: `niwa: error: cannot resume "` + arg + `": no launch record`,
		verbRetask: `niwa: error: cannot retask "` + arg + `": unknown-target: no launch record`,
	} {
		_, err := resolveLaunchRecord(f.root, verb, arg)
		if err == nil || !strings.HasPrefix(err.Error(), prefix) {
			t.Errorf("%s: refusal = %v, want it to start with %q", verb, err, prefix)
		}
	}
}

// TestResumeNewIdentifiers: resume finds a worker whose job entry is gone by
// its short id, its dispatch id and its full instance path too.
func TestResumeNewIdentifiers(t *testing.T) {
	for _, arg := range []string{"11111111", resumeTestDispatchID, ""} {
		name := arg
		if arg == "" {
			name = "full instance path"
		}
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			f.writeRecord(t, f.record())
			f.writeTranscript(t, resumeTestSessionID)
			f.presentInstance(t)
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID:    resumeTestSessionID,
				InstanceName: resumeTestInstance,
				InstancePath: f.instancePath(),
				Agent:        string(agent.AgentClaude),
				Origin:       workspace.MappingOriginDispatch,
				DispatchID:   resumeTestDispatchID,
				Handle:       "11111111",
			}); err != nil {
				t.Fatal(err)
			}
			if arg == "" {
				arg = f.instancePath()
			}
			if _, stderr, err := runResumeCmd(t, arg); err != nil {
				t.Fatalf("resume %s: %v\nstderr:\n%s", arg, err, stderr)
			}
			var launched bool
			for _, c := range f.calls(t) {
				if args := argsOf(c); len(args) >= 3 && args[0] == "--bg" && args[1] == "--resume" && args[2] == resumeTestSessionID {
					launched = true
				}
			}
			if !launched {
				t.Errorf("resume %s logged no --bg --resume %s launch: %q", arg, resumeTestSessionID, f.calls(t))
			}
		})
	}
}

// A mode Claude Code doesn't have can't be compared with anything, so resume
// refuses a session recorded in one under every policy, starts nothing and
// leaves the record as it was. auto and dontAsk are modes it has, and wake:
// TestResume_EveryRecordedModeUnderEveryPolicy.
func TestResume_RefusesAModeClaudeCodeDoesntHave(t *testing.T) {
	for _, recorded := range []string{"yolo", "Auto"} {
		for _, current := range []string{"", "bypassPermissions", "plan"} {
			t.Run(recorded+" under "+displayMode(current), func(t *testing.T) {
				f := newResumeFixture(t, "")
				rec := f.record()
				rec.PermissionMode = recorded
				f.writeRecord(t, rec)
				f.writeTranscript(t, resumeTestSessionID)
				f.presentInstance(t)
				if current != "" {
					f.setHostMode(t, current)
				}
				_, _, err := runResumeCmd(t, resumeTestInstance)
				if err == nil || !strings.Contains(err.Error(), `permission mode "`+recorded+`" is not one of Claude Code's`) {
					t.Fatalf("resume: %v, want a refusal naming the mode", err)
				}
				if calls := f.calls(t); len(calls) != 0 {
					t.Errorf("a refused resume launched %q", calls)
				}
				if got, err := workspace.ReadLaunchRecord(f.root, rec.DispatchID); err != nil || got.PermissionMode != recorded {
					t.Errorf("the record reads %q (%v), want %s", got.PermissionMode, err, recorded)
				}
			})
		}
	}
}

// TestResumeRecordModelShapes pins which recorded models resume accepts:
// dispatch forwards an unrecognized model as given, so a full model id must
// resume, while anything that could read as a flag or carry a space is
// refused.
func TestResumeRecordModelShapes(t *testing.T) {
	f := newResumeFixture(t, "")
	spec, _ := agentplan.For(agent.AgentClaude).LaunchSpec()
	for model, ok := range map[string]bool{
		"opus":                     true,
		"claude-opus-4-5[1m]":      true,
		"vendor/model:tag":         true,
		"model@2026-01-01":         true,
		"--dangerously-skip-perms": false,
		"[1m]":                     false,
		"opus --permission-mode x": false,
		"opus\nbypassPermissions":  false,
		strings.Repeat("a", 129):   false,
	} {
		rec := f.record()
		rec.Model = model
		err := launchplan.CheckRecord(rec, spec, []string{resumeTestPassName}, launchplan.Profile{})
		if (err == nil) != ok {
			t.Errorf("model %q: err = %v, want accepted = %v", model, err, ok)
		}
	}
}

// profiledDispatchRecord runs a real `niwa dispatch --profile coordinator`
// through the dispatch path with a fake launcher, in a subtest so the
// dispatch fakes are gone before the resume runs, and returns the launch
// record it wrote. Only its identities move onto the resume fixture's
// dispatch, session and instance; the settings document, the environment and
// the profile are what the dispatch recorded.
func profiledDispatchRecord(t *testing.T) workspace.LaunchRecord {
	t.Helper()
	var rec workspace.LaunchRecord
	t.Run("dispatch", func(t *testing.T) {
		got := runProfileFixtureDispatch(t, profileFixtureCase{name: "profiled", decl: coordinatorProfileDecl}, withProfile("coordinator"))
		r, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
		if err != nil {
			t.Fatalf("reading the dispatch's launch record: %v", err)
		}
		rec = r
	})
	if rec.DispatchProfile != "coordinator" || rec.Settings == "" {
		t.Fatalf("the profiled dispatch recorded profile %q, settings %q", rec.DispatchProfile, rec.Settings)
	}
	rec.DispatchID = resumeTestDispatchID
	rec.SessionID = resumeTestSessionID
	rec.InstanceName = resumeTestInstance
	rec.WrittenAt = time.Now().UTC().Add(-time.Hour)
	return rec
}

// editSettings returns doc with mut applied to its decoded top level.
func editSettings(t *testing.T, doc string, mut func(map[string]any)) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatalf("decoding the settings document: %v\n%s", err, doc)
	}
	mut(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// editSettingsEnv returns doc with mut applied to its env object.
func editSettingsEnv(t *testing.T, doc string, mut func(map[string]any)) string {
	t.Helper()
	return editSettings(t, doc, func(m map[string]any) {
		env, _ := m["env"].(map[string]any)
		if env == nil {
			env = map[string]any{}
		}
		mut(env)
		m["env"] = env
	})
}

// TestResumeProfiledRecord: the record a profiled dispatch writes resumes
// after a reap has deleted its session mapping. The relaunch carries the
// recorded settings document and environment, and the rewritten mapping
// carries the profile.
func TestResumeProfiledRecord(t *testing.T) {
	rec := profiledDispatchRecord(t)
	f := newResumeFixture(t, coordinatorProfileDecl)
	f.writeRecord(t, rec)
	f.writeTranscript(t, resumeTestSessionID)
	if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
		t.Fatal("the fixture already holds a session mapping")
	}
	// A dispatcher that itself runs under a profile: its marker and switch
	// must not leak past the recorded values.
	t.Setenv(config.DispatchProfileEnv, "other")
	t.Setenv("ENABLE_CLAUDEAI_MCP_SERVERS", "true")

	var launchedEnv []string
	prevLaunch := resumeLaunchFunc
	resumeLaunchFunc = func(ctx context.Context, bin string, args []string, dir string, env []string) error {
		launchedEnv = env
		return prevLaunch(ctx, bin, args, dir, env)
	}
	t.Cleanup(func() { resumeLaunchFunc = prevLaunch })

	_, stderr, err := runResumeCmd(t, resumeTestInstance, "-carry on")
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	var launches [][]string
	for _, c := range f.calls(t) {
		if a := argsOf(c); len(a) > 0 && a[0] == "--bg" {
			launches = append(launches, a)
		}
	}
	if len(launches) != 1 {
		t.Fatalf("stub claude launched %d times, want 1", len(launches))
	}
	if i := indexOf(launches[0], "--settings"); i < 0 || i+1 >= len(launches[0]) || launches[0][i+1] != rec.Settings {
		t.Errorf("the relaunch's --settings is not the recorded document:\n got %q\nwant %q", launches[0], rec.Settings)
	}
	for name, want := range rec.Env {
		if v, ok := envLookup(launchedEnv, name); !ok || v != want {
			t.Errorf("relaunch env %s = %q (%v), want the recorded %q", name, v, ok, want)
		}
	}
	for _, name := range []string{config.DispatchProfileEnv, "ENABLE_CLAUDEAI_MCP_SERVERS"} {
		if _, ok := rec.Env[name]; !ok {
			t.Errorf("the profiled record's Env lacks %s: %#v", name, rec.Env)
		}
	}
	m, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID)
	if err != nil {
		t.Fatalf("no session mapping after the resume: %v", err)
	}
	if m.DispatchProfile != "coordinator" {
		t.Errorf("rewritten mapping DispatchProfile = %q, want coordinator", m.DispatchProfile)
	}
}

// TestResumeProfileRefusals: a profiled record whose settings or env differ
// from what its profile resolves to now, a profile that's gone or changed, and
// profile keys or env on a record that names no profile each refuse before
// anything is restored or launched, naming the cause.
func TestResumeProfileRefusals(t *testing.T) {
	profiled := profiledDispatchRecord(t)
	changedDecl := strings.Replace(coordinatorProfileDecl, `, "Skill"]`, `]`, 1)
	if changedDecl == coordinatorProfileDecl {
		t.Fatal("the changed profile is the same as the coordinator profile")
	}
	cases := []struct {
		name  string
		decl  string
		rec   func(t *testing.T, f *resumeFixture) workspace.LaunchRecord
		wants []string
	}{
		{
			name: "marker in Env differs from the profile",
			decl: coordinatorProfileDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := profiled
				r.Env = map[string]string{}
				for k, v := range profiled.Env {
					r.Env[k] = v
				}
				r.Env[config.DispatchProfileEnv] = "other"
				return r
			},
			wants: []string{config.DispatchProfileEnv, `"other"`, `"coordinator"`},
		},
		{
			name: "marker in settings env differs from the profile",
			decl: coordinatorProfileDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := profiled
				r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { env[config.DispatchProfileEnv] = "other" })
				return r
			},
			wants: []string{"settings", config.DispatchProfileEnv, `"coordinator"`},
		},
		{
			name: "connectors switch on a record with no profile",
			decl: coordinatorProfileDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := f.record()
				r.Env["ENABLE_CLAUDEAI_MCP_SERVERS"] = "false"
				return r
			},
			wants: []string{"ENABLE_CLAUDEAI_MCP_SERVERS", "names none"},
		},
		{
			name: "marker on a record with no profile",
			decl: coordinatorProfileDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := f.record()
				r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { env[config.DispatchProfileEnv] = "coordinator" })
				return r
			},
			wants: []string{config.DispatchProfileEnv, "names no dispatch profile"},
		},
		{
			name: "deny name outside the tool-name grammar",
			decl: coordinatorProfileDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := profiled
				r.Settings = editSettings(t, r.Settings, func(m map[string]any) {
					m["permissions"] = map[string]any{"deny": []any{"Artifact", "Bash(rm:*)"}}
				})
				return r
			},
			wants: []string{"Bash(rm:*)", "not a whole-tool name"},
		},
		{
			name: "recorded profile removed from the config",
			decl: "",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				return profiled
			},
			wants: []string{`"coordinator"`, "unknown dispatch profile"},
		},
		{
			name: "recorded profile's drop_tools changed",
			decl: changedDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				return profiled
			},
			wants: []string{`"coordinator"`, "drop_tools"},
		},
		{
			name: "permissions key on a record with no profile",
			decl: coordinatorProfileDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := f.record()
				r.Settings = editSettings(t, r.Settings, func(m map[string]any) {
					m["permissions"] = map[string]any{"deny": []any{"Artifact"}}
				})
				return r
			},
			wants: []string{"permissions", "names no dispatch profile"},
		},
		{
			name: "permissions with an allow list on a profiled record",
			decl: coordinatorProfileDecl,
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := profiled
				r.Settings = editSettings(t, r.Settings, func(m map[string]any) {
					m["permissions"] = map[string]any{"deny": coordinatorDenyNames, "allow": []any{"Bash"}}
				})
				return r
			},
			wants: []string{"permissions", "only a deny list"},
		},
		{
			name: "permissions with an allow list on a record with no profile",
			decl: "",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := f.record()
				r.Settings = editSettings(t, r.Settings, func(m map[string]any) {
					m["permissions"] = map[string]any{"allow": []any{"Bash"}}
				})
				return r
			},
			wants: []string{"permissions", "only a deny list"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, c.decl)
			f.writeRecord(t, c.rec(t, f))
			f.writeTranscript(t, resumeTestSessionID)
			_, stderr, err := runResumeCmd(t, resumeTestInstance)
			if err == nil {
				t.Fatalf("resume succeeded; want a refusal\nstderr:\n%s", stderr)
			}
			for _, w := range append([]string{`"` + resumeTestInstance + `"`}, c.wants...) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal lacks %q: %v", w, err)
				}
			}
			if calls := f.calls(t); len(calls) != 0 {
				t.Errorf("stub claude was called: %q", calls)
			}
			if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("something was created at %s (%v)", f.instancePath(), err)
			}
			if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
				t.Errorf("a session mapping was written")
			}
		})
	}
}

func TestResumeArgvForAnAgentWithoutResumeLaunch(t *testing.T) {
	spec := agentplan.LaunchSpec{Binary: "x"}
	if got := reentryResumeArgs(spec, resumeLaunch{SessionID: resumeTestSessionID}); got != nil {
		t.Errorf("an agent with no resume-launch arguments got %q", got)
	}
	claude, _ := agentplan.For(agent.AgentClaude).LaunchSpec()
	noFlag := claude
	noFlag.Flags.Model = ""
	if got := reentryResumeArgs(noFlag, resumeLaunch{SessionID: resumeTestSessionID, Model: "opus"}); got != nil {
		t.Errorf("a recorded model with no flag to carry it was dropped silently: %q", got)
	}
}

// envResumeBasePath is the base PATH the launch-environment records hold.
const envResumeBasePath = "/usr/bin:/bin"

// envResumeDirs makes a usable PATH directory and two usable plugin
// directories, naming the plugins demo and other, for a recorded launch
// environment.
func envResumeDirs(t *testing.T) (bin, plugin, other string) {
	t.Helper()
	dir := canonicalTempDir(t)
	return envTestDir(t, dir, "bin"), envTestPluginDir(t, dir, "plugin", "demo"), envTestPluginDir(t, dir, "other", "other")
}

// withLaunchEnvironment gives a record the launch environment a dispatch
// with bin and plugins writes: the directories, the base PATH, and the
// composed PATH in both the record's environment and its settings document.
func withLaunchEnvironment(t *testing.T, bin string, plugins ...string) func(*workspace.LaunchRecord) {
	return func(r *workspace.LaunchRecord) {
		path := bin + ":" + envResumeBasePath
		r.Env["PATH"] = path
		r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { env["PATH"] = path })
		r.Environment = &workspace.LaunchEnvironment{
			PathDirs:   []string{bin},
			BasePath:   envResumeBasePath,
			PluginDirs: plugins,
		}
	}
}

// countResumeLaunches replaces the launch seam with one that records each
// launch's arguments and environment.
func countResumeLaunches(launches, envs *[][]string) {
	resumeLaunchFunc = func(_ context.Context, _ string, args []string, _ string, env []string) error {
		*launches = append(*launches, args)
		*envs = append(*envs, env)
		return nil
	}
}

// TestResumeLaunchEnvironment: a record whose launch environment still
// passes dispatch's checks resumes with its plugin directories after the
// settings document and its composed PATH in the worker's environment.
func TestResumeLaunchEnvironment(t *testing.T) {
	bin, plugin, _ := envResumeDirs(t)
	var launches, envs [][]string
	c := resumeGoldenCase{
		name:    "launch-environment",
		present: true,
		mod:     withLaunchEnvironment(t, bin, plugin),
		before:  func(*testing.T, *resumeFixture) { countResumeLaunches(&launches, &envs) },
	}
	_, _, stderr, code, err := runResumeCase(t, c)
	if code != 0 {
		t.Fatalf("resume exited %d: %v\nstderr:\n%s", code, err, stderr)
	}
	if len(launches) != 1 {
		t.Fatalf("%d launches, want 1", len(launches))
	}
	spec := claudeLaunchSpec()
	args := launches[0]
	s := indexOf(args, spec.Flags.Settings)
	if s < 0 || s+3 >= len(args) || args[s+2] != spec.Flags.PluginDir || args[s+3] != plugin {
		t.Errorf("launch argv %q: want %s %s right after the settings document", args, spec.Flags.PluginDir, plugin)
	}
	if !slices.Contains(envs[0], "PATH="+bin+":"+envResumeBasePath) {
		t.Errorf("the worker's environment lacks the composed PATH: %q", envs[0])
	}
}

// TestResumeLaunchEnvironmentNoLongerUsable: once a recorded PATH or plugin
// directory is removed or made writable by everyone, resume refuses with
// environment-unusable, names the directory on standard error, and neither
// restores nor launches anything. Under --json the document carries the same
// word and leaves the directory out.
func TestResumeLaunchEnvironmentNoLongerUsable(t *testing.T) {
	remove := func(t *testing.T, dir string) {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	open := func(t *testing.T, dir string) {
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		plugin bool
		spoil  func(*testing.T, string)
		want   string
	}{
		{"path directory removed", false, remove, "doesn't exist"},
		{"plugin directory removed", true, remove, "doesn't exist"},
		{"path directory writable by everyone", false, open, "is writable by everyone"},
		{"plugin directory writable by everyone", true, open, "is writable by everyone"},
	} {
		for _, jsonOut := range []bool{false, true} {
			name := c.name
			if jsonOut {
				name += " --json"
			}
			t.Run(name, func(t *testing.T) {
				bin, plugin, _ := envResumeDirs(t)
				dir, field := bin, launchplan.EnvironmentPathField
				if c.plugin {
					dir, field = plugin, launchplan.EnvironmentPluginField
				}
				var launches, envs [][]string
				rc := resumeGoldenCase{
					name: "launch-environment-unusable",
					mod:  withLaunchEnvironment(t, bin, plugin),
					before: func(t *testing.T, _ *resumeFixture) {
						c.spoil(t, dir)
						countResumeLaunches(&launches, &envs)
					},
				}
				var extra []string
				if jsonOut {
					extra = []string{"--json"}
				}
				f, stdout, stderr, code, _ := runResumeCase(t, rc, extra...)
				if code == 0 {
					t.Fatalf("resume succeeded; want a refusal\nstdout:\n%s", stdout)
				}
				want := field + " directory " + launchplan.QuoteEntry(dir) + " " + c.want
				if !strings.Contains(stderr, `cannot resume "`+resumeTestInstance+`"`) || !strings.Contains(stderr, want) {
					t.Errorf("standard error doesn't name the directory (%q):\n%s", want, stderr)
				}
				if strings.Contains(stderr, "--environment") {
					t.Errorf("the refusal names a flag resume wasn't given:\n%s", stderr)
				}
				if len(launches) != 0 {
					t.Errorf("%d launches, want none", len(launches))
				}
				if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the instance was restored (%v)", err)
				}
				if !jsonOut {
					return
				}
				// The document carries the word but no recorded value, as the
				// other record checks' documents don't: the directory is named
				// on standard error only.
				doc := decodeRefusal(t, []byte(stdout))
				if doc.Reason != clidoc.ReasonEnvironmentUnusable || doc.Detail == "" || strings.Contains(doc.Detail, dir) {
					t.Errorf("reason %q, detail %q; want %s with a detail that leaves out %s", doc.Reason, doc.Detail, clidoc.ReasonEnvironmentUnusable, dir)
				}
			})
		}
	}
}

// TestResumeLaunchEnvironmentPathMismatch: resume admits the recorded PATH
// only as the recorded directories, ":", and the recorded base PATH, in the
// record's environment and its settings document alike. Anything else
// refuses with invalid-record before a launch. A record with no launch
// environment refuses a PATH as it always has.
func TestResumeLaunchEnvironmentPathMismatch(t *testing.T) {
	type mismatch struct {
		name string
		mod  func(t *testing.T, bin, plugin string) func(*workspace.LaunchRecord)
	}
	var cases []mismatch
	for _, v := range []struct {
		name  string
		value func(bin string) string
	}{
		{"an added tail", func(bin string) string { return bin + ":" + envResumeBasePath + ":/tmp" }},
		{"a near-match", func(bin string) string { return bin + "-other:" + envResumeBasePath }},
		{"the base PATH alone", func(string) string { return envResumeBasePath }},
	} {
		cases = append(cases,
			mismatch{v.name + " in the environment", func(t *testing.T, bin, plugin string) func(*workspace.LaunchRecord) {
				return func(r *workspace.LaunchRecord) {
					withLaunchEnvironment(t, bin, plugin)(r)
					r.Env["PATH"] = v.value(bin)
				}
			}},
			mismatch{v.name + " in the settings document", func(t *testing.T, bin, plugin string) func(*workspace.LaunchRecord) {
				return func(r *workspace.LaunchRecord) {
					withLaunchEnvironment(t, bin, plugin)(r)
					r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { env["PATH"] = v.value(bin) })
				}
			}},
		)
	}
	cases = append(cases, mismatch{"a PATH with no launch environment", func(*testing.T, string, string) func(*workspace.LaunchRecord) {
		return func(r *workspace.LaunchRecord) { r.Env["PATH"] = envResumeBasePath }
	}})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bin, plugin, _ := envResumeDirs(t)
			var launches, envs [][]string
			rc := resumeGoldenCase{
				name:   "launch-environment-mismatch",
				mod:    c.mod(t, bin, plugin),
				before: func(*testing.T, *resumeFixture) { countResumeLaunches(&launches, &envs) },
			}
			f, stdout, stderr, code, _ := runResumeCase(t, rc, "--json")
			if code == 0 {
				t.Fatalf("resume succeeded; want a refusal")
			}
			if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != retaskInvalidRecord {
				t.Errorf("reason %q, want %s; stderr:\n%s", doc.Reason, retaskInvalidRecord, stderr)
			}
			if !strings.Contains(stderr, "PATH") {
				t.Errorf("the refusal doesn't name PATH:\n%s", stderr)
			}
			if len(launches) != 0 {
				t.Errorf("%d launches, want none", len(launches))
			}
			if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the instance was restored (%v)", err)
			}
		})
	}
}

// TestResumeLaunchEnvironmentBadRecordedEntry: a recorded launch environment
// holding an entry dispatch would have refused by shape (relative, holding
// ':' or a control character, or repeated in its list) refuses with
// invalid-record before any directory is checked or anything is restored.
func TestResumeLaunchEnvironmentBadRecordedEntry(t *testing.T) {
	for _, c := range []struct {
		name string
		mod  func(env *workspace.LaunchEnvironment)
	}{
		{"a relative PATH directory", func(env *workspace.LaunchEnvironment) { env.PathDirs = []string{"tools/bin"} }},
		{"a PATH directory holding a colon", func(env *workspace.LaunchEnvironment) { env.PathDirs = append(env.PathDirs, "/opt/a:b") }},
		{"a plugin directory holding a control character", func(env *workspace.LaunchEnvironment) { env.PluginDirs = []string{"/opt/plug\x1bin"} }},
		{"a plugin directory listed twice", func(env *workspace.LaunchEnvironment) {
			env.PluginDirs = append(env.PluginDirs, env.PluginDirs[0])
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			bin, plugin, _ := envResumeDirs(t)
			var launches, envs [][]string
			rc := resumeGoldenCase{
				name: "launch-environment-bad-entry",
				mod: func(r *workspace.LaunchRecord) {
					withLaunchEnvironment(t, bin, plugin)(r)
					c.mod(r.Environment)
				},
				before: func(*testing.T, *resumeFixture) { countResumeLaunches(&launches, &envs) },
			}
			f, stdout, stderr, code, _ := runResumeCase(t, rc, "--json")
			if code == 0 {
				t.Fatalf("resume succeeded; want a refusal")
			}
			if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != retaskInvalidRecord {
				t.Errorf("reason %q, want %s; stderr:\n%s", doc.Reason, retaskInvalidRecord, stderr)
			}
			if len(launches) != 0 {
				t.Errorf("%d launches, want none", len(launches))
			}
			if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the instance was restored (%v)", err)
			}
		})
	}
}

func listHas(list []string, s string) bool {
	return indexOf(list, s) >= 0
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}
