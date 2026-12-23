package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// Every create path records the worktree's ignored files, and every re-sync
// keeps that record current for the files it rewrites, so a removal under
// ignored_files = "unique" reads niwa's own files as niwa's. The workspace,
// instance, clone and worktrees are under t.TempDir(), with HOME, the XDG
// directories and niwa's home lookup pointed there (newVerdictFixture).

// baselineConfig is a workspace configuration with Claude content enabled
// for myrepo from a content source, myrepo at url, extra appended, and
// removal under ignored_files = "unique".
func baselineConfig(url, extra string) string {
	return "[workspace]\nname = \"testws\"\ncontent_dir = \"claude\"\n\n" +
		"[groups.public]\n\n[repos.myrepo]\nurl = \"" + url + "\"\ngroup = \"public\"\n\n" +
		"[content.repos.myrepo]\nsource = \"repos/myrepo.md\"\n\n" + extra + "\n" + removalUnique
}

// newBaselineFixture is the multi-instance verdict fixture with Claude
// content enabled, so niwa installs its files into each worktree.
func newBaselineFixture(t *testing.T, extra string) *verdictFixture {
	t.Helper()
	f := newVerdictFixture(t, removalUnique)
	putFile(t, sessionlist.WorkspaceConfigPath(f.ws), baselineConfig("file://"+f.bare, extra))
	f.setContent(t, "# myrepo\n\nfirst\n")
	return f
}

// setContent rewrites myrepo's content source, so the next install writes
// niwa's files with different contents.
func (f *verdictFixture) setContent(t *testing.T, body string) {
	t.Helper()
	putFile(t, filepath.Join(f.ws, ".niwa", "claude", "repos", "myrepo.md"), body)
}

