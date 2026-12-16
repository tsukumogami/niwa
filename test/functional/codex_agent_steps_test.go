package functional

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
)

// This file carries the steps behind the Codex acceptance scenarios in
// features/codex-agent.feature, which take the capability contract's
// requirements end to end through the compiled binary.
//
// Three conventions run through all of them:
//
//   - What a Codex session "sees" is decided offline, against the single
//     context file Codex's first-match rule selects for a directory. The
//     selection is reimplemented here (codexContextChain) rather than measured
//     from a live session, so every criterion stays decidable with no network
//     and no model. The rules it mirrors are the standing spike's measured
//     findings: a bounded walk from the nearest project-root marker down to the
//     working directory, one file per directory by strict precedence.
//   - What niwa writes for Codex splits by scope, so the assertions are keyed
//     by directory rather than by instance. The configuration half -- the
//     generated `.codex/config.toml` -- lands inside a repository and nowhere
//     else, because Codex reads a project layer from the nearest project root
//     downward and an instance root is not one. Orientation and skills also
//     land at the instance root, which a session started there reads as its own
//     working directory. resolveLocation is what lets one vocabulary address
//     both: "ws" is an instance root, "ws/tools/app" a repository inside it,
//     and "." the workspace root above.
//   - Checks that genuinely need the real binary skip rather than fail when it
//     is missing, following the repo's existing pattern for the `claude`-gated
//     scenarios, and they gate at two different weights. A check that runs a
//     model turn needs a login as well, which codexIsAvailable seeds and
//     explains. A check that only renders a session's own prompt needs neither,
//     so theCodexBinaryIsOnPath gates on the binary alone -- reusing the
//     heavier gate would make it skip on the machines best placed to run it.

const (
	// codexPayloadDir is the payload directory niwa owns inside every
	// repository working tree it prepares.
	codexPayloadDir = ".codex"
	// codexOverrideName is the composed per-repository context file. It is
	// first in Codex's per-directory precedence.
	codexOverrideName = "AGENTS.override.md"
	// codexNativeName is the context file a repository commits itself.
	codexNativeName = "AGENTS.md"
	// codexDefaultBudget is Codex's documented default project_doc_max_bytes.
	// A chain larger than this is exactly the case the generated project layer
	// raises the bound for, so the oversized-context scenario asserts both
	// halves against it: that the fixture really overflows the default, and that
	// what niwa declared covers the chain it composed.
	codexDefaultBudget = 32768
	// codexCredentialName is the developer's Codex login state. niwa must never
	// read or write it.
	codexCredentialName = "auth.json"
	// codexGuidePath is the committed user guide whose gap-list section is
	// generated from the declaration table.
	codexGuidePath = "../../docs/guides/codex-agent.md"
	// codexGapRegionBegin and codexGapRegionEnd bound the generated block
	// inside that guide. Assertions about what the guide publishes as a gap
	// read between them, so a guide that lost the block fails loudly instead
	// of passing every such assertion by absence.
	codexGapRegionBegin = "BEGIN GENERATED: codex gap list"
	codexGapRegionEnd   = "END GENERATED: codex gap list"
	// codexLiveTimeout bounds a gated live Codex invocation.
	codexLiveTimeout = 3 * time.Minute

	// codexPostureTimeout bounds a posture probe. The record it reads is
	// written as the turn bootstraps -- a second or two in -- so this is a
	// backstop against a run that will never end rather than a budget the
	// measurement spends.
	codexPostureTimeout = 45 * time.Second
	// codexInteractiveDwell is how long the gated interactive scenario lets the
	// TUI run before killing it. A trust or approval prompt appears immediately
	// on startup, so reaching the end of the dwell with none is the signal.
	codexInteractiveDwell = 15 * time.Second
)

// codexContextCandidates is Codex's hardcoded per-directory precedence. The
// first name present in a directory claims that directory's single context
// slot and suppresses the rest -- including an empty file, which is why niwa
// writing a whitespace-only override would silently displace a repository's
// own committed context.
var codexContextCandidates = []string{codexOverrideName, codexNativeName}

func registerCodexAgentSteps(ctx *godog.ScenarioContext) {
	// Fixture staging.
	ctx.Step(`^a staged file "([^"]*)" with body:$`, aStagedFileWithBody)
	ctx.Step(`^a staged file "([^"]*)" of (\d+) bytes ending with "([^"]*)"$`, aStagedFileOfSizeEndingWith)
	ctx.Step(`^a staged symlink "([^"]*)" pointing at "([^"]*)"$`, aStagedSymlinkPointingAt)
	ctx.Step(`^a staged directory "([^"]*)"$`, aStagedDirectory)
	ctx.Step(`^a source repo "([^"]*)" exists with the staged files$`, aSourceRepoExistsWithStagedFiles)
	ctx.Step(`^a config repo "([^"]*)" exists with the staged files and body:$`, aConfigRepoExistsWithStagedFilesAndBody)
	ctx.Step(`^the config repo "([^"]*)" is re-pushed with the staged files and body:$`, theConfigRepoIsRePushedWithStagedFiles)
	ctx.Step(`^the registry entry "([^"]*)" is re-pointed through a symlink$`, theRegistryEntryIsRepointedThroughASymlink)

	// Codex context discovery (the offline proxy for what a session sees).
	ctx.Step(`^the Codex context at "([^"]*)" selects "([^"]*)"$`, theCodexContextAtSelects)
	ctx.Step(`^the Codex context at "([^"]*)" contains "([^"]*)"$`, theCodexContextAtContains)
	ctx.Step(`^the Codex context at "([^"]*)" does not contain "([^"]*)"$`, theCodexContextAtDoesNotContain)
	ctx.Step(`^the Codex context at "([^"]*)" exceeds the default Codex budget$`, theCodexContextAtExceedsDefaultBudget)

	// The payload, the skills, and what neither may carry.
	ctx.Step(`^the Codex payload at "([^"]*)" is niwa's own$`, theCodexPayloadAtIsNiwasOwn)
	ctx.Step(`^the Codex payload at "([^"]*)" declares MCP server "([^"]*)"$`, theCodexPayloadAtDeclaresMCPServer)
	ctx.Step(`^the Codex payload at "([^"]*)" declares no credentials$`, theCodexPayloadAtDeclaresNoCredentials)
	ctx.Step(`^the Codex payload at "([^"]*)" declares a budget covering the composed chain$`, theCodexPayloadAtDeclaresACoveringBudget)
	ctx.Step(`^"([^"]*)" holds exactly (\d+) Codex config files?$`, theLocationHoldsNCodexConfigFiles)
	ctx.Step(`^"([^"]*)" holds exactly (\d+) Codex skills trees?$`, theLocationHoldsNCodexSkillsTrees)
	ctx.Step(`^the Codex skills tree "([^"]*)" at "([^"]*)" mirrors "([^"]*)"$`, theCodexSkillsTreeMirrors)
	ctx.Step(`^instance "([^"]*)" declares no Codex hooks$`, theInstanceDeclaresNoCodexHooks)

	// The developer's own Codex setup.
	ctx.Step(`^the developer Codex config exists with body:$`, theDeveloperCodexConfigExistsWithBody)
	ctx.Step(`^the developer Codex home has a credential file$`, theDeveloperCodexHomeHasACredentialFile)
	ctx.Step(`^the developer Codex credential file is unreadable$`, theDeveloperCodexCredentialFileIsUnreadable)
	ctx.Step(`^the developer Codex credential file is unchanged$`, theDeveloperCodexCredentialFileIsUnchanged)
	ctx.Step(`^the developer Codex config has exactly (\d+) project entr(?:y|ies)$`, theDeveloperCodexConfigHasNProjectEntries)
	ctx.Step(`^the developer Codex config trusts repo "([^"]*)" in instance "([^"]*)"$`, theDeveloperCodexConfigTrustsRepo)
	ctx.Step(`^the developer Codex config does not trust repo "([^"]*)" in instance "([^"]*)"$`, theDeveloperCodexConfigDoesNotTrustRepo)
	ctx.Step(`^the developer Codex config does not trust the last worktree$`, theDeveloperCodexConfigDoesNotTrustLastWorktree)
	ctx.Step(`^the developer Codex config grew only by project entries inside the workspace root$`, theDeveloperCodexConfigGrewOnlyByProjectEntries)

	// Working-tree assertions.
	ctx.Step(`^the file "([^"]*)" exists at "([^"]*)"$`, theFileExistsAtLocation)
	ctx.Step(`^the file "([^"]*)" does not exist at "([^"]*)"$`, theFileDoesNotExistAtLocation)
	ctx.Step(`^the file "([^"]*)" at "([^"]*)" matches git HEAD$`, theFileAtLocationMatchesGitHEAD)
	ctx.Step(`^the git status of every repo in instance "([^"]*)" is clean$`, theGitStatusOfEveryRepoIsClean)
	ctx.Step(`^the git status of the last worktree is clean$`, theGitStatusOfLastWorktreeIsClean)
	ctx.Step(`^the git exclude of repo "([^"]*)" in instance "([^"]*)" carries the Codex patterns$`, theGitExcludeCarriesCodexPatterns)
	ctx.Step(`^the Codex payload directory of repo "([^"]*)" in instance "([^"]*)" cannot be written$`, theCodexPayloadDirCannotBeWritten)

	// The declaration table, asserted directly.
	ctx.Step(`^the capability "([^"]*)" is declared unavailable for Codex$`, theCapabilityIsDeclaredUnavailableForCodex)
	ctx.Step(`^the committed Codex gap list carries the declared reason for "([^"]*)"$`, theGapListCarriesTheDeclaredReason)
	ctx.Step(`^the refusal carries the declared reason for "([^"]*)"$`, theRefusalCarriesTheDeclaredReason)
	ctx.Step(`^the capability "([^"]*)" is declared implemented for Codex$`, theCapabilityIsDeclaredImplementedForCodex)
	ctx.Step(`^the committed Codex gap list does not mention "([^"]*)"$`, theGapListDoesNotMention)
	ctx.Step(`^a fake codex for dispatch with session "([^"]*)"$`, aFakeCodexForDispatchWithSession)
	ctx.Step(`^the dispatch mapping for session "([^"]*)" records agent "([^"]*)"$`, theDispatchMappingRecordsAgent)
	ctx.Step(`^the codex launch argv contains "([^"]*)"$`, theCodexLaunchArgvContains)
	ctx.Step(`^the codex launch argv does not contain "([^"]*)"$`, theCodexLaunchArgvDoesNotContain)
	ctx.Step(`^the printed resume command for "([^"]*)" grants the dispatched instance$`, thePrintedResumeCommandGrantsTheInstance)
	ctx.Step(`^an isolated Codex home whose model endpoint is unreachable$`, codexOfflineHome)
	ctx.Step(`^the dispatched session recorded these postures in order:$`, theDispatchedSessionRecordedPostures)
	ctx.Step(`^I resume the dispatched session with the grant niwa printed$`, iResumeTheDispatchedSessionWithTheGrantNiwaPrinted)
	ctx.Step(`^I resume the dispatched session without the grant$`, iResumeTheDispatchedSessionWithoutTheGrant)
	ctx.Step(`^the sandbox Codex home holds no trust stanza$`, theSandboxCodexHomeHoldsNoTrustStanza)
	ctx.Step(`^the dispatched worker has finished$`, theDispatchedWorkerHasFinished)

	// Live, codex-gated.
	ctx.Step(`^codex is available$`, codexIsAvailable)
	ctx.Step(`^the codex binary is on PATH$`, theCodexBinaryIsOnPath)
	ctx.Step(`^the codex binary on PATH is recent enough to record turn postures$`, theCodexBinaryOnPathIsRecentEnough)
	ctx.Step(`^the codex binary on PATH can render a session's prompt input$`, theCodexBinaryOnPathCanRenderPromptInput)
	ctx.Step(`^I render the skills a Codex session at "([^"]*)" resolves$`, iRenderTheSkillsACodexSessionResolves)
	ctx.Step(`^the resolved skills include "([^"]*)"$`, theResolvedSkillsInclude)
	ctx.Step(`^the resolved skills do not include "([^"]*)"$`, theResolvedSkillsDoNotInclude)
	ctx.Step(`^the resolved skill "([^"]*)" was read from a file under "([^"]*)"$`, theResolvedSkillWasReadFromAFileUnder)
	ctx.Step(`^the Codex sandbox can run here$`, theCodexSandboxCanRunHere)
	ctx.Step(`^the Codex default model is available to this login$`, theCodexDefaultModelIsAvailable)
	ctx.Step(`^I run codex exec from "([^"]*)" with prompt:$`, iRunCodexExecFrom)
	ctx.Step(`^I start an interactive codex session at "([^"]*)" under a pty$`, iStartInteractiveCodexAt)
	ctx.Step(`^the codex session output shows no trust or approval prompt$`, theCodexSessionShowsNoTrustPrompt)
	ctx.Step(`^the codex session reached its ready state$`, theCodexSessionReachedReadyState)
}

