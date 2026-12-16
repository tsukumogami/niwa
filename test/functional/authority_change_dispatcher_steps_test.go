package functional

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The niwa authority change steps for a dispatcher: a kept dispatch is bound
// to a caller key, as niwa dispatch binds every session it starts, and runs
// the change with that key; the steps read the kept dispatches' record
// copies and the stub's calls.

func registerAuthorityChangeDispatcherSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the session of "([^"]*)" holds caller key "([^"]*)"$`, theSessionOfHoldsCallerKey)
	ctx.Step(`^I run the change "([^"]*)" as the session of "([^"]*)"$`, iRunTheChangeAsTheSessionOf)
	ctx.Step(`^I run the change "([^"]*)" naming kept dispatches at a terminal$`, iRunTheChangeNamingKeptDispatchesAtATerminal)
	ctx.Step(`^I note the authority records of "([^"]*)"$`, iNoteTheAuthorityRecordsOf)
	ctx.Step(`^the noted authority records are unchanged and nothing was woken$`, theNotedAuthorityRecordsAreUnchangedAndNothingWoken)
	ctx.Step(`^I run "([^"]*)" with kept instance paths$`, iRunWithKeptInstancePaths)
	ctx.Step(`^the error output contains "([^"]*)" naming kept dispatches$`, theErrorOutputContainsNamingKeptDispatches)
	ctx.Step(`^the last change to "([^"]*)" was made by the session of "([^"]*)" adding "([^"]*)"$`, theLastChangeWasMadeByTheSessionOf)
}

// changeKeys are the caller keys the scenario bound, by kept name.
func changeKeys(s *testState) map[string]string {
	if s.authorityChangeKeys == nil {
		s.authorityChangeKeys = map[string]string{}
	}
	return s.authorityChangeKeys
}

// theSessionOfHoldsCallerKey records the hash of key in the kept dispatch's
// session mapping, the hash niwa dispatch records for the key it mints, so
// a niwa run holding key is identified as that session.
func theSessionOfHoldsCallerKey(ctx context.Context, name, key string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	k, err := kept(s, name)
	if err != nil {
		return err
	}
	m, err := workspace.ReadSessionMapping(s.workspaceRoot, k.session)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(key))
	m.CallerKeySHA256 = hex.EncodeToString(sum[:])
	if err := workspace.WriteSessionMapping(s.workspaceRoot, m); err != nil {
		return err
	}
	changeKeys(s)[name] = key
	return nil
}

// markStub notes how many calls the claude stub has logged, so a later step
// reads only the calls the next command made.
func markStub(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	rs.mark = len(calls)
	return nil
}

func iRunTheChangeAsTheSessionOf(ctx context.Context, command, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	key, ok := changeKeys(s)[name]
	if !ok {
		return ctx, fmt.Errorf("no caller key bound to %q", name)
	}
	if err := markStub(ctx); err != nil {
		return ctx, err
	}
	return runAtATerminalTypingTheCode(ctx, expandKept(s, command), "", map[string]string{config.CallerKeyEnv: key})
}

func iRunTheChangeNamingKeptDispatchesAtATerminal(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if err := markStub(ctx); err != nil {
		return ctx, err
	}
	return runAtATerminalTypingTheCode(ctx, expandKept(s, command), "", nil)
}

// keptRecordPaths are a kept dispatch's two record copies: the instance's
// and the workspace root's.
func keptRecordPaths(s *testState, k keptDispatch) []string {
	return []string{
		filepath.Join(k.instance, ".niwa", "authority.json"),
		filepath.Join(s.workspaceRoot, ".niwa-lineage-authority", k.dispatchID+".json"),
	}
}

func iNoteTheAuthorityRecordsOf(ctx context.Context, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	k, err := kept(s, name)
	if err != nil {
		return err
	}
	s.authorityChangeNoted = map[string][]byte{}
	for _, p := range keptRecordPaths(s, k) {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s.authorityChangeNoted[p] = data
	}
	return nil
}

func theNotedAuthorityRecordsAreUnchangedAndNothingWoken(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if len(s.authorityChangeNoted) == 0 {
		return fmt.Errorf("no records were noted")
	}
	for p, before := range s.authorityChangeNoted {
		after, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(before, after) {
			return fmt.Errorf("%s changed:\nbefore %s\nafter  %s", p, before, after)
		}
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	since := calls[rs.mark:]
	if n := claudestub.Count(since, "stop") + claudestub.Count(since, "--bg"); n != 0 {
		return fmt.Errorf("the refused change stopped or woke a session:\n%s", claudestub.Quote(since))
	}
	return nil
}

func theLastChangeWasMadeByTheSessionOf(ctx context.Context, target, changer, added string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	t, err := kept(s, target)
	if err != nil {
		return err
	}
	c, err := kept(s, changer)
	if err != nil {
		return err
	}
	paths := keptRecordPaths(s, t)
	inst, err := os.ReadFile(paths[0])
	if err != nil {
		return err
	}
	root, err := os.ReadFile(paths[1])
	if err != nil {
		return err
	}
	if !bytes.Equal(inst, root) {
		return fmt.Errorf("the instance's copy and the root's differ:\n%s\n%s", inst, root)
	}
	var doc struct {
		Change struct {
			History []struct {
				By struct {
					Kind       string `json:"kind"`
					SessionID  string `json:"session_id"`
					DispatchID string `json:"dispatch_id"`
				} `json:"by"`
				Via   string   `json:"via"`
				Added []string `json:"added"`
			} `json:"history"`
		} `json:"change"`
	}
	if err := json.Unmarshal(root, &doc); err != nil {
		return err
	}
	h := doc.Change.History
	if len(h) == 0 {
		return fmt.Errorf("the record holds no change:\n%s", root)
	}
	e := h[len(h)-1]
	if e.By.Kind != "session" || e.By.SessionID != c.session || e.By.DispatchID != c.dispatchID || e.Via != "caller-key" || len(e.Added) != 1 || e.Added[0] != added {
		return fmt.Errorf("the last change isn't the session of %s (%s, dispatch %s) adding %s by caller key:\n%s", changer, c.session, c.dispatchID, added, root)
	}
	return nil
}

func theErrorOutputContainsNamingKeptDispatches(ctx context.Context, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	want = expandKept(s, want)
	if !strings.Contains(s.stderr, want) {
		return fmt.Errorf("error output lacks %q:\n%s%s", want, s.stdout, s.stderr)
	}
	return nil
}

// iRunWithKeptInstancePaths runs command from the workspace root with
// {<name>.path} filled with each kept dispatch's instance path, and the rest
// of the kept placeholders filled as expandKept fills them.
func iRunWithKeptInstancePaths(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	for name, k := range treeState(s).kept {
		command = strings.ReplaceAll(command, "{"+name+".path}", k.instance)
	}
	return ctx, runNiwa(s, s.workspaceRoot, expandKept(s, command))
}
