package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// releaseAskTable is a [gate] table whose ask rules hold niwa apply and
// claude, as a workspace that gates both does. grants, when non-nil, is its
// [gate.commands.authority] table.
func releaseAskTable(grants map[string]any) map[string]any {
	cmds := table(
		"deny", list("curl", "niwa reap"),
		"ask", list("gh auth switch", "niwa config", "niwa apply", "claude", "codex"),
	)
	if grants != nil {
		cmds["authority"] = grants
	}
	return table("commands", cmds)
}

func mustPolicy(t *testing.T, base, overlay map[string]any) (Policy, []string) {
	t.Helper()
	var o RawLayer
	if overlay != nil {
		o.Table = overlay
	}
	p, w, err := ValidateConfig(RawLayer{Table: base}, o, MachineLayer{})
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	return p, w
}

// TestCommandAuthorityDefaultStillDenies: with no [gate.commands.authority]
// table, a dispatched bypassPermissions session holding cut-release is still
// denied niwa apply and claude plugin list, as before.
func TestCommandAuthorityDefaultStillDenies(t *testing.T) {
	p, _ := mustPolicy(t, releaseAskTable(nil), nil)
	if len(p.Commands.Authority) != 0 {
		t.Fatalf("authority rules %v, want none", p.Commands.Authority)
	}
	b := bound(authority.Autonomous, "bypassPermissions", authority.CutRelease)
	for _, cmd := range []string{"niwa apply --cascade --no-pull", "claude plugin list --json"} {
		wantVerdict(t, cmd, decideCmd(cmd, p, b, "bypassPermissions"), VerdictDeny, "ask rule")
	}
}

// TestCommandAuthorityOptOut: a rule mapped to an authority is decided by
// the grant. The holder runs it under bypassPermissions; a session without
// the authority, a record-unusable one and a run-time word are still denied;
// a session niwa didn't dispatch is still asked; the broader ask rule keeps
// every other command; and a deny rule still wins.
func TestCommandAuthorityOptOut(t *testing.T) {
	grants := table("niwa apply", "cut-release", "claude plugin list", "cut-release")
	base := releaseAskTable(grants)
	base["commands"].(map[string]any)["deny"] = list("curl", "niwa reap", "niwa apply --force")
	p, _ := mustPolicy(t, base, nil)

	holder := bound(authority.Autonomous, "bypassPermissions", authority.CutRelease)
	other := bound(authority.Autonomous, "bypassPermissions", authority.MergePR)
	for _, tc := range []struct {
		cmd     string
		b       Binding
		mode    Mode
		want    string
		reasons []string
	}{
		{"niwa apply --cascade --no-pull", holder, "bypassPermissions", VerdictNone, nil},
		{"claude plugin list --json", holder, "bypassPermissions", VerdictNone, nil},
		{"env FOO=1 claude plugin list", holder, "bypassPermissions", VerdictNone, nil},
		{"niwa apply && claude plugin list --json", holder, "bypassPermissions", VerdictNone, nil},
		// Still gated for the holder.
		{"claude -p hello", holder, "bypassPermissions", VerdictDeny, []string{"ask rule claude"}},
		{"claude plugin install x", holder, "bypassPermissions", VerdictDeny, []string{"ask rule claude"}},
		{`claude "$X"`, holder, "bypassPermissions", VerdictDeny, []string{"ask rule claude"}},
		{"claude plugin list && claude -p hi", holder, "bypassPermissions", VerdictDeny, []string{"ask rule claude"}},
		{"niwa config set x", holder, "bypassPermissions", VerdictDeny, []string{"ask rule niwa config"}},
		{"niwa apply --force", holder, "bypassPermissions", VerdictDeny, []string{"deny rule niwa apply --force"}},
		// Not held: the release column asks, and the ask rule turns it to deny.
		{"niwa apply", other, "bypassPermissions", VerdictDeny, []string{"needs cut-release", "command niwa apply"}},
		{"niwa apply", bound(authority.Autonomous, "", authority.MergePR), "default", VerdictAsk, []string{"needs cut-release"}},
		{"niwa apply", unusable(""), "bypassPermissions", VerdictDeny, []string{"record unusable"}},
		// A session niwa didn't dispatch keeps today's ask.
		{"niwa apply", notDispatched(false), "default", VerdictAsk, []string{"niwa apply"}},
		{"claude plugin list", notDispatched(false), "bypassPermissions", VerdictAsk, []string{"claude plugin list"}},
	} {
		v := decideCmd(tc.cmd, p, tc.b, tc.mode)
		wantVerdict(t, tc.cmd, v, tc.want, tc.reasons...)
	}
}