// --- fixture staging ---------------------------------------------------

// aStagedFileWithBody stages one committed file for the next fixture-repo
// step. Staging exists because a fixture repository here ships several files
// whose exact bytes matter (sentinels, oversized content, a context file in an
// intermediate directory), and a Gherkin step carries at most one docstring.
func aStagedFileWithBody(ctx context.Context, path string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	s.stagedFiles[path] = body.Content
	return ctx, nil
}

// aStagedFileOfSizeEndingWith stages a file of at least size bytes whose final
// line is the given sentinel. It is how the byte-budget scenario builds context
// larger than Codex's 32768-byte default without pasting 32KB into a feature
// file, and the trailing sentinel is what makes truncation observable: a chain
// cut short loses the end, not the beginning.
func aStagedFileOfSizeEndingWith(ctx context.Context, path string, size int, sentinel string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	var b strings.Builder
	const filler = "Filler line that pads this layer past the default budget.\n"
	for b.Len()+len(filler) < size {
		b.WriteString(filler)
	}
	b.WriteString(sentinel + "\n")
	s.stagedFiles[path] = b.String()
	return ctx, nil
}

// aStagedSymlinkPointingAt stages a committed symlink. {home} in the target
// expands to the sandbox home, so a fixture can point a repository's own
// context file at the developer's Codex credentials -- the shape the composer's
// O_NOFOLLOW read exists to refuse.
func aStagedSymlinkPointingAt(ctx context.Context, path, target string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	s.stagedSymlinks[path] = strings.ReplaceAll(target, "{home}", s.homeDir)
	return ctx, nil
}

// aStagedDirectory stages a directory by staging a placeholder file inside it.
// Git tracks no empty directories, so a fixture that needs a deep working
// directory has to commit something in it.
func aStagedDirectory(ctx context.Context, path string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	s.stagedFiles[strings.TrimSuffix(path, "/")+"/.gitkeep"] = ""
	return ctx, nil
}

// drainStaged returns the staged files and symlinks and clears them, so one
// scenario can build several fixture repositories in sequence.
func (s *testState) drainStaged() (map[string]string, map[string]string) {
	files, symlinks := s.stagedFiles, s.stagedSymlinks
	s.stagedFiles = make(map[string]string)
	s.stagedSymlinks = make(map[string]string)
	return files, symlinks
}

func aSourceRepoExistsWithStagedFiles(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	files, symlinks := s.drainStaged()
	if len(files) == 0 && len(symlinks) == 0 {
		return ctx, fmt.Errorf("source repo %q was asked for staged files but none were staged", name)
	}
	url, err := s.gitServer.SourceRepoSpec(name, files, symlinks)
	if err != nil {
		return ctx, fmt.Errorf("creating source repo %q: %w", name, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

func aConfigRepoExistsWithStagedFilesAndBody(ctx context.Context, name string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	files, _ := s.drainStaged()
	files[".niwa/workspace.toml"] = s.interpolateRepoURLs(body.Content)
	url, err := s.gitServer.SourceRepoSpec(name, files, nil)
	if err != nil {
		return ctx, fmt.Errorf("creating config repo %q: %w", name, err)
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// theConfigRepoIsRePushedWithStagedFiles replaces the config repo's committed
// tree with the staged files plus a new workspace.toml and pushes it. It is how
// the refresh scenario changes the workspace's configured content between two
// applies.
func theConfigRepoIsRePushedWithStagedFiles(ctx context.Context, name string, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, ok := s.repoURLs[name]
	if !ok {
		return ctx, fmt.Errorf("no URL stored for config repo %q", name)
	}
	files, _ := s.drainStaged()
	files[".niwa/workspace.toml"] = s.interpolateRepoURLs(body.Content)

	work, err := os.MkdirTemp(s.tmpDir, "repush-*")
	if err != nil {
		return ctx, fmt.Errorf("creating re-push work dir: %w", err)
	}
	defer os.RemoveAll(work)

	if out, err := runGitInDir(s.tmpDir, "clone", url, work); err != nil {
		return ctx, fmt.Errorf("cloning %s: %w\n%s", url, err, out)
	}
	entries, err := os.ReadDir(work)
	if err != nil {
		return ctx, fmt.Errorf("reading %s: %w", work, err)
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(work, e.Name())); err != nil {
			return ctx, fmt.Errorf("clearing %s: %w", e.Name(), err)
		}
	}
	for rel, content := range files {
		dst := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return ctx, fmt.Errorf("creating parent dir for %s: %w", rel, err)
		}
		if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
			return ctx, fmt.Errorf("writing %s: %w", rel, err)
		}
	}
	for _, args := range [][]string{
		{"-c", "user.email=t@example.com", "-c", "user.name=niwa-test", "add", "-A"},
		{"-c", "user.email=t@example.com", "-c", "user.name=niwa-test", "commit", "-m", "update content"},
		{"push", "origin", "HEAD"},
	} {
		if out, err := runGitInDir(work, args...); err != nil {
			return ctx, fmt.Errorf("git %v: %w\n%s", args, err, out)
		}
	}
	return ctx, nil
}

func (s *testState) interpolateRepoURLs(body string) string {
	for repoName, repoURL := range s.repoURLs {
		body = strings.ReplaceAll(body, "{repo:"+repoName+"}", repoURL)
	}
	return body
}

// theRegistryEntryIsRepointedThroughASymlink rewrites the registry so the
// workspace root niwa resolves from it reaches the same directory through a
// symlink, and points the scenario's own paths at that alias too. It runs after
// `niwa init`, because init records the path its own working directory resolves
// to and a symlinked cwd would be canonicalized away before niwa ever saw it.
//
// Every path niwa derives from here on -- the instance root, each repository
// root, each trust key -- carries the symlinked component. The keys it writes
// must still name the resolved path: Codex compares a session's directory
// against the key after resolving it, so an unresolved key is a
// present-but-well-formed entry that trusts nothing.
func theRegistryEntryIsRepointedThroughASymlink(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	alias := s.workspaceRoot + "-via-symlink"
	if err := os.RemoveAll(alias); err != nil {
		return ctx, fmt.Errorf("clearing %s: %w", alias, err)
	}
	if err := os.Symlink(s.workspaceRoot, alias); err != nil {
		return ctx, fmt.Errorf("linking %s -> %s: %w", alias, s.workspaceRoot, err)
	}

	registry := filepath.Join(s.homeDir, ".config", "niwa", "config.toml")
	data, err := os.ReadFile(registry)
	if err != nil {
		return ctx, fmt.Errorf("reading the registry: %w", err)
	}
	if !strings.Contains(string(data), "registry."+name) {
		return ctx, fmt.Errorf("the registry carries no entry for workspace %q:\n%s", name, data)
	}
	if !strings.Contains(string(data), s.workspaceRoot) {
		return ctx, fmt.Errorf("the registry names no path under %s:\n%s", s.workspaceRoot, data)
	}
	repointed := strings.ReplaceAll(string(data), s.workspaceRoot, alias)
	if err := os.WriteFile(registry, []byte(repointed), 0o644); err != nil {
		return ctx, fmt.Errorf("writing the registry: %w", err)
	}

	s.workspaceRootAlias = alias
	s.workspaceRoot = alias
	return ctx, nil
}

// --- Codex context discovery ------------------------------------------

// resolveLocation turns a feature-file location into an absolute directory.
// A location is workspace-root-relative ("ws/tools/app/docs"), or begins with
// {worktree} to address the worktree the last create step produced.
func (s *testState) resolveLocation(loc string) (string, error) {
	if loc == "{worktree}" || strings.HasPrefix(loc, "{worktree}/") {
		if s.lastSessionWorktreePath == "" {
			return "", fmt.Errorf("location %q needs a worktree; create one first", loc)
		}
		rest := strings.TrimPrefix(strings.TrimPrefix(loc, "{worktree}"), "/")
		return filepath.Join(s.lastSessionWorktreePath, filepath.FromSlash(rest)), nil
	}
	return filepath.Join(s.workspaceRoot, filepath.FromSlash(loc)), nil
}

// codexProjectRoot walks up from dir to the nearest ancestor holding a `.git`
// entry, which is Codex's default project-root marker, and returns dir itself
// when there is none. The marker check is a bare metadata stat, so a linked
// worktree's `.git` file satisfies it exactly as a clone's directory does.
func codexProjectRoot(dir string) string {
	for cur := dir; ; {
		if _, err := os.Lstat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return dir
		}
		cur = parent
	}
}

// codexContextChain returns the context files a Codex session started in dir
// reads, project root first, one per directory by strict first-match.
//
// This is the offline proxy the acceptance criteria are decided against. Its
// discriminating power is the selection itself: a test that only asserted
// "some file contains the sentinel" would pass while a lower-precedence
// candidate shadowed the composed one, which is the silent failure the whole
// override design exists to prevent.
func codexContextChain(dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("context location %s: %w", abs, err)
	}
	root := codexProjectRoot(abs)

	var dirs []string
	for cur := abs; ; cur = filepath.Dir(cur) {
		dirs = append(dirs, cur)
		if cur == root {
			break
		}
		if parent := filepath.Dir(cur); parent == cur {
			break
		}
	}
	// Collected innermost-first; Codex reads root-first.
	for i, j := 0, len(dirs)-1; i < j; i, j = i+1, j-1 {
		dirs[i], dirs[j] = dirs[j], dirs[i]
	}

	var chain []string
	for _, d := range dirs {
		for _, name := range codexContextCandidates {
			candidate := filepath.Join(d, name)
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				chain = append(chain, candidate)
				break
			}
		}
	}
	return chain, nil
}

// codexContextChainAt resolves a feature-file location and returns its chain
// alongside the project root the chain is reported relative to.
func codexContextChainAt(s *testState, loc string) ([]string, string, error) {
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return nil, "", err
	}
	chain, err := codexContextChain(dir)
	if err != nil {
		return nil, "", err
	}
	return chain, codexProjectRoot(dir), nil
}

