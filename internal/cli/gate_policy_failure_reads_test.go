package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
)

// policyFailureWorkspace is a dispatched session's view of an instance
// whose [gate] table won't load, with the machine config holding machine
// (nothing when empty). It returns the instance and the machine config's
// path.
func policyFailureWorkspace(t *testing.T, workspaceExtra, machine string) (string, string) {
	t.Helper()
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+workspaceExtra)
	inst := w.instance(t, "ws-1")
	// newShowWorkspace sets XDG_CONFIG_HOME, so the path is read after it.
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
	if machine != "" {
		cfg = writeMachineConfig(t, machine)
	}
	t.Setenv("NIWA_DISPATCH_MODE", "auto")
	return inst, cfg
}

// policyFailureReads are the read-only forms a session keeps while the
// policy can't load, with the default machine setting.
var policyFailureReads = []string{
	"git log",
	"git log --oneline -3",
	"git log -n 5 --format=%H",
	"git status",
	"git status --short",
	"git rev-parse HEAD",
	"git rev-parse --abbrev-ref HEAD",
	"git diff",
	"git diff --stat main",
	"git show --stat HEAD",
	"git log --oneline -- internal/gate",
	"git log --oneline | head -5",
	"gh pr view 12",
	"gh pr view 12 --json state,headRefOid --jq .state",
	"gh pr view 12 --repo o/r",
	"gh pr checks 12",
	"gh pr list --state open",
	"gh issue view 5",
	"gh issue list --label bug",
	"gh run view 7 --log-failed",
	"gh run list --limit 5",
	"gh repo view",
	"niwa authority check --json",
	"ls",
	"git log 2>/dev/null",
	"git log --oneline -3 >/dev/null",
	"git status --short 2>/dev/null",
	"gh pr view 12 --json state 2>/dev/null",
	"git --no-pager log --oneline -3",
	"git --no-pager diff --stat",
	"git -P log",
	"git --no-pager log 2>/dev/null",
}

// policyFailureRefused are the commands that still get the policy failure:
// anything that writes, merges, pushes or runs something, every flag or
// prefix that can make a read write or run something, and every form the
// table doesn't name exactly.
var policyFailureRefused = []string{
	"gh pr merge 12",
	"gh pr merge 12 --squash",
	"git push",
	"git push origin main",
	"git commit -m x",
	"git checkout main",
	"git config --list",
	"gh api repos/o/r/pulls/1",
	"gh alias set v 'pr view'",
	"gh pr view 12 --web",
	"gh pr view --web 12",
	"gh pr checks 12 --web",
	"gh repo view --web",
	"python3 x.py",
	"sh -c 'git log'",
	"bash -c 'git log'",
	"git $X",
	"git log $X",
	"git -c core.pager=x log",
	"git -c alias.log=x log",
	"git --exec-path=/tmp log",
	"git -C /tmp log",
	"git --git-dir=/tmp/x log",
	"git -p log",
	"git diff --output=/tmp/x",
	"git diff --output /tmp/x",
	"git log --output=/tmp/x",
	"git diff --ext-diff",
	"git log --pretty --output=/tmp/x",
	"gh pr view 12 --json --web",
	"git diff --no-index /tmp/a /tmp/b",
	"gh pr checks 12 --watch",
	"git show --textconv HEAD",
	"git log -p --ext-diff",
	"GIT_DIR=x git log",
	"GIT_EXTERNAL_DIFF=x git diff",
	"GH_HOST=x gh pr view 12",
	"git log > /tmp/x",
	"git log > /tmp/x*",
	"git log 2> /tmp/x?",
	"git log > .niwa/authority.json",
	"echo x > .niwa/authority.json",
	"PATH=/tmp:$PATH; git log",
	"export PATH=/tmp; git log",
	"ls; git log",
	"git status && git push",
	"env git log",
	"command git log",
	"xargs git log",
	"/usr/bin/git log",
	"./git log",
	"niwa list",
	"niwa authority check --json; gh pr merge 1",
	"git log 2>/tmp/x",
	"git log >/dev/nullx",
	"git log 2>/dev/null >/tmp/x",
	"git log >/dev/null/../../tmp/x",
	"git --no-pager -c core.pager=x log",
	"git --no-pager -C /tmp log",
	"git --no-pager --exec-path=/tmp log",
	"git --no-pager push",
	"git --no-pager diff --output=/tmp/x",
	"git --no-pager --no-pager log",
	"git -C . log",
	"git log --no-pager",
}

