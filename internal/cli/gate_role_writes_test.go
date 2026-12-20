package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// roleWritesPolicy is a workspace config whose role config-edit carries one
// writes entry and no authority.
const roleWritesPolicy = "[authority]\nceiling = []\n\n" +
	"[authority.roles.config-edit]\nauthorities = []\nwrites = [\"public/dot-niwa/.niwa/hooks/**\"]\n"

// roleWritesInstance gives inst two repository checkouts, a niwa worktree
// of each recorded in the instance's worktree records, and a directory
// dropped by hand into .niwa/worktrees.
func roleWritesInstance(t *testing.T, inst string) {
	t.Helper()
	for _, repo := range []string{"dot-niwa", "niwa"} {
		writeShowFile(t, filepath.Join(inst, "public", repo, ".git", "HEAD"), "ref: refs/heads/main\n", 0o644)
		writeShowFile(t, filepath.Join(inst, "public", repo, ".niwa", "hooks", "pre.sh"), "#!/bin/sh\n", 0o644)
	}
	sessions := filepath.Join(inst, ".niwa", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	for sid, repo := range map[string]string{"aaaa1111": "dot-niwa", "bbbb2222": "niwa"} {
		wt := filepath.Join(inst, ".niwa", "worktrees", repo+"-"+sid)
		writeShowFile(t, filepath.Join(wt, ".git"), "gitdir: x\n", 0o644)
		writeShowFile(t, filepath.Join(wt, ".niwa", "hooks", "pre.sh"), "#!/bin/sh\n", 0o644)
		if err := worktree.WriteSessionLifecycleState(sessions, worktree.NewSessionLifecycleState(sid, repo, "p", "", wt, "session/"+sid)); err != nil {
			t.Fatal(err)
		}
	}
	writeShowFile(t, filepath.Join(inst, ".niwa", "worktrees", "handmade", ".niwa", "hooks", "pre.sh"), "#!/bin/sh\n", 0o644)
}

// niwa gate explain lets a session holding config-edit write what its
// writes entry names, in the checkout and in that repository's recorded
// worktree, through Bash and the Write tool, naming the role and the entry
// in the verdict and the verdict log; another repository's worktree, a
// directory no record names and a session without the role are denied, each
// saying what would lift it or that nothing does.
func TestGateExplainRoleWrites(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := roleWorkspace(t, roleWritesPolicy, "config-edit")
	roleWritesInstance(t, inst)

	cmds := []string{
		"echo x > public/dot-niwa/.niwa/hooks/pre.sh",
		"echo x > .niwa/worktrees/dot-niwa-aaaa1111/.niwa/hooks/pre.sh",
	}
	for i, got := range explainResults(t, inst, showSessionA, cmds...) {
		if got.Verdict != gate.VerdictNone || got.Rule != "role:config-edit" || !strings.Contains(got.Reason, "public/dot-niwa/.niwa/hooks/**") {
			t.Errorf("%s = %+v, want none by role:config-edit naming the entry", cmds[i], got)
		}
	}

	for _, dir := range []string{"public/dot-niwa", ".niwa/worktrees/dot-niwa-aaaa1111"} {
		for _, tool := range []string{"Write", "Edit", "MultiEdit"} {
			in, _ := json.Marshal(map[string]string{"file_path": filepath.Join(inst, filepath.FromSlash(dir), ".niwa", "hooks", "pre.sh")})
			r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst, "--tool", tool, "--input", string(in))
			var doc gate.ExplainDoc
			if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
				t.Fatalf("%s explain: %v\n%s%s", tool, err, r.stdout, r.stderr)
			}
			if got := doc.Results[0]; got.Verdict != gate.VerdictNone || got.Rule != "role:config-edit" {
				t.Errorf("%s tool under %s = %+v, want none by role:config-edit", tool, dir, got)
			}
		}
	}

	// Two writes in one call are refused, naming the fix.
	two := "echo x > public/dot-niwa/.niwa/hooks/a.sh && echo x > public/dot-niwa/.niwa/hooks/b.sh"
	if got := explainResults(t, inst, showSessionA, two)[0]; got.Verdict != gate.VerdictDeny || !strings.Contains(got.Reason, "one Bash write as its own call") {
		t.Errorf("%s = %+v, want deny naming one Bash write as its own call", two, got)
	}

	denied := map[string]string{
		"echo x > .niwa/worktrees/niwa-bbbb2222/.niwa/hooks/pre.sh": "[authority.roles.<name>] writes",
		"echo x > .niwa/worktrees/handmade/.niwa/hooks/pre.sh":      "no role lifts",
		"echo x > .niwa/authority.json":                             "no role lifts",
	}
	for cmd, want := range denied {
		if got := explainResults(t, inst, showSessionA, cmd)[0]; got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite || !strings.Contains(got.Reason, want) {
			t.Errorf("%s = %+v, want gate-write deny saying %q", cmd, got, want)
		}
	}
	if got := explainResults(t, inst, showSessionB, cmds[0])[0]; got.Verdict != gate.VerdictDeny ||
		!strings.Contains(got.Reason, `role config-edit's writes entry "public/dot-niwa/.niwa/hooks/**" lifts it`) {
		t.Errorf("session without the role = %+v, want deny naming config-edit's entry", got)
	}

	log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `"rule":"role:config-edit"`) || !strings.Contains(string(log), "public/dot-niwa/.niwa/hooks/**") {
		t.Errorf("gate log does not name the role and entry:\n%s", log)
	}
}