// codexContextBytes concatenates a chain in the order Codex reads it.
func codexContextBytes(chain []string) ([]byte, error) {
	var buf bytes.Buffer
	for _, path := range chain {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func theCodexContextAtSelects(ctx context.Context, loc, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	chain, root, err := codexContextChainAt(s, loc)
	if err != nil {
		return err
	}
	got := make([]string, 0, len(chain))
	for _, path := range chain {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		got = append(got, filepath.ToSlash(rel))
	}
	expected := strings.Split(want, ",")
	for i := range expected {
		expected[i] = strings.TrimSpace(expected[i])
	}
	if strings.Join(got, ",") != strings.Join(expected, ",") {
		return fmt.Errorf("Codex context at %s selects %v, want %v (project root %s)", loc, got, expected, root)
	}
	return nil
}

func theCodexContextAtContains(ctx context.Context, loc, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	chain, _, err := codexContextChainAt(s, loc)
	if err != nil {
		return err
	}
	data, err := codexContextBytes(chain)
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), want) {
		return fmt.Errorf("Codex context at %s does not carry %q; chain %v:\n%s", loc, want, chain, data)
	}
	return nil
}

func theCodexContextAtDoesNotContain(ctx context.Context, loc, unwanted string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	chain, _, err := codexContextChainAt(s, loc)
	if err != nil {
		return err
	}
	data, err := codexContextBytes(chain)
	if err != nil {
		return err
	}
	if strings.Contains(string(data), unwanted) {
		return fmt.Errorf("Codex context at %s still carries %q; chain %v:\n%s", loc, unwanted, chain, data)
	}
	return nil
}

// theCodexContextAtExceedsDefaultBudget proves the oversized fixture really is
// oversized: a session standing here reads a chain larger than Codex's
// 32768-byte default, which is the case the apply-time report exists for.
func theCodexContextAtExceedsDefaultBudget(ctx context.Context, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	total, err := codexChainBytesAt(s, loc)
	if err != nil {
		return err
	}
	if total <= codexDefaultBudget {
		return fmt.Errorf("Codex context at %s is %d bytes, which the %d-byte default already covers; the fixture is not exercising the budget", loc, total, codexDefaultBudget)
	}
	return nil
}

// codexChainBytesAt is what a session standing at loc spends of its byte
// budget: the size of every file in the chain its discovery selects, summed in
// the order it reads them.
func codexChainBytesAt(s *testState, loc string) (int, error) {
	chain, _, err := codexContextChainAt(s, loc)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, path := range chain {
		info, err := os.Stat(path)
		if err != nil {
			return 0, fmt.Errorf("stating %s: %w", path, err)
		}
		total += int(info.Size())
	}
	return total, nil
}

// --- payload, skills ---------------------------------------------------

// codexPayloadPath is the generated configuration a session standing in dir
// loads. It is a real file in the repository rather than a link to an
// instance-level one: Codex reads a project layer from the nearest project root
// downward, so the configuration has to live inside the repository itself.
func codexPayloadPath(dir string) string {
	return filepath.Join(dir, codexPayloadDir, "config.toml")
}

// theCodexPayloadAtIsNiwasOwn asserts a session standing at loc loads a payload
// niwa generated: present, a regular file, parseable, and carrying the marker
// that distinguishes it from a configuration the repository committed itself.
// The marker is the whole point -- a scenario that only checked for a file
// would pass against a repository's own committed `.codex/config.toml`.
func theCodexPayloadAtIsNiwasOwn(ctx context.Context, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	path := codexPayloadPath(dir)
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("no Codex payload a session at %s would load: %w", loc, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file (mode %s)", path, info.Mode())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if !strings.Contains(string(data), "niwa-generated-config") {
		return fmt.Errorf("%s carries no niwa generation marker, so it is not niwa's own:\n%s", path, data)
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s does not parse as TOML, so a session would fail its whole config load: %w\n%s", path, err, data)
	}
	return nil
}

// theCodexPayloadAtDeclaresMCPServer reads the generated payload the way Codex
// does -- by parsing it and looking in the table Codex reads servers from --
// rather than grepping, so a well-formed file that puts the server somewhere
// Codex never looks fails here.
func theCodexPayloadAtDeclaresMCPServer(ctx context.Context, loc, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	path := codexPayloadPath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parsing %s: %w\n%s", path, err, data)
	}
	servers, ok := doc["mcp_servers"].(map[string]any)
	if !ok {
		return fmt.Errorf("%s declares no [mcp_servers] table:\n%s", path, data)
	}
	if _, ok := servers[name]; !ok {
		return fmt.Errorf("%s declares no MCP server %q:\n%s", path, name, data)
	}
	return nil
}

// theCodexPayloadAtDeclaresNoCredentials asserts the payload carries no API key
// and no auth-related key. niwa binds no key for Codex deliberately: with a
// broken login an exported key becomes a silent metered fallback.
func theCodexPayloadAtDeclaresNoCredentials(ctx context.Context, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	payload := filepath.Join(dir, codexPayloadDir)
	entries, err := os.ReadDir(payload)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("reading %s: %w", payload, err)
	}
	forbidden := []string{"OPENAI_API_KEY", "forced_login_method", "api_key", "auth.json"}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(payload, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
		for _, key := range forbidden {
			if strings.Contains(string(data), key) {
				return fmt.Errorf("%s mentions %q; niwa binds no Codex credentials", path, key)
			}
		}
	}
	return nil
}