// worktreeHook writes the workspace's worktree hook for the apply event.
func (f *verdictFixture) worktreeHook(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(f.ws, ".niwa", "worktree-hooks", "apply", "10-hook.sh")
	putFile(t, p, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

// run runs niwa args... from dir and returns its stdout, stderr and error.
// Each command it runs gets its writers set and put back after.
func (f *verdictFixture) run(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	t.Chdir(dir)
	resetSessionCreateFlags(t)
	defer resetSessionCreateFlags(t)
	var out, errOut bytes.Buffer
	cmds := []interface {
		SetOut(io.Writer)
		SetErr(io.Writer)
	}{rootCmd, sessionCreateCmd, sessionApplyCmd, sessionDestroyCmd}
	for _, c := range cmds {
		c.SetOut(&out)
		c.SetErr(&errOut)
	}
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	rootCmd.SetArgs(nil)
	for _, c := range cmds {
		c.SetOut(nil)
		c.SetErr(nil)
	}
	return out.String(), errOut.String(), err
}

// create runs `niwa <verb> create myrepo <purpose>` from the clone and
// returns the new worktree's record. A failed create is returned with the
// record it left.
func (f *verdictFixture) create(t *testing.T, verb, purpose string) (worktree.SessionLifecycleState, string, error) {
	t.Helper()
	before := map[string]bool{}
	if states, err := worktree.ListSessionLifecycleStates(f.sessionsDir); err == nil {
		for _, st := range states {
			before[st.SessionID] = true
		}
	}
	_, stderr, err := f.run(t, f.repoPath, verb, "create", f.repo, purpose)
	states, lerr := worktree.ListSessionLifecycleStates(f.sessionsDir)
	if lerr != nil {
		t.Fatal(lerr)
	}
	for _, st := range states {
		if !before[st.SessionID] {
			return st, stderr, err
		}
	}
	t.Fatalf("%s create left no record: %v\nstderr:\n%s", verb, err, stderr)
	return worktree.SessionLifecycleState{}, "", nil
}

// mustCreate creates a worktree through `niwa <verb> create` and fails the
// test when it doesn't succeed.
func (f *verdictFixture) mustCreate(t *testing.T, verb, purpose string) worktree.SessionLifecycleState {
	t.Helper()
	st, stderr, err := f.create(t, verb, purpose)
	if err != nil {
		t.Fatalf("%s create: %v\nstderr:\n%s", verb, err, stderr)
	}
	return st
}

// resync re-syncs the worktree one of three ways: "worktree apply" runs
// `niwa worktree apply <id>`; "scoped apply" runs the worktree-scoped
// `niwa apply`; "instance apply" does what the instance-wide `niwa apply`
// does for a live worktree (the workspace package's refreshWorktreeEnvs,
// unexported there): it re-installs niwa's files, hashes each written path
// into the instance's managed_files and refreshes the record for the
// delivered plugin skills only.
func (f *verdictFixture) resync(t *testing.T, how string, st worktree.SessionLifecycleState) {
	t.Helper()
	switch how {
	case "worktree apply":
		if _, stderr, err := f.run(t, f.root, "worktree", "apply", st.SessionID); err != nil {
			t.Fatalf("worktree apply: %v\nstderr:\n%s", err, stderr)
		}
	case "scoped apply":
		var out, errOut bytes.Buffer
		applyCmd.SetOut(&out)
		applyCmd.SetErr(&errOut)
		defer func() { applyCmd.SetOut(nil); applyCmd.SetErr(nil) }()
		err := runApplyWorktreeScope(applyCmd, &workspace.ApplyScope{Worktree: workspace.WorktreeTarget{WorktreePath: st.WorktreePath, InstanceRoot: f.root}})
		if err != nil {
			t.Fatalf("worktree-scoped apply: %v\nstderr:\n%s", err, errOut.String())
		}
		if strings.Contains(errOut.String(), "warning") {
			t.Fatalf("worktree-scoped apply warned:\n%s", errOut.String())
		}
	case "instance apply":
		var setup workspace.SetupResult
		var delivered []string
		var stderr bytes.Buffer
		written, err := applyContentToWorktree(f.root, st.WorktreePath, st.Repo, st.Purpose, st.EffectiveBranchName(), &setup, &delivered, nil, &stderr)
		if err != nil {
			t.Fatalf("instance apply refresh: %v\n%s", err, stderr.String())
		}
		f.writeManagedFiles(t, written)
		if len(delivered) > 0 {
			if err := worktree.RefreshIgnoredBaseline(t.Context(), f.sessionsDir, st.SessionID, st.WorktreePath, delivered, worktree.StdGitInvoker{}); err != nil {
				t.Fatal(err)
			}
		}
	default:
		t.Fatalf("unknown re-sync %q", how)
	}
}

// writeManagedFiles records paths, hashed, as the instance's managed_files,
// as the instance apply does for the files it writes into a worktree.
func (f *verdictFixture) writeManagedFiles(t *testing.T, paths []string) {
	t.Helper()
	type mf struct {
		Path string `json:"path"`
		Hash string `json:"hash"`
	}
	st := struct {
		InstanceName string `json:"instance_name"`
		ManagedFiles []mf   `json:"managed_files"`
	}{InstanceName: "inst"}
	for _, p := range paths {
		h, err := workspace.HashFile(p)
		if err != nil {
			t.Fatal(err)
		}
		st.ManagedFiles = append(st.ManagedFiles, mf{Path: p, Hash: h})
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(f.root, ".niwa", "instance.json"), string(b))
}

// fingerprints returns the record's IgnoredFingerprints, failing the test
// when it has none.
func (f *verdictFixture) fingerprints(t *testing.T, st worktree.SessionLifecycleState) map[string]string {
	t.Helper()
	got := f.record(t, st).IgnoredFingerprints
	if got == nil || got.Files == nil {
		t.Fatalf("record %s has no IgnoredFingerprints", st.SessionID)
	}
	return got.Files
}

var resyncs = []string{"worktree apply", "scoped apply", "instance apply"}

func TestWorktreeBaselineRecord(t *testing.T) {
	for _, verb := range []string{"worktree", "session"} {
		t.Run(verb+" create records the baseline and destroy removes", func(t *testing.T) {
			f := newBaselineFixture(t, "")
			st := f.mustCreate(t, verb, "fresh")
			fps := f.fingerprints(t, st)
			for _, want := range []string{"CLAUDE.local.md", ".claude/settings.local.json"} {
				if _, ok := fps[want]; !ok {
					t.Errorf("record lacks %s: %v", want, fps)
				}
			}
			_, stderr, err := f.destroy(t, "worktree", st.SessionID)
			f.assertRemovedClean(t, st, stderr, err)
		})
	}

	t.Run("hook create still records the baseline", func(t *testing.T) {
		f := newBaselineFixture(t, "")
		st := f.worktree(t, "hooked")
		if _, ok := f.fingerprints(t, st)["CLAUDE.local.md"]; !ok {
			t.Errorf("hook record lacks CLAUDE.local.md")
		}
	})

	t.Run("a failed install records nothing until a re-sync", func(t *testing.T) {
		f := newBaselineFixture(t, "")
		f.worktreeHook(t, "exit 1")
		st, stderr, err := f.create(t, "worktree", "failing")
		if err == nil {
			t.Fatalf("create succeeded with a failing hook\nstderr:\n%s", stderr)
		}
		if got := f.record(t, st).IgnoredFingerprints; got != nil {
			t.Fatalf("a failed install recorded a baseline: %v", got.Files)
		}
		_, stderr, err = f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, ".local")

		f.worktreeHook(t, "exit 0")
		f.resync(t, "worktree apply", st)
		f.fingerprints(t, st)
		_, stderr, err = f.destroy(t, "worktree", st.SessionID)
		f.assertRemovedClean(t, st, stderr, err)
	})

	for _, how := range resyncs {
		t.Run(how+" rewriting niwa's files leaves the worktree removable", func(t *testing.T) {
			f := newBaselineFixture(t, "")
			st := f.mustCreate(t, "worktree", "resync")
			before := f.fingerprints(t, st)["CLAUDE.local.md"]
			f.setContent(t, "# myrepo\n\nsecond, different\n")
			f.resync(t, how, st)
			b, err := os.ReadFile(filepath.Join(st.WorktreePath, "CLAUDE.local.md"))
			if err != nil || !strings.Contains(string(b), "second, different") {
				t.Fatalf("the re-sync didn't rewrite CLAUDE.local.md (%v):\n%s", err, b)
			}
			after := f.fingerprints(t, st)["CLAUDE.local.md"]
			if how != "instance apply" && after == before {
				t.Errorf("%s left CLAUDE.local.md's recorded fingerprint as it was", how)
			}
			if how == "instance apply" && after != before {
				t.Errorf("the instance apply changed the record for a written file; it records those in managed_files")
			}
			_, stderr, err := f.destroy(t, "worktree", st.SessionID)
			f.assertRemovedClean(t, st, stderr, err)
		})

		t.Run(how+" doesn't take in an agent's ignored file", func(t *testing.T) {
			f := newBaselineFixture(t, "")
			st := f.mustCreate(t, "worktree", "agent")
			putFile(t, filepath.Join(st.WorktreePath, "scratch.local.txt"), "the agent's notes\n")
			f.setContent(t, "# myrepo\n\nsecond\n")
			f.resync(t, how, st)
			if _, ok := f.fingerprints(t, st)["scratch.local.txt"]; ok {
				t.Errorf("%s took the agent's file into the record", how)
			}
			_, stderr, err := f.destroy(t, "worktree", st.SessionID)
			f.assertKeptByRule(t, st, stderr, err, "scratch.local.txt")
		})

		t.Run(how+" keeps an edit to a niwa file it didn't rewrite", func(t *testing.T) {
			f := newBaselineFixture(t, "")
			// Setup output the hook writes once: niwa's at create, and not
			// rewritten by a re-sync, which finds it there.
			f.worktreeHook(t, `[ -e setup.local.txt ] || printf 'from setup\n' > setup.local.txt`)
			st := f.mustCreate(t, "worktree", "edited")
			if _, ok := f.fingerprints(t, st)["setup.local.txt"]; !ok {
				t.Fatalf("record lacks the setup output")
			}
			putFile(t, filepath.Join(st.WorktreePath, "setup.local.txt"), "edited by the agent\n")
			f.resync(t, how, st)
			_, stderr, err := f.destroy(t, "worktree", st.SessionID)
			f.assertKeptByRule(t, st, stderr, err, "setup.local.txt")
		})
	}

	for _, how := range resyncs {
		t.Run(how+" re-delivering a changed plugin skill leaves the worktree removable", func(t *testing.T) {
			f := newBaselineFixture(t, "[claude]\nplugins = [\"shirabe@tools\"]\n\n[[claude.marketplaces]]\nsource = \"acme/tools\"\n")
			market := filepath.Join(f.root, ".niwa", "marketplaces", "tools")
			writeSkillsMarketplace(t, market, "shirabe")
			st := f.mustCreate(t, "worktree", "skills")
			// Skills reach a worktree as a delivery into Codex's skills
			// directory; Claude Code reads plugins from its own install.
			link := ".codex/skills/shirabe"
			before, ok := f.fingerprints(t, st)[link]
			if !ok {
				t.Fatalf("record lacks the delivered skill %s: %v", link, f.fingerprints(t, st))
			}

			// The plugin moves inside its marketplace, so the re-delivered
			// link points somewhere else.
			writeSkillsMarketplace(t, market, "shirabe-v2")
			f.resync(t, how, st)
			after := f.fingerprints(t, st)[link]
			if after == before {
				t.Fatalf("%s left the skill's recorded fingerprint as it was", how)
			}
			if how == "instance apply" {
				if b, err := os.ReadFile(filepath.Join(f.root, ".niwa", "instance.json")); err != nil || strings.Contains(string(b), "skills") {
					t.Errorf("managed_files gained a skill path (%v):\n%s", err, b)
				}
			}

			// The session-end removal asks the same verdict.
			var w bytes.Buffer
			swept, done, reason := worktreeVerdict(&w, f.root, f.record(t, st), f.fingerprints(t, st), worktreeVerdictDeadline)
			done()
			if swept == nil {
				t.Fatalf("the verdict keeps the worktree: %s\n%s", reason, w.String())
			}
			_, stderr, err := f.destroy(t, "worktree", st.SessionID)
			f.assertRemovedClean(t, st, stderr, err)
		})
	}
}

// writeSkillsMarketplace writes a marketplace at root whose plugin shirabe
// lives under plugins/<dir>, holding one skill.
func writeSkillsMarketplace(t *testing.T, root, dir string) {
	t.Helper()
	putFile(t, filepath.Join(root, ".claude-plugin", "marketplace.json"),
		`{"name":"tools","plugins":[{"name":"shirabe","source":"./plugins/`+dir+`"}]}`)
	putFile(t, filepath.Join(root, "plugins", dir, ".claude-plugin", "plugin.json"), `{"name":"shirabe"}`)
	putFile(t, filepath.Join(root, "plugins", dir, "skills", "review", "SKILL.md"), "review "+dir+"\n")
}