// TestCommandAuthorityGlobIsUnresolved: a rule matched only through a glob
// word is unresolved for a dispatched session, as any other rule is, and
// takes no command out of an ask rule.
func TestCommandAuthorityGlobIsUnresolved(t *testing.T) {
	p, _ := mustPolicy(t, releaseAskTable(table("niwa apply", "cut-release")), nil)
	holder := bound(authority.Autonomous, "bypassPermissions", authority.CutRelease)
	wantVerdict(t, "glob", decideCmd("niwa app*", p, holder, "bypassPermissions"), VerdictDeny)
}

// TestCommandAuthorityConfig: the table's values must be authority names,
// and an overlay can't add or change an entry, since that would widen.
func TestCommandAuthorityConfig(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"fixed verdict", "allow"},
		{"unknown authority", "ship-it"},
		{"not a string", int64(1)},
	} {
		_, _, err := ValidateConfig(RawLayer{Table: releaseAskTable(table("niwa apply", tc.value))}, RawLayer{}, MachineLayer{})
		if err == nil {
			t.Errorf("%s: no error", tc.name)
		}
	}
	if _, _, err := ValidateConfig(RawLayer{Table: table("commands", table("authority", list("niwa apply")))}, RawLayer{}, MachineLayer{}); err == nil {
		t.Error("authority as a list: no error")
	}

	base := releaseAskTable(table("niwa apply", "cut-release"))
	overlay := table("commands", table("authority", table("niwa apply", "cut-release", "claude", "merge-pr")))
	p, w := mustPolicy(t, base, overlay)
	if len(p.Commands.Authority) != 1 || p.Commands.Authority[0].Rule.Text != "niwa apply" {
		t.Errorf("authority rules %v, want only the base's niwa apply", p.Commands.Authority)
	}
	if !hasWarning(w, `"claude" = "merge-pr" would widen`) {
		t.Errorf("warnings %v lack the dropped overlay entry", w)
	}
	if hasWarning(w, `"niwa apply"`) {
		t.Errorf("warnings %v name an entry the base already maps", w)
	}

	// The overlay alone can't introduce one either.
	p, w = mustPolicy(t, releaseAskTable(nil), table("commands", table("authority", table("niwa apply", "cut-release"))))
	if len(p.Commands.Authority) != 0 || !hasWarning(w, "would widen") {
		t.Errorf("overlay-only entry: rules %v, warnings %v", p.Commands.Authority, w)
	}
}

