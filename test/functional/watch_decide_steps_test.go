package functional

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Steps for niwa watch decide: a planted staged document session (its
// record, an instance with document settings and a docs/ tree, and a koto
// store whose workflow waits on its acceptance question) and a stub koto
// that answers the reads and writes decide makes. No Claude Code process
// exists, so decide's stop confirms on the process listing, and the record
// carries no short id, so claude stop isn't called.

const decideStubRaiser = "doc-worker"

// decideStubKillFile, under HOME and not empty, has the stub koto kill the niwa
// that asks it for an answer, once, with nothing answered.
const decideStubKillFile = "koto-stub-kill"

var (
	decideStoresMu sync.Mutex
	decideStores   = map[*testState][]string{}
)

func registerWatchDecideSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a staged document session "([^"]*)" in workspace "([^"]*)" waits on its question under a stub koto$`, aStagedDocumentSessionWaitsUnderAStubKoto)
	ctx.Step(`^the staged document "([^"]*)" in workspace "([^"]*)" is marked "([^"]*)"$`, theStagedDocumentIsMarked)
	ctx.Step(`^the decided store of "([^"]*)" in workspace "([^"]*)" holds the stub decision and answer$`, theDecidedStoreHoldsTheStubDecisionAndAnswer)
	ctx.Step(`^the draft export of "([^"]*)" in workspace "([^"]*)" holds "([^"]*)"$`, theDraftExportHolds)
	ctx.Step(`^the live store of "([^"]*)" in workspace "([^"]*)" is read-only$`, theLiveStoreIsReadOnly)
	ctx.Step(`^the stub koto recorded (\d+) decisions?$`, theStubKotoRecordedDecisions)
	ctx.Step(`^niwa is killed when it next asks the stub koto to record an answer$`, niwaIsKilledAtTheNextAnswer)
	ctx.Step(`^niwa was killed$`, niwaWasKilled)
	ctx.Step(`^the staged document "([^"]*)" in workspace "([^"]*)" isn't marked$`, theStagedDocumentIsntMarked)
	ctx.Step(`^the staged document "([^"]*)" in workspace "([^"]*)" names session "([^"]*)" of dispatch "([^"]*)" as its eligible coordinator$`, theStagedDocumentNamesACoordinator)
	ctx.Step(`^session "([^"]*)" in workspace "([^"]*)" was dispatched holding caller key "([^"]*)"$`, sessionWasDispatchedHoldingCallerKey)
	ctx.Step(`^I run "([^"]*)" from workspace "([^"]*)" holding caller key "([^"]*)"$`, iRunFromWorkspaceHoldingCallerKey)
	ctx.Step(`^the staged document "([^"]*)" in workspace "([^"]*)" was decided by "([^"]*)" with authority "([^"]*)"$`, theStagedDocumentWasDecidedBy)
	ctx.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		s := getState(ctx)
		decideStoresMu.Lock()
		dirs := decideStores[s]
		delete(decideStores, s)
		decideStoresMu.Unlock()
		// decide seals live/ read-only; the sandbox's removal needs its
		// write bits back.
		for _, d := range dirs {
			_ = filepath.WalkDir(d, func(p string, e fs.DirEntry, werr error) error {
				if werr == nil && e.Type()&fs.ModeSymlink == 0 {
					_ = os.Chmod(p, 0o700)
				}
				return nil
			})
		}
		return ctx, err
	})
}

func decideWorkspaceRoot(s *testState, ws string) string {
	return filepath.Join(s.workspaceRoot, ws)
}

func decideStore(s *testState, ws, handle string) (watch.KotoStore, error) {
	return watch.NewKotoStore(s.homeDir, decideWorkspaceRoot(s, ws), filepath.Join(s.homeDir, ".koto"), handle)
}

func aStagedDocumentSessionWaitsUnderAStubKoto(ctx context.Context, handle, ws string) (context.Context, error) {
	s := getState(ctx)
	return ctx, plantStagedDocument(s, decideWorkspaceRoot(s, ws), ws, handle)
}