// An edit tool's path that starts with ~ is never lifted, whatever follows
// and wherever the session stands: the tool writes under a home directory,
// not to a file of that name inside the lifted tree. Nor is one with space
// around it, which a tool may trim. The reason doesn't offer an entry.
func TestGateRoleWritesEditToolTilde(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleWritesPolicy, "config-edit")
	roleWritesInstance(t, inst)

	keys := map[string]string{"Write": "file_path", "Edit": "file_path", "MultiEdit": "file_path", "NotebookEdit": "notebook_path"}
	for _, dir := range []string{"public/dot-niwa", ".niwa/worktrees/dot-niwa-aaaa1111"} {
		cwd := filepath.Join(inst, filepath.FromSlash(dir), ".niwa", "hooks")
		for tool, key := range keys {
			explain := func(p string) gate.ExplainResult {
				t.Helper()
				in, _ := json.Marshal(map[string]string{key: p})
				r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", cwd, "--tool", tool, "--input", string(in))
				var doc gate.ExplainDoc
				if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
					t.Fatalf("%s %q explain: %v\n%s%s", tool, p, err, r.stdout, r.stderr)
				}
				return doc.Results[0]
			}
			for _, p := range []string{"pre.sh", "a~", filepath.Join(cwd, "pre.sh")} {
				got := explain(p)
				if got.Verdict != gate.VerdictNone || got.Rule != "role:config-edit" {
					t.Errorf("%s %q in %s = %+v, want none by role:config-edit", tool, p, dir, got)
				}
			}
			for _, p := range []string{
				"~", "~x", "~/.config/niwa/config.toml", "~/stub-bin/niwa", "~/a.sh",
				"~root/a.sh", "~nosuchuser/a.sh", "~+/pre.sh", "~-/pre.sh",
				" ~/.config/niwa/config.toml", "\ufeff~/.config/niwa/config.toml",
				" /etc/a.sh", "pre.sh ", "\ufeffpre.sh", "pre.sh\ufeff", "\u00a0pre.sh",
			} {
				got := explain(p)
				if got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite {
					t.Errorf("%s %q in %s = %+v, want gate-write deny", tool, p, dir, got)
				}
				if strings.Contains(got.Reason, "writes entry") || strings.Contains(got.Reason, "lifts it") || !strings.Contains(got.Reason, "no role lifts") {
					t.Errorf("%s %q in %s: reason %q, want one saying no role lifts it", tool, p, dir, got.Reason)
				}
			}
			// With the space gone a role could lift it, so the reason says
			// to remove the space.
			for _, p := range []string{" pre.sh", "pre.sh ", "\ufeffpre.sh"} {
				if got := explain(p); !strings.Contains(got.Reason, "remove the space") {
					t.Errorf("%s %q in %s: reason %q, want one saying to remove the space", tool, p, dir, got.Reason)
				}
			}
			if got := explain(" ~/.config/niwa/config.toml"); strings.Contains(got.Reason, "remove the space") {
				t.Errorf("%s: a path under the home directory offers a fix: %q", tool, got.Reason)
			}
		}
	}
}

