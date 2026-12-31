package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	protectMaker = "e1e1e1e1-0000-4000-8000-000000000001"
	protectOther = "e2e2e2e2-0000-4000-8000-000000000002"
)

func agentPlace(session string) attribution.Attribution {
	return attribution.Attribution{Kind: attribution.Agent, Session: session, Evidence: callerplace.EvidenceCallerKey}
}

// protectFixture is a workspace in a home of the test's own, with the instances
// ws+a and ws+b, each with a creation time of its own.
func protectFixture(t *testing.T) (home, root string) {
	t.Helper()
	home = lockTestHome(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	root = destroyTestSetup(t, []string{"ws+a", "ws+b"})
	createdApart(t, root, "ws+a", "ws+b")
	chdirTo(t, root)
	prevWait, prevPoll := provision.LockWait, provision.LockPoll
	provision.LockWait, provision.LockPoll = 20*time.Millisecond, time.Millisecond
	t.Cleanup(func() { provision.LockWait, provision.LockPoll = prevWait, prevPoll })
	return home, root
}

// createdApart gives each named instance a creation time of its own.
func createdApart(t *testing.T, root string, names ...string) {
	t.Helper()
	for i, name := range names {
		dir := filepath.Join(root, name)
		st, err := workspace.LoadState(dir)
		if err != nil {
			t.Fatal(err)
		}
		st.Created = time.Date(2030, 1, 1, i, 0, 0, 0, time.UTC)
		if err := workspace.SaveState(dir, st); err != nil {
			t.Fatal(err)
		}
	}
}

// protectAs runs niwa protect or niwa unprotect with args as place.
func protectAs(t *testing.T, place attribution.Attribution, args ...string) (string, error) {
	t.Helper()
	return protectPlacedBy(t, func(string) attribution.Attribution { return place }, args...)
}

// protectPlacedBy is protectAs for a caller that placer places.
func protectPlacedBy(t *testing.T, placer func(root string) attribution.Attribution, args ...string) (string, error) {
	t.Helper()
	prev := protectPlace
	protectPlace = placer
	defer func() { protectPlace = prev }()
	cmd := newProtectCmd()
	if args[0] == "unprotect" {
		cmd = newUnprotectCmd()
	}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args[1:])
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	return out.String(), err
}

func mustProtect(t *testing.T, place attribution.Attribution, name string) {
	t.Helper()
	if out, err := protectAs(t, place, "protect", name, "--reason", "only copy"); err != nil {
		t.Fatalf("protect %s: %v\n%s", name, err, out)
	}
}

func protectedNames(root string) []string {
	names := []string{}
	for _, e := range workspace.ReadProtected(root).Entries {
		names = append(names, e.Instance)
	}
	return names
}

func TestProtect_AddsAnEntryAndKeepsTheFirst(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, suitePerson, "ws+a")
	out, err := protectAs(t, agentPlace(protectMaker), "protect", "ws+a", "--reason", "another")
	if err != nil || !strings.Contains(out, "was protected already: a person") {
		t.Errorf("second protect: %v, %q", err, out)
	}
	l := workspace.ReadProtected(root)
	if len(l.Entries) != 1 || l.Entries[0].Reason != "only copy" || !l.Entries[0].By.IsPerson() {
		t.Errorf("entries = %+v", l.Entries)
	}
	if l.Entries[0].Created.IsZero() || l.Entries[0].Name != "ws+a" {
		t.Errorf("the entry doesn't hold the state's facts: %+v", l.Entries[0])
	}
}

func TestProtect_RefusesWithoutWritingAList(t *testing.T) {
	_, root := protectFixture(t)
	for _, args := range [][]string{
		{"protect", "ws+c", "--reason", "x"},
		{"protect", "ws+a"},
		{"protect", "ws+a", "--reason", ""},
		{"protect", "ws+a", "--reason", "two\nlines"},
		{"protect", "--reason", "x"},
		{"protect", "ws+a", "--take-over", "x"},
	} {
		if out, err := protectAs(t, suitePerson, args...); err == nil {
			t.Errorf("%q succeeded: %s", args, out)
		}
	}
	if s := workspace.ReadProtected(root).State(nil); s != protect.StateNone {
		t.Errorf("the list is %q after refusals only", s)
	}
}