// plantStagedDocument plants a launched staged document session for handle
// in the workspace at root, named ws: its record, its instance (with an
// instance state file, so niwa can destroy it as an instance), its document
// settings and docs/ tree, and its koto store waiting on the acceptance
// question, and puts the stub koto on PATH.
func plantStagedDocument(s *testState, root, ws, handle string) error {
	staged := "niwa-staged-" + handle

	store, err := watch.NewKotoStore(s.homeDir, root, filepath.Join(s.homeDir, ".koto"), handle)
	if err != nil {
		return err
	}
	if err := store.Create(); err != nil {
		return err
	}
	decideStoresMu.Lock()
	decideStores[s] = append(decideStores[s], store.Dir())
	decideStoresMu.Unlock()
	files := map[string]string{
		filepath.Join(store.Live, "sessions", decideStubRaiser, "koto-"+decideStubRaiser+".state.jsonl"): `{"schema_version":1,"workflow":"` + decideStubRaiser + `"}` + "\n" +
			`{"seq":1,"type":"workflow_initialized","payload":{"template_path":"` + store.Live + `/cache/t.json","variables":{}}}` + "\n",
		filepath.Join(store.Live, "cache", "t.json"): "{}\n",
	}
	inst := filepath.Join(root, ws+"+"+handle)
	files[filepath.Join(inst, "tools", "app", "docs", "briefs", "BRIEF-alpha.md")] = "# Alpha\n\nThe accepted draft.\n"
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			return err
		}
	}
	if err := workspace.SaveState(inst, &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion, InstanceName: filepath.Base(inst), Root: inst,
	}); err != nil {
		return err
	}
	// The guard hooks name the niwa binary that wrote them; decide checks
	// them against itself, so they must name the binary under test, not
	// this test executable.
	bin, err := filepath.EvalSymlinks(s.binPath)
	if err != nil {
		return err
	}
	places, err := watch.NewReadPlaces(watch.ReadPlacesInput{
		Instance: inst, WorkspaceRoot: root, Home: s.homeDir, Sandbox: true,
		Getenv: func(string) string { return "" }, Store: &store, PluginDir: inst,
	})
	if err != nil {
		return err
	}
	restore := watch.SetGuardBinPath(bin)
	err = watch.ApplyDocumentSettings(inst, store, places, "fixture-flow")
	restore()
	if err != nil {
		return err
	}
	digest, err := watch.ReviewSettingsDigest(inst)
	if err != nil {
		return err
	}
	// The session has ended and has no job entry. Its record still gives its id,
	// as a captured launch's does: a pass keeps a launched one without it.
	if _, err := makeJobDir(s, ""); err != nil {
		return err
	}
	rec := watch.StagedRecord{
		Handle: handle, Owner: "acme", Repo: "app", InstancePath: inst, SettingsDigest: digest,
		Kind: watch.RecordKindDocument, SessionID: "00000000-0000-4000-8000-00000000a1fa", Path: "docs/briefs/BRIEF-alpha.md", Commit: "0123456789abcdef0123456789abcdef01234567",
		Topic: "briefs-alpha", KotoRoot: store.Dir(), StagedSession: staged, Launched: true,
		ReadPlaces: places,
	}
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		return err
	}
	return writeDecideKotoStub(s.sharedBinDir, staged)
}