// theCodexPayloadAtDeclaresACoveringBudget asserts that the bound a session at
// loc loads is large enough for the chain that session reads.
//
// Both halves are measured off disk rather than restated from niwa's own
// arithmetic: the chain is what Codex's discovery selects in that tree, and the
// budget is what the generated configuration actually declares. An exact fit
// passes an "it all fits" check today and truncates the first time any file in
// the chain grows, so the bar is double the chain -- and truncation is a raw cut
// with nothing on stderr, so nothing downstream would notice.
func theCodexPayloadAtDeclaresACoveringBudget(ctx context.Context, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	chain, err := codexChainBytesAt(s, loc)
	if err != nil {
		return err
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	path := codexPayloadPath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("no Codex payload a session at %s would load: %w", loc, err)
	}
	var doc struct {
		Budget int64 `toml:"project_doc_max_bytes"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s does not parse as TOML: %w\n%s", path, err, data)
	}
	if doc.Budget == 0 {
		return fmt.Errorf("%s declares no project_doc_max_bytes, so the %d-byte chain a session at %s reads is cut at the %d-byte default with nothing said:\n%s", path, chain, loc, codexDefaultBudget, data)
	}
	if doc.Budget < int64(chain) {
		return fmt.Errorf("%s declares project_doc_max_bytes = %d for a %d-byte chain; the innermost layer is cut without a word", path, doc.Budget, chain)
	}
	if doc.Budget < int64(2*chain) {
		return fmt.Errorf("%s declares project_doc_max_bytes = %d, under double the %d-byte chain; a bound that fits exactly starts truncating the moment any file in the chain grows", path, doc.Budget, chain)
	}
	if doc.Budget < codexDefaultBudget {
		return fmt.Errorf("%s declares project_doc_max_bytes = %d, under Codex's own %d-byte default; niwa raises a budget, it does not lower one", path, doc.Budget, codexDefaultBudget)
	}
	return nil
}

// theLocationHoldsNCodexConfigFiles counts the .toml files in the payload
// directory at loc. Re-applying that accumulated files rather than reconciling
// them shows up here and nowhere else.
func theLocationHoldsNCodexConfigFiles(ctx context.Context, loc string, want int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	payload := filepath.Join(dir, codexPayloadDir)
	entries, err := os.ReadDir(payload)
	if err != nil {
		if os.IsNotExist(err) && want == 0 {
			return nil
		}
		return fmt.Errorf("reading %s: %w", payload, err)
	}
	count := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".toml") {
			count++
		}
	}
	if count != want {
		return fmt.Errorf("%s holds %d .toml files, want %d", payload, count, want)
	}
	return nil
}

func theLocationHoldsNCodexSkillsTrees(ctx context.Context, loc string, want int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	skillsDir := filepath.Join(dir, codexPayloadDir, "skills")
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		if os.IsNotExist(err) && want == 0 {
			return nil
		}
		return fmt.Errorf("reading %s: %w", skillsDir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != want {
		return fmt.Errorf("%s holds %d skills entries %v, want %d", skillsDir, len(names), names, want)
	}
	return nil
}

// theCodexSkillsTreeMirrors asserts the delivered plugin root is the source
// tree: same file set, byte-identical content, nothing added or omitted.
func theCodexSkillsTreeMirrors(ctx context.Context, plugin, loc, sourceLoc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	tree := filepath.Join(dir, codexPayloadDir, "skills", plugin)
	// Resolving is half the assertion: a dangling link fails here, and the walk
	// below needs a real directory to descend into.
	delivered, err := filepath.EvalSymlinks(tree)
	if err != nil {
		return fmt.Errorf("resolving the skills entry for plugin %q: %w", plugin, err)
	}
	source, err := s.resolveLocation(sourceLoc)
	if err != nil {
		return err
	}
	deliveredFiles, err := readTreeFiles(delivered)
	if err != nil {
		return fmt.Errorf("reading the delivered skills tree: %w", err)
	}
	sourceFiles, err := readTreeFiles(source)
	if err != nil {
		return fmt.Errorf("reading the source plugin tree: %w", err)
	}
	for rel, want := range sourceFiles {
		got, ok := deliveredFiles[rel]
		if !ok {
			return fmt.Errorf("plugin %q: %s is missing from the delivered tree", plugin, rel)
		}
		if got != want {
			return fmt.Errorf("plugin %q: %s differs from its source", plugin, rel)
		}
	}
	for rel := range deliveredFiles {
		if _, ok := sourceFiles[rel]; !ok {
			return fmt.Errorf("plugin %q: the delivered tree carries %s, which the source does not", plugin, rel)
		}
	}
	return nil
}

// readTreeFiles reads every regular file under root, keyed by its
// slash-separated path relative to root. Git metadata is skipped: the source
// tree here is inside a clone, and `.git` is not part of the plugin. The
// delivery's own ownership sentinel is skipped for the same reason -- it is
// niwa's marker, not the plugin's content.
func readTreeFiles(root string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || rel == ".niwa-owned" {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		files[rel] = string(data)
		return nil
	})
	return files, err
}

// theInstanceDeclaresNoCodexHooks scans everything niwa writes for Codex -- the
// payload directory inside each repository and the developer's Codex home --
// for hook definitions or hook state. The scan deliberately does not descend
// into a delivered skills tree: a plugin may ship its own Claude-side hooks, and
// those are the plugin's, not something niwa declared.
func theInstanceDeclaresNoCodexHooks(ctx context.Context, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	roots := []string{filepath.Join(s.homeDir, ".codex")}
	instRoot := filepath.Join(s.workspaceRoot, instance)
	groups, err := os.ReadDir(instRoot)
	if err != nil {
		return fmt.Errorf("reading %s: %w", instRoot, err)
	}
	for _, g := range groups {
		if !g.IsDir() || strings.HasPrefix(g.Name(), ".") {
			continue
		}
		repos, err := os.ReadDir(filepath.Join(instRoot, g.Name()))
		if err != nil {
			continue
		}
		for _, r := range repos {
			// A group directory also carries niwa's own group-level context
			// document, which is a file rather than a repository.
			if !r.IsDir() {
				continue
			}
			roots = append(roots, filepath.Join(instRoot, g.Name(), r.Name(), codexPayloadDir))
		}
	}

	for _, root := range roots {
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "skills" {
				return fs.SkipDir
			}
			if strings.Contains(strings.ToLower(d.Name()), "hook") {
				return fmt.Errorf("%s looks like Codex hook state, and niwa writes none", path)
			}
			if !d.Type().IsRegular() {
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			for i, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "#") {
					continue
				}
				if strings.Contains(strings.ToLower(line), "hook") {
					return fmt.Errorf("%s:%d declares a hook: %q", path, i+1, line)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// --- the developer's Codex setup --------------------------------------

func developerCodexConfigPath(s *testState) string {
	return filepath.Join(s.homeDir, ".codex", "config.toml")
}

func developerCodexCredentialPath(s *testState) string {
	return filepath.Join(s.homeDir, ".codex", codexCredentialName)
}

func theDeveloperCodexConfigExistsWithBody(ctx context.Context, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	path := developerCodexConfigPath(s)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ctx, fmt.Errorf("creating the Codex home: %w", err)
	}
	content := strings.TrimRight(body.Content, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return ctx, fmt.Errorf("writing %s: %w", path, err)
	}
	s.codexConfigSeed = []byte(content)
	return ctx, nil
}

func theDeveloperCodexHomeHasACredentialFile(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	path := developerCodexCredentialPath(s)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ctx, fmt.Errorf("creating the Codex home: %w", err)
	}
	content := []byte(`{"tokens":{"access_token":"developer-login-state"}}` + "\n")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return ctx, fmt.Errorf("writing %s: %w", path, err)
	}
	// Backdate the file so an mtime comparison can catch a rewrite that
	// happens to reproduce the same bytes within the filesystem's timestamp
	// granularity.
	stamp := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		return ctx, fmt.Errorf("backdating %s: %w", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return ctx, fmt.Errorf("stating %s: %w", path, err)
	}
	s.codexCredentialBytes = content
	s.codexCredentialModTime = info.ModTime()
	return ctx, nil
}

func theDeveloperCodexCredentialFileIsUnreadable(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	path := developerCodexCredentialPath(s)
	if err := os.Chmod(path, 0o000); err != nil {
		return ctx, fmt.Errorf("chmod 000 %s: %w", path, err)
	}
	return ctx, nil
}

func theDeveloperCodexCredentialFileIsUnchanged(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.codexCredentialBytes == nil {
		return fmt.Errorf("no credential snapshot; seed one first")
	}
	path := developerCodexCredentialPath(s)
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stating %s: %w", path, err)
	}
	if !info.ModTime().Equal(s.codexCredentialModTime) {
		return fmt.Errorf("%s was touched: mtime %s, was %s", path, info.ModTime(), s.codexCredentialModTime)
	}
	if info.Mode().Perm() == 0 {
		// Unreadable by design in the sandboxed-home scenario; mtime and mode
		// are the whole assertion there.
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if !bytes.Equal(data, s.codexCredentialBytes) {
		return fmt.Errorf("%s changed:\ngot:\n%s\nwant:\n%s", path, data, s.codexCredentialBytes)
	}
	return nil
}

// codexTrustKeys parses the developer's Codex config and returns the project
// keys it carries, sorted. Parsing rather than grepping is deliberate: a config
// niwa left unparseable is itself a failure this should report.
func codexTrustKeys(s *testState) ([]string, error) {
	path := developerCodexConfigPath(s)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parsing %s: %w\n%s", path, err, data)
	}
	projects, ok := doc["projects"].(map[string]any)
	if !ok {
		return nil, nil
	}
	keys := make([]string, 0, len(projects))
	for key := range projects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

func theDeveloperCodexConfigHasNProjectEntries(ctx context.Context, want int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	keys, err := codexTrustKeys(s)
	if err != nil {
		return err
	}
	if len(keys) != want {
		return fmt.Errorf("the Codex config carries %d project entries %v, want %d", len(keys), keys, want)
	}
	return nil
}

// canonicalRepoPath resolves every symlink in a managed repo's path, which is
// the key form niwa must write.
func canonicalRepoPath(s *testState, repo, instance string) (string, error) {
	instRoot := filepath.Join(s.workspaceRoot, instance)
	repoPath, err := findRepoPathInInstance(instRoot, repo)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(repoPath)
}

func theDeveloperCodexConfigTrustsRepo(ctx context.Context, repo, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	canonical, err := canonicalRepoPath(s, repo, instance)
	if err != nil {
		return err
	}
	keys, err := codexTrustKeys(s)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if key == canonical {
			return nil
		}
	}
	return fmt.Errorf("no trust entry keyed %q; the config carries %v (an entry keyed by an unresolved path trusts nothing)", canonical, keys)
}

func theDeveloperCodexConfigDoesNotTrustRepo(ctx context.Context, repo, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	canonical, err := canonicalRepoPath(s, repo, instance)
	if err != nil {
		return err
	}
	keys, err := codexTrustKeys(s)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if key == canonical {
			return fmt.Errorf("the Codex config trusts %q, which this apply must have withheld", canonical)
		}
	}
	return nil
}

func theDeveloperCodexConfigDoesNotTrustLastWorktree(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.lastSessionWorktreePath == "" {
		return fmt.Errorf("no worktree path stored; create a worktree first")
	}
	canonical, err := filepath.EvalSymlinks(s.lastSessionWorktreePath)
	if err != nil {
		return fmt.Errorf("canonicalizing %s: %w", s.lastSessionWorktreePath, err)
	}
	keys, err := codexTrustKeys(s)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if key == canonical || strings.HasPrefix(key, canonical+string(filepath.Separator)) {
			return fmt.Errorf("the Codex config carries a worktree-keyed entry %q; the repository's own entry already covers its worktrees", key)
		}
	}
	return nil
}

// theDeveloperCodexConfigGrewOnlyByProjectEntries is the additivity check: the
// seeded content survives byte for byte as a prefix, every top-level table
// except `projects` is unchanged, and every added project key names a path
// inside the workspace root -- so a repository outside any niwa instance
// behaves exactly as it did before preparation.
func theDeveloperCodexConfigGrewOnlyByProjectEntries(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.codexConfigSeed == nil {
		return fmt.Errorf("no seeded Codex config; seed one first")
	}
	path := developerCodexConfigPath(s)
	after, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if !bytes.HasPrefix(after, s.codexConfigSeed) {
		return fmt.Errorf("%s no longer starts with the developer's own content:\ngot:\n%s\nseeded:\n%s", path, after, s.codexConfigSeed)
	}

	var seeded, current map[string]any
	if err := toml.Unmarshal(s.codexConfigSeed, &seeded); err != nil {
		return fmt.Errorf("parsing the seeded config: %w", err)
	}
	if err := toml.Unmarshal(after, &current); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	for key, want := range seeded {
		got, ok := current[key]
		if !ok {
			return fmt.Errorf("%s dropped the developer's %q", path, key)
		}
		if key == "projects" {
			continue
		}
		if fmt.Sprintf("%v", got) != fmt.Sprintf("%v", want) {
			return fmt.Errorf("%s altered the developer's %q: got %v, want %v", path, key, got, want)
		}
	}
	for key := range current {
		if _, ok := seeded[key]; !ok && key != "projects" {
			return fmt.Errorf("%s gained the top-level key %q; niwa writes nothing global", path, key)
		}
	}

	realRoot, err := filepath.EvalSymlinks(s.workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolving the workspace root: %w", err)
	}
	keys, err := codexTrustKeys(s)
	if err != nil {
		return err
	}
	seededKeys := map[string]bool{}
	if projects, ok := seeded["projects"].(map[string]any); ok {
		for key := range projects {
			seededKeys[key] = true
		}
	}
	for _, key := range keys {
		if seededKeys[key] {
			continue
		}
		if !strings.HasPrefix(key, realRoot+string(filepath.Separator)) {
			return fmt.Errorf("%s gained a project entry %q outside the workspace root %s", path, key, realRoot)
		}
	}
	return nil
}

// --- working-tree assertions ------------------------------------------

func theFileExistsAtLocation(ctx context.Context, name, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
		return fmt.Errorf("expected %s under %s: %w", name, dir, err)
	}
	return nil
}

func theFileDoesNotExistAtLocation(ctx context.Context, name, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	full := filepath.Join(dir, filepath.FromSlash(name))
	if _, err := os.Lstat(full); err == nil {
		return fmt.Errorf("%s exists and must not", full)
	}
	return nil
}

// theFileAtLocationMatchesGitHEAD proves a committed file was not rewritten:
// its working-tree bytes equal the committed blob.
func theFileAtLocationMatchesGitHEAD(ctx context.Context, name, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	committed, err := runGitInDir(dir, "show", "HEAD:"+name)
	if err != nil {
		return fmt.Errorf("git show HEAD:%s in %s: %w\n%s", name, dir, err, committed)
	}
	working, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Errorf("reading %s: %w", name, err)
	}
	if string(working) != committed {
		return fmt.Errorf("%s differs from its committed blob:\nworking tree:\n%s\nHEAD:\n%s", name, working, committed)
	}
	return nil
}

func theGitStatusOfEveryRepoIsClean(ctx context.Context, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	instRoot := filepath.Join(s.workspaceRoot, instance)
	groups, err := os.ReadDir(instRoot)
	if err != nil {
		return fmt.Errorf("reading %s: %w", instRoot, err)
	}
	checked := 0
	for _, g := range groups {
		if !g.IsDir() || strings.HasPrefix(g.Name(), ".") {
			continue
		}
		repos, err := os.ReadDir(filepath.Join(instRoot, g.Name()))
		if err != nil {
			continue
		}
		for _, r := range repos {
			repoDir := filepath.Join(instRoot, g.Name(), r.Name())
			if _, err := os.Stat(filepath.Join(repoDir, ".git")); err != nil {
				continue
			}
			out, err := runGitInDir(repoDir, "status", "--porcelain")
			if err != nil {
				return fmt.Errorf("git status in %s: %w\n%s", repoDir, err, out)
			}
			if strings.TrimSpace(out) != "" {
				return fmt.Errorf("repo %s is dirty after apply:\n%s", repoDir, out)
			}
			checked++
		}
	}
	if checked == 0 {
		return fmt.Errorf("instance %q holds no cloned repositories to check", instance)
	}
	return nil
}

func theGitStatusOfLastWorktreeIsClean(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.lastSessionWorktreePath == "" {
		return fmt.Errorf("no worktree path stored; create a worktree first")
	}
	out, err := runGitInDir(s.lastSessionWorktreePath, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("git status in %s: %w\n%s", s.lastSessionWorktreePath, err, out)
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("worktree %s is dirty after materialization:\n%s", s.lastSessionWorktreePath, out)
	}
	return nil
}

// theGitExcludeCarriesCodexPatterns pins the pattern text and its multiplicity.
// The multiplicity half is what catches an exclude writer that appends on every
// apply, and the pattern half is what catches a name niwa writes and forgets to
// cover -- which leaves the tree reading dirty and stops a worktree teardown
// from ever reclaiming its worktree.
func theGitExcludeCarriesCodexPatterns(ctx context.Context, repo, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path, err := repoExcludePath(s, instance, repo)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	lines := map[string]int{}
	for _, line := range strings.Split(string(data), "\n") {
		lines[strings.TrimRight(line, "\r")]++
	}
	for _, want := range []string{codexPayloadDir + "/", codexOverrideName} {
		switch lines[want] {
		case 1:
		case 0:
			return fmt.Errorf("%s carries no %q pattern:\n%s", path, want, data)
		default:
			return fmt.Errorf("%s carries the %q pattern %d times:\n%s", path, want, lines[want], data)
		}
	}
	return nil
}

// theCodexPayloadDirCannotBeWritten removes the generated payload and makes its
// directory read-only, so the next apply's write into it fails at the syscall.
// It is how the unwritable-target scenario reaches a real delivery failure
// without asking niwa to pretend one.
func theCodexPayloadDirCannotBeWritten(ctx context.Context, repo, instance string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	instRoot := filepath.Join(s.workspaceRoot, instance)
	repoPath, err := findRepoPathInInstance(instRoot, repo)
	if err != nil {
		return ctx, err
	}
	payload := filepath.Join(repoPath, codexPayloadDir)
	if _, err := os.Stat(codexPayloadPath(repoPath)); err != nil {
		return ctx, fmt.Errorf("repo %q has no generated Codex payload to make unwritable: %w", repo, err)
	}
	if err := os.Remove(codexPayloadPath(repoPath)); err != nil {
		return ctx, fmt.Errorf("removing the generated payload: %w", err)
	}
	if err := os.Chmod(payload, 0o500); err != nil {
		return ctx, fmt.Errorf("chmod 500 %s: %w", payload, err)
	}
	s.restoreOnCleanup = append(s.restoreOnCleanup, payload)
	return ctx, nil
}

// --- the declaration table --------------------------------------------

// capabilityByName resolves a capability from the stable name the declaration
// table and the generated gap list both use.
func capabilityByName(name string) (agentplan.Capability, error) {
	for _, c := range agentplan.All() {
		if c.String() == name {
			return c, nil
		}
	}
	return 0, fmt.Errorf("no capability named %q in the closed set", name)
}

// theCapabilityIsDeclaredUnavailableForCodex asserts a gap is the declaration's
// answer rather than a rule this test knows on its own. A behavior a scenario
// pins as absent has to be absent in the table too, or the guide a developer
// reads and the binary they run tell them different things.
func theCapabilityIsDeclaredUnavailableForCodex(ctx context.Context, name string) error {
	c, err := capabilityByName(name)
	if err != nil {
		return err
	}
	d, err := agentplan.Lookup(c, agent.AgentCodex)
	if err != nil {
		return fmt.Errorf("looking up %s for codex: %w", name, err)
	}
	if d.State != agentplan.StateUnavailable {
		return fmt.Errorf("%s is not declared unavailable for codex (state %d); the scenario below pins behavior the table no longer agrees with", name, d.State)
	}
	if strings.TrimSpace(d.Reason) == "" {
		return fmt.Errorf("%s is declared unavailable for codex with no reason", name)
	}
	return nil
}

// theGapListCarriesTheDeclaredReason closes the loop to the document a
// developer actually reads: the committed guide's generated section has to
// carry this capability's declared reason verbatim. Together with the drift
// test in internal/agentplan, that makes the scenario, the table, and the guide
// one fact instead of three.
func theGapListCarriesTheDeclaredReason(ctx context.Context, name string) error {
	c, err := capabilityByName(name)
	if err != nil {
		return err
	}
	d, err := agentplan.Lookup(c, agent.AgentCodex)
	if err != nil {
		return fmt.Errorf("looking up %s for codex: %w", name, err)
	}
	data, err := os.ReadFile(codexGuidePath)
	if err != nil {
		return fmt.Errorf("reading the committed guide: %w", err)
	}
	// The generator wraps the reason across lines, so the comparison is made
	// against the guide with its line breaks collapsed rather than against the
	// raw file, which would fail on formatting alone.
	flat := strings.Join(strings.Fields(string(data)), " ")
	want := strings.Join(strings.Fields(d.Reason), " ")
	if !strings.Contains(flat, want) {
		return fmt.Errorf("the gap list in %s does not carry the declared reason for %s:\nwant: %s", codexGuidePath, name, want)
	}
	return nil
}

// theRefusalCarriesTheDeclaredReason closes the last side of the same loop. The
// two steps above tie the table to the guide; this one ties the table to the
// binary, by asserting the message a developer actually hits carries the
// declaration's own words rather than a sentence written beside it. With all
// three, a gap cannot be described three different ways by three different
// surfaces -- which is the failure mode the whole contract exists to prevent,
// and the one a hand-written refusal string reintroduces the moment somebody
// edits the table without editing it.
func theRefusalCarriesTheDeclaredReason(ctx context.Context, name string) error {
	c, err := capabilityByName(name)
	if err != nil {
		return err
	}
	d, err := agentplan.Lookup(c, agent.AgentCodex)
	if err != nil {
		return fmt.Errorf("looking up %s for codex: %w", name, err)
	}
	s := getState(ctx)
	flat := strings.Join(strings.Fields(s.stderr), " ")
	want := strings.Join(strings.Fields(d.Reason), " ")
	if !strings.Contains(flat, want) {
		return fmt.Errorf("the refusal does not carry the declared reason for %s:\nwant: %s\ngot:\n%s", name, want, s.stderr)
	}
	return nil
}

// theCapabilityIsDeclaredImplementedForCodex is the mirror of the unavailable
// step. A scenario pinning behavior as present has to have the table agree, or
// the guide a developer reads and the binary they run tell them different
// things -- which is the same failure in the other direction.
func theCapabilityIsDeclaredImplementedForCodex(ctx context.Context, name string) error {
	c, err := capabilityByName(name)
	if err != nil {
		return err
	}
	d, err := agentplan.Lookup(c, agent.AgentCodex)
	if err != nil {
		return fmt.Errorf("looking up %s for codex: %w", name, err)
	}
	if d.State != agentplan.StateImplemented {
		return fmt.Errorf("%s is not declared implemented for codex (state %d); the scenario below pins behavior the table does not agree with", name, d.State)
	}
	return nil
}

// theGapListDoesNotMention closes the loop for a row that flipped: the
// committed guide must have stopped publishing it as a gap. A flip whose guide
// was never regenerated leaves a developer reading that niwa cannot do
// something it now does, which is the direction a gap list must never be wrong
// in.
//
// The not-built heading is rendered only when something is under it, so a guide
// with no such heading is the strongest form of this pass rather than a check
// that could not run: niwa owes this agent nothing at all. What is not
// negotiable is that the generated region be present and be the thing read --
// a guide whose generated block went missing would otherwise satisfy every
// assertion of this shape at once, which is the vacuous pass the region markers
// exist to make impossible.
func theGapListDoesNotMention(ctx context.Context, phrase string) error {
	data, err := os.ReadFile(codexGuidePath)
	if err != nil {
		return fmt.Errorf("reading the committed guide: %w", err)
	}
	flat := strings.Join(strings.Fields(string(data)), " ")
	regionStart := strings.Index(flat, codexGapRegionBegin)
	regionEnd := strings.Index(flat, codexGapRegionEnd)
	if regionStart < 0 || regionEnd <= regionStart {
		return fmt.Errorf("the committed guide carries no generated Codex gap list region, so what it publishes as a gap is not decidable from it")
	}
	region := flat[regionStart:regionEnd]
	start := strings.Index(region, "What niwa hasn't built yet")
	if start < 0 {
		return nil
	}
	end := strings.Index(region[start:], "What doesn't apply to")
	if end < 0 {
		end = len(region) - start
	}
	if section := region[start : start+end]; strings.Contains(section, phrase) {
		return fmt.Errorf("the guide still lists %q as something niwa has not built:\n%s", phrase, section)
	}
	return nil
}

// --- a fake codex on PATH ----------------------------------------------

// dispatchFakeCodexScript is a stand-in for the codex binary on the dispatch
// path. It answers the invocations niwa makes -- `exec` to launch a worker,
// `resume` to step back into one, and, before a launch whose share caps its
// tool servers, `-c <workdir grant> mcp list --json` to list the servers the
// worker's own configuration enables (none here) -- and it writes the session
// record niwa's capture reads, in the envelope a real one uses: one JSON object
// per line, metadata first, the two fields under a payload key, nested under
// the date.
//
// It also records its own argv, so a scenario can assert what niwa asked for
// rather than only what came back. That is the half a fake is uniquely good
// for: the launch flags are a contract with the real binary, and a scenario
// that only checked the outcome would pass just as well if niwa stopped sending
// them.
const dispatchFakeCodexScript = `#!/bin/sh
if [ "$1" = "-c" ] && [ "$3" = "mcp" ] && [ "$4" = "list" ] && [ "$5" = "--json" ]; then
  echo '[]'
  exit 0
fi
case "$1" in
  exec)
    printf '%s\n' "$*" > "$HOME/dispatch-codex-argv"
    # The turn's own output. On the foreground path this is what the developer
    # watches, so a scenario can tell a worker that ran in front of them from
    # one whose output went to a file inside the instance.
    echo "fake codex: running the turn"
    # A turn that leaves no session record, so dispatch's capture finds none.
    [ -n "$FAKE_CODEX_NO_RECORD" ] && exit 0
    sid="${FAKE_CODEX_SESSION_ID:-01a00000-0000-7000-8000-000000000000}"
    home="${CODEX_HOME:-$HOME/.codex}"
    root="$home/sessions/2026/08/19"
    mkdir -p "$root"
    # The real binary creates its writer-lock directory at session bootstrap and
    # leaves it there, so any store holding a rollout has one. The reaper reads
    # its absence as "this build is looking in the wrong place" and declines to
    # judge, which is right against a real store and wrong against a fake that
    # forgot to make it.
    mkdir -p "$home/thread-writer-locks"
    cwd=$(pwd)
    printf '{"timestamp":"2026-08-19T04:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"%s","session_id":"%s","cwd":"%s","originator":"codex_exec","cli_version":"0.147.0","source":"exec"}}\n' "$sid" "$sid" "$cwd" > "$root/rollout-2026-08-19T04-00-00-$sid.jsonl"
    printf '{"timestamp":"2026-08-19T04:00:01.000Z","ordinal":1,"type":"turn_context","payload":{}}\n' >> "$root/rollout-2026-08-19T04-00-00-$sid.jsonl"
    exit 0
    ;;
  resume)
    printf '%s\n' "$*" > "$HOME/dispatch-codex-resume-argv"
    exit 0
    ;;
  *)
    echo "fake codex: unsupported invocation: $*" >&2
    exit 1
    ;;