// An instance whose lock another command holds, or whose removal has begun, is
// never reported as protected.
func TestProtect_FailsWhileTheInstanceIsRemoved(t *testing.T) {
	home, root := protectFixture(t)
	a, b := filepath.Join(root, "ws+a"), filepath.Join(root, "ws+b")
	holdRealInstanceLock(t, home, a, "destroy")
	st, err := workspace.LoadState(b)
	if err != nil {
		t.Fatal(err)
	}
	st.Lifecycle = workspace.LifecycleRemoving
	if err := workspace.SaveState(b, st); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ws+a", "ws+b"} {
		out, err := protectAs(t, suitePerson, "protect", name, "--reason", "x")
		if err == nil || !strings.Contains(err.Error(), name+" is NOT protected") {
			t.Errorf("%s: %v, %q", name, err, out)
		}
		if name == "ws+a" && err != nil && !strings.Contains(err.Error(), "run the same command again") {
			t.Errorf("a busy instance's refusal doesn't say to try again: %v", err)
		}
	}
	if got := protectedNames(root); len(got) != 0 {
		t.Errorf("entries = %v", got)
	}
}

// A second protect that fails doesn't call an instance unprotected that an
// earlier entry protects.
func TestProtect_FailsOnAnInstanceThatHasAnEntry(t *testing.T) {
	home, root := protectFixture(t)
	mustProtect(t, suitePerson, "ws+a")
	holdRealInstanceLock(t, home, filepath.Join(root, "ws+a"), "destroy")
	_, err := protectAs(t, agentPlace(protectMaker), "protect", "ws+a", "--reason", "another")
	if err == nil || strings.Contains(err.Error(), "NOT protected") || !strings.Contains(err.Error(), "no entry was added; ws+a was protected already: a person") {
		t.Errorf("err = %v", err)
	}
}

func damageState(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, workspace.StateDir, workspace.StateFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProtect_AnInstanceWithAnUnreadableState(t *testing.T) {
	_, root := protectFixture(t)
	damageState(t, filepath.Join(root, "ws+a"))
	mustProtect(t, suitePerson, "ws+a")
	if got := protectedNames(root); len(got) != 1 || got[0] != "ws+a" {
		t.Errorf("entries = %v", got)
	}
}

// Renamed, and with a state niwa can't read, a protected instance shares nothing
// with its entry any more. It stays, and niwa list says that niwa can't tell.
func TestProtect_RenamedFolderWithAnUnreadableState(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, suitePerson, "ws+a")
	renamed := filepath.Join(root, "ws+renamed")
	if err := os.Rename(filepath.Join(root, "ws+a"), renamed); err != nil {
		t.Fatal(err)
	}
	damageState(t, renamed)
	if err := workspace.CheckProtected(root, renamed); !errors.Is(err, protect.ErrProtected) {
		t.Errorf("the renamed instance: %v", err)
	}
	if err := workspace.CheckProtected(root, filepath.Join(root, "ws+b")); err != nil {
		t.Errorf("another instance is kept: %v", err)
	}
	if out := runListAs(t, false, false); !strings.Contains(out, "protected: niwa can't tell, so it keeps the instance: its own state can't be read") {
		t.Errorf("list doesn't say so: %s", out)
	}
	var records []struct {
		Path      string `json:"path"`
		Protected *bool  `json:"protected"`
	}
	if err := json.Unmarshal([]byte(runListAs(t, true, false)), &records); err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if unsure := filepath.Base(r.Path) == "ws+renamed"; unsure != (r.Protected == nil) {
			t.Errorf("%s: protected = %v", r.Path, r.Protected)
		}
	}
	if len(records) != 2 {
		t.Errorf("records = %+v", records)
	}
}

