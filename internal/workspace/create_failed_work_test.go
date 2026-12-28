package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// leaveNote is a setup script that writes a file of its own beside the
// repositories.
const leaveNote = "#!/bin/sh\necho mine > \"$NIWA_INSTANCE_ROOT/note.txt\"\n"

// newScriptedCreate is newCreateHarness with script as repository alpha's
// setup script; "" leaves alpha without one.
func newScriptedCreate(t *testing.T, script string) (*setupVerdictHarness, string) {
	t.Helper()
	h, dir := newCreateHarness(t)
	h.applier.cloneRepo = func(_ context.Context, _, repo, _ string, _ *Reporter) (bool, error) {
		if script != "" && filepath.Base(repo) == "alpha" {
			writeSetupScript(t, repo, "01-setup.sh", script)
		}
		return true, os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	}
	return h, dir
}

func (h *setupVerdictHarness) createWith(opts CreateOptions) error {
	_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, opts)
	return err
}

func answer(reason string) func(string, bool) string {
	return func(string, bool) string { return reason }
}

// After a setup script has run, the caller's KeepOnFailure decides whether a
// failed create's folder goes. Without a script nobody is asked and it goes.
func TestCreateWith_FailureAfterASetupScript(t *testing.T) {
	const reason = "alpha holds a commit"
	for _, tc := range []struct {
		name   string
		script string
		opts   CreateOptions
		want   string // in the kept folder's reason; "" when the folder goes
	}{
		{"no script", "", CreateOptions{KeepOnFailure: answer(reason)}, ""},
		{"no work", leaveNote, CreateOptions{KeepOnFailure: answer("")}, ""},
		{"work", leaveNote, CreateOptions{KeepOnFailure: answer(reason)}, reason},
		{"nobody to ask", leaveNote, CreateOptions{}, "can't tell"},
		{"work, though told to remove", leaveNote, CreateOptions{KeepOnFailure: answer(reason), RemoveOnFailure: true}, reason},
		{"no work and told to remove", leaveNote, CreateOptions{KeepOnFailure: answer(""), RemoveOnFailure: true}, ""},
		{"nobody to ask, told to remove", leaveNote, CreateOptions{RemoveOnFailure: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, dir := newScriptedCreate(t, tc.script)
			failAtStep(t, createStepBeforeReady)
			err := h.createWith(tc.opts)
			if !errors.Is(err, errCreateBoom) {
				t.Fatalf("the create gave %v", err)
			}
			var kept *KeptInstanceError
			if tc.want == "" {
				if _, statErr := os.Lstat(dir); !os.IsNotExist(statErr) || errors.As(err, &kept) {
					t.Errorf("the folder was kept: %v, %v", statErr, err)
				}
				return
			}
			if !errors.As(err, &kept) || kept.Path != dir || !strings.Contains(kept.Reason, tc.want) || kept.ByHand {
				t.Fatalf("the create gave %#v, want %s kept because %q", err, dir, tc.want)
			}
			if got := readFileString(t, filepath.Join(dir, "note.txt")); got != "mine\n" {
				t.Errorf("the script's file holds %q", got)
			}
			for _, want := range []string{"boom", dir, tc.want, "niwa destroy " + h.instanceName} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error lacks %q: %v", want, err)
				}
			}
			if st, err := LoadState(dir); err != nil || st.Lifecycle != LifecycleProvisioning {
				t.Errorf("the kept folder's marker is %+v, %v; want it half-made", st, err)
			}
		})
	}
}

