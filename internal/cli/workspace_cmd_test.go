package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// runWorkspaceCommand runs niwa workspace with args and returns what it
// printed on standard output and the error it returned.
func runWorkspaceCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newWorkspaceCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// wsExitCode is the exit code cli.Execute gives err.
func wsExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ece *exitCodeError
	if errors.As(err, &ece) {
		return ece.code
	}
	return 1
}

// wsInstance records an instance at dir whose last apply saw repos.
func wsInstance(t *testing.T, dir string, repos ...string) {
	t.Helper()
	state := &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion,
		InstanceName:  filepath.Base(dir),
		Repos:         map[string]workspace.RepoState{},
	}
	for _, r := range repos {
		state.Repos[r] = workspace.RepoState{URL: "https://example.com/" + r, Cloned: true}
	}
	if err := workspace.SaveState(dir, state); err != nil {
		t.Fatal(err)
	}
}

// wsConfig makes a folder whose workspace config is body and returns it.
func wsConfig(t *testing.T, body string) string {
	t.Helper()
	root := canonicalTempDir(t)
	probeWriteFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), body)
	return root
}

// wsList decodes a niwa.workspace.list/v1 document's rows as generic maps, so
// a test can tell a member that's left out from one that's zero.
func wsList(t *testing.T, out string) []map[string]any {
	t.Helper()
	if !strings.HasPrefix(out, `{"schema":"`+clidoc.KindWorkspaceList+`"`) {
		t.Fatalf("the document doesn't start with its schema: %s", out)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("want one line ending in a newline, got %q", out)
	}
	var doc struct {
		Workspaces []map[string]any `json:"workspaces"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return doc.Workspaces
}

// wsCounts fails the test unless row carries exactly these counts.
func wsCounts(t *testing.T, row map[string]any, instances, repos, unreadable int) {
	t.Helper()
	for key, want := range map[string]int{"instances": instances, "repos": repos, "unreadable_instances": unreadable} {
		got, ok := row[key].(float64)
		if !ok || int(got) != want {
			t.Errorf("row %v: %s = %v, want %d", row["name"], key, row[key], want)
		}
	}
}

// wsNoCounts fails the test when row carries any count.
func wsNoCounts(t *testing.T, row map[string]any) {
	t.Helper()
	for _, key := range []string{"instances", "repos", "unreadable_instances"} {
		if _, ok := row[key]; ok {
			t.Errorf("row %v in state %v carries %s", row["name"], row["state"], key)
		}
	}
}

func TestWorkspaceCmd_WiredIntoRoot(t *testing.T) {
	for _, c := range rootCmd.Commands() {
		if c.Name() != "workspace" {
			continue
		}
		var subs []string
		for _, s := range c.Commands() {
			subs = append(subs, s.Name())
		}
		if !reflect.DeepEqual(subs, []string{"check", "list", "make", "retry"}) {
			t.Fatalf("workspace subcommands = %v, want check, list, make and retry", subs)
		}
		return
	}
	t.Fatal("expected 'workspace' command to be wired into rootCmd")
}

// A root registered under two names and reached through a symlink is one
// entry bound to all three names.
func TestGroupRegistryRootsBindsEveryNameToOneRoot(t *testing.T) {
	root := probeWorkspace(t)
	other := probeWorkspace(t)
	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	probeRegistry(t, probeEntry("alpha", root)+probeEntry("beta", root)+probeEntry("gamma", link)+probeEntry("other", other))
	gc, err := enginebase.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	groups := enginebase.GroupRegistryRoots(gc)
	if len(groups) != 2 {
		t.Fatalf("groups = %+v, want two roots", groups)
	}
	byRoot := map[string][]string{}
	for _, g := range groups {
		byRoot[g.Root] = g.Names
	}
	if got := byRoot[root]; !reflect.DeepEqual(got, []string{"alpha", "beta", "gamma"}) {
		t.Errorf("names bound to %s = %v, want alpha, beta and gamma", root, got)
	}
	if got := byRoot[other]; !reflect.DeepEqual(got, []string{"other"}) {
		t.Errorf("names bound to %s = %v, want other", other, got)
	}
}

// Instances, distinct repositories and unreadable state are counted once per
// root, and every name bound to the root reports the same counts.
func TestWorkspaceListCountsEachRootOnce(t *testing.T) {
	root := probeWorkspace(t)
	wsInstance(t, filepath.Join(root, "ws-1"), "app", "lib")
	wsInstance(t, filepath.Join(root, "ws-2"), "app", "tool")
	probeWriteFile(t, filepath.Join(root, "ws-3", workspace.StateDir, workspace.StateFile), "{not json")
	// Neither niwa's own directories nor a plain folder are instances.
	probeWriteFile(t, filepath.Join(root, ".niwa-tombstone-ws-9-abcd", workspace.StateDir, workspace.StateFile), "{}")
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	probeRegistry(t, probeEntry("beta", root)+probeEntry("alpha", root)+probeEntry("gamma", link))

	out, err := runWorkspaceCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	rows := wsList(t, out)
	if len(rows) != 3 {
		t.Fatalf("rows = %v, want one per name", rows)
	}
	for i, want := range []struct{ name, root string }{{"alpha", root}, {"beta", root}, {"gamma", link}} {
		if rows[i]["name"] != want.name || rows[i]["root"] != want.root {
			t.Errorf("row %d = %v, want name %s and root %s", i, rows[i], want.name, want.root)
		}
		if rows[i]["state"] != clidoc.RowOK {
			t.Errorf("row %d state = %v, want ok", i, rows[i]["state"])
		}
		wsCounts(t, rows[i], 3, 3, 1)
	}
}

func TestWorkspaceListCountsASingleInstanceLayout(t *testing.T) {
	root := probeWorkspace(t)
	wsInstance(t, root, "app", "lib")
	probeRegistry(t, probeEntry("solo", root))
	out, err := runWorkspaceCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	rows := wsList(t, out)
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	wsCounts(t, rows[0], 1, 2, 0)
}

// A root with no instances yet prints zero counts rather than leaving them
// out.
func TestWorkspaceListPrintsZeroCounts(t *testing.T) {
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("fresh", root))
	out, err := runWorkspaceCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	rows := wsList(t, out)
	if len(rows) != 1 {
		t.Fatalf("rows = %v", rows)
	}
	wsCounts(t, rows[0], 0, 0, 0)
}

// Stale and unusable roots are rows with their state and no counts, and the
// listing still succeeds.
func TestWorkspaceListReportsEveryRowState(t *testing.T) {
	missing := filepath.Join(canonicalTempDir(t), "gone")
	midRefresh := probeMidRefresh(t)
	empty := canonicalTempDir(t)
	registry := probeEntry("a-missing", missing) +
		probeEntry("b-mid-refresh", midRefresh) +
		probeEntry("c-empty", empty) +
		"[registry.d-relative]\nsource = \"x\"\nroot = \"relative/root\"\n\n"
	want := map[string]string{
		"a-missing":     clidoc.RowRootMissing,
		"b-mid-refresh": clidoc.RowMidRefresh,
		"c-empty":       clidoc.RowNotAWorkspace,
		"d-relative":    clidoc.RowNotAWorkspace,
	}
	if os.Geteuid() != 0 {
		registry += probeEntry("e-unreadable", probeUnreadable(t))
		want["e-unreadable"] = clidoc.RowRootUnreadable
	}
	probeRegistry(t, registry)

	out, err := runWorkspaceCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v (exit %d)", err, wsExitCode(err))
	}
	rows := wsList(t, out)
	if len(rows) != len(want) {
		t.Fatalf("rows = %v, want %d", rows, len(want))
	}
	for _, row := range rows {
		name, _ := row["name"].(string)
		if row["state"] != want[name] {
			t.Errorf("row %s state = %v, want %s", name, row["state"], want[name])
		}
		wsNoCounts(t, row)
	}
}

func TestWorkspaceListWithNoGlobalConfigListsNothing(t *testing.T) {
	probeRegistry(t, "")
	out, err := runWorkspaceCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if want := `{"schema":"niwa.workspace.list/v1","workspaces":[]}` + "\n"; out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
	out, err = runWorkspaceCommand(t, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if out != "No workspaces are registered.\n" {
		t.Fatalf("human output = %q", out)
	}
}

func TestWorkspaceListRefusesAGlobalConfigItCantUse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T)
		reason string
	}{
		{"unreadable", func(t *testing.T) {
			probeRegistry(t, "")
			// A directory where the file should be can't be read.
			if err := os.MkdirAll(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, clidoc.ReasonGlobalConfigUnreadable},
		{"invalid", func(t *testing.T) {
			probeRegistry(t, "[registry.alpha\nroot = ")
		}, clidoc.ReasonGlobalConfigInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			out, err := runWorkspaceCommand(t, "list", "--json")
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != tc.reason || doc.Command != verbWorkspaceList {
				t.Fatalf("reason %q command %q, want %q from %q", doc.Reason, doc.Command, tc.reason, verbWorkspaceList)
			}
			if len(doc.Request) != 0 {
				t.Errorf("request = %v, want empty", doc.Request)
			}
		})
	}
}

func TestWorkspaceListPrintsATable(t *testing.T) {
	root := probeWorkspace(t)
	wsInstance(t, filepath.Join(root, "ws-1"), "app")
	probeRegistry(t, probeEntry("alpha", root)+probeEntry("stale", filepath.Join(canonicalTempDir(t), "gone")))
	out, err := runWorkspaceCommand(t, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "NAME") {
		t.Fatalf("output = %q, want a header and two rows", out)
	}
	if f := strings.Fields(lines[1]); len(f) != 5 || f[0] != "alpha" || f[1] != clidoc.RowOK || f[2] != "1" || f[3] != "1" || f[4] != root {
		t.Errorf("alpha row = %q", lines[1])
	}
	if f := strings.Fields(lines[2]); len(f) != 5 || f[0] != "stale" || f[1] != clidoc.RowRootMissing || f[2] != "-" || f[3] != "-" {
		t.Errorf("stale row = %q", lines[2])
	}
}

// A registered root left mid-refresh, and a folder inside it, are reported
// and left exactly as they were: .niwa.prev stays, nothing is created and no
// lock file appears.
func TestWorkspaceCommandsLeaveAMidRefreshRootAlone(t *testing.T) {
	root := probeMidRefresh(t)
	inside := filepath.Join(root, "ws-1", "app")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	probeRegistry(t, probeEntry("alpha", root))
	before := probeTree(t, root)

	out, err := runWorkspaceCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if rows := wsList(t, out); len(rows) != 1 || rows[0]["state"] != clidoc.RowMidRefresh {
		t.Fatalf("rows = %v", rows)
	}
	for _, folder := range []string{root, inside} {
		out, err := runWorkspaceCommand(t, "check", "--json", folder)
		if wsExitCode(err) != 1 {
			t.Fatalf("check %s: exit %d (%v), want 1", folder, wsExitCode(err), err)
		}
		if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonMidRefresh {
			t.Fatalf("check %s: reason %q, want mid-refresh", folder, doc.Reason)
		}
	}
	if after := probeTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("the tree changed:\nbefore %v\nafter  %v", before, after)
	}
	if _, err := os.Stat(filepath.Join(root, config.ConfigDir+config.PrevSuffix, config.ConfigFile)); err != nil {
		t.Fatalf(".niwa.prev is gone: %v", err)
	}
}

// Each refusal of the folder check, one per word, in the order the check
// tries them.
func TestWorkspaceCheckRefusals(t *testing.T) {
	probeRegistry(t, "")
	for _, tc := range []struct {
		name   string
		folder func(t *testing.T) string
		reason string
	}{
		{"absent", func(t *testing.T) string { return filepath.Join(canonicalTempDir(t), "gone") }, clidoc.ReasonFolderMissing},
		{"a file", func(t *testing.T) string {
			p := filepath.Join(canonicalTempDir(t), "file")
			probeWriteFile(t, p, "x")
			return p
		}, clidoc.ReasonFolderMissing},
		{"mid refresh", probeMidRefresh, clidoc.ReasonMidRefresh},
		{"outside any workspace", func(t *testing.T) string { return canonicalTempDir(t) }, clidoc.ReasonNotInWorkspace},
		{"broken toml", func(t *testing.T) string {
			return wsConfig(t, "[workspace\nname = ")
		}, clidoc.ReasonConfigSyntax},
		{"duplicate key", func(t *testing.T) string {
			return wsConfig(t, "[workspace]\nname = \"ws\"\nname = \"again\"\n")
		}, clidoc.ReasonConfigSyntax},
		{"provider without a kind", func(t *testing.T) string {
			return wsConfig(t, "[workspace]\nname = \"ws\"\n\n[vault.providers.team]\nproject = \"p\"\n")
		}, clidoc.ReasonConfigInvalid},
		// Well-formed TOML whose decode into niwa's types fails: its error
		// reads "parsing config", so matching on text would call it syntax.
		{"wrong type", func(t *testing.T) string {
			return wsConfig(t, "[workspace]\nname = 5\n")
		}, clidoc.ReasonConfigInvalid},
		{"a name that is a secret reference", func(t *testing.T) string {
			return wsConfig(t, "[workspace]\nname = \"vault://team/name\"\n")
		}, clidoc.ReasonConfigInvalid},
		{"nested past the limit", func(t *testing.T) string {
			return wsConfig(t, "a = "+strings.Repeat("[", 64)+strings.Repeat("]", 64)+"\n[workspace]\nname = \"ws\"\n")
		}, clidoc.ReasonConfigInvalid},
		{"larger than the limit", func(t *testing.T) string {
			return wsConfig(t, "[workspace]\nname = \"ws\"\n#"+strings.Repeat("x", 16<<20))
		}, clidoc.ReasonConfigInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := tc.folder(t)
			out, err := runWorkspaceCommand(t, "check", "--json", folder)
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != tc.reason {
				t.Fatalf("reason = %q (%s), want %q", doc.Reason, doc.Detail, tc.reason)
			}
			if doc.Command != verbWorkspaceCheck {
				t.Errorf("command = %q", doc.Command)
			}
			if !reflect.DeepEqual(doc.Request, map[string]string{"folder": folder}) {
				t.Errorf("request = %v, want the folder", doc.Request)
			}
			if strings.Contains(out, `"root"`) {
				t.Errorf("a %s refusal carries a root: %s", tc.reason, out)
			}
		})
	}
}

func TestWorkspaceCheckRefusesAConfigItCantRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits don't bind root")
	}
	probeRegistry(t, "")
	root := probeWorkspace(t)
	path := filepath.Join(root, config.ConfigDir, config.ConfigFile)
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	out, err := runWorkspaceCommand(t, "check", "--json", root)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonConfigUnreadable {
		t.Fatalf("reason = %q, want config-unreadable", doc.Reason)
	}
}

// A folder inside a workspace names the enclosing root; one outside any
// workspace doesn't.
func TestWorkspaceCheckNamesTheEnclosingRoot(t *testing.T) {
	probeRegistry(t, "")
	root := probeWorkspace(t)
	wsInstance(t, filepath.Join(root, "ws-1"), "app")
	for _, folder := range []string{
		filepath.Join(root, "ws-1"),
		filepath.Join(root, "ws-1", "app", "src"),
		filepath.Join(root, config.ConfigDir),
	} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := runWorkspaceCommand(t, "check", "--json", folder)
		if wsExitCode(err) != 1 {
			t.Fatalf("check %s: exit %d (%v), want 1", folder, wsExitCode(err), err)
		}
		doc := decodeRefusal(t, []byte(out))
		if doc.Reason != clidoc.ReasonNotWorkspaceRoot || doc.Root != root {
			t.Errorf("check %s: reason %q root %q, want not-workspace-root naming %s", folder, doc.Reason, doc.Root, root)
		}
	}

	out, err := runWorkspaceCommand(t, "check", "--json", canonicalTempDir(t))
	if wsExitCode(err) != 1 {
		t.Fatalf("exit %d (%v), want 1", wsExitCode(err), err)
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonNotInWorkspace || doc.Root != "" {
		t.Fatalf("reason %q root %q, want not-in-workspace with no root", doc.Reason, doc.Root)
	}
}

// decodeCheck decodes a niwa.workspace.check/v1 document.
func decodeCheck(t *testing.T, out string) (workspaceCheckDoc, map[string]any) {
	t.Helper()
	if !strings.HasPrefix(out, `{"schema":"`+clidoc.KindWorkspaceCheck+`"`) {
		t.Fatalf("the document doesn't start with its schema: %s", out)
	}
	var doc workspaceCheckDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return doc, raw
}

func TestWorkspaceCheckSucceeds(t *testing.T) {
	root := wsConfig(t, "[workspace]\nname = \"ws\"\nnot_a_key = 1\n")
	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	other := probeWorkspace(t)
	probeRegistry(t, probeEntry("beta", root)+probeEntry("alpha", link)+probeEntry("other", other))

	out, err := runWorkspaceCommand(t, "check", "--json", link)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	doc, _ := decodeCheck(t, out)
	if doc.Folder != link || doc.Root != root {
		t.Errorf("folder %q root %q, want %q and %q", doc.Folder, doc.Root, link, root)
	}
	if doc.Names == nil || !reflect.DeepEqual(*doc.Names, []string{"alpha", "beta"}) {
		t.Errorf("names = %v, want alpha and beta", doc.Names)
	}
	if len(doc.Warnings) != 1 || !strings.Contains(doc.Warnings[0], "not_a_key") {
		t.Errorf("warnings = %v, want the parser's unknown-field warning", doc.Warnings)
	}

	human, err := runWorkspaceCommand(t, "check", root)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(human, root+" is a workspace root") || !strings.Contains(human, "alpha, beta") || !strings.Contains(human, "warning: ") {
		t.Errorf("human output = %q", human)
	}
}

// An unregistered root prints an empty list of names and no warnings.
func TestWorkspaceCheckOfAnUnregisteredRoot(t *testing.T) {
	probeRegistry(t, "")
	root := probeWorkspace(t)
	out, err := runWorkspaceCommand(t, "check", "--json", root)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(out, `"names":[]`) || !strings.Contains(out, `"warnings":[]`) {
		t.Fatalf("output = %s, want empty names and warnings", out)
	}
}

// A global config that can't be read leaves names out and says why, and the
// check still succeeds.
func TestWorkspaceCheckWithAGlobalConfigItCantRead(t *testing.T) {
	for _, body := range []string{"", "[registry.alpha\nroot = "} {
		probeRegistry(t, body)
		if body == "" {
			if err := os.MkdirAll(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		root := probeWorkspace(t)
		out, err := runWorkspaceCommand(t, "check", "--json", root)
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		doc, raw := decodeCheck(t, out)
		if _, ok := raw["names"]; ok {
			t.Errorf("names printed with an unusable global config: %s", out)
		}
		if len(doc.Warnings) != 1 || !strings.HasPrefix(doc.Warnings[0], "registry names left out: ") {
			t.Errorf("warnings = %v, want one saying why the names are missing", doc.Warnings)
		}
	}
}

// The check runs offline: references to a secret provider and an overlay
// scope that nothing can reach are validated for shape only. No program can
// be found on PATH, so a check that tried to resolve them would fail.
func TestWorkspaceCheckRunsOffline(t *testing.T) {
	probeRegistry(t, "")
	t.Setenv("PATH", canonicalTempDir(t))
	t.Setenv("HOME", canonicalTempDir(t))
	root := wsConfig(t, `[workspace]
name = "ws"
vault_scope = "nowhere"

[vault.providers.team]
kind = "infisical"
project = "unreachable"

[claude.settings]
custom = "vault://team/GITHUB_TOKEN"
`)
	before := probeTree(t, root)
	out, err := runWorkspaceCommand(t, "check", "--json", root)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if doc, _ := decodeCheck(t, out); doc.Root != root {
		t.Fatalf("root = %q, want %q", doc.Root, root)
	}
	if after := probeTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("the check changed the tree:\nbefore %v\nafter  %v", before, after)
	}
}

// The check validates with config.ParseFrom alone: it never calls Discover or
// Load, which can restore a refresh or wait on the snapshot lock, nor
// ClassifyCwd, which calls Discover, and it imports nothing that resolves
// secrets. The probe has one definition.
func TestWorkspaceCommandsOnlyLook(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "workspace_cmd.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range file.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); strings.Contains(path, "vault") {
			t.Errorf("workspace_cmd.go imports %s", path)
		}
	}
	forbidden := []string{
		"config.Discover",
		"config.Load",
		"workspace.ClassifyCwd",
		"workspace.DiscoverInstance",
	}
	called := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			if pkg, ok := fn.X.(*ast.Ident); ok {
				called[pkg.Name+"."+fn.Sel.Name] = true
			}
		case *ast.Ident:
			called[fn.Name] = true
		}
		return true
	})
	for _, name := range forbidden {
		if called[name] {
			t.Errorf("workspace_cmd.go calls %s", name)
		}
	}
	for _, name := range []string{"config.ParseFrom", "sessionlist.ProbeWorkspaceRoot", "enginebase.GroupRegistryRoots", "workspace.CanonicalPath"} {
		if !called[name] {
			t.Errorf("workspace_cmd.go doesn't call %s", name)
		}
	}

	defs := 0
	for _, file := range commandSources(t) {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		defs += strings.Count(strings.ToLower(string(src)), "func probeworkspaceroot(")
	}
	if defs != 1 {
		t.Errorf("ProbeWorkspaceRoot has %d definitions, want 1", defs)
	}
}

// A wrong command line exits 2 on both subcommands, with a usage refusal
// under --json.
func TestWorkspaceCommandsUsage(t *testing.T) {
	probeRegistry(t, "")
	for _, args := range [][]string{
		{"check", "--json"},
		{"check", "--json", ""},
		{"check", "--json", "--", "-x"},
		{"check", "--json", "a", "b"},
		{"check", "--json", "-x"},
		{"check", "--json", "--bogus", "a"},
		{"list", "--json", "extra"},
		{"list", "--json", "--bogus"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, err := runWorkspaceCommand(t, args...)
			if wsExitCode(err) != 2 {
				t.Fatalf("exit = %d (%v), want 2", wsExitCode(err), err)
			}
			var ur *usageRefusal
			if !errors.As(err, &ur) {
				t.Errorf("error = %T, want a usageRefusal", err)
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonUsage {
				t.Errorf("reason = %q, want usage", doc.Reason)
			}
		})
	}

	// Without --json nothing reaches standard output.
	out, err := runWorkspaceCommand(t, "check")
	if wsExitCode(err) != 2 || out != "" {
		t.Fatalf("exit %d, output %q", wsExitCode(err), out)
	}
	if !strings.HasPrefix(err.Error(), "niwa: error: ") {
		t.Errorf("human line = %q", err.Error())
	}
}