func TestProtect_WrongArgumentsExitTwo(t *testing.T) {
	protectFixture(t)
	for _, args := range [][]string{
		{"protect", "--reason", "x"},
		{"protect", "ws+a", "ws+b", "--reason", "x"},
		{"unprotect", "--reason", "x"},
		{"unprotect", "ws+a", "ws+b", "--reason", "x"},
	} {
		_, err := protectAs(t, suitePerson, args...)
		var exit *exitCodeError
		if !errors.As(err, &exit) || exit.code != 2 {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestUnprotect_WhoMay(t *testing.T) {
	unknown := attribution.Attribution{Kind: attribution.Unknown, Evidence: "no terminal"}
	unnamed := attribution.Attribution{Kind: attribution.Agent, Evidence: "an ancestor"}
	for _, tc := range []struct {
		name         string
		maker, taker attribution.Attribution
		reason       string
	}{
		{"a person takes off a person's", suitePerson, suitePerson, ""},
		{"a person takes off a session's", agentPlace(protectMaker), suitePerson, ""},
		{"a session takes off its own, with no record of the instance", agentPlace(protectMaker), agentPlace(protectMaker), ""},
		{"another session doesn't", agentPlace(protectMaker), agentPlace(protectOther), clidoc.ReasonNotDispatched},
		{"a session doesn't take off a person's", suitePerson, agentPlace(protectMaker), clidoc.ReasonProtected},
		{"nor one niwa couldn't identify", unknown, agentPlace(protectMaker), clidoc.ReasonProtected},
		{"a caller niwa can't place doesn't", agentPlace(protectMaker), unknown, clidoc.ReasonCallerUnplaced},
		{"nor an agent without a session", unnamed, unnamed, clidoc.ReasonUnboundSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, root := protectFixture(t)
			mustProtect(t, tc.maker, "ws+a")
			mustProtect(t, suitePerson, "ws+b")
			out, err := protectAs(t, tc.taker, "unprotect", "ws+a", "--reason", "done")
			left := protectedNames(root)
			if tc.reason == "" {
				if err != nil || len(left) != 1 || left[0] != "ws+b" {
					t.Errorf("err = %v, left %v, %q", err, left, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("taken off: %q", out)
			}
			if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(tc.reason) {
				t.Errorf("reason %q, want %q: %v", got, tc.reason, err)
			}
			if len(left) != 2 {
				t.Errorf("left %v", left)
			}
			// Whoever may take it off has to be found by the message.
			if tc.reason == clidoc.ReasonNotDispatched && !strings.Contains(err.Error(), "The entry for ws+a was made by the agent session "+protectMaker+", ") {
				t.Errorf("the refusal doesn't name the maker: %v", err)
			}
		})
	}
}

// A session in whose dispatch subtree the instance is may take off another
// session's entry, and a manager beside it may not.
func TestUnprotect_DispatchSubtree(t *testing.T) {
	lockTestHome(t)
	root, _ := destroyCallerFixture(t)
	// The fixture writes one creation time for all, which would make them one
	// instance to the list.
	createdApart(t, root, destroyOwnInst, destroySibInst, destroyReapInst, destroyBareInst)
	mustProtect(t, agentPlace(protectMaker), destroyOwnInst)
	mustProtect(t, agentPlace(protectMaker), destroySibInst)
	if out, err := protectAs(t, destroyManagerA, "unprotect", destroyOwnInst, "--reason", "done"); err != nil {
		t.Errorf("own worker: %v, %q", err, out)
	}
	_, err := protectAs(t, destroyManagerA, "unprotect", destroySibInst, "--reason", "done")
	if err == nil {
		t.Fatal("a sibling's worker was unprotected")
	}
	if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(clidoc.ReasonSessionContext) {
		t.Errorf("reason %q: %v", got, err)
	}
	if got := protectedNames(root); len(got) != 1 || got[0] != destroySibInst {
		t.Errorf("entries = %v", got)
	}
}

// An entry can stand for several instances, here through a creation time they
// share. A session needs the right to all of them, not only to the one it names.
func TestUnprotect_AnEntryForSeveralInstances(t *testing.T) {
	lockTestHome(t)
	root, _ := destroyCallerFixture(t)
	mustProtect(t, agentPlace(protectMaker), destroyOwnInst)
	if err := workspace.CheckProtected(root, filepath.Join(root, destroySibInst)); err == nil {
		t.Fatal("the entry stands for one instance only")
	}
	if out, err := protectAs(t, destroyManagerA, "unprotect", destroyOwnInst, "--reason", "done"); err == nil {
		t.Errorf("taken off: %q", out)
	}
	if got := protectedNames(root); len(got) != 1 {
		t.Errorf("entries = %v", got)
	}
}

// With an entry of its own and one of another session, a session takes off its
// own and is told that the instance stays protected.
func TestUnprotect_LeavesAnotherSessionsEntry(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, agentPlace(protectMaker), "ws+a")
	mustProtect(t, agentPlace(protectOther), "ws+a")
	out, err := protectAs(t, agentPlace(protectMaker), "unprotect", "ws+a", "--reason", "done")
	if err == nil || !strings.Contains(err.Error(), "ws+a is still protected by another entry: the agent session "+protectOther) {
		t.Errorf("err = %v", err)
	}
	if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(clidoc.ReasonProtected) {
		t.Errorf("reason %q", got)
	}
	if !strings.Contains(out, "took ws+a off the list of protected instances: the agent session "+protectMaker) {
		t.Errorf("the output doesn't name what came off: %q", out)
	}
	if l := workspace.ReadProtected(root).Entries; len(l) != 1 || l[0].By.Session != protectOther {
		t.Errorf("entries = %+v", l)
	}
}

// A caller is placed by what niwa finds, not only by what a test hands in: a
// manager by its caller key, and an agent without one as no session at all.
func TestUnprotect_PlacesItsCaller(t *testing.T) {
	lockTestHome(t)
	root, _ := destroyCallerFixture(t)
	place := func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
	if out, err := protectPlacedBy(t, place, "protect", destroySibInst, "--reason", "only copy"); err != nil {
		t.Fatalf("%v, %q", err, out)
	}
	if l := workspace.ReadProtected(root).Entries; len(l) != 1 || l[0].By.Session != lineageManagerB {
		t.Fatalf("entries = %+v", l)
	}

	os.Unsetenv(config.CallerKeyEnv)
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "ancestor 4211 is claude"}
	}))
	_, err := protectPlacedBy(t, place, "unprotect", destroySibInst, "--reason", "done")
	if got, _ := refusalReasonAndDetail(err); err == nil || got != clidoc.ReasonWord(clidoc.ReasonUnboundSession) {
		t.Errorf("without its key: reason %q, %v", got, err)
	}

	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
	if out, err := protectPlacedBy(t, place, "unprotect", destroySibInst, "--reason", "done"); err != nil {
		t.Errorf("%v, %q", err, out)
	}
}

