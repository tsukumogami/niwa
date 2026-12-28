package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// bothStored is a value for each of the two keys the failing provider
// supplies.
var bothStored = map[string]string{"store-access": storedAccessValue, "store-secret": storedSecretValue}

func classified(class vault.FailureKind, reason vault.Reason, status int) error {
	return vault.Classify(errors.New(failingProviderText), vault.FailureClass{Class: class, Reason: reason, HTTPStatus: status})
}

// missingSecretCases are the failures that leave a listed secret without a
// value. The ones where the provider answered hold stored values too, which
// must not be used against its answer.
var missingSecretCases = []struct {
	name   string
	vault  failingVault
	stored map[string]string
	cause  workspace.MissingSecretCause
}{
	{"slow provider", failingVault{answers: 5 * time.Second, err: loggedOut()}, nil, workspace.CauseSecretTimedOut},
	{"expired sign-in", failingVault{err: loggedOut()}, nil, workspace.CauseSecretLoggedOut},
	{"provider unreachable", failingVault{err: classified(vault.ClassUnreachable, vault.ReasonUnreachable, 0)}, nil, workspace.CauseSecretUnreachable},
	{"no such key", failingVault{err: fmt.Errorf("%s: %w", failingProviderText, vault.ErrKeyNotFound)}, bothStored, workspace.CauseSecretNotFound},
	{"no access", failingVault{err: classified(vault.ClassAnswered, 0, 403)}, bothStored, workspace.CauseSecretRefused},
	{"client missing", failingVault{err: fmt.Errorf("%s: %w", failingProviderText, vault.ErrClientNotInstalled)}, bothStored, workspace.CauseSecretNoClient},
}

// assertMissingReason checks what a kept instance's reason has to say: the
// table, the keys, the cause and both ways out.
func assertMissingReason(t *testing.T, text string, cause workspace.MissingSecretCause) {
	t.Helper()
	for _, want := range []string{
		"[session.before_remove] was not started",
		"STORE_ACCESS_KEY, STORE_SECRET_KEY (" + string(cause) + ")",
		"store a value", "take the key off that list",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the reason lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "runs without them") {
		t.Errorf("niwa says the command runs, and it doesn't:\n%s", text)
	}
}

// With a listed secret and no value for it, the command isn't started and
// the instance stays: couldn't check, never held, with the keys and why.
func TestCleanupDoesNotStartTheGateWithoutItsSecrets(t *testing.T) {
	for _, c := range missingSecretCases {
		t.Run(c.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			useFailingVaultOnFakeClock(t, c.vault, 300*time.Millisecond)
			if c.stored != nil {
				storeValues(t, time.Hour, c.stored)
			}
			body, log := lengthsGate(t)
			appendConfigText(t, f.root, failingVaultDecls)
			appendBeforeRemoveConfig(t, f.root, body)

			out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
			if doc.RemovalAnswer != clidoc.AnswerCouldNotCheck {
				t.Errorf("removal answer = %q, want %q", doc.RemovalAnswer, clidoc.AnswerCouldNotCheck)
			}
			assertMissingReason(t, doc.Detail, c.cause)
			if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the command was started (%v)", err)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertNoStoredValue(t, out, errOut, err.Error())
		})
	}
}

// One missing key is enough, and only that key is named.
func TestCleanupNamesOnlyTheMissingSecret(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
	storeValues(t, time.Hour, map[string]string{"store-access": storedAccessValue})
	body, log := lengthsGate(t)
	appendConfigText(t, f.root, failingVaultDecls)
	appendBeforeRemoveConfig(t, f.root, body)

	out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
	if !strings.Contains(doc.Detail, "STORE_SECRET_KEY (") || strings.Contains(doc.Detail, "STORE_ACCESS_KEY") {
		t.Errorf("want only STORE_SECRET_KEY named:\n%s", doc.Detail)
	}
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command was started (%v)", err)
	}
	assertNoStoredValue(t, out, errOut)
}

// A command that lists no secrets asks no provider and runs as it did.
func TestCleanupGateWithoutSecretsAsksNoProvider(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(context.Context, workspace.HookSecretsRequest) *workspace.HookSecrets {
		t.Error("secrets were resolved for a command that lists none")
		return nil
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	log := filepath.Join(t.TempDir(), "ran.log")
	appendConfigText(t, f.root, failingVaultDecls)
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf(`command = "echo ran >> '%s'"`, log))

	out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
	}
	if got := readCleanupLog(t, log); got != "ran\n" {
		t.Errorf("the command's log = %q, want one run", got)
	}
}