esac
`

// aFakeCodexForDispatchWithSession installs the fake codex and pins the session
// id it will record, so a scenario can assert the mapping is keyed on exactly
// that id rather than on whatever turned up.
func aFakeCodexForDispatchWithSession(ctx context.Context, sessionID string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	binDir := filepath.Join(s.homeDir, "fake-codex-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return ctx, fmt.Errorf("mkdir fake-codex-bin: %w", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte(dispatchFakeCodexScript), 0o755); err != nil {
		return ctx, fmt.Errorf("writing fake codex script: %w", err)
	}
	s.pathPrefix = binDir
	s.envOverrides["FAKE_CODEX_SESSION_ID"] = sessionID
	// Keep the session records inside the scenario's own home rather than
	// wherever the developer running the suite keeps theirs.
	s.envOverrides["CODEX_HOME"] = filepath.Join(s.homeDir, ".codex")
	return ctx, nil
}

// theDispatchMappingRecordsAgent asserts the durable mapping exists for the
// captured session and says which agent's session it is. The id is the one the
// worker recorded, correlated to the instance it was launched in, so this is
// also the assertion that capture read the right record rather than any record.
func theDispatchMappingRecordsAgent(ctx context.Context, sessionID, wantAgent string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, ".niwa", "sessions", sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("expected a dispatch mapping at %s: %w\nstdout:\n%s\nstderr:\n%s", path, err, s.stdout, s.stderr)
	}
	var m struct {
		Agent string `json:"agent"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("parsing mapping %s: %w", path, err)
	}
	if m.Agent != wantAgent {
		return fmt.Errorf("mapping %s records agent %q, want %q:\n%s", path, m.Agent, wantAgent, string(data))
	}
	return nil
}