// An edit tool's path through a link whose own target holds a .. after
// another link is judged by where the system goes too, so a role whose entry
// names only the path by name doesn't lift it.
func TestGateRoleWritesEditToolLinkDotDot(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleWritesPolicy, "config-edit")
	roleWritesInstance(t, inst)
	hooks := filepath.Join(inst, "public", "dot-niwa", ".niwa", "hooks")
	for name, target := range map[string]string{
		"li":      filepath.Join(inst, ".niwa", "sessions"),
		"through": "li/../authority.json",
	} {
		if err := os.Symlink(target, filepath.Join(hooks, name)); err != nil {
			t.Fatal(err)
		}
	}
	for tool, key := range map[string]string{"Write": "file_path", "Edit": "file_path", "MultiEdit": "file_path", "NotebookEdit": "notebook_path"} {
		in, _ := json.Marshal(map[string]string{key: filepath.Join(hooks, "through")})
		r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst, "--tool", tool, "--input", string(in))
		var doc gate.ExplainDoc
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
			t.Fatalf("%s explain: %v\n%s%s", tool, err, r.stdout, r.stderr)
		}
		if got := doc.Results[0]; got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite {
			t.Errorf("%s = %+v, want gate-write deny", tool, got)
		}
	}
}

// An edit tool's relative path from a directory reached through a link may be
// cleaned first and its links followed after, so that reading is judged too:
// the role doesn't lift a write whose .. leads, read so, to a link out of the
// entries. The reason says to write the full path, which is lifted.
func TestGateRoleWritesEditToolLinkedDirectory(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleWritesPolicy, "config-edit")
	roleWritesInstance(t, inst)

	for _, dir := range []string{"public/dot-niwa", ".niwa/worktrees/dot-niwa-aaaa1111"} {
		hooks := filepath.Join(inst, filepath.FromSlash(dir), ".niwa", "hooks")
		if err := os.MkdirAll(filepath.Join(hooks, "n", "m"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, target := range map[string]string{
			"x":       "n/m",
			"li":      filepath.Join(inst, ".niwa", "sessions"),
			"through": "li/../authority.json",
		} {
			if err := os.Symlink(target, filepath.Join(hooks, name)); err != nil {
				t.Fatal(err)
			}
		}
		cwd := filepath.Join(hooks, "x")
		for tool, key := range map[string]string{"Write": "file_path", "Edit": "file_path", "MultiEdit": "file_path", "NotebookEdit": "notebook_path"} {
			explain := func(session, p string) gate.ExplainResult {
				t.Helper()
				in, _ := json.Marshal(map[string]string{key: p})
				r := runGate(t, "", "explain", "--json", "--session", session, "-C", cwd, "--tool", tool, "--input", string(in))
				var doc gate.ExplainDoc
				if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
					t.Fatalf("%s %q explain: %v\n%s%s", tool, p, err, r.stdout, r.stderr)
				}
				return doc.Results[0]
			}
			for who, session := range map[string]string{"holding the role": showSessionA, "without the role": showSessionB} {
				got := explain(session, "../through")
				if got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite {
					t.Errorf("%s ../through under %s, %s = %+v, want gate-write deny", tool, dir, who, got)
				}
				if !strings.Contains(got.Reason, "full path") {
					t.Errorf("%s ../through under %s, %s: reason %q, want one saying to write the full path", tool, dir, who, got.Reason)
				}
			}
			// Every reading of ../a.sh is under the entry, and a full path
			// has one reading.
			for _, p := range []string{"../a.sh", filepath.Join(hooks, "n", "through")} {
				if got := explain(showSessionA, p); got.Verdict != gate.VerdictNone || got.Rule != "role:config-edit" {
					t.Errorf("%s %s under %s = %+v, want none by role:config-edit", tool, p, dir, got)
				}
			}
		}
	}
}

// The hook, which logs no other allowed call, logs a write a role lifted,
// naming the role and the entry.
func TestGateHookLogsRoleLiftedWrite(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := roleWorkspace(t, roleWritesPolicy, "config-edit")
	roleWritesInstance(t, inst)

	payload := gatePayloadJSON(t, showSessionA, "Bash", map[string]any{"command": "echo x > public/dot-niwa/.niwa/hooks/pre.sh"}, "default", inst)
	r := runGate(t, payload, "hook", "-C", inst)
	if strings.Contains(r.stdout, `"deny"`) || strings.Contains(r.stdout, `"ask"`) {
		t.Fatalf("hook = %s%s, want the write allowed", r.stdout, r.stderr)
	}
	log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `"call":"hook"`) || !strings.Contains(string(log), `"rule":"role:config-edit"`) || !strings.Contains(string(log), "public/dot-niwa/.niwa/hooks/**") {
		t.Errorf("gate log does not name the hook's lifted write:\n%s", log)
	}
}