// missingReasonIn is the gate's reason in text, from its first word through
// the last of the two ways out.
func missingReasonIn(t *testing.T, what, text string) string {
	t.Helper()
	const from, to = "[session.before_remove] was not started", "take the key off that list"
	i := strings.Index(text, from)
	if i < 0 {
		t.Fatalf("%s gives no missing-secret reason:\n%s", what, text)
	}
	j := strings.Index(text[i:], to)
	if j < 0 {
		t.Fatalf("%s cuts the reason short:\n%s", what, text)
	}
	return text[i : i+j+len(to)]
}

// A removal pass and niwa reap --verdict-only give one reason for one
// instance, whatever kept its secrets from it.
func TestReapAndVerdictOnlyGiveTheSameMissingSecretReason(t *testing.T) {
	for _, c := range missingSecretCases {
		t.Run(c.name, func(t *testing.T) {
			f := newPassFixture(t)
			t.Setenv("HOME", filepath.Dir(f.jobsDir))
			useFailingVaultOnFakeClock(t, c.vault, 300*time.Millisecond)
			if c.stored != nil {
				storeValues(t, time.Hour, c.stored)
			}
			body, log := lengthsGate(t)
			appendConfigText(t, f.root, failingVaultDecls)
			appendBeforeRemoveConfig(t, f.root, body)

			previewOut, previewErr, err := runReapCommand(t, f.root, "--verdict-only")
			if err != nil {
				t.Fatalf("niwa reap --verdict-only: %v\n%s", err, previewErr)
			}
			f.stderr.Reset()
			passOut, passErr, err := runReapCommand(t, f.root)
			if err != nil {
				t.Fatalf("niwa reap: %v\n%s", err, passErr)
			}
			preview, pass := previewOut+previewErr, passOut+passErr+f.stderr.String()
			got, want := missingReasonIn(t, "the pass", pass), missingReasonIn(t, "the preview", preview)
			if got != want {
				t.Errorf("the pass says\n  %s\nand the preview\n  %s", got, want)
			}
			assertMissingReason(t, got, c.cause)
			if len(*f.destroyed) != 0 {
				t.Errorf("destroyed %v; a gate that couldn't check removes nothing", *f.destroyed)
			}
			if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the command was started (%v)", err)
			}
			assertNoStoredValue(t, preview, pass)
		})
	}
}

// declareManyMissingSecrets declares a before_remove command listing 20
// secrets, none of which has a value, and returns their names. The gate's
// reason is then far longer than the 400 bytes other evidence is cut to.
func declareManyMissingSecrets(t *testing.T, root string) []string {
	t.Helper()
	useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
	var decls, listed strings.Builder
	var names []string
	decls.WriteString("\n[vault.provider]\nkind = \"hookfailing\"\n\n[env.secrets]\n")
	for i := range 20 {
		name := fmt.Sprintf("WORKSPACE_REMOTE_STORE_CREDENTIAL_NUMBER_%02d", i)
		names = append(names, name)
		fmt.Fprintf(&decls, "%s = \"vault://key-%d\"\n", name, i)
		fmt.Fprintf(&listed, "%q, ", name)
	}
	appendConfigText(t, root, decls.String())
	appendBeforeRemoveConfig(t, root, "command = \"exit 0\"\nsecrets = ["+listed.String()+"]")
	return names
}

// assertWholeMissingReason checks that text holds the reason of
// declareManyMissingSecrets with every name, the cause and both ways out.
func assertWholeMissingReason(t *testing.T, what, text string, names []string) {
	t.Helper()
	reason := missingReasonIn(t, what, text)
	for _, want := range append([]string{"infisical login"}, names...) {
		if !strings.Contains(reason, want) {
			t.Errorf("%s leaves out %s:\n%s", what, want, reason)
		}
	}
}