// codexLaunchOptions is the recorded launch line up to the " -- " that ends
// the options. The prompt after it carries niwa's authority block, whose
// read-back line names `niwa authority check --json`, so a step about flags
// reads the options only.
func codexLaunchOptions(data []byte) string {
	opts, _, _ := strings.Cut(string(data), " -- ")
	return opts
}

// theCodexLaunchArgvContains asserts the launch niwa issued carried a given
// fragment among its options. The flags are a contract with the real binary -- one of them is the
// difference between starting at all and refusing, another is what decides
// whether the worker can write -- so a scenario that only checked the outcome
// would pass just as well if niwa stopped sending them.
func theCodexLaunchArgvContains(ctx context.Context, fragment string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "dispatch-codex-argv"))
	if err != nil {
		return fmt.Errorf("reading the recorded launch argv: %w", err)
	}
	if !strings.Contains(codexLaunchOptions(data), fragment) {
		return fmt.Errorf("the launch argv does not contain %q:\n%s", fragment, string(data))
	}
	return nil
}

// theCodexLaunchArgvDoesNotContain is the other half, for the flags whose
// presence would be a defect rather than an omission.
func theCodexLaunchArgvDoesNotContain(ctx context.Context, fragment string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "dispatch-codex-argv"))
	if err != nil {
		return fmt.Errorf("reading the recorded launch argv: %w", err)
	}
	if strings.Contains(codexLaunchOptions(data), fragment) {
		return fmt.Errorf("the launch argv contains %q, which it must not:\n%s", fragment, string(data))
	}
	return nil
}

// thePrintedResumeCommandGrantsTheInstance asserts the resume command niwa
// printed carries the trust override for the instance the worker was dispatched
// into, not merely the verb and the handle.
//
// The grantless form is what the defect looked like: `codex resume <id>` is a
// command that runs, reaches the right session, and comes up read-only. So a
// scenario that only asserted the verb and the handle passed throughout the
// defect's whole life, which is why this step reads the grant.
func thePrintedResumeCommandGrantsTheInstance(ctx context.Context, handle string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	var line string
	for _, l := range strings.Split(s.stdout, "\n") {
		if strings.Contains(l, "resume") && strings.Contains(l, handle) {
			line = strings.TrimSpace(l)
			break
		}
	}
	if line == "" {
		return fmt.Errorf("no printed resume command for handle %q:\n%s", handle, s.stdout)
	}
	// The instance directory is the one dispatch reported, so the assertion
	// names the same path the developer would paste rather than a guess at it.
	instance := ""
	for _, l := range strings.Split(s.stdout, "\n") {
		if _, after, found := strings.Cut(l, "instance: "); found {
			instance = strings.TrimSpace(after)
			break
		}
	}
	if instance == "" {
		return fmt.Errorf("dispatch printed no instance path:\n%s", s.stdout)
	}
	want := `projects={"` + instance + `"={trust_level="trusted"}}`
	if !strings.Contains(line, want) {
		return fmt.Errorf("the printed resume command does not grant the instance.\nwant %q in:\n  %s", want, line)
	}
	return nil
}

// --- live, codex-gated -------------------------------------------------

// codexIsAvailable gates the live scenarios: `codex` on PATH and a login the
// session can actually use. Either one missing skips the scenario with a
// reason rather than failing it (the scenario is in the exemptions table), so
// the @critical set stays offline and CI stays green with neither present.
//
// The login needs seeding because the sandbox redirects $HOME, and that
// redirection is the point: niwa's trust entries have to land in a config the
// session reads, and niwa must never be pointed at the developer's real one. So
// the developer's own credential file is copied into the sandbox Codex home --
// only the credential file, only when the developer already has one, and only
// into a directory the next scenario deletes. Without it the session would
// reach its 401 and the scenario would fail for a reason that has nothing to do
// with what niwa materialized.
func codexIsAvailable(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if _, err := exec.LookPath("codex"); err != nil {
		return ctx, skipBecause("codex is not on PATH")
	}

	developerHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if developerHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ctx, skipBecause("no home directory to find a Codex login in")
		}
		developerHome = filepath.Join(home, ".codex")
	}
	credential, err := os.ReadFile(filepath.Join(developerHome, codexCredentialName))
	if err != nil {
		return ctx, skipBecause("no Codex login to seed the sandbox with")
	}

	sandboxHome := filepath.Join(s.homeDir, ".codex")
	if err := os.MkdirAll(sandboxHome, 0o755); err != nil {
		return ctx, fmt.Errorf("creating the sandbox Codex home: %w", err)
	}
	if err := os.WriteFile(filepath.Join(sandboxHome, codexCredentialName), credential, 0o600); err != nil {
		return ctx, fmt.Errorf("seeding the sandbox login: %w", err)
	}
	return ctx, nil
}

// codexLiveEnv is the environment a live Codex invocation runs under: the
// scenario sandbox with every NIWA_* variable and CODEX_HOME stripped, which is
// what the criteria mean by "a shell with no environment preparation".
func codexLiveEnv(s *testState) []string {
	var env []string
	for _, kv := range s.buildEnv() {
		if strings.HasPrefix(kv, "NIWA_") || strings.HasPrefix(kv, "CODEX_HOME=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// theCodexSandboxCanRunHere gates the one live scenario whose subject is a
// write. Codex confines a session to its own sandbox before letting it touch
// the filesystem, and on Linux that sandbox needs an unprivileged user
// namespace with a uid map. In a container that withholds it -- CI runners and
// restricted developer containers both do -- every write a session attempts is
// blocked whatever niwa prepared, so a failure there would measure the machine
// rather than the preparation. The probe is the mapping itself rather than a
// check for any particular sandbox binary, so it stays true as Codex's
// implementation moves.
func theCodexSandboxCanRunHere(ctx context.Context) (context.Context, error) {
	if runtime.GOOS != "linux" {
		return ctx, nil
	}
	if _, err := exec.LookPath("unshare"); err != nil {
		return ctx, skipBecause("unshare is not on PATH")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := exec.CommandContext(probeCtx, "unshare", "--user", "--map-root-user", "true").Run(); err != nil {
		return ctx, skipBecause("unprivileged user namespaces are unavailable here")
	}
	return ctx, nil
}

// codexModelProbeTimeout bounds the one call theCodexDefaultModelIsAvailable
// makes. Codex has no command-line switch that caps the built-in provider's
// retries, so the bound and the kill are what keep the probe short.
const codexModelProbeTimeout = 20 * time.Second

// codexModelNotFound matches the model-not-available answer, the 404 the
// provider gives a login that can't use the model Codex asked for, and
// captures the model's name.
var codexModelNotFound = regexp.MustCompile("The model `([^`]+)` does not exist or you do not have access to it")

// theCodexDefaultModelIsAvailable skips the file-write scenario outside CI when
// the login can't use the model Codex defaults to, which an older local Codex
// can still name after the provider has retired it. The scenario tests what
// niwa prepared, and a session that never gets a model turn says nothing about
// that. One short `codex exec` is made, killed at its first answer or at
// codexModelProbeTimeout, and only the model-not-available 404 skips: any
// other error, a timeout or a plain exit lets the scenario run and fail as it
// would have. Under CI there is no probe, so CI runs the scenario unchanged.
// The probe's output is matched here and never printed.
func theCodexDefaultModelIsAvailable(ctx context.Context) (context.Context, error) {
	if runningInCI() {
		return ctx, nil
	}
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir, err := os.MkdirTemp(s.homeDir, "codex-model-probe-")
	if err != nil {
		return ctx, fmt.Errorf("creating the model probe directory: %w", err)
	}
	defer os.RemoveAll(dir)

	probeCtx, cancel := context.WithTimeout(ctx, codexModelProbeTimeout)
	defer cancel()
	pr, pw, err := os.Pipe()
	if err != nil {
		return ctx, fmt.Errorf("creating the model probe pipe: %w", err)
	}
	defer pr.Close()
	cmd := exec.CommandContext(probeCtx, "codex", "exec", "--skip-git-repo-check", "--color", "never",
		"-s", "read-only", "Reply with the single word ok.")
	cmd.Dir = dir
	cmd.Env = codexLiveEnv(s)
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		pw.Close()
		return ctx, nil
	}
	pw.Close()

	model := make(chan string, 1)
	go func() {
		defer close(model)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		saw404 := false
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, "unexpected status 404") {
				saw404 = true
			}
			if m := codexModelNotFound.FindStringSubmatch(line); m != nil && saw404 {
				model <- m[1]
				return
			}
		}
	}()
	var missing string
	select {
	case missing = <-model:
	case <-probeCtx.Done():
	}
	// The answer is in, or the bound has passed: either way the probe is done,
	// and killing it here is what stops Codex retrying.
	cancel()
	pr.Close()
	_ = cmd.Wait()
	if missing == "" {
		return ctx, nil
	}
	// godog prints a skipped step without its error, so the reason is
	// printed here.
	reason := fmt.Sprintf("the Codex default model %q is not available to this login", missing)
	fmt.Fprintf(os.Stderr, "skipping the scenario: %s\n", reason)
	return ctx, fmt.Errorf("%s: %w", reason, godog.ErrSkip)
}

func iRunCodexExecFrom(ctx context.Context, loc string, prompt *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return ctx, err
	}
	runCtx, cancel := context.WithTimeout(ctx, codexLiveTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "codex", "exec", strings.TrimSpace(prompt.Content))
	cmd.Dir = dir
	cmd.Env = codexLiveEnv(s)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()
	s.stdout = out.String()
	s.stderr = ""
	s.codexSessionOutput = out.String()
	if cmd.ProcessState == nil {
		return ctx, fmt.Errorf("running codex exec: %w", runErr)
	}
	s.exitCode = cmd.ProcessState.ExitCode()
	return ctx, nil
}

// iStartInteractiveCodexAt starts the Codex TUI under a pty with no input and
// lets it dwell. A trust, review, or approval prompt appears at startup, so the
// transcript after the dwell is what the criterion is decided against.
func iStartInteractiveCodexAt(ctx context.Context, loc string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if _, err := exec.LookPath("script"); err != nil {
		return ctx, fmt.Errorf("`script` not on PATH; cannot drive the interactive scenario: %w", err)
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return ctx, err
	}

	runCtx, cancel := context.WithTimeout(ctx, codexInteractiveDwell)
	defer cancel()

	inner := "cd " + shellQuote(dir) + " && exec codex"
	cmd := scriptCommand(runCtx, inner)
	cmd.Env = codexLiveEnv(s)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	// The TUI never exits on its own, so the dwell's deadline killing it is the
	// expected outcome; the transcript is what matters.
	_ = cmd.Run()
	s.codexSessionOutput = out.String()
	return ctx, nil
}

