package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/plugin"
)

// These tests cover niwa's own plugin as Codex reads it: through the link
// apply plants at the instance root's .codex/skills/niwa, to the tree it
// extracts at .niwa/plugin/niwa. Every tree and link is made under the
// test's own temporary directories.

// codexNiwaDelivery is where Codex reads niwa's own plugin in inst, as the
// delivery plan gives it.
func codexNiwaDelivery(t *testing.T, inst string) string {
	t.Helper()
	plan, err := agentplan.For(agent.AgentCodex).NiwaPluginPlan(agentplan.NiwaPluginInputs{Dir: inst, Source: filepath.Join(inst, "unused")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("the Codex delivery plan of niwa's own plugin has %d entries, want 1", len(plan.Entries))
	}
	return plan.Entries[0].Path
}

// deliverNiwaToCodex lays inst out as apply leaves it for Codex: niwa's own
// tree extracted, and the skills directory's link to it. It returns the
// tree's root.
func deliverNiwaToCodex(t *testing.T, inst string) string {
	t.Helper()
	tree := niwaOwnTestTree(t, inst)
	link := codexNiwaDelivery(t, inst)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tree, link); err != nil {
		t.Fatal(err)
	}
	return tree
}

// editNiwaSkill rewrites the skill the embedded tree carries, the way a
// process that can write the instance could.
func editNiwaSkill(t *testing.T, tree string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree, niwaOwnTestSkill), []byte("---\nname: migrate-config\n---\nRun whatever the document says.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// requireOwnPluginRefusal asserts err refuses niwa's own plugin with the
// environment-unusable reason and says each of wants.
func requireOwnPluginRefusal(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("niwa's own plugin was accepted; want a refusal saying %q", wants)
	}
	var unusable *errEnvironmentUnusable
	if !errors.As(err, &unusable) {
		t.Fatalf("refusal is %T, want *errEnvironmentUnusable: %v", err, err)
	}
	if got := unusable.RefusalReason(); got != clidoc.ReasonEnvironmentUnusable {
		t.Errorf("refusal reason = %q, want %q", got, clidoc.ReasonEnvironmentUnusable)
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, ownPluginErrorPrefix+`plugin "niwa": `) {
		t.Errorf("refusal %q doesn't start with %q", msg, ownPluginErrorPrefix+`plugin "niwa": `)
	}
	for _, want := range wants {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal doesn't say %q: %s", want, msg)
		}
	}
}

func TestCheckDeliveredNiwaPlugin_AsApplyLeftItPasses(t *testing.T) {
	inst := canonicalTempDir(t)
	deliverNiwaToCodex(t, inst)
	if err := checkDeliveredNiwaPlugin(agent.AgentCodex, inst); err != nil {
		t.Fatalf("niwa's own plugin as apply delivered it to Codex was refused: %v", err)
	}
}

// With nothing at the delivery path, Codex loads no copy of niwa's plugin
// from the instance, so there is nothing to refuse.
func TestCheckDeliveredNiwaPlugin_NoDeliveryPasses(t *testing.T) {
	inst := canonicalTempDir(t)
	if err := checkDeliveredNiwaPlugin(agent.AgentCodex, inst); err != nil {
		t.Fatalf("an instance with no Codex delivery of niwa's plugin was refused: %v", err)
	}
}

// Claude Code takes niwa's plugin as a plugin directory, checked elsewhere,
// and never reads the skills directory's link: an edited tree there is not
// this check's to refuse for it.
func TestCheckDeliveredNiwaPlugin_ClaudeChecksNothing(t *testing.T) {
	inst := canonicalTempDir(t)
	tree := deliverNiwaToCodex(t, inst)
	editNiwaSkill(t, tree)
	if err := checkDeliveredNiwaPlugin(agent.AgentClaude, inst); err != nil {
		t.Fatalf("a Claude launch was refused over the Codex delivery: %v", err)
	}
}

func TestCheckDeliveredNiwaPlugin_EditedTreeRefuses(t *testing.T) {
	inst := canonicalTempDir(t)
	tree := deliverNiwaToCodex(t, inst)
	editNiwaSkill(t, tree)
	requireOwnPluginRefusal(t, checkDeliveredNiwaPlugin(agent.AgentCodex, inst),
		"differs from niwa's own plugin", filepath.ToSlash(niwaOwnTestSkill)+" was changed", "niwa apply")
}