// writeDecideKotoStub replaces the suite's koto with one that answers what
// decide asks. decide runs koto with no PATH, so the stub uses shell
// builtins only. The open question stays open until an answer is written in
// the store koto runs against; each call is logged under HOME.
func writeDecideKotoStub(dir, staged string) error {
	script := `#!/bin/sh
staged='` + staged + `'
printf '%s|%s\n' "${KOTO_HOME:-}" "$*" >> "$HOME/koto-stub-calls.log"
case "$1 $2" in
"version --json")
  printf '{"version":"0.49.0","commit":"stub","built_at":"stub"}\n'; exit 0 ;;
"version ")
  printf 'koto 0.49.0 (stub)\n'; exit 0 ;;
"decisions open")
  if [ -f "$KOTO_HOME/stub-answer" ]; then
    printf '{"v":1,"at":"%s","questions":[]}\n' "$staged"
  else
    printf '{"v":1,"at":"%s","questions":[{"identity":"q-1","session":"` + decideStubRaiser + `","id":"0000000007","relation":"addressee","addressee":{"typed":true,"kind":"session","name":"%s"}}]}\n' "$staged" "$staged"
  fi
  exit 0 ;;
"status "*)
  printf '{}\n'; exit 0 ;;
"decisions list")
  if [ -f "$KOTO_HOME/stub-decision" ]; then
    read id outcome < "$KOTO_HOME/stub-decision"
    printf '{"v":1,"session":"%s","decisions":[{"session":"%s","id":"%s","status":"in-effect","decision":{"id":"%s","kind":"accept","outcome":"%s","time":"2026-12-14T10:00:00.000Z"}}]}\n' "$staged" "$staged" "$id" "$id" "$outcome"
  else
    printf '{"v":1,"session":"%s","decisions":[]}\n' "$staged"
  fi
  exit 0 ;;
"decisions record")
  outcome=""; prev=""
  for a in "$@"; do
    if [ "$prev" = "--outcome" ]; then outcome="$a"; fi
    prev="$a"
  done
  printf '0000000001 %s\n' "$outcome" > "$KOTO_HOME/stub-decision"
  printf '{"v":1,"session":"%s","id":"0000000001","status":"in-effect"}\n' "$staged"; exit 0 ;;
"decisions answer")
  if [ -s "$HOME/` + decideStubKillFile + `" ]; then
    : > "$HOME/` + decideStubKillFile + `"
    kill -9 "$PPID"
    exit 3
  fi
  printf '0000000002\n' > "$KOTO_HOME/stub-answer"
  printf '{"v":1,"session":"%s","id":"0000000002","status":"in-effect"}\n' "$staged"; exit 0 ;;
"session pin")
  printf '{}\n'; exit 0 ;;
esac
echo "koto: stubbed by the functional suite" >&2
exit 3
`
	return os.WriteFile(filepath.Join(dir, "koto"), []byte(script), 0o755)
}

func niwaIsKilledAtTheNextAnswer(ctx context.Context) error {
	return os.WriteFile(filepath.Join(getState(ctx).homeDir, decideStubKillFile), []byte("1\n"), 0o600)
}

// niwaWasKilled tells a run a signal ended, whose exit code is -1, from one that
// failed by itself.
func niwaWasKilled(ctx context.Context) error {
	s := getState(ctx)
	if s.exitCode != -1 {
		return fmt.Errorf("niwa exited %d, want it killed\n%s%s", s.exitCode, s.stdout, s.stderr)
	}
	return nil
}

func theStagedDocumentIsntMarked(ctx context.Context, handle, ws string) error {
	rec, err := watch.LoadStagedRecord(decideWorkspaceRoot(getState(ctx), ws), handle)
	if err != nil {
		return err
	}
	if rec.Decided != nil {
		return fmt.Errorf("the record of %s is marked %q", handle, rec.Decided.Outcome)
	}
	return nil
}

func theStagedDocumentIsMarked(ctx context.Context, handle, ws, outcome string) error {
	s := getState(ctx)
	rec, err := watch.LoadStagedRecord(decideWorkspaceRoot(s, ws), handle)
	if err != nil {
		return err
	}
	if rec.Decided == nil {
		return fmt.Errorf("the record of %s isn't marked decided", handle)
	}
	if rec.Decided.Outcome != outcome {
		return fmt.Errorf("the record of %s is marked %q, want %q", handle, rec.Decided.Outcome, outcome)
	}
	return nil
}

func theDecidedStoreHoldsTheStubDecisionAndAnswer(ctx context.Context, handle, ws string) error {
	s := getState(ctx)
	store, err := decideStore(s, ws, handle)
	if err != nil {
		return err
	}
	for _, name := range []string{"stub-decision", "stub-answer"} {
		if _, err := os.Stat(filepath.Join(store.Decided(), name)); err != nil {
			return fmt.Errorf("decided/ lacks %s: %w", name, err)
		}
		if _, err := os.Stat(filepath.Join(store.Live, name)); err == nil {
			return fmt.Errorf("koto wrote %s into live/", name)
		}
	}
	return nil
}

