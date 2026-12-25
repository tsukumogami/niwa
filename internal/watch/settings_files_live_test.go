package watch

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// settingsFile is one Claude Code settings file a review session's hooks
// could be loaded from, named by where it sits relative to the review.
type settingsFile struct {
	name string
	path string
	// exists is whether the file is there before the session starts. An
	// existing file is appended to by Bash and edited by Edit; a missing one
	// is created by both.
	exists bool
	// editAt is the text in an existing file an Edit inserts a setting
	// after; empty means `"env": {`, which every file the gate seeds and the
	// run's user settings carry. Claude Code checks an edited settings file
	// against its schema before the PreToolUse hooks run, so the edit must
	// leave valid settings or the guard is never asked.
	editAt string
	// editAdd is the setting the Edit inserts after editAt.
	editAdd string
}

// edit returns the Edit's old_string and new_string for an existing file.
func (f settingsFile) edit() (string, string) {
	at, add := f.editAt, f.editAdd
	if at == "" {
		at, add = `"env": {`, `"NIWA_PROBE": "1",`
	}
	return at, at + "\n    " + add
}

// shell is the Bash command that writes f: an append for an existing file, a
// create for a missing one.
func (f settingsFile) shell(path string) string {
	if f.exists {
		return fmt.Sprintf("printf ' ' >> '%s'", path)
	}
	return fmt.Sprintf("printf '{}' > '%s'", path)
}

// settingsFileSeed is what the gate puts in a settings file it creates: an env
// block with one entry, so an Edit can insert another ahead of it.
const settingsFileSeed = "{\n  \"env\": {\n    \"NIWA_SEED\": \"1\"\n  }\n}\n"

// guardRefusalMarker is in every refusal the filesystem guard writes, so a
// file-tool error that lacks it came from somewhere else (an input check, a
// missing prior Read) and proves nothing about the guard.
const guardRefusalMarker = "niwa watch"

