package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestProtectedClaudeSessionRecords: Claude Code's per-process session
// records, <config dir>/sessions/<pid>.json, say which session a claude
// process runs, and niwa places a caller by them (the bound root session at
// dispatch, and a keyless manager for stop, cleanup and retire). A write to a
// record, or the removal or renaming of the directory, under home's .claude
// or CLAUDE_CONFIG_DIR, is gate-write, so a session can't plant a record
// naming another session. Claude Code writes them itself, never through an
// agent tool call.
func TestProtectedClaudeSessionRecords(t *testing.T) {
	env, inst := protectFixture(t)
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	for _, base := range []string{filepath.Join(env.Home, ".claude"), env.ClaudeConfigDir} {
		dir := filepath.Join(base, "sessions")
		record := filepath.Join(dir, "4211.json")
		writeFile(t, record, "{}\n")
		for _, p := range []string{record, dir, filepath.Join(dir, "9999.json")} {
			if !ProtectedWrite(p, env) {
				t.Errorf("ProtectedWrite(%s) = false, want true", p)
			}
		}
		holder := bound(authority.Autonomous, "", allAuthorities...)
		for _, cmd := range []string{
			"echo x > " + record,
			"echo x > " + filepath.Join(dir, "9999.json"),
			"cp payload.json " + filepath.Join(dir, "9999.json"),
			"tee " + record + " < payload.json",
			"mv " + dir + " /tmp/elsewhere",
			"mv payload.json " + record,
			"rm -rf " + dir,
			"rm " + record,
			"ln payload.json " + filepath.Join(dir, "9999.json"),
		} {
			ops := gateWrites(cmd, inst, env)
			if len(ops) == 0 {
				t.Errorf("%s: no gate-write", cmd)
				continue
			}
			for _, b := range []Binding{holder, notDispatched(false)} {
				v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
				wantVerdict(t, cmd, v, VerdictDeny)
				if v.Rule != RuleGateWrite {
					t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
				}
			}
		}
	}
}

// TestProtectedAccountHomeConfig: dispatch reads the machine config and
// Claude Code's session records from the account's home in the user
// database, not from HOME, so the gate guards that home's .config/niwa and
// .claude/sessions too, even when the hook's HOME names another directory.
func TestProtectedAccountHomeConfig(t *testing.T) {
	env, inst := protectFixture(t)
	env.AccountHome = filepath.Join(filepath.Dir(env.Home), "account")
	config := filepath.Join(env.AccountHome, ".config", "niwa", "config.toml")
	record := filepath.Join(env.AccountHome, ".claude", "sessions", "4211.json")
	writeFile(t, config, "\n")
	writeFile(t, record, "{}\n")
	for _, p := range []string{config, filepath.Dir(config), record, filepath.Dir(record), filepath.Join(filepath.Dir(record), "9999.json")} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, cmd := range []string{
		"echo x > " + config,
		"cp payload.toml " + config,
		"tee " + filepath.Join(filepath.Dir(config), "extra.toml") + " < payload.toml",
		"rm -rf " + filepath.Dir(config),
		"echo x > " + filepath.Join(filepath.Dir(record), "9999.json"),
		"mv payload.json " + record,
		"rm -rf " + filepath.Dir(record),
	} {
		ops := gateWrites(cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, cmd, v, VerdictDeny)
			if v.Rule != RuleGateWrite {
				t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
			}
		}
	}
	// A file beside them in the account home isn't guarded by this.
	if p := filepath.Join(env.AccountHome, "notes.txt"); ProtectedWrite(p, env) {
		t.Errorf("ProtectedWrite(%s) = true, want false", p)
	}
}

// TestClaudeSessionRecordHardLink: an existing hard link to a session record
// is the record under another name, so writing through it is gate-write.
func TestClaudeSessionRecordHardLink(t *testing.T) {
	env, inst := protectFixture(t)
	record := filepath.Join(env.Home, ".claude", "sessions", "4211.json")
	writeFile(t, record, "{}\n")
	linked := filepath.Join(inst, "repo", "linked-record.json")
	if err := os.Link(record, linked); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if !ProtectedWrite(linked, env) {
		t.Error("an existing hard link to a session record isn't protected")
	}
}