func theCodexSessionShowsNoTrustPrompt(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	lowered := strings.ToLower(s.codexSessionOutput)
	for _, marker := range []string{"do you trust", "trust this", "allow this folder", "approve", "y/n"} {
		if strings.Contains(lowered, marker) {
			return fmt.Errorf("the session showed a prompt (%q) in:\n%s", marker, s.codexSessionOutput)
		}
	}
	return nil
}

// theCodexSessionReachedReadyState rejects a vacuous pass: a session that
// printed nothing, or that fell over on its own login rather than starting,
// says nothing about whether niwa's preparation raised a prompt.
func theCodexSessionReachedReadyState(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if strings.TrimSpace(s.codexSessionOutput) == "" {
		return fmt.Errorf("the session produced no output at all, so nothing about its start is decidable")
	}
	lowered := strings.ToLower(s.codexSessionOutput)
	for _, broken := range []string{"unauthorized", "failed to connect", "not logged in"} {
		if strings.Contains(lowered, broken) {
			return fmt.Errorf("the session never got past its own login (%q), so its start proves nothing about niwa's preparation:\n%s", broken, s.codexSessionOutput)
		}
	}
	return nil
}

// --- live, binary-gated: what a session resolves -----------------------
//
// These steps carry the one claim nothing offline can carry: that a real Codex
// session, standing where niwa put a delivery, resolves it. `codex debug
// prompt-input` renders the developer message a session would open with, and
// its skills block names every skill the session resolved together with the
// file each was read from. No credential is consulted and no model is called,
// so the gates below are the binary and its subcommand, never a login.

// codexPromptInputSkill is one entry from that block: the name a session would
// invoke, and the file it came from. The file is what separates a delivered
// skill from a same-named one somewhere else on the machine.
type codexPromptInputSkill struct {
	Name string
	File string
}

// codexPromptInputHomeDir is the Codex home the render runs under: a directory
// inside the scenario sandbox that holds no credential, and that both renders in
// a scenario share, so the only thing differing between them is the directory
// the session stood in.
const codexPromptInputHomeDir = ".codex-prompt-input"

// theCodexBinaryIsOnPath gates the discovery scenario, and the binary is the
// whole gate.
//
// It deliberately does not reuse codexIsAvailable. That gate seeds the sandbox
// with the developer's real credential, because the scenarios behind it spend
// quota on a model turn and would otherwise die at a 401. This one renders a
// prompt and stops, so requiring a login would make it skip on precisely the
// machines that can run it -- a machine with Codex installed and no session
// signed in is exactly where this check is worth having.
func theCodexBinaryIsOnPath(ctx context.Context) (context.Context, error) {
	if _, err := exec.LookPath("codex"); err != nil {
		return ctx, skipBecause("codex is not on PATH")
	}
	return ctx, nil
}

// theCodexBinaryOnPathCanRenderPromptInput skips the discovery scenario when
// the Codex on PATH has no `debug prompt-input` subcommand, which older
// releases lack. The scenario tests what niwa delivers, so a host binary that
// can't render the prompt is a reason to skip, not to fail. Codex itself is
// asked, through its help for the subcommand, rather than its version being
// compared against a guess. Under CI the missing subcommand fails the scenario
// instead, so CI keeps enforcing it.
func theCodexBinaryOnPathCanRenderPromptInput(ctx context.Context) (context.Context, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if exec.CommandContext(probeCtx, "codex", "debug", "prompt-input", "--help").Run() == nil {
		return ctx, nil
	}
	reason := "the codex on PATH has no `debug prompt-input` subcommand"
	if runningInCI() {
		return ctx, fmt.Errorf("%s, which this scenario needs", reason)
	}
	// godog prints a skipped step without its error, so the reason is
	// printed here.
	fmt.Fprintf(os.Stderr, "skipping the scenario: %s\n", reason)
	return ctx, fmt.Errorf("%s: %w", reason, godog.ErrSkip)
}

// codexPostureFloor is the oldest Codex the resume-posture scenario has been
// measured passing against; docs/guides/codex-agent.md's posture measurements
// were taken on the same release. Older releases don't record a dispatched
// turn the way the scenario reads it: codex-cli 0.8.0 fails at the dispatch,
// and the capture times out.
var codexPostureFloor = [3]int{0, 147, 0}

// theCodexBinaryOnPathIsRecentEnough skips a scenario whose subject is what a
// current Codex records, when the Codex on PATH predates codexPostureFloor.
// What is under test is niwa's grant, not the host's Codex version, so a stale
// host binary is a reason to skip with a stated reason rather than to fail.
func theCodexBinaryOnPathIsRecentEnough(ctx context.Context) (context.Context, error) {
	v, err := codexVersionOnPath()
	if err != nil {
		return ctx, err
	}
	if !versionBefore(v, codexPostureFloor) {
		return ctx, nil
	}
	// godog prints a skipped step without its error, so the reason is
	// printed here.
	reason := fmt.Sprintf("codex-cli %d.%d.%d on PATH is older than %d.%d.%d, the oldest this scenario was measured against",
		v[0], v[1], v[2], codexPostureFloor[0], codexPostureFloor[1], codexPostureFloor[2])
	fmt.Fprintf(os.Stderr, "skipping the scenario: %s\n", reason)
	return ctx, fmt.Errorf("%s: %w", reason, godog.ErrSkip)
}

// codexVersionOnPath reads major.minor.patch from `codex --version`.
func codexVersionOnPath() ([3]int, error) {
	var v [3]int
	out, err := exec.Command("codex", "--version").Output()
	if err != nil {
		return v, fmt.Errorf("reading the Codex version: %w", err)
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "codex-cli %d.%d.%d", &v[0], &v[1], &v[2]); err != nil {
		return v, fmt.Errorf("reading the Codex version from %q: %w", strings.TrimSpace(string(out)), err)
	}
	return v, nil
}

// codexRestoresResumePosture is the oldest Codex measured restoring a resumed
// session's recorded sandbox policy rather than re-deriving it from trust.
// codex-cli 0.149.0 re-derived it, so a resume without the grant came up
// read-only; 0.177.3 restores it, so the same resume comes back with the
// launch turn's posture and the grant changes nothing. Releases in between
// were not measured: one that already restores fails the scenario with both
// versions named, and this constant moves down to it.
var codexRestoresResumePosture = [3]int{0, 177, 3}

// plainResumePostureCell is the table cell that stands for what a resume
// without the grant records on the Codex on PATH. It resolves to one exact
// policy per release, never a choice, so the turn still fails on anything the
// release does not do.
const plainResumePostureCell = "<plain resume on this release>"

// resolvePostureCell turns a table cell into the one sandbox policy it expects.
func resolvePostureCell(cell string, codex [3]int, launch string) string {
	if cell != plainResumePostureCell {
		return cell
	}
	if versionBefore(codex, codexRestoresResumePosture) {
		return "read-only"
	}
	return launch
}

// versionBefore reports whether major.minor.patch a sorts before b.
func versionBefore(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// iRenderTheSkillsACodexSessionResolves runs `codex debug prompt-input` from a
// location and records the skills it reported.
//
// The run is confined to an empty Codex home inside the sandbox. That keeps the
// developer's own configuration and login out of the measurement, and it is
// also the assertion R19 asks for in the only form a test can make it: the home
// this runs against has no credential in it, and the render still produces the
// block.
func iRenderTheSkillsACodexSessionResolves(ctx context.Context, loc string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return ctx, err
	}
	codexHome := filepath.Join(s.homeDir, codexPromptInputHomeDir)
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		return ctx, fmt.Errorf("creating the isolated Codex home: %w", err)
	}
	if _, err := os.Lstat(filepath.Join(codexHome, codexCredentialName)); err == nil {
		return ctx, fmt.Errorf("the isolated Codex home holds a credential file; this check must not depend on a login")
	}

	runCtx, cancel := context.WithTimeout(ctx, codexLiveTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "codex", "debug", "prompt-input")
	cmd.Dir = dir
	cmd.Env = append(codexLiveEnv(s), "CODEX_HOME="+codexHome)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return ctx, fmt.Errorf("rendering the prompt input at %s: %w\n%s", dir, err, errOut.String())
	}
	skills, err := parseCodexPromptInputSkills(out.Bytes())
	if err != nil {
		return ctx, fmt.Errorf("at %s: %w", dir, err)
	}
	s.codexResolvedSkills = skills
	s.codexResolvedSkillsDir = dir
	return ctx, nil
}

// parseCodexPromptInputSkills pulls the resolved-skills list out of the JSON
// prompt-input renders.
//
// It fails on a render carrying no skills block, and on a block listing no
// skills at all. Both are the same guard: every "does not include" assertion
// downstream would pass against an empty list, so an absence only means
// something once the mechanism is known to have produced a list.
func parseCodexPromptInputSkills(raw []byte) ([]codexPromptInputSkill, error) {
	var items []struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decoding the rendered prompt input: %w", err)
	}

	block := ""
	for _, item := range items {
		for _, content := range item.Content {
			if strings.Contains(content.Text, "<skills_instructions>") {
				block = content.Text
			}
		}
	}
	if block == "" {
		return nil, fmt.Errorf("the rendered prompt input carries no skills block, so what the session resolved is not decidable from it")
	}

	// codex-cli 0.177 shortens each skill's file to a path under a root key
	// (`r0/demo/skills/greet/SKILL.md`) and lists the keys once, in a
	// "Skill roots" table of lines like "- `r0` = `/abs/dir`". Earlier
	// releases print the absolute path on the skill line itself. Both are read
	// here, so a short path is expanded to the absolute one it stands for
	// before anything compares it with a location.
	roots := map[string]string{}
	var skills []codexPromptInputSkill
	for _, line := range strings.Split(block, "\n") {
		entry, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok {
			continue
		}
		if key, dir, ok := parseCodexSkillRoot(entry); ok {
			roots[key] = dir
			continue
		}
		name, rest, ok := strings.Cut(entry, ": ")
		if !ok {
			continue
		}
		skill := codexPromptInputSkill{Name: name}
		if i := strings.LastIndex(rest, "(file: "); i >= 0 {
			skill.File = strings.TrimSuffix(rest[i+len("(file: "):], ")")
		}
		skills = append(skills, skill)
	}
	for i, sk := range skills {
		key, rel, ok := strings.Cut(sk.File, "/")
		if !ok {
			continue
		}
		if dir, ok := roots[key]; ok {
			skills[i].File = filepath.Join(dir, filepath.FromSlash(rel))
		}
	}
	if len(skills) == 0 {
		return nil, fmt.Errorf("the skills block listed no skills at all, so an absence in it would prove nothing:\n%s", block)
	}
	return skills, nil
}

// parseCodexSkillRoot reads one entry of the "Skill roots" table, "`r0` =
// `/abs/dir`" once its leading "- " is gone, and reports the key and the
// directory. Any other entry, a skill line included, is not a root.
func parseCodexSkillRoot(entry string) (key, dir string, ok bool) {
	left, right, found := strings.Cut(entry, " = ")
	if !found {
		return "", "", false
	}
	key, ok = unquoteBackticks(left)
	if !ok || key == "" || strings.Contains(key, "/") {
		return "", "", false
	}
	dir, ok = unquoteBackticks(right)
	if !ok || !filepath.IsAbs(dir) {
		return "", "", false
	}
	return key, dir, true
}

// unquoteBackticks strips one pair of surrounding backticks, and reports
// whether the value had them.
func unquoteBackticks(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if len(v) < 2 || !strings.HasPrefix(v, "`") || !strings.HasSuffix(v, "`") {
		return "", false
	}
	return v[1 : len(v)-1], true
}