// A caller above whom a process ended while niwa read it can't be placed: its
// entry has an unknown owner, and it takes no entry off. A person niwa read
// completely takes that one off.
func TestUnprotect_AnEntryWithAnUnknownOwner(t *testing.T) {
	_, root := protectFixture(t)
	withoutAgentVariables(t)
	t.Cleanup(callerplace.StubTerminal(true))
	place := func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	walk := callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "process 4211's environment couldn't be read"}
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return walk }))

	if out, err := protectPlacedBy(t, place, "protect", "ws+a", "--reason", "only copy"); err != nil {
		t.Fatalf("%v, %q", err, out)
	}
	if l := workspace.ReadProtected(root).Entries; len(l) != 1 || l[0].By.Kind != attribution.Unknown || l[0].By.Evidence != walk.Detail {
		t.Fatalf("entries = %+v, want one with an unknown owner", l)
	}
	_, err := protectPlacedBy(t, place, "unprotect", "ws+a", "--reason", "done")
	if err == nil {
		t.Fatal("taken off by a caller niwa couldn't place")
	}
	if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(clidoc.ReasonCallerUnplaced) {
		t.Errorf("reason %q, want %q: %v", got, clidoc.ReasonCallerUnplaced, err)
	}
	if left := protectedNames(root); len(left) != 1 {
		t.Errorf("left %v, want the entry", left)
	}

	walk = callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	if out, err := protectPlacedBy(t, place, "unprotect", "ws+a", "--reason", "done"); err != nil {
		t.Errorf("a person: %v, %q", err, out)
	}
	if left := protectedNames(root); len(left) != 0 {
		t.Errorf("left %v, want none", left)
	}
}