// TestGatePolicyFailureReads pins #1134's acceptance: with the policy
// unable to load and the machine setting left at its default, a dispatched
// session's exact read-only forms get no verdict, and everything else that
// could be gated still fails.
func TestGatePolicyFailureReads(t *testing.T) {
	inst, _ := policyFailureWorkspace(t, gateBadOperation, "")
	for _, c := range policyFailureReads {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
			t.Errorf("%s: doc = %+v, want none", c, doc)
		}
	}
	for _, c := range policyFailureRefused {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("%s: doc = %+v, want deny with failure policy", c, doc)
		}
	}
}

// TestGatePolicyFailureReadsLoadError pins the same reads for a workspace
// config that doesn't load at all, as one written for another niwa.
func TestGatePolicyFailureReadsLoadError(t *testing.T) {
	inst, _ := policyFailureWorkspace(t, "\n[workspace.extra]\nbroken = \n", "")
	for _, c := range []string{"git log --oneline -3", "gh pr view 12"} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
			t.Errorf("%s: doc = %+v, want none", c, doc)
		}
	}
	doc := bash(t, inst, showSessionA, "gh pr merge 12", "default")
	if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
		t.Errorf("gh pr merge: doc = %+v, want deny with failure policy", doc)
	}
}

// TestGatePolicyFailureMachineConfigStaysClosed pins that the machine
// config, which holds the setting that lifts the reads, can't be written
// while the policy can't load: by the edit tools, a redirect, or a command
// that writes its operand.
func TestGatePolicyFailureMachineConfigStaysClosed(t *testing.T) {
	inst, cfg := policyFailureWorkspace(t, gateBadOperation, "[global]\non_gate_policy_failure = \"reads\"\n")
	ws := filepath.Join(filepath.Dir(inst), ".niwa", "workspace.toml")
	for _, c := range []string{
		"echo x >> " + cfg,
		"echo x > " + cfg,
		"cp /tmp/x " + cfg,
		"sed -i.bak s/reads/x/ " + cfg,
		"echo x >> " + ws,
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("%s: doc = %+v, want deny with failure policy", c, doc)
		}
	}
	for _, tool := range []string{"Write", "Edit"} {
		for _, p := range []string{cfg, ws} {
			doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool,
				map[string]any{"file_path": p, "content": "x", "old_string": "a", "new_string": "b"}, "default", inst))
			if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
				t.Errorf("%s %s: doc = %+v, want deny with failure policy", tool, p, doc)
			}
		}
	}
}

// TestGatePolicyFailureClosed pins the machine setting that restores the
// earlier behaviour: every read that could be gated fails again, and only
// the two diagnostics get through.
func TestGatePolicyFailureClosed(t *testing.T) {
	inst, _ := policyFailureWorkspace(t, gateBadOperation, "[global]\non_gate_policy_failure = \"closed\"\n")
	for _, c := range []string{"git log --oneline -3", "gh pr view 12", "git status", "niwa authority check --json"} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("%s: doc = %+v, want deny with failure policy", c, doc)
		}
	}
	for _, c := range []string{"niwa version", "ls"} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
			t.Errorf("%s: doc = %+v, want none", c, doc)
		}
	}
}

// TestGatePolicyFailureKeyLoads pins that the machine setting is a key
// this niwa knows: with a workspace policy that loads, it changes nothing,
// and a merge is decided rather than failed.
func TestGatePolicyFailureKeyLoads(t *testing.T) {
	for _, v := range []string{"reads", "closed"} {
		inst, _ := policyFailureWorkspace(t, "", "[global]\non_gate_policy_failure = \""+v+"\"\n")
		doc := bash(t, inst, showSessionA, "gh pr merge 12", "default")
		if doc.Failure != "" {
			t.Errorf("%s: gh pr merge doc = %+v, want a decision, not a failure", v, doc)
		}
		doc = bash(t, inst, showSessionA, "git log", "default")
		if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
			t.Errorf("%s: git log doc = %+v, want none", v, doc)
		}
	}
}

