package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// secondStartWorkspace is an ephemeral-mode workspace whose hook provisions
// for real, with a job entry for testSessionID. Its one declared key has no
// value, so a create succeeds until setStrict makes it fail.
func secondStartWorkspace(t *testing.T) (root, jobsDir string) {
	t.Helper()
	isolateProvisioning(t)
	t.Setenv("CLAUDE_ENV_FILE", "")
	root = fallbackWorkspace(t, true)
	if err := workspace.SaveState(root, &workspace.InstanceState{
		SchemaVersion:        workspace.SchemaVersion,
		InstanceName:         "fb-cli",
		Root:                 root,
		EphemeralSessionMode: true,
		Repos:                map[string]workspace.RepoState{},
	}); err != nil {
		t.Fatal(err)
	}
	jobsDir = t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	return root, jobsDir
}

func startAtRoot(t *testing.T, root, jobsDir string) (stdout, stderr string, err error) {
	t.Helper()
	return runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
}

// A session the hook gave an instance starts again at the workspace root
// while a create would fail. The instance and the uncommitted file in it stay
// as they were, and the session is told where the instance is (issue #1715).
func TestSessionStart_SecondStartKeepsTheInstance(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	if _, stderr, err := startAtRoot(t, root, jobsDir); err != nil {
		t.Fatalf("first start: %v\n%s", err, stderr)
	}
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatalf("the first start wrote no mapping: %v", err)
	}
	work := filepath.Join(m.InstancePath, "uncommitted.txt")
	if err := os.WriteFile(work, []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(m.InstancePath, workspace.StateDir, workspace.StateFile)
	before, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}

	setStrict(t, root)
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("second start: %v\n%s", err, stderr)
	}
	if got, err := os.ReadFile(work); err != nil || string(got) != "work" {
		t.Fatalf("the uncommitted file after the second start = %q, %v", got, err)
	}
	if after, err := os.ReadFile(marker); err != nil || string(after) != string(before) {
		t.Errorf("the second start changed the instance's marker (%v)", err)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, "cd "+m.InstancePath) {
		t.Errorf("the session isn't told where its instance is:\n%s", ctx)
	}
}

// The same second start while a create would succeed: the instance is still
// left alone, and the context is the one the first start gave.
func TestSessionStart_SecondStartMakesNothing(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	envFile := filepath.Join(t.TempDir(), "env")
	t.Setenv("CLAUDE_ENV_FILE", envFile)
	first, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("first start: %v\n%s", err, stderr)
	}
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.InstancePath, "CLAUDE.md"), []byte("# the instance's guidance\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(envFile); err != nil {
		t.Fatalf("the first start wrote no reap key: %v", err)
	}

	orig := provisionInstanceFunc
	t.Cleanup(func() { provisionInstanceFunc = orig })
	provisionInstanceFunc = func(context.Context, string, string, string, string, int) (provisionResult, error) {
		t.Error("the second start provisioned")
		return provisionResult{}, errors.New("provisioned")
	}
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("second start: %v\n%s", err, stderr)
	}
	ctx := decodeContext(t, out)
	lead, _, _ := strings.Cut(decodeContext(t, first), "\n\nBefore")
	for _, want := range []string{lead, "cd " + m.InstancePath, "# the instance's guidance"} {
		if !strings.Contains(ctx, want) {
			t.Errorf("the context lacks %q:\n%s", want, ctx)
		}
	}
	if key, err := os.ReadFile(envFile); err != nil || !strings.Contains(string(key), "NIWA_REAP_KEY='"+testSessionID+"'") {
		t.Errorf("env file = %q, %v; want the session's reap key", key, err)
	}
	if after, err := workspace.ReadSessionMapping(root, testSessionID); err != nil || after != m {
		t.Errorf("the mapping changed: %+v, %v; want %+v", after, err, m)
	}
}

// Only a real directory directly under the workspace root counts as the
// session's instance. Any other mapping provisions, as before.
func TestSessionStart_MappingElsewhereStillProvisions(t *testing.T) {
	for name, path := range map[string]func(t *testing.T, root string) string{
		"outside the root": func(t *testing.T, _ string) string { return t.TempDir() },
		"below an instance": func(t *testing.T, root string) string {
			return mkdir(t, filepath.Join(root, "ws", "repo"))
		},
		"a symlink": func(t *testing.T, root string) string {
			link := filepath.Join(root, "ws-link")
			if err := os.Symlink(t.TempDir(), link); err != nil {
				t.Fatal(err)
			}
			return link
		},
		"a relative path": func(t *testing.T, root string) string {
			mkdir(t, filepath.Join(root, "ws-rel"))
			return "ws-rel"
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			jobsDir := t.TempDir()
			writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
			rec := stubProvision(t, "# instance guidance\n")
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID: testSessionID, InstanceName: "ws-old", InstancePath: path(t, root), Ephemeral: true,
			}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := startAtRoot(t, root, jobsDir); err != nil {
				t.Fatalf("runInstanceHookStart: %v", err)
			}
			if !rec.called {
				t.Error("the mapping stopped provisioning")
			}
		})
	}
}

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A start with no mapping whose instance name is already a folder can still
// reach the create. When strict mode refuses it, the folder stays and the
// session is told; a start with no such folder leaves nothing behind.
func TestSessionStart_RefusedCreateKeepsAFoundFolder(t *testing.T) {
	for _, found := range []bool{true, false} {
		t.Run(fmt.Sprintf("found=%v", found), func(t *testing.T) {
			root, jobsDir := secondStartWorkspace(t)
			setStrict(t, root)
			dir := filepath.Join(root, "fb-cli-"+testSessionID[:sessionNamePrefixLen])
			work := filepath.Join(dir, "work.txt")
			if found {
				mkdir(t, dir)
				if err := os.WriteFile(work, []byte("work"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out, stderr, err := startAtRoot(t, root, jobsDir)
			if err != nil {
				t.Fatalf("start: %v\n%s", err, stderr)
			}
			ctx := decodeContext(t, out)
			if said := strings.Contains(ctx, "The folder "+dir+" was there before this create"); said != found {
				t.Errorf("the context says the folder was kept = %v, want %v:\n%s", said, found, ctx)
			}
			if !found {
				if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the refused create left its folder behind (%v)", err)
				}
				return
			}
			if got, err := os.ReadFile(work); err != nil || string(got) != "work" {
				t.Errorf("the file = %q, %v; want it kept", got, err)
			}
		})
	}
}

// A numbered name is claimed by making its folder, so the create it is for
// still removes that folder when it fails.
func TestProvision_FailedCreateRemovesItsClaim(t *testing.T) {
	root, _ := secondStartWorkspace(t)
	setStrict(t, root)
	if _, err := realProvisionInstance(context.Background(), root, root, "", "-", 0); !errors.Is(err, workspace.ErrStrictSecrets) {
		t.Fatalf("realProvisionInstance err = %v, want the strict refusal", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "fb-cli")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the failed create left its claimed folder behind (%v)", err)
	}
}
