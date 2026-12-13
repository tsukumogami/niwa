package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
)

// A capped share is enforced through the launch settings document, and an
// agent with no settings flag (Codex) gets none. Such a dispatch is refused
// when its share withholds a server the instance approves, rather than
// launching a worker that could start it.

func useCodex(t *testing.T) {
	t.Helper()
	t.Setenv("NIWA_DISPATCH_HARNESS", string(agent.AgentCodex))
}

// fakeCodexListing puts a codex on PATH that prints listing, standing in for
// the servers the worker's own Codex configuration defines. CODEX_HOME points
// at an empty directory of the test's own, so the developer's real one is
// never read.
func fakeCodexListing(t *testing.T, listing string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ncat <<'EOF'\n" + listing + "\nEOF\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_HOME", t.TempDir())
	// installDispatchFakes stubs the listing out; this test runs it.
	prev := dispatchListMCPServers
	dispatchListMCPServers = listAgentMCPServers
	t.Cleanup(func() { dispatchListMCPServers = prev })
}

// A capped Codex dispatch is refused when the worker's own Codex configuration
// enables a server the share doesn't hold, though the instance approves only
// servers the share holds. A disabled server in that configuration isn't
// named, since the worker doesn't start it.
func TestDispatchMCPShare_CodexOwnConfigServerRefused(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	useCodex(t)
	approveBoth(t)
	fakeCodexListing(t, `[{"name":"s1","enabled":true},{"name":"s2","enabled":true},{"name":"own","enabled":true,"command":"own-server"},{"name":"off","enabled":false}]`)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	dispatchMCPServers = []string{"s1", "s2"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("the record and the launch can disagree: the capped Codex worker launched though its own CODEX_HOME configuration enables %q, which the share doesn't hold\n%s", "own", stderr)
	}
	requireCodexCapRefusal(t, f, []string{"own"}, stderr, err)
	msg := err.Error()
	if !strings.Contains(msg, "the worker's own codex configuration") {
		t.Errorf("refusal %q does not say the server came from the worker's own Codex configuration", msg)
	}
	if strings.Contains(msg, `"off"`) {
		t.Errorf("refusal %q names a server the configuration disables", msg)
	}
	if strings.Contains(msg, "own-server") {
		t.Errorf("refusal %q quotes a listed server's command", msg)
	}
	// The refusal authority-grants.md quotes.
	want := `niwa: error: this dispatch's share caps its tool servers (s1, s2 from flag), but the worker's own codex configuration enables "own", which the share doesn't hold, and the codex launch has no settings document to disable them (set enabled = false on them there, for Codex in config.toml under CODEX_HOME or ~/.codex); the capped dispatch is refused`
	if msg != want {
		t.Errorf("refusal = %q\nwant      %q", msg, want)
	}
}

// requireCodexCapRefusal asserts the dispatch was refused before launch,
// naming every withheld server, and that the rollback destroyed the instance.
func requireCodexCapRefusal(t *testing.T, f *dispatchFakes, withheld []string, stderr string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("a capped Codex dispatch withholding %q launched with no way to disable them\n%s", withheld, stderr)
	}
	msg := err.Error()
	for _, name := range withheld {
		if !strings.Contains(msg, strconv.Quote(name)) {
			t.Errorf("refusal %q does not name withheld server %q", msg, name)
		}
	}
	if !strings.Contains(msg, "capped dispatch is refused") {
		t.Errorf("refusal %q does not say the capped dispatch is refused", msg)
	}
	if f.launchCalled != 0 {
		t.Errorf("the refused dispatch launched %d times", f.launchCalled)
	}
	if f.destroyCalled != 1 || f.destroyedPath != f.instancePath {
		t.Errorf("the rollback destroyed %d instances (last %q), want the provisioned %q", f.destroyCalled, f.destroyedPath, f.instancePath)
	}
}

// A Codex dispatch narrowed by --mcp-server is refused when the instance
// approves a server it withholds.
func TestDispatchMCPShare_CodexFlagCapRefused(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	useCodex(t)
	approveBoth(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	dispatchMCPServers = []string{"s1"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	requireCodexCapRefusal(t, f, []string{"s2"}, stderr, err)
	if err != nil {
		// The refusal authority-grants.md quotes.
		want := `niwa: error: this dispatch's share caps its tool servers (s1 from flag), but the codex launch has no settings document to disable the withheld servers "s2", so the worker could start them; the capped dispatch is refused`
		if err.Error() != want {
			t.Errorf("refusal = %q\nwant      %q", err.Error(), want)
		}
	}
}

// A Codex child capped by its dispatcher's share is refused the same way. The
// mapped-session route is left out: the caller is read through the child
// agent's lineage variables, so a Codex child doesn't find a Claude caller's
// mapping and that route never reaches the dispatcher's share. Finding the
// caller is the caller-identity work tracked in #498, which owns that test.
func TestDispatchMCPShare_CodexDispatcherCapRefused(t *testing.T) {
	for _, route := range []levelCapRoute{levelCapRoutes[0], levelCapRoutes[2]} {
		t.Run(route.name, func(t *testing.T) {
			f, _ := serverDispatcherWith(t, serverDispatcherRecord(t, []string{"s1"}), route)
			useCodex(t)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			requireCodexCapRefusal(t, f, []string{"s2"}, stderr, err)
			if err != nil && !strings.Contains(err.Error(), "from dispatcher") {
				t.Errorf("refusal %q does not name the dispatcher's cap", err)
			}
		})
	}
}

// A capped Codex dispatch whose instance state can't be read is refused, since
// nothing says which servers it would withhold.
func TestDispatchMCPShare_CodexUnreadableStateRefused(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	useCodex(t)
	corruptStateAfterCreate(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	dispatchMCPServers = []string{"s1"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil || !strings.Contains(err.Error(), "capped dispatch is refused") {
		t.Fatalf("a capped Codex dispatch with unreadable state was not refused: %v\n%s", err, stderr)
	}
	if f.launchCalled != 0 || f.destroyCalled != 1 {
		t.Errorf("launched %d, destroyed %d; want 0 and 1", f.launchCalled, f.destroyCalled)
	}
}

// A capped Codex dispatch that withholds nothing the instance approves
// launches: here the share holds both approved servers.
func TestDispatchMCPShare_CodexCapWithholdingNothingLaunches(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	useCodex(t)
	approveBoth(t)
	fakeCodexListing(t, `[{"name":"s1","enabled":true},{"name":"s2","enabled":true},{"name":"off","enabled":false}]`)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	dispatchMCPServers = []string{"s1", "s2"}
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("a capped Codex dispatch withholding nothing was refused: %v\n%s", err, stderr)
	}
	requireRecordServers(t, readRecord(t, f), []string{"s1", "s2"}, authority.LayerFlag)
	if f.launchCalled != 1 {
		t.Errorf("launched %d times, want 1", f.launchCalled)
	}
}

// An uncapped Codex dispatch launches as before.
func TestDispatchMCPShare_CodexUncappedLaunches(t *testing.T) {
	resetParentFrom(t)
	plainTerminalEnv(t)
	_, f := authorityWorkspace(t, twoServerWorkspace, "")
	useCodex(t)
	approveBoth(t)
	var pass []string
	captureLaunchPassthrough(f, &pass)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("an uncapped Codex dispatch was refused: %v\n%s", err, stderr)
	}
	if f.launchCalled != 1 || f.destroyCalled != 0 {
		t.Errorf("launched %d, destroyed %d; want 1 and 0", f.launchCalled, f.destroyCalled)
	}
}