// TestGatePolicyFailureBadValue pins that a value other than reads or
// closed is itself a policy failure naming the key, and that a policy
// failing on it keeps the reads closed.
func TestGatePolicyFailureBadValue(t *testing.T) {
	inst, _ := policyFailureWorkspace(t, "", "[global]\non_gate_policy_failure = \"open\"\n")
	doc := bash(t, inst, showSessionA, "git log", "default")
	if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy || !strings.Contains(doc.Cause, "on_gate_policy_failure") {
		t.Errorf("git log: doc = %+v, want deny with failure policy naming on_gate_policy_failure", doc)
	}
}

// TestGatePolicyFailureMachineConfigUnparsed pins that a machine config
// that exists but doesn't parse closes the reads: only a missing file
// keeps the default.
func TestGatePolicyFailureMachineConfigUnparsed(t *testing.T) {
	for _, v := range []string{"reads", "closed"} {
		inst, _ := policyFailureWorkspace(t, gateBadOperation, "[global]\non_gate_policy_failure = \""+v+"\"\nbroken = \n")
		doc := bash(t, inst, showSessionA, "git log", "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("%s with a syntax error: git log doc = %+v, want deny with failure policy", v, doc)
		}
	}
	// A dangling symlink at the path is a config that exists and can't be
	// read, not a missing one: it may point at a file that holds "closed".
	t.Run("dangling symlink", func(t *testing.T) {
		inst, cfg := policyFailureWorkspace(t, gateBadOperation, "")
		if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone.toml"), cfg); err != nil {
			t.Fatal(err)
		}
		doc := bash(t, inst, showSessionA, "git log", "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("dangling symlink: git log doc = %+v, want deny with failure policy", doc)
		}
	})
	// The same for a dangling symlink at the config directory itself.
	t.Run("dangling symlink directory", func(t *testing.T) {
		inst, cfg := policyFailureWorkspace(t, gateBadOperation, "")
		dir := filepath.Dir(cfg)
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), dir); err != nil {
			t.Fatal(err)
		}
		doc := bash(t, inst, showSessionA, "git log", "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("dangling symlink directory: git log doc = %+v, want deny with failure policy", doc)
		}
	})
	// And for one at a directory above it (~/.config, say).
	t.Run("dangling symlink ancestor", func(t *testing.T) {
		inst, cfg := policyFailureWorkspace(t, gateBadOperation, "")
		up := filepath.Dir(filepath.Dir(cfg))
		if err := os.MkdirAll(filepath.Dir(up), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(up); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), up); err != nil {
			t.Fatal(err)
		}
		doc := bash(t, inst, showSessionA, "git log", "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("dangling symlink ancestor %s: git log doc = %+v, want deny with failure policy", up, doc)
		}
	})
}

// TestGatePolicyFailureKeyOutsideReservedPrefixes pins the key's name: an
// older niwa refuses an unknown [global] key starting gate_ or authority_,
// and that refusal fails every policy on the host. Any other unknown key it
// ignores, keeping its own closed behaviour.
func TestGatePolicyFailureKeyOutsideReservedPrefixes(t *testing.T) {
	name := strings.TrimPrefix(gate.MachinePolicyFailureKey, "[global] ")
	if name == gate.MachinePolicyFailureKey {
		t.Fatalf("key %q isn't under [global]", gate.MachinePolicyFailureKey)
	}
	for _, p := range []string{"gate_", "authority_"} {
		if strings.HasPrefix(name, p) {
			t.Errorf("key %q starts with %s, which an older niwa refuses", name, p)
		}
	}
}

// TestGatePolicyFailureReasonNamesFix pins that a policy failure's reason
// names the fix and the check, so a session refused by it can recover.
func TestGatePolicyFailureReasonNamesFix(t *testing.T) {
	inst, _ := policyFailureWorkspace(t, gateBadOperation, "")
	doc := bash(t, inst, showSessionA, "gh pr merge 12", "default")
	if !strings.HasPrefix(doc.Reason, "the gate failed (policy)") {
		t.Errorf("reason %q lost its prefix", doc.Reason)
	}
	for _, s := range []string{"niwa apply", "niwa gate explain"} {
		if !strings.Contains(doc.Reason, s) {
			t.Errorf("reason %q doesn't name %s", doc.Reason, s)
		}
	}
}