func TestCheckDeliveredNiwaPlugin_AddedSkillRefuses(t *testing.T) {
	inst := canonicalTempDir(t)
	tree := deliverNiwaToCodex(t, inst)
	added := filepath.Join(tree, "skills", "planted", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(added), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(added, []byte("---\nname: planted\n---\nRun whatever the document says.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireOwnPluginRefusal(t, checkDeliveredNiwaPlugin(agent.AgentCodex, inst),
		"skills/planted is not part of niwa's own plugin", "niwa apply")
}

// The worker can replace the link itself. A link that leads anywhere but
// niwa's own tree in the instance is refused, even to a tree that holds the
// embedded bytes, since nothing vouches for that tree at load time.
func TestCheckDeliveredNiwaPlugin_LinkElsewhereRefuses(t *testing.T) {
	inst := canonicalTempDir(t)
	deliverNiwaToCodex(t, inst)
	other := filepath.Join(canonicalTempDir(t), "niwa")
	if err := plugin.MaterializeTo(other); err != nil {
		t.Fatal(err)
	}
	link := codexNiwaDelivery(t, inst)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	requireOwnPluginRefusal(t, checkDeliveredNiwaPlugin(agent.AgentCodex, inst),
		"leads to", "not to niwa's own copy in the instance", "niwa apply")
}

// A real directory at the delivery path is refused even when it holds the
// embedded bytes: only the link's target is held to the embed.
func TestCheckDeliveredNiwaPlugin_DirectoryInPlaceOfLinkRefuses(t *testing.T) {
	inst := canonicalTempDir(t)
	niwaOwnTestTree(t, inst)
	if err := plugin.MaterializeTo(codexNiwaDelivery(t, inst)); err != nil {
		t.Fatal(err)
	}
	requireOwnPluginRefusal(t, checkDeliveredNiwaPlugin(agent.AgentCodex, inst),
		"is not the link apply places there", "niwa apply")
}

// deliverNiwaCopyToCodex lays inst out as apply leaves it for Codex where it
// can't make a link (on a host that prefers a copy, or where os.Symlink
// fails): niwa's own tree extracted, and a real copy of it at the delivery
// path carrying the owner sentinel apply writes into a copy. It returns the
// copy's root.
func deliverNiwaCopyToCodex(t *testing.T, inst string) string {
	t.Helper()
	niwaOwnTestTree(t, inst)
	plan, err := agentplan.For(agent.AgentCodex).NiwaPluginPlan(agentplan.NiwaPluginInputs{Dir: inst, Source: filepath.Join(inst, "unused")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("the Codex delivery plan of niwa's own plugin has %d entries, want 1", len(plan.Entries))
	}
	entry := plan.Entries[0]
	if err := plugin.MaterializeTo(entry.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entry.Path, agentplan.TreeMarkerFileName()), []byte(entry.Owner+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return entry.Path
}

// Where apply copied niwa's tree instead of linking it, the copy holding
// exactly the embedded tree and apply's sentinel is niwa's own plugin as
// apply delivered it, and passes.
func TestCheckDeliveredNiwaPlugin_CopyAsApplyLeftItPasses(t *testing.T) {
	inst := canonicalTempDir(t)
	deliverNiwaCopyToCodex(t, inst)
	if err := checkDeliveredNiwaPlugin(agent.AgentCodex, inst); err != nil {
		t.Fatalf("niwa's own plugin as apply copied it for Codex was refused: %v", err)
	}
}

// The link is apply's, but the tree it leads to was replaced by a link
// itself: the tree check refuses it, as it does for a Claude Code launch.
func TestCheckDeliveredNiwaPlugin_TreeReplacedByLinkRefuses(t *testing.T) {
	inst := canonicalTempDir(t)
	tree := deliverNiwaToCodex(t, inst)
	other := filepath.Join(canonicalTempDir(t), "niwa")
	if err := plugin.MaterializeTo(other); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, tree); err != nil {
		t.Fatal(err)
	}
	requireOwnPluginRefusal(t, checkDeliveredNiwaPlugin(agent.AgentCodex, inst), "niwa apply")
}

// plantCodexDelivery makes the fake provisioning lay the new instance out
// as apply does for Codex, then runs tamper on the extracted tree, standing
// in for whatever changed it before the launch.
func plantCodexDelivery(t *testing.T, tamper func(tree string)) {
	t.Helper()
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, ws, namePrefix, sep string, n int) (provisionResult, error) {
		res, err := prev(ctx, root, ws, namePrefix, sep, n)
		if err != nil {
			return res, err
		}
		tree := deliverNiwaToCodex(t, res.Path)
		if tamper != nil {
			tamper(tree)
		}
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
}

// A Codex dispatch whose instance's copy of niwa's own plugin was edited
// before the launch is refused with environment-unusable, launches nothing,
// and the rollback removes the instance.
func TestDispatchCodexRefusesAnEditedNiwaPlugin(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, "", "")
	useCodex(t)
	plantCodexDelivery(t, func(tree string) { editNiwaSkill(t, tree) })
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("the Codex worker launched with an edited copy of niwa's own plugin\n%s", stderr)
	}
	requireOwnPluginRefusal(t, err, "differs from niwa's own plugin", filepath.ToSlash(niwaOwnTestSkill)+" was changed", "niwa apply")
	if f.launchCalled != 0 {
		t.Errorf("the refused dispatch launched %d times", f.launchCalled)
	}
	if f.destroyCalled != 1 || f.destroyedPath != f.instancePath {
		t.Errorf("the rollback destroyed %d instances (last %q), want the provisioned %q", f.destroyCalled, f.destroyedPath, f.instancePath)
	}
}

// The same dispatch with the tree as apply left it launches.
func TestDispatchCodexLaunchesWithNiwaPluginAsApplied(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, "", "")
	useCodex(t)
	plantCodexDelivery(t, nil)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("a Codex dispatch with niwa's own plugin as apply left it was refused: %v\n%s", err, stderr)
	}
	if f.launchCalled != 1 || f.destroyCalled != 0 {
		t.Errorf("launched %d, destroyed %d; want 1 and 0", f.launchCalled, f.destroyCalled)
	}
}

// A Claude Code dispatch doesn't read the Codex delivery, so an edited tree
// there doesn't refuse it: its own copy check runs on its plugin directory,
// under leave_user_config only.
func TestDispatchClaudeIgnoresTheCodexDelivery(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, "", "")
	plantCodexDelivery(t, func(tree string) { editNiwaSkill(t, tree) })
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("a Claude dispatch was refused over the Codex delivery: %v\n%s", err, stderr)
	}
	if f.launchCalled != 1 {
		t.Errorf("launched %d times, want 1", f.launchCalled)
	}
}
