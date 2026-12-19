package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
)

// gateBadOperation is a [gate] table that won't load: pr-merge takes no
// such value.
const gateBadOperation = "\n[gate.operations]\npr-merge = \"bogus\"\n"

// TestGateHookPolicyFailureNamesCause pins that a policy failure carries the
// load error as its cause, in the hook document and on the verdict log line,
// so the key that failed can be read without running niwa apply.
func TestGateHookPolicyFailureNamesCause(t *testing.T) {
	home := gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+gateBadOperation)
	inst := w.instance(t, "ws-1")
	doc := bash(t, inst, showSessionA, "gh pr merge 12", "default")
	if doc.Failure != gate.FailurePolicy {
		t.Fatalf("doc = %+v, want failure policy", doc)
	}
	if !strings.Contains(doc.Cause, "[gate.operations] pr-merge") {
		t.Errorf("cause %q doesn't name the key", doc.Cause)
	}
	if doc.Reason != "the gate failed (policy)"+gate.PolicyFailureHint {
		t.Errorf("reason %q changed; the cause has its own field, and the reason names only the fix", doc.Reason)
	}
	log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `"cause":`) || !strings.Contains(string(log), "pr-merge") {
		t.Errorf("gate.log lacks the cause:\n%s", log)
	}
}

// TestGateExplainPolicyFailureNamesCause pins the same cause on an explain
// result.
func TestGateExplainPolicyFailureNamesCause(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+gateBadOperation)
	inst := w.instance(t, "ws-1")
	res := explainResults(t, inst, showSessionA, "gh pr merge 12", "ls")
	if res[0].Verdict != gate.VerdictDeny || !strings.Contains(res[0].Cause, "pr-merge") {
		t.Errorf("gh pr merge: %+v, want deny with the cause", res[0])
	}
	if res[1].Cause != "" {
		t.Errorf("ls: cause %q, want none", res[1].Cause)
	}
}

// TestGateHookPolicyFailureLetsDiagnosticsThrough pins that niwa version and
// niwa gate explain get no verdict while the policy can't load, for a
// session with a dispatch marker too, and that anything around them that
// could be gated still fails.
func TestGateHookPolicyFailureLetsDiagnosticsThrough(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+gateBadOperation)
	inst := w.instance(t, "ws-1")
	t.Setenv("NIWA_BIN", "/opt/niwa/bin/niwa")
	t.Setenv("NIWA_DISPATCH_MODE", "auto")
	explain := "niwa gate explain --json --session " + showSessionA + " -C " + inst + " --command 'git status'"
	for _, c := range []string{
		"niwa version",
		"/opt/niwa/bin/niwa version",
		explain,
		explain + " | jq .results",
		explain + " 2>&1 | head -5",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
			t.Errorf("%s: doc = %+v, want none", c, doc)
		}
	}
	for _, c := range []string{
		"niwa dispatch 'x'",
		"niwa gate hook -C " + inst,
		"./niwa version",
		"/tmp/niwa version",
		"FOO=1 niwa version",
		"cd /tmp && niwa version",
		"niwa version; gh pr merge 12",
		"niwa version && git push",
		"niwa version | bash",
		"niwa $(echo version)",
		"niwa version > .niwa/authority.json",
		"env niwa version",
		"git push",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
			t.Errorf("%s: doc = %+v, want deny with failure policy", c, doc)
		}
	}
}

// TestGateHookLoadFailureNamesFile pins that a cause from the config load
// names the file and the key: the failure of an instance pinned to a niwa
// older than its workspace config.
func TestGateHookLoadFailureNamesFile(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+"\n[workspace.extra]\nbroken = \n")
	inst := w.instance(t, "ws-1")
	doc := bash(t, inst, showSessionB, "gh pr merge 12", "default")
	if doc.Failure != gate.FailurePolicy || !strings.Contains(doc.Cause, "workspace.toml") {
		t.Errorf("doc = %+v, want failure policy naming workspace.toml", doc)
	}
}

// TestGateHookToleratesNewerKeysOutsideGate pins that an unknown key in a
// table niwa apply refuses unknown keys in only to protect another command
// ([session.answers] here, as a config written for a newer niwa carries)
// leaves the gate deciding as it would without the key.
func TestGateHookToleratesNewerKeysOutsideGate(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+"\n[session.answers.mode]\ncommand = \"true\"\nadded_by_a_later_niwa = true\n")
	inst := w.instance(t, "ws-1")
	for _, c := range []string{"git status", "gh pr list"} {
		doc := bash(t, inst, showSessionB, c, "default")
		if doc.Verdict != gate.VerdictNone || doc.Failure != "" {
			t.Errorf("%s: doc = %+v, want none", c, doc)
		}
	}
	doc := bash(t, inst, showSessionB, "gh pr merge 12", "default")
	if doc.Failure != "" {
		t.Errorf("gh pr merge: doc = %+v, want a decision, not a failure", doc)
	}
}

// TestGateHookUnknownGateKeyStillFails pins that the tolerance stops at the
// gate's own table: an unknown key there may be a narrowing this niwa can't
// read, so the policy still fails.
func TestGateHookUnknownGateKeyStillFails(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+"\n[gate]\nadded_by_a_later_niwa = true\n")
	inst := w.instance(t, "ws-1")
	doc := bash(t, inst, showSessionB, "gh pr merge 12", "default")
	if doc.Failure != gate.FailurePolicy || !strings.Contains(doc.Cause, "added_by_a_later_niwa") {
		t.Errorf("doc = %+v, want failure policy with the key as its cause", doc)
	}
}
