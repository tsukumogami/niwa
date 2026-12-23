package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
)

// homeWritesPolicy is a workspace config whose role par carries ~/ entries
// naming GNU parallel's configuration under the home directory.
const homeWritesPolicy = "[authority]\nceiling = []\n\n" +
	"[authority.roles.par]\nauthorities = []\nwrites = [\"~/.parallel/**\", \"~/.parallelrc\"]\n"

// homeWritesEnv is gateTestEnv with GNU parallel's configuration under the
// hook's home, and no $PARALLEL_HOME or XDG directory to add others.
func homeWritesEnv(t *testing.T) (home, inst string) {
	t.Helper()
	home = gateTestEnv(t)
	for _, v := range []string{"PARALLEL_HOME", "XDG_CONFIG_HOME", "XDG_CONFIG_DIRS"} {
		t.Setenv(v, "")
	}
	_, inst = roleWorkspace(t, homeWritesPolicy, "par")
	writeShowFile(t, filepath.Join(home, ".parallel", "config"), "-j2\n", 0o644)
	writeShowFile(t, filepath.Join(home, ".parallelrc"), "--plus\n", 0o644)
	return home, inst
}

// explainTool runs niwa gate explain for one tool call.
func explainTool(t *testing.T, inst, session, tool string, input map[string]any) gate.ExplainResult {
	t.Helper()
	in, _ := json.Marshal(input)
	r := runGate(t, "", "explain", "--json", "--session", session, "-C", inst, "--tool", tool, "--input", string(in))
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
		t.Fatalf("%s %v explain: %v\n%s%s", tool, input, err, r.stdout, r.stderr)
	}
	return doc.Results[0]
}

// A session holding par writes GNU parallel's configuration under the hook's
// home through one Bash write and through each edit tool given the full
// path, and the hook lets each through; niwa gate explain and the verdict log
// name the role and the entry. A session without the role is refused with a
// reason naming par's entry.
func TestGateRoleWritesHomeParallel(t *testing.T) {
	home, inst := homeWritesEnv(t)
	cfg := filepath.Join(home, ".parallel", "config")
	calls := append(roleWriteCalls(cfg), roleWriteCall{"Bash", map[string]any{"command": "printf '%s\\n' --plus >> ~/.parallelrc"}})
	for _, c := range calls {
		if got := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, c.tool, c.input, "default", inst)); got.Verdict != gate.VerdictNone {
			t.Errorf("hook %s %v = %+v, want none", c.tool, c.input, got)
		}
		got := explainTool(t, inst, showSessionA, c.tool, c.input)
		if got.Verdict != gate.VerdictNone || got.Rule != "role:par" || !strings.Contains(got.Reason, "writes entry ~/.parallel") {
			t.Errorf("explain %s %v = %+v, want none by role:par naming its entry", c.tool, c.input, got)
		}
		got = explainTool(t, inst, showSessionB, c.tool, c.input)
		if got.Verdict != gate.VerdictDeny || !strings.Contains(got.Reason, "GNU parallel") || !strings.Contains(got.Reason, `role par's writes entry "~/.parallel`) {
			t.Errorf("explain %s %v without the role = %+v, want deny naming par's entry", c.tool, c.input, got)
		}
	}
	log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"rule":"role:par"`, "~/.parallel/**", "~/.parallelrc", `"call":"hook"`} {
		if !strings.Contains(string(log), want) {
			t.Errorf("gate log does not hold %s:\n%s", want, log)
		}
	}
}

// An edit tool's path starting with ~ isn't lifted, nor is one through a
// link out of the entry, nor the configuration under the account's home or
// in a directory $PARALLEL_HOME names outside the hook's home.
func TestGateRoleWritesHomeParallelNotLifted(t *testing.T) {
	home, inst := homeWritesEnv(t)
	phome := filepath.Join(t.TempDir(), "phome")
	writeShowFile(t, filepath.Join(phome, "config"), "-j2\n", 0o644)
	t.Setenv("PARALLEL_HOME", phome)
	elsewhere := filepath.Join(t.TempDir(), "file")
	writeShowFile(t, elsewhere, "x\n", 0o644)
	if err := os.Symlink(elsewhere, filepath.Join(home, ".parallel", "out")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []roleWriteCall{
		{"Write", map[string]any{"file_path": "~/.parallel/config"}},
		{"Edit", map[string]any{"file_path": "~/.parallelrc"}},
		{"Write", map[string]any{"file_path": filepath.Join(home, ".parallel", "out")}},
		{"Write", map[string]any{"file_path": filepath.Join(phome, "config")}},
		{"Bash", map[string]any{"command": "echo x > " + filepath.Join(phome, "config")}},
		{"Bash", map[string]any{"command": "echo x > " + filepath.Join(home, ".parallel", "out")}},
	} {
		got := explainTool(t, inst, showSessionA, c.tool, c.input)
		if got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite || !strings.Contains(got.Reason, "GNU parallel") {
			t.Errorf("%s %v = %+v, want gate-write deny about GNU parallel", c.tool, c.input, got)
		}
		if strings.Contains(got.Reason, "writes entry") {
			t.Errorf("%s %v: reason %q offers an entry", c.tool, c.input, got.Reason)
		}
	}
}