func theDraftExportHolds(ctx context.Context, handle, ws, rel string) error {
	s := getState(ctx)
	path := filepath.Join(hostdir.WorkspaceDir(s.homeDir, decideWorkspaceRoot(s, ws)), watch.DraftsDirName, handle, rel)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("the export lacks %s: %w", rel, err)
	}
	return nil
}

func theLiveStoreIsReadOnly(ctx context.Context, handle, ws string) error {
	s := getState(ctx)
	store, err := decideStore(s, ws, handle)
	if err != nil {
		return err
	}
	fi, err := os.Stat(store.Live)
	if err != nil {
		return err
	}
	if fi.Mode().Perm() != 0o500 {
		return fmt.Errorf("live/ mode is %v, want 0500", fi.Mode().Perm())
	}
	return nil
}

func theStagedDocumentNamesACoordinator(ctx context.Context, handle, ws, session, dispatch string) error {
	s := getState(ctx)
	root := decideWorkspaceRoot(s, ws)
	rec, err := watch.LoadStagedRecord(root, handle)
	if err != nil {
		return err
	}
	rec.EligibleCoordinator = &watch.EligibleCoordinator{SessionID: session, DispatchID: dispatch}
	return watch.SaveStagedRecord(root, rec)
}

// sessionWasDispatchedHoldingCallerKey writes the dispatch mapping niwa
// dispatch writes for a session, with the hash of the caller key it minted,
// so a niwa run holding that key is bound to the session.
func sessionWasDispatchedHoldingCallerKey(ctx context.Context, session, ws, key string) error {
	s := getState(ctx)
	sum := sha256.Sum256([]byte(key))
	return workspace.WriteSessionMapping(decideWorkspaceRoot(s, ws), workspace.SessionMapping{
		SessionID: session, InstanceName: ws, InstancePath: decideWorkspaceRoot(s, ws),
		Origin: workspace.MappingOriginDispatch, CallerKeySHA256: hex.EncodeToString(sum[:]),
	})
}

// iRunFromWorkspaceHoldingCallerKey runs a command from the workspace the
// way a dispatched session's command runs: with the caller key its dispatch
// minted, for this one command.
func iRunFromWorkspaceHoldingCallerKey(ctx context.Context, command, ws, key string) (context.Context, error) {
	s := getState(ctx)
	prev, had := s.envOverrides[config.CallerKeyEnv]
	s.envOverrides[config.CallerKeyEnv] = key
	defer func() {
		if had {
			s.envOverrides[config.CallerKeyEnv] = prev
		} else {
			delete(s.envOverrides, config.CallerKeyEnv)
		}
	}()
	return iRunFromWorkspace(ctx, command, ws)
}

func theStagedDocumentWasDecidedBy(ctx context.Context, handle, ws, decider, auth string) error {
	s := getState(ctx)
	rec, err := watch.LoadStagedRecord(decideWorkspaceRoot(s, ws), handle)
	if err != nil {
		return err
	}
	if rec.Decided == nil || rec.Decided.Decider != decider || rec.Decided.Authority != auth {
		return fmt.Errorf("the record of %s was decided as %+v, want %s with authority %s", handle, rec.Decided, decider, auth)
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "koto-stub-calls.log"))
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), "--by "+decider+" ") {
		return fmt.Errorf("koto didn't record %s as the decider; calls:\n%s", decider, data)
	}
	return nil
}

func theStubKotoRecordedDecisions(ctx context.Context, n int) error {
	s := getState(ctx)
	data, err := os.ReadFile(filepath.Join(s.homeDir, "koto-stub-calls.log"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	got := strings.Count(string(data), "|decisions record ")
	if got != n {
		return fmt.Errorf("the stub koto recorded %d decisions, want %d; calls:\n%s", got, n, data)
	}
	return nil
}