// A create that fails before the first script has started asks nobody.
func TestCreateWith_FailureBeforeTheSetupScripts(t *testing.T) {
	h, dir := newScriptedCreate(t, leaveNote)
	failAtStep(t, createStepClone)
	err := h.createWith(CreateOptions{KeepOnFailure: func(string, bool) string {
		t.Error("it was asked about a folder no script ran in")
		return "work"
	}})
	if !errors.Is(err, errCreateBoom) {
		t.Fatalf("the create gave %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("looking for the folder gave %v", err)
	}
}

// The create's last write, of the finished instance's state, can fail with the
// marker from before it still readable. The folder then stays only for work,
// and niwa destroy can take it.
func TestCreateWith_FailedLastWriteWithAReadableMarker(t *testing.T) {
	for _, reason := range []string{"", "alpha holds a commit"} {
		t.Run("reason "+reason, func(t *testing.T) {
			h, dir := newScriptedCreate(t, leaveNote)
			orig := saveStateBeforeRename
			saveStateBeforeRename = func(tmp string) error {
				if strings.Contains(readFileString(t, tmp), `"lifecycle": "ready"`) {
					return errCreateBoom
				}
				return nil
			}
			t.Cleanup(func() { saveStateBeforeRename = orig })
			err := h.createWith(CreateOptions{KeepOnFailure: answer(reason)})
			if !errors.Is(err, errCreateBoom) || !strings.Contains(err.Error(), "saving instance state") {
				t.Fatalf("the create gave %v", err)
			}
			var kept *KeptInstanceError
			if reason == "" {
				if _, statErr := os.Lstat(dir); !os.IsNotExist(statErr) || errors.As(err, &kept) {
					t.Errorf("the folder was kept: %v, %v", statErr, err)
				}
				return
			}
			if !errors.As(err, &kept) || kept.Path != dir || kept.Reason != reason || kept.ByHand {
				t.Fatalf("the create gave %#v, want %s kept because %q", err, dir, reason)
			}
			if st, err := LoadState(dir); err != nil || st.Lifecycle != LifecycleProvisioning {
				t.Errorf("the kept folder's marker is %+v, %v; want it half-made", st, err)
			}
		})
	}
}

// A delivery outside the instance can fail after the instance is finished.
// RemoveOnFailure then takes it back, unless it holds work.
func TestCreateWith_FailedDeliveryAfterASetupScript(t *testing.T) {
	for _, reason := range []string{"", "alpha holds a commit"} {
		t.Run("reason "+reason, func(t *testing.T) {
			h, dir := newScriptedCreate(t, leaveNote)
			calls := 0
			err := h.createWith(CreateOptions{
				RemoveOnFailure: true,
				KeepOnFailure:   answer(reason),
				PendingMarker: func(string) error {
					if calls++; calls == 1 {
						return nil
					}
					return errCreateBoom
				},
			})
			if !errors.Is(err, errCreateBoom) {
				t.Fatalf("the create gave %v", err)
			}
			var kept *KeptInstanceError
			_, statErr := os.Lstat(dir)
			if stays := reason != ""; errors.As(err, &kept) != stays || (statErr == nil) != stays {
				t.Errorf("want the folder kept: %v; got %v, %v", stays, statErr, err)
			}
		})
	}
}

// Whatever leaves open what in the folder is niwa's own keeps it, even when
// the caller saw no work there. The caller is told that the folder stays, so
// that it records nothing as gone.
func TestCreateWith_FailureWithNoRecordOfNiwasFiles(t *testing.T) {
	noWork := CreateOptions{KeepOnFailure: func(_ string, stays bool) string {
		if !stays {
			t.Error("it was asked as if the folder could go")
		}
		return ""
	}}
	t.Run("the record can't be made", func(t *testing.T) {
		h, dir := newScriptedCreate(t, leaveNote)
		orig := saveStateBeforeRename
		t.Cleanup(func() { saveStateBeforeRename = orig })
		saveStateBeforeRename = func(tmp string) error {
			if data, err := os.ReadFile(tmp); err == nil && strings.Contains(string(data), `"lifecycle": "provisioning"`) && strings.Contains(string(data), `"alpha"`) {
				return errCreateBoom
			}
			return nil
		}
		failAtStep(t, createStepBeforeReady)
		err := h.createWith(noWork)
		var kept *KeptInstanceError
		if !errors.As(err, &kept) || !strings.Contains(kept.Reason, "couldn't record") || kept.ByHand {
			t.Fatalf("the create gave %v", err)
		}
		readFileString(t, filepath.Join(dir, "note.txt"))
	})
	t.Run("the marker can't be read", func(t *testing.T) {
		h, dir := newScriptedCreate(t, "#!/bin/sh\ncd \"$NIWA_INSTANCE_ROOT/.niwa\" && rm instance.json && mkdir instance.json && echo x > instance.json/held\n")
		err := h.createWith(noWork)
		var kept *KeptInstanceError
		if !errors.As(err, &kept) || !strings.Contains(kept.Reason, "can't read") || !kept.ByHand {
			t.Fatalf("the create gave %v", err)
		}
		if strings.Contains(err.Error(), "niwa destroy") || !strings.Contains(err.Error(), handRemovalGuide) {
			t.Errorf("the error doesn't send to the guide on removing by hand: %v", err)
		}
		if _, err := os.Lstat(dir); err != nil {
			t.Error(err)
		}
	})
}

// The record a failed create is judged by holds niwa's own files as they were
// before the first script, and the file the plugin pre-warm wrote after it;
// nothing a script wrote.
func TestCreateWith_RecordsNiwasFilesBeforeTheSetupScripts(t *testing.T) {
	h, dir := newScriptedCreate(t, leaveNote+"echo changed >> \"$NIWA_INSTANCE_ROOT/.gitignore\"\n")
	configPath := filepath.Join(h.niwaDir, "workspace.toml")
	writeSettings(t, configPath, readFileString(t, configPath)+prewarmConfigTOML)
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	h.cfg = loaded.Config
	settings := filepath.Join(dir, filepath.FromSlash(ProvisionedLocalSettingsRel))
	h.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {
		writeSettings(t, settings, generatedV2)
	}
	failAtStep(t, createStepBeforeReady)
	if err := h.createWith(CreateOptions{KeepOnFailure: answer("work")}); !errors.Is(err, errCreateBoom) {
		t.Fatalf("the create gave %v", err)
	}
	st, err := LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	recorded := map[string]string{}
	for _, mf := range st.ManagedFiles {
		recorded[mf.Path] = mf.ContentHash
	}
	if _, ok := recorded[filepath.Join(dir, "note.txt")]; ok {
		t.Error("the script's file is recorded as niwa's")
	}
	ignore := filepath.Join(dir, ".gitignore")
	if now, err := HashFile(ignore); err != nil || recorded[ignore] == "" || recorded[ignore] == now {
		t.Errorf(".gitignore is recorded as %q and is now %q, %v; want the bytes from before the script", recorded[ignore], now, err)
	}
	if now, err := HashFile(settings); err != nil || recorded[settings] != now {
		t.Errorf("the pre-warm's file is recorded as %q and is %q, %v", recorded[settings], now, err)
	}
	if len(st.Repos) != 2 {
		t.Errorf("the record names %d repositories, want both", len(st.Repos))
	}
}

// A folder the create found is kept as ever, script or not, with no reason.
func TestCreateWith_FailureInAFoundFolderAsksNobody(t *testing.T) {
	h, dir := newScriptedCreate(t, leaveNote)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	failAtStep(t, createStepBeforeReady)
	err := h.createWith(CreateOptions{KeepOnFailure: func(string, bool) string {
		t.Error("it was asked about a folder the create found")
		return ""
	}})
	var kept *KeptInstanceError
	if !errors.As(err, &kept) || kept.Reason != "" || !strings.Contains(err.Error(), "was there before") {
		t.Errorf("the create gave %v", err)
	}
}

// The command in the text is one a shell runs as meant.
func TestKeptInstanceError_NamesTheCommand(t *testing.T) {
	for name, want := range map[string]string{
		"ws":      "niwa destroy ws",
		"my ws":   "niwa destroy 'my ws'",
		"-n":      "niwa destroy -- -n",
		"ws+2022": "niwa destroy ws+2022",
	} {
		e := &KeptInstanceError{Path: filepath.Join("/w", name), Err: errCreateBoom, Reason: "work"}
		if got := e.Error(); !strings.HasSuffix(got, ": "+want) {
			t.Errorf("%s: the text ends %q, want %q", name, got, want)
		}
	}
}