func TestUnprotect_ARenamedInstanceByEitherName(t *testing.T) {
	for _, name := range []string{"ws+a", "ws+renamed"} {
		_, root := protectFixture(t)
		mustProtect(t, suitePerson, "ws+a")
		if err := os.Rename(filepath.Join(root, "ws+a"), filepath.Join(root, "ws+renamed")); err != nil {
			t.Fatal(err)
		}
		if out := runListAs(t, false, true); !strings.Contains(out, "ws+a (now ws+renamed): a person, ") {
			t.Errorf("list --protected: %s", out)
		}
		if out, err := protectAs(t, suitePerson, "unprotect", name, "--reason", "done"); err != nil {
			t.Errorf("%s: %v, %q", name, err, out)
		}
		if got := protectedNames(root); len(got) != 0 {
			t.Errorf("%s: entries = %v", name, got)
		}
	}
}

func TestUnprotect_AnEntryThatMatchesNoInstance(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, agentPlace(protectMaker), "ws+a")
	if err := os.Rename(filepath.Join(root, "ws+a"), filepath.Join(t.TempDir(), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if _, err := protectAs(t, suitePerson, "unprotect", "ws+c", "--reason", "x"); err == nil {
		t.Error("a name with no entry was accepted")
	}
	if out, err := protectAs(t, agentPlace(protectMaker), "unprotect", "ws+a", "--reason", "gone"); err != nil {
		t.Errorf("%v, %q", err, out)
	}
	if s := workspace.ReadProtected(root).State(nil); s != protect.StateEmpty {
		t.Errorf("state %q", s)
	}
}

// The refusal of a whole-workspace destroy names the command that ends it, as a
// shell takes it.
func TestDestroyWorkspace_NamesTheWayPastAGoneInstance(t *testing.T) {
	home := lockTestHome(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	const gone = "ws b's"
	root := destroyTestSetup(t, []string{"ws+a", gone})
	createdApart(t, root, "ws+a", gone)
	chdirTo(t, root)
	mustProtect(t, suitePerson, gone)
	if err := os.RemoveAll(filepath.Join(root, gone)); err != nil {
		t.Fatal(err)
	}

	err, stderr := runWorkspaceDestroy(t, root)
	if got, _ := refusalReasonAndDetail(err); err == nil || got != clidoc.ReasonWord(clidoc.ReasonProtected) {
		t.Fatalf("destroy --workspace = %v\n%s", err, stderr)
	}
	assertInstancesExist(t, root, "ws+a")
	_, typed, found := strings.Cut(err.Error(), "off the list with: niwa ")
	if !found {
		t.Fatalf("the refusal names no command: %v", err)
	}
	words, shErr := exec.Command("sh", "-c", `printf '%s\n' `+typed).Output()
	if shErr != nil {
		t.Fatalf("a shell can't read %q: %v", typed, shErr)
	}
	args := strings.Split(strings.TrimSuffix(string(words), "\n"), "\n")
	if out, err := protectAs(t, suitePerson, args...); err != nil {
		t.Fatalf("niwa %q: %v\n%s", args, err, out)
	}

	if err, stderr := runWorkspaceDestroy(t, root); err != nil {
		t.Fatalf("destroy --workspace after it = %v\n%s", err, stderr)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the workspace is still there: %v", err)
	}
}

// runListAs runs niwa list in the cwd with the given flags.
func runListAs(t *testing.T, asJSON, onlyProtected bool) string {
	t.Helper()
	prevJSON, prevProtected := listJSON, listProtected
	listJSON, listProtected = asJSON, onlyProtected
	defer func() { listJSON, listProtected = prevJSON, prevProtected }()
	var out bytes.Buffer
	listCmd.SetOut(&out)
	defer listCmd.SetOut(nil)
	if err := runList(listCmd, nil); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestList_Protected(t *testing.T) {
	_, root := protectFixture(t)
	if out := runListAs(t, false, false); !strings.Contains(out, "protected instances: no list") {
		t.Errorf("no list: %s", out)
	}
	mustProtect(t, suitePerson, "ws+a")
	mustProtect(t, suitePerson, "ws+b")
	out := runListAs(t, false, false)
	for _, want := range []string{"ws+a (protected)", `protected by: a person, `, `reason "only copy"`, "protected instances: 2 entries"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q: %s", want, out)
		}
	}

	if err := os.Rename(filepath.Join(root, "ws+b"), filepath.Join(t.TempDir(), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if out := runListAs(t, false, false); !strings.Contains(out, "the protected entry ws+b matches no instance") || !strings.Contains(out, `niwa unprotect ws+b --reason "<why>"`) {
		t.Errorf("unmatched entry isn't named: %s", out)
	}
	text := runListAs(t, false, true)
	for _, want := range []string{workspace.ReadProtected(root).Path, "ws+a: a person, ", "ws+b (matches no instance): a person, "} {
		if !strings.Contains(text, want) {
			t.Errorf("list --protected lacks %q: %s", want, text)
		}
	}
	var doc clidoc.Protected
	if err := json.Unmarshal([]byte(runListAs(t, true, true)), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != clidoc.KindProtected || doc.State != protect.StateReadable || len(doc.Entries) != 2 ||
		doc.Entries[0].Instance == nil || *doc.Entries[0].Instance != "ws+a" || doc.Entries[1].Instance != nil {
		t.Errorf("document = %+v", doc)
	}

	for _, name := range []string{"ws+a", "ws+b"} {
		if _, err := protectAs(t, suitePerson, "unprotect", name, "--reason", "done"); err != nil {
			t.Fatal(err)
		}
	}
	if out := runListAs(t, false, false); !strings.Contains(out, "protected instances: the list is empty") {
		t.Errorf("empty list: %s", out)
	}
}

func TestList_JSONSaysTrueFalseOrNull(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, suitePerson, "ws+a")
	read := func() map[string]string {
		var records []map[string]json.RawMessage
		if err := json.Unmarshal([]byte(runListAs(t, true, false)), &records); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, r := range records {
			got[string(r["name"])] = string(r["protected"])
		}
		return got
	}
	if got := read(); got[`"ws+a"`] != "true" || got[`"ws+b"`] != "false" {
		t.Errorf("protected = %v", got)
	}
	if err := os.WriteFile(workspace.ReadProtected(root).Path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := read(); got[`"ws+a"`] != "null" || got[`"ws+b"`] != "null" {
		t.Errorf("with an unreadable list, protected = %v", got)
	}
}

// In a moved workspace nothing goes while the old list applies, and the command
// the message names works.
func TestProtect_TakeOverAfterAMove(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, agentPlace(protectMaker), "ws+a")
	old := workspace.ReadProtected(root).Path
	moved := filepath.Join(canonicalTempDir(t), "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	chdirTo(t, moved)
	for _, name := range []string{"ws+a", "ws+b"} {
		err := protectRefusal(moved, filepath.Join(moved, name), "nothing was destroyed")
		if err == nil || !strings.Contains(err.Error(), "niwa protect --take-over "+old) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := protectAs(t, suitePerson, "protect", "ws+b", "--reason", "x"); err == nil {
		t.Error("a plain protect started a second list")
	}
	if out := runListAs(t, false, false); !strings.Contains(out, "--take-over "+old) {
		t.Errorf("list doesn't say so: %s", out)
	}
	if out := runListAs(t, false, true); !strings.Contains(out, "--take-over "+old) {
		t.Errorf("list --protected doesn't say so: %s", out)
	}
	var doc clidoc.Protected
	if err := json.Unmarshal([]byte(runListAs(t, true, true)), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.State != protect.StateMoved || len(doc.OlderFiles) != 1 || doc.OlderFiles[0] != old || !strings.Contains(doc.Detail, "--take-over") {
		t.Errorf("document = %+v", doc)
	}
	if _, err := protectAs(t, suitePerson, "unprotect", "ws+a", "--reason", "done"); err == nil || !strings.Contains(err.Error(), "--take-over "+old) {
		t.Errorf("unprotect doesn't name the older list: %v", err)
	}
	if out, err := protectAs(t, suitePerson, "protect", "--take-over", old); err != nil {
		t.Fatalf("%v, %q", err, out)
	}
	if err := protectRefusal(moved, filepath.Join(moved, "ws+b"), ""); err != nil {
		t.Errorf("ws+b: %v", err)
	}
	if err := protectRefusal(moved, filepath.Join(moved, "ws+a"), ""); err == nil {
		t.Error("ws+a isn't protected after the take-over")
	}
	// The entry is still its maker's.
	if _, err := protectAs(t, agentPlace(protectMaker), "unprotect", "ws+a", "--reason", "done"); err != nil {
		t.Error(err)
	}
}

// A take-over copies a person's entry as theirs, whoever runs it, so an agent
// can't make it its own that way and then take it off.
func TestProtect_TakeOverByAnAgentKeepsAPersonsEntry(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, suitePerson, "ws+a")
	old := workspace.ReadProtected(root).Path
	moved := filepath.Join(canonicalTempDir(t), "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	chdirTo(t, moved)
	agent := agentPlace(protectMaker)
	if out, err := protectAs(t, agent, "protect", "--take-over", old); err != nil {
		t.Fatalf("%v, %q", err, out)
	}
	// Protecting it again doesn't make the entry the agent's either.
	mustProtect(t, agent, "ws+a")
	_, err := protectAs(t, agent, "unprotect", "ws+a", "--reason", "done")
	if got, _ := refusalReasonAndDetail(err); err == nil || got != clidoc.ReasonWord(clidoc.ReasonProtected) {
		t.Errorf("unprotect by the agent: reason %q, %v", got, err)
	}
	entries := workspace.ReadProtected(moved).Entries
	if len(entries) != 1 || !entries[0].PersonOnly() {
		t.Errorf("entries = %+v", entries)
	}
}

// With a list niwa can't read, any name could be on it, so no instance is made,
// under a name of the caller's or a numbered one.
func TestCreate_RefusesWithAnUnreadableList(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, suitePerson, "ws+a")
	path := workspace.ReadProtected(root).Path
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, custom := range []string{"c", ""} {
		name, claimed, err := claimInstanceName("ws", custom, "+", root)
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("custom name %q: got %q, claimed %v, %v", custom, name, claimed, err)
		}
	}
	if !pathGone(filepath.Join(root, "ws")) {
		t.Error("a folder was claimed all the same")
	}
}

func TestCreate_DoesNotTakeAProtectedName(t *testing.T) {
	_, root := protectFixture(t)
	mustProtect(t, suitePerson, "ws+a")
	if err := os.Rename(filepath.Join(root, "ws+a"), filepath.Join(root, "ws+renamed")); err != nil {
		t.Fatal(err)
	}
	if name, err := computeInstanceName("ws", "a", "+", root); err == nil {
		t.Errorf("got %q", name)
	}
	if name, err := computeInstanceName("ws", "c", "+", root); err != nil || name != "ws+c" {
		t.Errorf("got %q, %v", name, err)
	}
	if name, err := computeInstanceName("ws+a", "", "-", root); err != nil || name == "ws+a" {
		t.Errorf("got %q, %v", name, err)
	}
}