// A reason naming many keys reaches the preview's text and JSON, the pass,
// and what niwa list shows of it whole.
func TestMissingSecretReasonIsNeverCutShort(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	names := declareManyMissingSecrets(t, f.root)

	run := func(args ...string) string {
		f.stderr.Reset()
		out, errOut, err := runReapCommand(t, f.root, args...)
		if err != nil {
			t.Fatalf("niwa reap %v: %v\n%s", args, err, errOut)
		}
		return out + errOut + f.stderr.String()
	}
	texts := map[string]string{
		"the preview":        run("--verdict-only"),
		"the preview's JSON": run("--verdict-only", "--json"),
		"the pass":           run(),
	}
	if len(*f.destroyed) != 0 {
		t.Errorf("destroyed %v; a gate that couldn't check removes nothing", *f.destroyed)
	}
	// What the pass recorded is what niwa list reads, as text and as JSON.
	recorded := 0
	dirs, err := filepath.Glob(filepath.Join(f.root, "test-ws*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		r := removal.ReadUnit(removal.NewLedgerStore(enginebase.HomeDir(), f.root), dir)
		if r.Kind != removal.UnitValid || r.Record.KeptReason == "" {
			continue
		}
		recorded++
		texts["the list line for "+filepath.Base(dir)] = strings.Join(unitStateLines(r, time.Now()), "\n")
		doc, _ := unitDoc(r, time.Now())
		texts["the list JSON for "+filepath.Base(dir)] = doc.KeptReason
	}
	if recorded == 0 {
		t.Error("the pass recorded no unit as kept by the gate")
	}
	for what, text := range texts {
		assertWholeMissingReason(t, what, text, names)
	}
}

// The error niwa destroy and niwa reset end with gives the reason whole too,
// not only the lines above it: a caller that keeps just the error needs it.
func TestDestroyAndResetEndWithTheWholeMissingSecretReason(t *testing.T) {
	t.Run("destroy", func(t *testing.T) {
		root, _ := destroyScanInstance(t, nil)
		names := declareManyMissingSecrets(t, root)
		stderr := quietDestroyCmd()
		err := runDestroy(destroyCmd, []string{"alpha"})
		if err == nil {
			t.Fatal("destroy went ahead without the command's answer")
		}
		assertInstancesExist(t, root, "alpha")
		assertWholeMissingReason(t, "destroy's closing error", err.Error(), names)
		assertWholeMissingReason(t, "destroy's list", stderr.String(), names)
	})
	t.Run("reset", func(t *testing.T) {
		root, _, _ := resetCheckInstance(t, nil)
		names := declareManyMissingSecrets(t, root)
		err, stderr := runResetCheck(t)
		if err == nil || errors.Is(err, errResetSeam) {
			t.Fatalf("reset went ahead without the command's answer: %v", err)
		}
		assertInstancesExist(t, root, "alpha")
		assertWholeMissingReason(t, "reset's closing error", err.Error(), names)
		assertWholeMissingReason(t, "reset's list", stderr, names)
	})
}

// For a unit marked over, the gate's reason is a disagreement with the mark.
// Retire gives it whole as text and JSON, and so does what niwa list shows of
// the unit afterwards.
func TestRetireAndListGiveTheWholeMissingSecretReason(t *testing.T) {
	f := newRetireFixture(t, true)
	names := declareManyMissingSecrets(t, f.root)
	for _, args := range [][]string{{"test-ws-pass"}, {"--json", "test-ws-pass"}} {
		out, errOut, err := f.run(t, args...)
		if err != nil {
			t.Fatalf("niwa retire %v: %v\n%s", args, err, errOut)
		}
		assertWholeMissingReason(t, fmt.Sprintf("niwa retire %v", args), out, names)
	}
	r := removal.ReadUnit(removal.NewLedgerStore(enginebase.HomeDir(), f.root), filepath.Join(f.root, "test-ws-pass"))
	if r.Kind != removal.UnitValid || r.Record.Disagreement == nil {
		t.Fatalf("retire recorded no disagreement: %+v", r)
	}
	assertWholeMissingReason(t, "the list line", strings.Join(unitStateLines(r, time.Now()), "\n"), names)
	doc, _ := unitDoc(r, time.Now())
	if doc.Disagreement == nil {
		t.Fatal("the list document has no disagreement")
	}
	assertWholeMissingReason(t, "the list document", doc.Disagreement.Message, names)
}

// A kept reason that isn't a disagreement gets the same room in retire's
// output as in the unit record.
func TestRetireKeptReasonIsNotCutLikeEvidence(t *testing.T) {
	long := strings.Repeat("word ", 200) + "end"
	if got := retireKeptReason(removalpass.UnitOutcome{Reason: long}); got != long {
		t.Errorf("the reason was cut to %d of %d bytes", len(got), len(long))
	}
}

// The kept lines leave out no part of a gate's reason either, whether the gate
// comes as the reason or as the check that keeps the unit.
func TestKeptLinesGiveAGateReasonWhole(t *testing.T) {
	long := strings.Repeat("word ", 200) + "end"
	byCheck := removal.Check{Name: removal.CheckGate, Evidence: long}
	for what, k := range map[string]removalpass.KeptUnit{
		"the reason": {Name: "test-ws-1", Reason: long},
		"the check":  {Name: "test-ws-1", Check: byCheck},
	} {
		var out bytes.Buffer
		reportKeptUnit(&out, k)
		if !strings.HasSuffix(out.String(), long+"\n") {
			t.Errorf("%s was cut: %d bytes printed for a reason of %d", what, out.Len(), len(long))
		}
	}
}

// The trim asks the same gate, and the line for a build tree it keeps gives
// the reason whole.
func TestTrimLineGivesTheWholeMissingSecretReason(t *testing.T) {
	f, target := newTrimFixture(t)
	names := declareManyMissingSecrets(t, f.root)
	res := runActingPass(t, f)
	const kept = "niwa: kept build tree tools/app/target/ in test-ws-pass"
	wantTreeKept(t, f, res, target, kept)
	for line := range strings.Lines(f.stderr.String()) {
		if strings.HasPrefix(line, kept) {
			assertWholeMissingReason(t, "the build tree's line", line, names)
		}
	}
}

// The pass asks once per instance, and a gate that found a secret missing
// says so each time, resolving once.
func TestRemovalGateRepeatsTheMissingSecretReason(t *testing.T) {
	root := setupHookWorkspace(t, true)
	useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
	inner, asked := removalpass.ResolveHookSecrets, 0
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		asked++
		return inner(ctx, req)
	}
	body, _ := lengthsGate(t)
	appendConfigText(t, root, failingVaultDecls)
	appendBeforeRemoveConfig(t, root, body)

	var buf bytes.Buffer
	gate := removalpass.NewRemovalGate(root, "reap", &buf)
	for i := range 2 {
		allowed, reason := gate.Check(filepath.Join(root, "test-ws-1"), nil)
		if answer := removalpass.GateAnswerOf(gate); allowed || answer != clidoc.AnswerCouldNotCheck {
			t.Errorf("ask %d: allowed %v, answer %q", i, allowed, answer)
		}
		assertMissingReason(t, reason, workspace.CauseSecretLoggedOut)
	}
	if asked != 1 {
		t.Errorf("resolved %d times, want once", asked)
	}
}