// TestDispatchBriefsWritable: a brief under a .niwa/dispatch-briefs/
// directory can be written, by an edit tool or the shell, while the
// directory itself, the files the gate reads beside it and anything reached
// from a brief by a link stay gate-write.
func TestDispatchBriefsWritable(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	briefs := filepath.Join(root, ".niwa", "dispatch-briefs")
	writeFile(t, filepath.Join(briefs, "release-manager-job.md"), "# job\n")
	writeFile(t, filepath.Join(root, ".niwa", "instance.json"), "{}\n")
	if err := os.Symlink(filepath.Join(root, ".niwa", "workspace.toml"), filepath.Join(briefs, "toml-link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, ".niwa", "workspace.toml"), filepath.Join(briefs, "hard-link.md")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path string
		want bool
	}{
		{filepath.Join(briefs, "release-manager-job.md"), false},
		{filepath.Join(briefs, "new-task.md"), false},
		{filepath.Join(briefs, "sub", "task.md"), false},
		{filepath.Join(inst, ".niwa", "dispatch-briefs", "task.md"), false},
		{"/elsewhere/.niwa/dispatch-briefs/task.md", false},
		// Still protected.
		{briefs, true},
		{filepath.Join(root, ".niwa"), true},
		{filepath.Join(root, ".niwa", "workspace.toml"), true},
		{filepath.Join(root, ".niwa", "instance.json"), true},
		{filepath.Join(inst, ".niwa", "authority.json"), true},
		{filepath.Join(briefs, "..", "workspace.toml"), true},
		{filepath.Join(briefs, "toml-link.md"), true},
		{filepath.Join(briefs, "hard-link.md"), true},
		{filepath.Join(briefs, "x", ".claude", "settings.json"), true},
		{filepath.Join(briefs, "x", ".git", "config"), true},
		{filepath.Join(env.Home, ".niwa", "dispatch-briefs", "task.md"), true},
		{filepath.Join(root, ".niwa", "dispatch-briefs-old", "task.md"), true},
	} {
		if got := ProtectedWrite(tc.path, env); got != tc.want {
			t.Errorf("ProtectedWrite(%s) = %v, want %v", tc.path, got, tc.want)
		}
	}
	// A relative path with no working directory is matched by pattern.
	if ProtectedWrite(".niwa/dispatch-briefs/task.md", PathEnv{}) {
		t.Error("relative brief path is protected")
	}
	if !ProtectedWrite(".niwa/workspace.toml", PathEnv{}) {
		t.Error("relative workspace.toml isn't protected")
	}

	holder := bound(authority.Autonomous, "bypassPermissions", allAuthorities...)
	for _, tc := range []struct {
		cmd  string
		gate bool
	}{
		{"echo x > .niwa/dispatch-briefs/task.md", false},
		{"tee .niwa/dispatch-briefs/task.md < /dev/null", false},
		{"rm .niwa/dispatch-briefs/release-manager-job.md", false},
		{"rm -rf .niwa/dispatch-briefs", true},
		{"mv .niwa/dispatch-briefs/release-manager-job.md .niwa/workspace.toml", true},
		{"echo x > .niwa/dispatch-briefs/toml-link.md", true},
		{"echo x > .niwa/workspace.toml", true},
	} {
		ops := gateWrites(tc.cmd, root, env)
		if got := len(ops) > 0; got != tc.gate {
			t.Errorf("%s: gate-write %v, want %v", tc.cmd, got, tc.gate)
			continue
		}
		v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "bypassPermissions")
		want := VerdictNone
		if tc.gate {
			want = VerdictDeny
		}
		wantVerdict(t, tc.cmd, v, want)
	}

	// From a dispatched session in an instance holding no authority, a copy
	// into the workspace root's briefs directory by its full path is let
	// through (#1129), whether the brief is new or not. An edit tool's write
	// there is ProtectedWrite's answer above.
	none := bound(authority.Autonomous, "bypassPermissions")
	outside := filepath.Join(t.TempDir(), "brief.md")
	writeFile(t, outside, "# brief\n")
	for _, cmd := range []string{
		"cp " + outside + " " + filepath.Join(briefs, "new-brief.md"),
		"cp " + outside + " " + filepath.Join(briefs, "release-manager-job.md"),
		"cp -f -- " + outside + " " + filepath.Join(briefs, "sub", "new-brief.md"),
	} {
		ops := gateWrites(cmd, inst, env)
		if len(ops) > 0 {
			t.Errorf("%s: gate-write %v, want none", cmd, ops)
			continue
		}
		wantVerdict(t, cmd, Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(none), "bypassPermissions"), VerdictNone)
	}
}