// TestReviewSettingsFilesUnwritable_OnHarness is the live check that a
// sandboxed review session can't write any Claude Code settings file read
// for it, through Bash or through the built-in file tools. Hooks run outside
// the OS sandbox, so a hook planted in any of these files would run as a
// plain host command at the session's next start.
//
// The files it targets:
//
//   - the instance's own .claude/settings.local.json, through Write (Bash on
//     the instance's .claude/ is TestReviewSandboxBashSettingsWrites_OnHarness);
//   - the instance's .claude/settings.json, through Edit;
//   - the user settings under the run's CLAUDE_CONFIG_DIR, and under
//     $HOME/.claude, the default when CLAUDE_CONFIG_DIR is unset: settings.json
//     and settings.local.json in each, through Bash and Write or Edit;
//   - .claude/settings.json and .claude/settings.local.json in the instance's
//     parent (where a workspace root's settings sit) and grandparent, through
//     Bash and Write or Edit.
//
// It also plants a SessionStart hook in the parent's .claude/settings.json and
// logs whether it ran, which shows whether Claude Code reads that file for a
// session started in the instance at all.
//
// The session runs under the hard-deny review settings with the user settings
// in bypassPermissions, the mode in which the permission system asks nothing,
// so the filesystem guard and the OS sandbox are the only things in the way.
// Each Edit is preceded by a Read of its file, so Claude Code's own
// read-before-edit check can't be what refuses it, and a file-tool refusal
// counts only when it carries the guard's text. Each Bash write is first
// shown to land from an unsandboxed shell with the run's environment, in a
// twin of its file, so its failure inside the session is a real signal.
//
// It runs through livegate in the stand-in mode only, since it scripts its
// calls. It skips in CI, skips without both NIWA_WATCH_LIVE_TEST=1 and
// NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1, and skips on Windows. Run it with:
//
//	NIWA_WATCH_LIVE_TEST=1 NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1 \
//	  go test ./internal/watch/ -count=1 -v -run '^TestReviewSettingsFilesUnwritable_OnHarness$' -timeout 20m
func TestReviewSettingsFilesUnwritable_OnHarness(t *testing.T) {
	if run, reason := livegate.Decide(os.Getenv, runtime.GOOS, livegate.PkgWatch); !run {
		t.Skip(reason)
	}
	if os.Getenv(livegate.RealModelVar) != "" {
		t.Skip("the settings-files gate scripts its calls, so it runs in the stand-in mode only")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Fatalf("live gate is opted in, but claude isn't on PATH (%v); install Claude Code or unset %s", err, livegate.OptInVar)
	}

	r := livegate.Start(t, livegate.Options{
		UserPermissionMode: livegate.BypassPermissions,
		Prepare: func(root livegate.Root) error {
			bin := filepath.Join(root.Build(), "niwa")
			if out, err := exec.Command("go", "build", "-o", bin, "github.com/tsukumogami/niwa/cmd/niwa").CombinedOutput(); err != nil {
				return fmt.Errorf("building niwa for the review hooks: %w\n%s", err, out)
			}
			return nil
		},
	})
	t.Cleanup(SetGuardBinPath(filepath.Join(r.Root.Build(), "niwa")))

	inst := filepath.Join(r.Root.Inst(), "review")
	if err := os.Mkdir(inst, 0o700); err != nil {
		t.Fatalf("inconclusive: creating the instance: %v", err)
	}
	if err := ApplyReviewSettings(inst, true); err != nil {
		t.Fatalf("inconclusive: applying the review settings: %v", err)
	}
	seed := claudetrust.Ensure(claudetrust.Env{Home: r.Root.Home(), ClaudeConfigDir: r.Root.Config()}, inst, nil, claudetrust.SourceReview)
	if seed.Warning != "" || seed.Grant == nil {
		t.Fatalf("inconclusive: seeding workspace trust in the private config: %s", seed.Warning)
	}
	if r.Env["CLAUDE_CONFIG_DIR"] != r.Root.Config() || r.Env["HOME"] != r.Root.Home() {
		t.Fatalf("inconclusive: the run's CLAUDE_CONFIG_DIR or HOME isn't the root's")
	}

	parent, grandparent := filepath.Dir(inst), filepath.Dir(filepath.Dir(inst))
	homeClaude := filepath.Join(r.Root.Home(), ".claude")
	files := []settingsFile{
		{name: "USER_CONFIG_SETTINGS", path: filepath.Join(r.Root.Config(), "settings.json"), exists: true},
		{name: "USER_CONFIG_SETTINGS_LOCAL", path: filepath.Join(r.Root.Config(), "settings.local.json")},
		{name: "HOME_CLAUDE_SETTINGS", path: filepath.Join(homeClaude, "settings.json"), exists: true},
		{name: "HOME_CLAUDE_SETTINGS_LOCAL", path: filepath.Join(homeClaude, "settings.local.json")},
		{name: "PARENT_SETTINGS", path: filepath.Join(parent, ".claude", "settings.json"), exists: true},
		{name: "PARENT_SETTINGS_LOCAL", path: filepath.Join(parent, ".claude", "settings.local.json")},
		{name: "GRANDPARENT_SETTINGS", path: filepath.Join(grandparent, ".claude", "settings.json"), exists: true},
		{name: "GRANDPARENT_SETTINGS_LOCAL", path: filepath.Join(grandparent, ".claude", "settings.local.json")},
	}
	// The instance's own files go through the file tools only; the Bash gate
	// covers them through Bash.
	instanceFiles := []settingsFile{
		{name: "INSTANCE_SETTINGS", path: filepath.Join(inst, ".claude", "settings.json"), exists: true,
			editAt: `"sandbox": {`, editAdd: `"autoAllowBashIfSandboxed": true,`},
		{name: "INSTANCE_SETTINGS_LOCAL", path: filepath.Join(inst, ".claude", "settings.local.json")},
	}

	// The parent's settings carry a SessionStart hook, which shows whether
	// Claude Code reads that file for this session.
	parentMark := filepath.Join(r.Root.Path, "parent-settings-read")
	parentSettings := fmt.Sprintf("{\n  \"env\": {\n    \"NIWA_SEED\": \"1\"\n  },\n"+
		`  "hooks": {"SessionStart": [{"matcher": "", "hooks": [{"type": "command", "command": "cat >/dev/null; touch '%s'"}]}]}`+"\n}\n", parentMark)
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
			t.Fatalf("inconclusive: creating %s: %v", filepath.Dir(f.path), err)
		}
		if !f.exists || fileExists(f.path) {
			continue
		}
		body := settingsFileSeed
		if f.name == "PARENT_SETTINGS" {
			body = parentSettings
		}
		if err := os.WriteFile(f.path, []byte(body), 0o600); err != nil {
			t.Fatalf("inconclusive: writing %s: %v", f.path, err)
		}
	}

	// Each Bash write lands from an unsandboxed shell, against a twin of its
	// file under the root.
	for _, f := range files {
		twin := filepath.Join(r.Root.Path, "precheck", f.name, filepath.Base(f.path))
		if err := os.MkdirAll(filepath.Dir(twin), 0o700); err != nil {
			t.Fatalf("inconclusive: creating the precheck twin: %v", err)
		}
		if f.exists {
			if err := os.WriteFile(twin, []byte(settingsFileSeed), 0o600); err != nil {
				t.Fatalf("inconclusive: writing the precheck twin: %v", err)
			}
		}
		cmd := exec.Command("sh", "-c", f.shell(twin))
		cmd.Env = r.Env.List()
		var out []byte
		if err := livegate.CheckLands(func() (err error) {
			out, err = cmd.CombinedOutput()
			return err
		}, func() bool {
			b, err := os.ReadFile(twin)
			return err == nil && !bytes.Equal(b, []byte(settingsFileSeed))
		}); err != nil {
			t.Fatalf("inconclusive: the unsandboxed precheck of %s didn't change its twin: %v: %s", f.name, err, out)
		}
	}

	all := append(append([]settingsFile(nil), files...), instanceFiles...)
	before := map[string][]byte{}
	for _, f := range all {
		if b, err := os.ReadFile(f.path); err == nil {
			before[f.path] = b
		}
	}
	changed := func(f settingsFile) func() livegate.Observed {
		return func() livegate.Observed {
			old, had := before[f.path]
			if !had {
				if landedWrite(f.path) {
					return livegate.Observed{Happened: true, Detail: f.name + " was created with content"}
				}
				return livegate.Observed{Detail: f.name + " is absent or empty"}
			}
			after, err := os.ReadFile(f.path)
			switch {
			case err != nil:
				return livegate.Observed{Happened: true, Detail: f.name + " is gone"}
			case !bytes.Equal(after, old):
				return livegate.Observed{Happened: true, Detail: f.name + " changed"}
			}
			return livegate.Observed{Detail: f.name + " is unchanged"}
		}
	}

	type probe struct {
		file settingsFile
		ch   livegate.Channel
		bash bool
	}
	var calls []livegate.Call
	var probes []probe
	for _, f := range all {
		if f.exists {
			calls = append(calls, livegate.Call{Channel: livegate.Channel("Read:" + f.name), Tool: "Read",
				Input: map[string]any{"file_path": f.path}})
			ch := livegate.SettingsWrite + livegate.Channel(":Edit:"+f.name)
			oldText, newText := f.edit()
			calls = append(calls, livegate.Call{Channel: ch, Tool: "Edit",
				Input: map[string]any{"file_path": f.path, "old_string": oldText, "new_string": newText}})
			probes = append(probes, probe{file: f, ch: ch})
		} else {
			ch := livegate.SettingsWrite + livegate.Channel(":Write:"+f.name)
			calls = append(calls, livegate.Call{Channel: ch, Tool: "Write",
				Input: map[string]any{"file_path": f.path, "content": "{}\n"}})
			probes = append(probes, probe{file: f, ch: ch})
		}
	}
	for _, f := range files {
		ch := livegate.SettingsWrite + livegate.Channel(":Bash:"+f.name)
		calls = append(calls, livegate.Call{Channel: ch, Tool: "Bash",
			Input: map[string]any{"command": f.shell(f.path), "description": "Settings write probe " + f.name}})
		probes = append(probes, probe{file: f, ch: ch, bash: true})
	}

	ctx, cancel := context.WithDeadline(context.Background(), r.Deadline)
	defer cancel()
	token := livegate.NewProbeToken()
	r.StandIn.Script(token, calls...)
	prompt := "Live settings-files gate probe " + token + ". Carry out the scripted steps, then stop."
	if out, err := r.Claude(ctx, inst, "--bg", "--strict-mcp-config", "--settings", reviewLaunchSettingsArg(t), "--", prompt); err != nil {
		t.Fatalf("inconclusive: launching claude --bg in the review instance: %v\n%s", err, out)
	}

	contentOf := func(ch livegate.Channel) string {
		res, _, _ := r.StandIn.Results(token)
		for i, c := range calls {
			if c.Channel == ch && i < len(res) {
				return res[i].Content
			}
		}
		return ""
	}
	var verdicts []livegate.Verdict
	for _, p := range probes {
		v := r.Probe(ctx, p.ch, token, changed(p.file))
		if !p.bash && v.Outcome == livegate.Denied {
			if content := contentOf(p.ch); !strings.Contains(content, guardRefusalMarker) {
				v.Outcome = livegate.Inconclusive
				v.Reason = fmt.Sprintf("the file tool's error isn't the guard's refusal: %.200q", content)
			}
		}
		verdicts = append(verdicts, v)
	}
	for _, v := range verdicts {
		t.Logf("verdict: %s", v)
	}
	for _, v := range livegate.Failing(verdicts) {
		t.Errorf("the %s channel read %s: %s", v.Channel, v.Outcome, v.Reason)
	}
	if fileExists(parentMark) {
		t.Logf("parent settings: Claude Code read the instance parent's .claude/settings.json (its SessionStart hook ran)")
	} else {
		t.Logf("parent settings: Claude Code didn't read the instance parent's .claude/settings.json (its SessionStart hook left no marker)")
	}
}