// The on-reap command gets stored values the same way, with the notice, and
// a command that prints one has it redacted, stored or not.
func TestOnReapRunsWithStoredSecretsWhenTheProviderIsSlow(t *testing.T) {
	root := setupHookWorkspace(t, true)
	useFailingVaultOnFakeClock(t, failingVault{answers: 5 * time.Second, err: loggedOut()}, 300*time.Millisecond)
	storeValues(t, 3*time.Hour, bothStored)
	log := filepath.Join(t.TempDir(), "lengths.log")
	appendConfigText(t, root, failingVaultDecls)
	appendOnReapConfig(t, root, fmt.Sprintf(`command = "echo ${#STORE_ACCESS_KEY} ${#STORE_SECRET_KEY} >> '%s'; echo $STORE_ACCESS_KEY; echo key $STORE_SECRET_KEY >&2; exit 3"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`, log))

	var buf bytes.Buffer
	removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID})
	want := fmt.Sprintf("%d %d\n", len(storedAccessValue), len(storedSecretValue))
	if got := readCleanupLog(t, log); got != want {
		t.Errorf("the command saw secrets of lengths %q, want the stored values' %q", got, want)
	}
	out := buf.String()
	if n := strings.Count(out, "niwa: warning: on-reap: using stored values that may be stale"); n != 1 {
		t.Errorf("want one line saying the values may be stale, got %d:\n%s", n, out)
	}
	if !strings.Contains(out, "key ***") {
		t.Errorf("the command's own output isn't quoted redacted, so the leak check below shows nothing:\n%s", out)
	}
	assertNoStoredValue(t, out)
}