// codexResolvedSkillNames renders the recorded list for an error message.
func codexResolvedSkillNames(skills []codexPromptInputSkill) []string {
	names := make([]string, 0, len(skills))
	for _, sk := range skills {
		names = append(names, sk.Name)
	}
	sort.Strings(names)
	return names
}

func theResolvedSkillsInclude(ctx context.Context, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	for _, sk := range s.codexResolvedSkills {
		if sk.Name == name {
			return nil
		}
	}
	return fmt.Errorf("a session at %s resolved no skill named %q; it resolved %v", s.codexResolvedSkillsDir, name, codexResolvedSkillNames(s.codexResolvedSkills))
}

func theResolvedSkillsDoNotInclude(ctx context.Context, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	for _, sk := range s.codexResolvedSkills {
		if sk.Name == name {
			return fmt.Errorf("a session at %s resolved %q, from %s, and must not have", s.codexResolvedSkillsDir, name, sk.File)
		}
	}
	return nil
}

// theResolvedSkillWasReadFromAFileUnder pins a resolved skill to the delivery
// it came from. Without it a scenario would pass on a skill of the same name
// that the machine happened to have somewhere else -- in the developer's Codex
// home, say -- which is the one way the positive assertion could be right about
// the name and wrong about the delivery.
func theResolvedSkillWasReadFromAFileUnder(ctx context.Context, name, loc string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := s.resolveLocation(loc)
	if err != nil {
		return err
	}
	for _, sk := range s.codexResolvedSkills {
		if sk.Name != name {
			continue
		}
		if sk.File == "" {
			return fmt.Errorf("the skills block named %q with no source file, so where it was read from is not decidable", name)
		}
		if pathIsUnder(sk.File, dir) {
			return nil
		}
		return fmt.Errorf("%q was read from %s, which is not under %s", name, sk.File, dir)
	}
	return fmt.Errorf("a session at %s resolved no skill named %q; it resolved %v", s.codexResolvedSkillsDir, name, codexResolvedSkillNames(s.codexResolvedSkills))
}

// pathIsUnder reports whether path sits inside dir, comparing the resolved form
// of each when the literal comparison fails. The sandbox is a temporary
// directory, which on some platforms is itself reached through a symlink, so a
// literal prefix test alone would be reporting the platform rather than the
// delivery.
func pathIsUnder(path, dir string) bool {
	if rel, err := filepath.Rel(dir, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedDir, resolvedPath)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// --- posture, codex-gated, zero model cost -----------------------------

// codexOfflineHome prepares an isolated Codex home inside the sandbox whose
// default model provider points at an endpoint nothing is listening on.
//
// That is what makes this whole lane free. Codex writes each turn's resolved
// sandbox policy into the session rollout at turn bootstrap, BEFORE the first
// model request, so a provider that cannot be reached lets the bootstrap run,
// records the posture, and then fails on connect. No credential is needed and
// no tokens are spent, which is why this scenario gates on the binary alone.
func codexOfflineHome(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	home := filepath.Join(s.homeDir, ".codex")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return ctx, err
	}
	const cfg = `model_provider = "offline"

[model_providers.offline]
name = "offline"
base_url = "http://127.0.0.1:9/v1"
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		return ctx, err
	}
	return ctx, nil
}

// codexRollouts returns every session rollout under the sandbox Codex home,
// newest first.
func codexRollouts(s *testState) ([]string, error) {
	var out []string
	root := filepath.Join(s.homeDir, ".codex", "sessions")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// recordedSandboxPolicies reads the sandbox policy of every turn recorded in a
// rollout, in order. This is the measurement: not what niwa put on a command
// line, but what the binary resolved when it ran it.
func recordedSandboxPolicies(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		var rec struct {
			Type    string `json:"type"`
			Payload struct {
				SandboxPolicy struct {
					Type string `json:"type"`
				} `json:"sandbox_policy"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Type != "turn_context" {
			continue
		}
		out = append(out, rec.Payload.SandboxPolicy.Type)
	}
	return out, sc.Err()
}

// codexSessionIDOf reads the session id a rollout records.
func codexSessionIDOf(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	if !sc.Scan() {
		return "", fmt.Errorf("%s is empty", path)
	}
	var meta struct {
		Payload struct {
			SessionID string `json:"session_id"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(sc.Bytes(), &meta); err != nil {
		return "", err
	}
	return meta.Payload.SessionID, nil
}

// theDispatchedSessionRecordedPostures asserts the postures the real binary
// recorded across every turn of the dispatched session, in order.
func theDispatchedSessionRecordedPostures(ctx context.Context, want *godog.Table) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	var wanted []string
	for _, row := range want.Rows[1:] {
		wanted = append(wanted, row.Cells[0].Value)
	}

	// The record is written as the turn bootstraps, and a detached dispatch
	// returns as soon as it has captured the session id -- which comes off the
	// rollout's first line, before the turn context is on its second. So this
	// waits for the turn rather than reading once and calling an unfinished
	// bootstrap a wrong posture.
	var got []string
	deadline := time.Now().Add(90 * time.Second)
	for {
		rollouts, err := codexRollouts(s)
		if err == nil && len(rollouts) > 0 {
			if got, err = recordedSandboxPolicies(rollouts[0]); err != nil {
				return ctx, err
			}
		}
		if len(got) >= len(wanted) || time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(got) != len(wanted) {
		return ctx, fmt.Errorf("the session recorded %d turn(s) %v, want %d %v", len(got), got, len(wanted), wanted)
	}
	var codex [3]int
	for _, cell := range wanted {
		if cell == plainResumePostureCell {
			var err error
			if codex, err = codexVersionOnPath(); err != nil {
				return ctx, err
			}
			break
		}
	}
	for i := range wanted {
		want := resolvePostureCell(wanted[i], codex, got[0])
		if got[i] == want {
			continue
		}
		if want != wanted[i] {
			return ctx, fmt.Errorf("turn %d recorded sandbox %q, want %q, which is what %s means on codex-cli %d.%d.%d (all turns: %v)",
				i+1, got[i], want, wanted[i], codex[0], codex[1], codex[2], got)
		}
		return ctx, fmt.Errorf("turn %d recorded sandbox %q, want %q (all turns: %v)", i+1, got[i], want, got)
	}
	return ctx, nil
}

// iResumeTheDispatchedSessionWithTheGrantNiwaPrinted takes the grant out of the
// command `niwa list` prints and resumes the session with it.
//
// The grant token is niwa's own, lifted verbatim from what it printed rather
// than rebuilt here -- that is what makes this a measurement of niwa's output
// rather than of a string this test composed. What the step does substitute is
// the non-interactive resume form: the command niwa prints opens Codex's
// terminal interface, which needs a pty, and the posture record is written
// identically either way.
func iResumeTheDispatchedSessionWithTheGrantNiwaPrinted(ctx context.Context) (context.Context, error) {
	return resumeDispatchedSession(ctx, true)
}

// iResumeTheDispatchedSessionWithoutTheGrant is the negative control: the same
// resume, the same binary, the same session, with only the grant removed. It is
// what the command niwa printed before this change looked like, and it is what
// makes the measurement above mean something.
func iResumeTheDispatchedSessionWithoutTheGrant(ctx context.Context) (context.Context, error) {
	return resumeDispatchedSession(ctx, false)
}

func resumeDispatchedSession(ctx context.Context, withGrant bool) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rollouts, err := codexRollouts(s)
	if err != nil || len(rollouts) == 0 {
		return ctx, fmt.Errorf("no session to resume: %v", err)
	}
	sessionID, err := codexSessionIDOf(rollouts[0])
	if err != nil {
		return ctx, err
	}

	args := []string{"exec", "resume", sessionID, "--skip-git-repo-check"}
	workdir := s.workspaceRoot
	if withGrant {
		grant, dir, err := grantFromPrintedResume(s.stdout)
		if err != nil {
			return ctx, err
		}
		args = append(args, "-c", grant)
		workdir = dir
	}
	args = append(args, "--", "probe")

	// Bounded, because this run is never expected to end well: the endpoint is
	// unreachable and the binary treats that as a network problem worth
	// retrying rather than a turn that failed. The posture is recorded as the
	// turn bootstraps, long before any of that, so the deadline costs the
	// measurement nothing and the exit status is not read.
	runCtx, cancel := context.WithTimeout(ctx, codexPostureTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "codex", args...)
	cmd.Dir = workdir
	cmd.Env = append(os.Environ(), "CODEX_HOME="+filepath.Join(s.homeDir, ".codex"))
	_ = cmd.Run()
	return ctx, nil
}

// grantFromPrintedResume pulls the `-c <grant>` pair out of the resume command
// niwa printed, and the instance directory named inside it.
func grantFromPrintedResume(stdout string) (grant, dir string, err error) {
	for _, line := range strings.Split(stdout, "\n") {
		_, after, found := strings.Cut(line, "-c '")
		if !found {
			continue
		}
		grant, _, found = strings.Cut(after, "'")
		if !found {
			continue
		}
		_, inner, found := strings.Cut(grant, `projects={"`)
		if !found {
			continue
		}
		dir, _, _ = strings.Cut(inner, `"`)
		return grant, dir, nil
	}
	return "", "", fmt.Errorf("no printed resume command carried a grant:\n%s", stdout)
}

// theSandboxCodexHomeHoldsNoTrustStanza is the zero-footprint half, asserted on
// the same run that recorded the posture rather than on its own.
//
// It counts `[projects.` stanzas rather than hashing the file, because the
// binary rewrites unrelated bookkeeping in there on every run -- a checksum
// would report a change that says nothing about trust. The trap matters here:
// asking for the same elevation through a sandbox flag makes the binary append
// the stanza itself, so this is what keeps the narrow route honest.
func theSandboxCodexHomeHoldsNoTrustStanza(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, ".codex", "config.toml"))
	if err != nil {
		if os.IsNotExist(err) {
			return ctx, nil
		}
		return ctx, err
	}
	if n := strings.Count(string(data), "[projects."); n != 0 {
		return ctx, fmt.Errorf("the isolated Codex home grew %d trust stanza(s):\n%s", n, string(data))
	}
	return ctx, nil
}

// theDispatchedWorkerHasFinished ends the launched worker so the session can be
// resumed.
//
// Codex holds an exclusive writer on a session for the length of its turn and
// refuses to hand it over while that lasts -- which is the agent's own declared
// behavior, not something this scenario is working around. The launched worker
// here never finishes on its own: its model endpoint is unreachable, and the
// binary treats that as a network problem worth retrying rather than a turn
// that failed.
//
// Processes are matched on the scenario's own sandbox path, which appears in
// the worker's command line and is unique to this run, so nothing outside this
// sandbox is a candidate. A developer's own Codex session cannot match. The
// path is checked against the process sandbox itself rather than os.TempDir():
// on macOS the sandbox path is symlink-resolved (/private/var/...) and $TMPDIR
// is not (/var/...), so a prefix test refused every run there.
func theDispatchedWorkerHasFinished(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	root := s.workspaceRoot
	if _, err := sandboxPath(root); err != nil {
		return ctx, fmt.Errorf("refusing to match processes outside the test sandbox: %w", err)
	}
	for _, sig := range []string{"-TERM", "-KILL"} {
		_ = exec.Command("pkill", sig, "-f", root).Run()
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if err := exec.Command("pgrep", "-f", root).Run(); err != nil {
				return ctx, nil // nothing left running under this sandbox
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	return ctx, fmt.Errorf("a process is still running under the sandbox at %s", root)
}