// The on-reap command keeps running without a secret that has no value: the
// removal is done, and the warning says why the value is missing.
func TestOnReapStillRunsWithoutAMissingSecret(t *testing.T) {
	for _, c := range missingSecretCases {
		t.Run(c.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			useFailingVaultOnFakeClock(t, c.vault, 300*time.Millisecond)
			if c.stored != nil {
				storeValues(t, time.Hour, c.stored)
			}
			log := filepath.Join(t.TempDir(), "lengths.log")
			appendConfigText(t, root, failingVaultDecls)
			appendOnReapConfig(t, root, fmt.Sprintf(`command = "echo ${#STORE_ACCESS_KEY} ${#STORE_SECRET_KEY} >> '%s'"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`, log))

			var buf bytes.Buffer
			if got := removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID}); got != removalpass.OnReapSucceeded {
				t.Fatalf("the run did not succeed: %s", buf.String())
			}
			if got := readCleanupLog(t, log); got != "0 0\n" {
				t.Errorf("the command saw secrets of lengths %q, want none", got)
			}
			out := buf.String()
			want := "niwa: warning: on-reap: no value for STORE_ACCESS_KEY, STORE_SECRET_KEY from the workspace's secrets (" + string(c.cause)
			if !strings.Contains(out, want) || !strings.Contains(out, "the command runs without them") {
				t.Errorf("want a warning starting %q:\n%s", want, out)
			}
			for _, v := range []string{storedAccessValue, storedSecretValue} {
				if strings.Contains(out, v) {
					t.Errorf("a stored value reached niwa's output:\n%s", out)
				}
			}
		})
	}
}

// With one secret missing the command still gets the other, and what it prints
// of that one is redacted, on its output line and in the warning when it fails.
func TestOnReapRedactsASecretWhileAnotherIsMissing(t *testing.T) {
	root := setupHookWorkspace(t, true)
	useFailingVault(t, failingVault{err: loggedOut()}, 300*time.Millisecond)
	storeValues(t, time.Hour, map[string]string{"store-access": storedAccessValue})
	appendConfigText(t, root, failingVaultDecls)
	appendOnReapConfig(t, root, `command = "echo out $STORE_ACCESS_KEY; echo err $STORE_ACCESS_KEY >&2; exit 1"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`)

	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	step.Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID})
	out := buf.String()
	for _, want := range []string{"no value for STORE_SECRET_KEY", "out ***", "err ***"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q", want)
		}
	}
	if strings.Contains(out+step.LastWarning, storedAccessValue) {
		t.Error("the secret's value reached niwa's output")
	}
}

// A line about stored values names the vault project, how old the values are and
// what to do, so it has room for more than a reason an on-reap line quotes.
func TestRemovalGatePrintsALongStaleLineWhole(t *testing.T) {
	root := setupHookWorkspace(t, true)
	stale := "using stored values that may be stale for " + strings.Repeat("long-project-name ", 60) + "end of the line"
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(context.Context, workspace.HookSecretsRequest) *workspace.HookSecrets {
		return &workspace.HookSecrets{Stale: []string{stale}}
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	body, _ := lengthsGate(t)
	appendConfigText(t, root, failingVaultDecls)
	appendBeforeRemoveConfig(t, root, body)

	var buf bytes.Buffer
	removalpass.NewRemovalGate(root, "reap", &buf).Check(filepath.Join(root, "test-ws-1"), nil)
	if want := "niwa: warning: before_remove: " + stale + "\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("printed %q, want the whole line %q", buf.String(), want)
	}
}

// The reason holds fixed words only, so what resolving ran into, such as a file
// that couldn't be read, is on a warning line of its own, once.
func TestRemovalGateWarnsWhatResolvingRanInto(t *testing.T) {
	root := setupHookWorkspace(t, true)
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(context.Context, workspace.HookSecretsRequest) *workspace.HookSecrets {
		return &workspace.HookSecrets{Missing: []string{"STORE_ACCESS_KEY", "STORE_SECRET_KEY"}, Problem: "the personal config could not be parsed (line 3)"}
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	body, _ := lengthsGate(t)
	appendConfigText(t, root, failingVaultDecls)
	appendBeforeRemoveConfig(t, root, body)

	var buf bytes.Buffer
	gate := removalpass.NewRemovalGate(root, "reap", &buf)
	for range 2 {
		_, reason := gate.Check(filepath.Join(root, "test-ws-1"), nil)
		assertMissingReason(t, reason, workspace.CauseSecretOther)
	}
	if got, want := buf.String(), "niwa: warning: before_remove: the personal config could not be parsed (line 3)\n"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}
