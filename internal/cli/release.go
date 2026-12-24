package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	verbRelease = "release"

	releaseRepoFlag      = "repo"
	releaseBranchFlag    = "branch"
	releaseDetachedFlag  = "detached"
	releasePRFlag        = "pr"
	releaseUncheckedFlag = "unchecked"
	releaseWorkspaceFlag = "workspace"
	releaseJSONFlag      = "json"

	// The words a release add refuses with that aren't the forge's
	// contradictions (release.Reason*). Every one is in clidoc's closed
	// set, so a --json refusal carries it rather than failed.
	releaseItemUnknown    = clidoc.ReasonReleaseItemUnknown
	releaseProofInvalid   = clidoc.ReasonReleaseProofInvalid
	releaseUnchecked      = clidoc.ReasonReleaseUnchecked
	releaseUnwritten      = clidoc.ReasonReleaseUnwritten
	releaseInsideInstance = clidoc.ReasonReleaseInsideInstance
	releaseNotAuthorized  = clidoc.ReasonReleaseNotAuthorized
	releaseAPIURLInvalid  = clidoc.ReasonReleaseAPIURLInvalid
)

func init() {
	rootCmd.AddCommand(newReleaseCmd())
}

// newReleaseCmd builds the niwa release command group.
func newReleaseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "release",
		Short: "Let a removal go past work a merged pull request holds",
		Long: `Record that a branch's commits are safe to lose because a merged pull
request holds them, and read the record of the removals that let such work go.

A squash merge lands a branch's changes as a new commit, so the branch's own
commits are in no remote branch and the default branch may not match them by
content either. The unpushed-work check then keeps the instance. A release
names the pull request that holds the commits; niwa asks the forge whether it
merged into the default branch with the branch's commit in it, and records the
release only when the forge confirms it.`,
	}
	cmd.AddCommand(newReleaseAddCmd(), newReleaseListCmd(), newReleaseWithdrawCmd(), newReleaseLogCmd())
	return cmd
}

func newReleaseAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <instance> --repo <repo> (--branch <branch> | --detached <worktree>) --pr <url-or-number> [--unchecked]",
		Short: "Release one branch of an instance on a merged pull request's proof",
		Long: `Release one branch of an instance, pinned to the commit it points at now.

--repo is the repository's path inside the instance, as niwa cleanup names it.
--detached releases a worktree's detached HEAD instead of a branch: its value
is the worktree's path relative to the instance, and it must name a worktree
the repository lists. The release is pinned to that HEAD's commit and checked
against the proof as a branch's is. --branch and --detached can't be given
together.
--pr is the pull request's URL on github.com or its number in that repository.
niwa reads the pull request and two compare answers from GitHub: the pull
request must be merged into the repository's default branch, and the branch's
commit must be in the history of its last head and not already in its base.
When the forge confirms all of that the release is recorded and a later
removal lets the branch go, as long as it still points at the same commit.
When the forge contradicts it, nothing is recorded, whatever flags are given.

A release is made from outside the workspace's instances: run from inside one,
from a dispatched session or a reap's command, or under a process whose working
directory is inside one, it is refused with release-inside-instance, and so is
a run where niwa can't tell.

When niwa can't check the proof (the repository or the pull request isn't on
github.com, the forge denies access, doesn't find the pull request, or fails
to answer), the release is refused with release-unchecked and its cause.
--unchecked acknowledges that for the one branch this command names: the
release is recorded as unchecked, with its cause, and the removal record and
niwa release log say so. It is never remembered for another branch or a
later call, and it never turns a contradicted proof into a release.

--json prints one niwa.release.add/v1 document, or a niwa.refusal/v1 document
on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runReleaseAdd,
	}
	cmd.Flags().String(releaseRepoFlag, "", "repository path inside the instance")
	cmd.Flags().String(releaseBranchFlag, "", "branch to release")
	cmd.Flags().String(releaseDetachedFlag, "", "worktree, relative to the instance, whose detached HEAD to release")
	cmd.Flags().String(releasePRFlag, "", "the merged pull request that holds the branch's commits: its URL or number")
	cmd.Flags().Bool(releaseUncheckedFlag, false, "record the release as unchecked when niwa can't check the proof; this branch only")
	cmd.Flags().StringP(releaseWorkspaceFlag, "w", "", "workspace root or registered name")
	releaseJSONFlags(cmd, clidoc.KindReleaseAdd)
	return cmd
}

// releaseJSONFlags gives a release command its --json flag, printing a
// document of kind, and makes a flag error a usage refusal that prints its
// document when --json came first.
func releaseJSONFlags(cmd *cobra.Command, kind string) {
	cmd.Flags().Bool(releaseJSONFlag, false, "print a "+kind+" document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(releaseCommandName(cmd), releaseJSONFlag))
}

// releaseCommandName is the command field of a release command's refusal:
// "release add", "release list", "release withdraw" or "release log".
func releaseCommandName(cmd *cobra.Command) string {
	return verbRelease + " " + cmd.Name()
}

// releaseRequest is the request a release command's refusal echoes: the
// instance argument, when given, and each flag the caller set, under its
// own name. --unchecked is "true" when given.
func releaseRequest(cmd *cobra.Command, args []string) map[string]string {
	request := map[string]string{}
	if len(args) > 0 {
		request["instance"] = args[0]
	}
	for _, name := range []string{releaseRepoFlag, releaseBranchFlag, releaseDetachedFlag, releasePRFlag, releaseWorkspaceFlag} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			request[name] = f.Value.String()
		}
	}
	if unchecked, err := cmd.Flags().GetBool(releaseUncheckedFlag); err == nil && unchecked {
		request[releaseUncheckedFlag] = "true"
	}
	return request
}

// releaseUsage is a release command's usage refusal: exit 2, and reason
// usage under --json.
func releaseUsage(format string, args ...any) error {
	return &usageRefusal{err: usageError(format, args...)}
}

// releaseDocEntry is rel as a release document lists it, in the shape of a
// released entry, and false when a value doesn't pass clidoc.Clean.
func releaseDocEntry(rel release.Release) (clidoc.Released, bool) {
	docs := removalpass.ReleasedDocs([]release.Release{rel})
	if len(docs) != 1 {
		return clidoc.Released{}, false
	}
	return docs[0], true
}

// releaseAddDoc is the niwa.release.add/v1 document: the release recorded.
type releaseAddDoc struct {
	Schema   string          `json:"schema"`
	Instance string          `json:"instance"`
	Release  clidoc.Released `json:"release"`
}

// releaseListEntry is one release in a niwa.release.list/v1 document, and
// whether it still applies to the item's current commit.
type releaseListEntry struct {
	clidoc.Released
	Applies bool `json:"applies"`
}

// releaseListDoc is the niwa.release.list/v1 document. Releases is never
// null.
type releaseListDoc struct {
	Schema   string             `json:"schema"`
	Instance string             `json:"instance"`
	Releases []releaseListEntry `json:"releases"`
}

// releaseItemDoc is the item a withdraw named.
type releaseItemDoc struct {
	Repo string `json:"repo"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// releaseWithdrawDoc is the niwa.release.withdraw/v1 document.
type releaseWithdrawDoc struct {
	Schema    string         `json:"schema"`
	Instance  string         `json:"instance"`
	Withdrawn releaseItemDoc `json:"withdrawn"`
}

// releaseLogItem is one released item of a removal record, and the kind of
// caller who made its release.
type releaseLogItem struct {
	clidoc.Released
	ReleasedBy string `json:"released_by"`
}

// releaseLogRemoval is one removal record in a niwa.release.log/v1 document.
type releaseLogRemoval struct {
	RemovedAt string           `json:"removed_at"`
	Instance  string           `json:"instance"`
	Released  []releaseLogItem `json:"released"`
	Waived    []clidoc.Waived  `json:"waived,omitempty"`
	// LetGo are the commits only a clone's logs held that the rule let go.
	LetGo []release.LetGo `json:"let_go,omitempty"`
}

// releaseLogDoc is the niwa.release.log/v1 document, newest removal first.
// Removals is never null.
type releaseLogDoc struct {
	Schema   string              `json:"schema"`
	Removals []releaseLogRemoval `json:"removals"`
}

func newReleaseListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list <instance>",
		Short: "List the releases an instance holds and whether each still applies",
		Long: `List every release the instance holds, one line each: the repository, the
branch, the commit the release is pinned to, the proof, whether the forge
checked it, and whether it still applies. A release applies only while the
branch points at the commit it was pinned to; a branch that moved on or was
deleted shows as not applying, and a removal judges it as if it had no
release. Listing asks the forge nothing.

--json prints one niwa.release.list/v1 document, or a niwa.refusal/v1 document
on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runReleaseList,
	}
	cmd.Flags().StringP(releaseWorkspaceFlag, "w", "", "workspace root or registered name")
	releaseJSONFlags(cmd, clidoc.KindReleaseList)
	return cmd
}

func newReleaseWithdrawCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "withdraw <instance> --repo <repo> (--branch <branch> | --detached <worktree>)",
		Short: "Withdraw one release of an instance",
		Long: `Withdraw the release of one branch, or with --detached of one worktree's
detached HEAD, whether or not it still applies. A later removal judges the
item as it would with no release. The instance's
other releases are left as they were, and the forge isn't asked anything.
Withdrawing a release the instance doesn't hold is refused with
release-item-unknown. Like release add, it is refused with
release-inside-instance when run from inside an instance.

--json prints one niwa.release.withdraw/v1 document, or a niwa.refusal/v1
document on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runReleaseWithdraw,
	}
	cmd.Flags().String(releaseRepoFlag, "", "repository path inside the instance")
	cmd.Flags().String(releaseBranchFlag, "", "branch whose release to withdraw")
	cmd.Flags().String(releaseDetachedFlag, "", "worktree, relative to the instance, whose detached HEAD's release to withdraw")
	cmd.Flags().StringP(releaseWorkspaceFlag, "w", "", "workspace root or registered name")
	releaseJSONFlags(cmd, clidoc.KindReleaseWithdraw)
	return cmd
}

func newReleaseLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log [<instance>]",
		Short: "List the removals that let released work or leftover commits go",
		Long: `List the record of every removal that let released work go, or a commit only
its clone's logs held, newest first: one line per released item, and one per
commit with the reason it could go. Records are kept for 30 days after the
removal and outlive the instance they name.

--json prints one niwa.release.log/v1 document, or a niwa.refusal/v1 document
on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runReleaseLog,
	}
	cmd.Flags().StringP(releaseWorkspaceFlag, "w", "", "workspace root or registered name")
	releaseJSONFlags(cmd, clidoc.KindReleaseLog)
	return cmd
}

// releaseRefusal is a release command that refused, with its reason word.
type releaseRefusal struct {
	// Verb is what couldn't be done, "release" when empty.
	Verb   string
	Target string
	Word   string
	Detail string
}

func (e *releaseRefusal) Error() string {
	verb := e.Verb
	if verb == "" {
		verb = "release"
	}
	return fmt.Sprintf("niwa: error: cannot %s %q: %s: %s", verb, e.Target, e.Word, e.Detail)
}

func (e *releaseRefusal) RefusalReason() string { return e.Word }

func releaseRefuse(target, word, format string, args ...any) error {
	return &releaseRefusal{Target: target, Word: word, Detail: fmt.Sprintf(format, args...)}
}

// releaseGuard refuses release add and withdraw from inside an instance of
// the workspace at root, with release-inside-instance. It runs before the
// instance is resolved, its lock taken or the forge asked anything, and it
// fails closed (insideInstanceStrict): a session must never release, or
// drop a release of, the work it holds, and a run niwa can't place is
// treated as one. verb is the refusal's verb, release when empty.
func releaseGuard(ctx context.Context, root, target, verb string) error {
	inside, why := insideInstanceStrict(ctx, root)
	if !inside {
		return nil
	}
	return &releaseRefusal{
		Verb: verb, Target: target, Word: releaseInsideInstance,
		Detail: fmt.Sprintf("a release is made from outside the workspace's instances; run it from a shell outside them (%s); nothing was changed", why),
	}
}

// releaseAuthorizer decides whether release add may make a release, before
// the forge is asked anything. A variable so a test, or a later policy, can
// replace it; the default allows every caller.
var releaseAuthorizer release.Authorizer = release.AllowAll

// releaseAPIURLLoopbackHTTP reports whether a plain-http loopback
// NIWA_GITHUB_API_URL is accepted: true only in niwa's test build, whose
// fake forge answers there. A variable so a test can turn it on.
var releaseAPIURLLoopbackHTTP = testhook.ReleaseAPIURLAcceptsLoopbackHTTP

// releaseAPIURL returns the NIWA_GITHUB_API_URL release add sends the
// person's GitHub token to and records on the release, "" when it is unset
// (GitHub's own API). A set value must pass the check niwa watch makes on the
// same variable (watch.CheckEndpointValue): an https URL with no user or
// password and no control character. Otherwise release add refuses with
// release-api-url-invalid before the forge is asked, --unchecked or not. The
// refusal names the variable and the reason, never the value, which can hold
// a password.
func releaseAPIURL(instance string) (string, error) {
	const name = "NIWA_GITHUB_API_URL"
	v := os.Getenv(name)
	if v == "" {
		return "", nil
	}
	err := watch.CheckEndpointValue(name, v)
	if err == nil || (releaseAPIURLLoopbackHTTP() && loopbackHTTPURL(v)) {
		return v, nil
	}
	return "", releaseRefuse(instance, releaseAPIURLInvalid, "%v, and release add won't send your GitHub token there; unset it to ask GitHub's own API; nothing was recorded", err)
}

// loopbackHTTPURL reports whether v is a plain-http URL on a loopback
// address that passes every other rule of watch's check: it is checked again
// with https in http's place, so the two can't differ in anything else.
func loopbackHTTPURL(v string) bool {
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "http" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	return watch.CheckEndpointValue("NIWA_GITHUB_API_URL", "https"+v[len("http"):]) == nil
}

// releaseForge is the forge release add checks proofs against. A variable
// so tests can hand it a fake; the real one is the GitHub API, with the
// token the removal environment resolves on first use.
var releaseForge = func(token func() string) release.Forge {
	return &githubReleaseForge{token: token}
}

// githubReleaseForge answers the proof check from the GitHub API. removal
// is set for the worktree branch proof a destroy makes, which asks
// GitHub's own API (removalpass.RemovalGitHubClient); release add, run by a person,
// keeps NIWA_GITHUB_API_URL and records it on the release.
type githubReleaseForge struct {
	token   func() string
	removal bool
	client  *github.APIClient
}

func (f *githubReleaseForge) api() *github.APIClient {
	if f.client == nil {
		if f.removal {
			f.client = removalpass.RemovalGitHubClient(f.token())
		} else {
			f.client = github.NewAPIClient(f.token())
		}
	}
	return f.client
}

// releaseForgeErr turns a GitHub status error into the check's.
func releaseForgeErr(err error) error {
	var se *github.StatusError
	if errors.As(err, &se) {
		return &release.StatusError{Code: se.StatusCode, Err: err}
	}
	return err
}

func (f *githubReleaseForge) Repo(ctx context.Context, owner, repo string) (release.RepoInfo, error) {
	r, err := f.api().GetRepoDefault(ctx, owner, repo)
	if err != nil {
		return release.RepoInfo{}, releaseForgeErr(err)
	}
	return release.RepoInfo{DefaultBranch: r.DefaultBranch, Fork: r.Fork, Parent: r.Parent}, nil
}

func (f *githubReleaseForge) Pull(ctx context.Context, owner, repo string, n int) (release.PullInfo, error) {
	p, err := f.api().GetPullProof(ctx, owner, repo, n)
	if err != nil {
		return release.PullInfo{}, releaseForgeErr(err)
	}
	return release.PullInfo{
		Merged: p.Merged, BaseRef: p.BaseRef, BaseSHA: p.BaseSHA,
		BaseRepo: p.BaseRepo, BaseDefault: p.BaseDefault, HeadSHA: p.HeadSHA,
	}, nil
}

func (f *githubReleaseForge) Compare(ctx context.Context, owner, repo, base, head string) (string, error) {
	st, err := f.api().CompareStatus(ctx, owner, repo, base, head)
	return st, releaseForgeErr(err)
}

// instanceNamed returns the instance directly under the workspace root whose
// directory is named arg, when there is one.
func instanceNamed(root, arg string) (string, bool) {
	if arg == "" || strings.ContainsAny(arg, `/\`) || arg == "." || arg == ".." {
		return "", false
	}
	dir := filepath.Join(root, arg)
	_, err := removal.InstanceCreated(dir)
	return dir, err == nil
}

// releaseInstancePath resolves the instance a release command names: an
// instance directly under the workspace root by name first, then any target
// the session commands take.
func releaseInstancePath(root, arg string) (string, error) {
	if dir, ok := instanceNamed(root, arg); ok {
		return dir, nil
	}
	c, err := resolveSessionTarget(root, verbRelease, arg)
	if err != nil {
		return "", err
	}
	if c.InstancePath == "" {
		return "", releaseRefuse(arg, releaseItemUnknown, "the target names no instance in this workspace")
	}
	return c.InstancePath, nil
}

// releaseItemFlags reads the item release add and withdraw name: --repo with
// either --branch or --detached, never both. ok is false when neither, or
// both, was given; the item's paths are slash-separated and cleaned.
func releaseItemFlags(cmd *cobra.Command) (release.Item, bool) {
	repo, _ := cmd.Flags().GetString(releaseRepoFlag)
	branch, _ := cmd.Flags().GetString(releaseBranchFlag)
	detached, _ := cmd.Flags().GetString(releaseDetachedFlag)
	if repo == "" || (branch == "") == (detached == "") {
		return release.Item{}, false
	}
	item := release.Item{Repo: path.Clean(filepath.ToSlash(repo)), Kind: release.KindBranch, Name: branch}
	if detached != "" {
		item.Kind, item.Name = release.KindDetached, path.Clean(filepath.ToSlash(detached))
	}
	return item, true
}

// releaseItemLabel names an item in release's messages: "branch feature" or
// "the detached HEAD of worktree tools/app-wt".
func releaseItemLabel(item release.Item) string {
	if item.Kind == release.KindDetached {
		return "the detached HEAD of worktree " + item.Name
	}
	return "branch " + item.Name
}

// releaseItemCommit finds the commit item points at now in the instance at
// dir, as git reports it through env: a branch's tip, or the HEAD of a
// worktree the repository lists, which must be detached. It returns a
// refusal when the item isn't there.
func releaseItemCommit(ctx context.Context, env *removal.Env, dir, instance string, item release.Item) (string, error) {
	if item.Kind == release.KindDetached {
		heads, err := env.ReadWorktreeHeads(ctx, dir)
		if err != nil {
			return "", releaseRefuse(instance, releaseItemUnknown, "the worktrees of instance %s couldn't be read: %v", instance, err)
		}
		for _, h := range heads {
			if h.Repo != item.Repo || h.Path != item.Name {
				continue
			}
			if !h.Detached {
				return "", releaseRefuse(instance, releaseItemUnknown, "worktree %s of repository %s is on a branch, not a detached HEAD; release the branch with --%s", item.Name, item.Repo, releaseBranchFlag)
			}
			return h.Head, nil
		}
		return "", releaseRefuse(instance, releaseItemUnknown, "repository %s of instance %s lists no worktree %s", item.Repo, instance, item.Name)
	}
	branches, err := env.ReadBranches(ctx, dir)
	if err != nil {
		return "", releaseRefuse(instance, releaseItemUnknown, "the branches of instance %s couldn't be read: %v", instance, err)
	}
	for _, b := range branches {
		if b.Repo == item.Repo && b.Name == item.Name {
			return b.Head, nil
		}
	}
	return "", releaseRefuse(instance, releaseItemUnknown, "instance %s has no branch %s in repository %s", instance, item.Name, item.Repo)
}

// runRelease runs a release command's body and, under --json, prints the
// refusal document for the error it returns. A wrong number of arguments
// is a usage refusal: at most max, and at least min.
func runRelease(cmd *cobra.Command, args []string, min, max int, body func(cmd *cobra.Command, args []string, jsonOut bool) error) error {
	jsonOut, _ := cmd.Flags().GetBool(releaseJSONFlag)
	var err error
	if len(args) < min || len(args) > max {
		err = releaseUsage("niwa: error: %s takes %s, got %d", releaseCommandName(cmd), releaseArgsWord(min, max), len(args))
	} else {
		err = body(cmd, args, jsonOut)
	}
	return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), releaseCommandName(cmd), releaseRequest(cmd, args), err)
}

// releaseArgsWord says how many instance arguments a release command takes.
func releaseArgsWord(min, max int) string {
	if min == max {
		return "one instance argument"
	}
	return "at most one instance argument"
}

func runReleaseAdd(cmd *cobra.Command, args []string) error {
	return runRelease(cmd, args, 1, 1, releaseAdd)
}

func releaseAdd(cmd *cobra.Command, args []string, jsonOut bool) error {
	proof, _ := cmd.Flags().GetString(releasePRFlag)
	unchecked, _ := cmd.Flags().GetBool(releaseUncheckedFlag)
	wsValue, _ := cmd.Flags().GetString(releaseWorkspaceFlag)
	wsSet := cmd.Flags().Changed(releaseWorkspaceFlag)
	target := args[0]

	item, ok := releaseItemFlags(cmd)
	if !ok || proof == "" {
		return releaseUsage("niwa: error: release add needs --%s, one of --%s or --%s, and --%s", releaseRepoFlag, releaseBranchFlag, releaseDetachedFlag, releasePRFlag)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := sessionWorkspaceRoot(verbRelease+" add", releaseWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	if err := releaseGuard(ctx, root, target, ""); err != nil {
		return err
	}
	dir, err := releaseInstancePath(root, target)
	if err != nil {
		return err
	}
	instance := filepath.Base(dir)
	if err := release.ValidateItem(item); err != nil {
		return releaseRefuse(instance, releaseItemUnknown, "%v", err)
	}

	unlock, err := instancelock.Take(dir, "release add")
	if err != nil {
		return err
	}
	defer unlock()

	created, err := removal.InstanceCreated(dir)
	if err != nil {
		return releaseRefuse(instance, releaseItemUnknown, "instance %s records no creation time, so a release can't be bound to it", instance)
	}

	home := enginebase.HomeDir()
	env := removalpass.NewRemovalEnv(root, home, os.Getenv("PATH"))
	defer env.Close()
	commit, err := releaseItemCommit(ctx, env, dir, instance, item)
	if err != nil {
		return err
	}

	// The repository on the forge is the one the workspace configuration
	// names, read from the root and never from the clone's own remote,
	// which the instance's agent can rewrite.
	cfg, err := sessionlist.LoadWorkspaceConfig(root)
	if err != nil {
		return releaseRefuse(instance, releaseUnchecked, "the workspace configuration can't be read, so the repository's forge isn't known: %v", err)
	}
	cloneURL, _ := removalpass.CloneURLsFromConfig(cfg)(path.Base(item.Repo))

	forge := releaseForge(func() string { return env.GitHubToken(ctx) })
	rel, err := releaseCheckAndPut(ctx, releaseCheck{
		Forge: forge, Home: home, Root: root, Instance: instance, Created: created,
		Item: item, Commit: commit, CloneURL: cloneURL, Proof: proof, Unchecked: unchecked,
	})
	if err != nil {
		return err
	}
	if jsonOut {
		doc := releaseAddDoc{Schema: clidoc.KindReleaseAdd, Instance: cleanOrEmpty(instance)}
		doc.Release, _ = releaseDocEntry(rel)
		return clidoc.Encode(cmd.OutOrStdout(), doc)
	}
	check := "checked"
	if !rel.Checked {
		check = "unchecked (" + rel.Cause + ")"
	}
	fmt.Fprintf(cmd.OutOrStdout(), "niwa: released %s in %s of instance %s at %s on %s, %s\n", releaseItemLabel(item), item.Repo, instance, commit, rel.Proof, check)
	return nil
}

// cleanOrEmpty is s when it passes clidoc.Clean, and "" otherwise.
func cleanOrEmpty(s string) string {
	c, _ := clidoc.Clean(s)
	return c
}

// releaseCheck is what release add's check and write act on: where the
// release goes, the item and the commit it is pinned to, the proof, and
// whether the caller acknowledged a proof niwa can't check.
type releaseCheck struct {
	Forge    release.Forge
	Home     string
	Root     string
	Instance string
	Created  time.Time
	Item     release.Item
	Commit   string
	CloneURL string
	Proof    string
	// Unchecked is the --unchecked acknowledgement. It holds for this one
	// item and this one call.
	Unchecked bool
}

// releaseCheckAndPut asks the forge whether the proof holds the item at its
// commit and writes the release when the forge confirms it, or, with the
// acknowledgement, when niwa couldn't check it. Every refusal leaves the
// instance's release set as it was, a release already in place for the item
// included, since nothing is written before the verdict allows it.
func releaseCheckAndPut(ctx context.Context, in releaseCheck) (release.Release, error) {
	apiBase, err := releaseAPIURL(in.Instance)
	if err != nil {
		return release.Release{}, err
	}
	releasedBy := releaseAttribution(in.Root)
	if err := releaseAuthorizer(ctx, release.Request{
		Item: in.Item, Commit: in.Commit, Proof: in.Proof, Unchecked: in.Unchecked, ReleasedBy: releasedBy,
	}); err != nil {
		return release.Release{}, releaseRefuse(in.Instance, releaseNotAuthorized, "%v; nothing was recorded", err)
	}
	verdict, err := release.Verify(ctx, in.Forge, in.CloneURL, in.Proof, in.Commit)
	if err != nil {
		if errors.Is(err, release.ErrProofInvalid) {
			return release.Release{}, releaseRefuse(in.Instance, releaseProofInvalid, "--%s takes a pull request URL on github.com or a pull request number", releasePRFlag)
		}
		return release.Release{}, releaseRefuse(in.Instance, releaseItemUnknown, "%v", err)
	}
	cause, err := releaseVerdictAllows(in.Instance, verdict, in.Unchecked)
	if err != nil {
		return release.Release{}, err
	}

	rel := release.Release{
		Item:        in.Item,
		Commit:      in.Commit,
		Proof:       verdict.Proof,
		APIBase:     apiBase,
		Checked:     cause == "",
		Cause:       cause,
		ReleasedBy:  releasedBy,
		NiwaVersion: buildinfo.Version(),
		ReleasedAt:  time.Now().UTC(),
	}
	if err := release.Put(in.Home, in.Root, in.Instance, in.Created, rel); err != nil {
		return release.Release{}, releaseRefuse(in.Instance, releaseUnwritten, "the release couldn't be written: %v", err)
	}
	return rel, nil
}

// releaseVerdictAllows decides whether a verdict lets a release be written:
// a refusal, or the cause to record it as unchecked with (empty for a proof
// the forge confirmed).
//
// A contradiction is refused first, before anything that looks at
// verdict.Cause. No uncheckable or acknowledged path may come ahead of this
// check: the --unchecked acknowledgement only ever answers a proof niwa
// couldn't check, never one the forge contradicted.
// TestReleaseVerdictContradictionWinsOverTheAcknowledgement turns red if the
// two are swapped. Verify's Detail names the pull request for every
// contradiction.
func releaseVerdictAllows(instance string, verdict release.Verdict, unchecked bool) (string, error) {
	if verdict.Contradiction != "" {
		return "", releaseRefuse(instance, verdict.Contradiction, "%s; nothing was recorded", verdict.Detail)
	}
	if verdict.Cause == "" {
		return "", nil
	}
	if !unchecked {
		return "", releaseRefuse(instance, releaseUnchecked,
			"%s: niwa couldn't check pull request %s: %s; nothing was recorded. To release it anyway, run the command again with --%s, which records it as unchecked with that cause",
			verdict.Cause, verdict.Proof, verdict.Detail, releaseUncheckedFlag)
	}
	return verdict.Cause, nil
}

// releasePlace places release add's caller. A variable so tests can fix the
// placement.
var releasePlace = func(root string) attribution.Attribution { return callerplace.Place(root) }

// releaseAttribution is released_by for a new release: the kind, session
// and evidence callerplace.Place gives for the caller. A placement that
// can't stand in a record reads unknown with evidenceUnrecordablePlacement,
// so the release says niwa couldn't tell rather than say nothing.
func releaseAttribution(root string) release.Attribution {
	a := releasePlace(root)
	if a.Check(workspace.ValidSessionID) != nil {
		a = attribution.Attribution{Kind: attribution.Unknown, Evidence: evidenceUnrecordablePlacement}
	}
	r := release.Attribution{Kind: string(a.Kind), Session: a.Session, Evidence: []string{}}
	if a.Evidence != "" {
		r.Evidence = append(r.Evidence, a.Evidence)
	}
	return r
}

func runReleaseList(cmd *cobra.Command, args []string) error {
	return runRelease(cmd, args, 1, 1, releaseList)
}

func releaseList(cmd *cobra.Command, args []string, jsonOut bool) error {
	write := writeReleaseList
	if jsonOut {
		write = func(w io.Writer, instance string, set release.Set, branches []removal.BasisBranch, heads []removal.WorktreeHead) {
			_ = clidoc.Encode(w, releaseListDocument(instance, set, branches, heads))
		}
	}
	wsValue, _ := cmd.Flags().GetString(releaseWorkspaceFlag)
	wsSet := cmd.Flags().Changed(releaseWorkspaceFlag)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := sessionWorkspaceRoot(verbRelease+" list", releaseWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	dir, err := releaseInstancePath(root, args[0])
	if err != nil {
		return err
	}
	instance := filepath.Base(dir)
	home := enginebase.HomeDir()
	// An instance with no creation time can hold no release: Load binds
	// every release file to it.
	created, _ := removal.InstanceCreated(dir)
	set := release.Load(home, root, instance, created)
	if set.Len() == 0 {
		write(cmd.OutOrStdout(), instance, set, nil, nil)
		return nil
	}
	// The tips are read as release add reads them. The forge isn't asked
	// anything, so no token is resolved.
	env := removalpass.NewRemovalEnv(root, home, os.Getenv("PATH"))
	defer env.Close()
	branches, err := env.ReadBranches(ctx, dir)
	if err != nil {
		return fmt.Errorf("niwa: error: the branches of instance %s couldn't be read, so whether its releases apply isn't known: %w", instance, err)
	}
	var heads []removal.WorktreeHead
	for _, rel := range set.All() {
		if rel.Item.Kind == release.KindDetached {
			if heads, err = env.ReadWorktreeHeads(ctx, dir); err != nil {
				return fmt.Errorf("niwa: error: the worktrees of instance %s couldn't be read, so whether its releases apply isn't known: %w", instance, err)
			}
			break
		}
	}
	write(cmd.OutOrStdout(), instance, set, branches, heads)
	return nil
}

// releaseListDocument is the niwa.release.list/v1 document for set: each
// release, in the order writeReleaseList prints them, with whether it
// applies. A release with a value that doesn't pass clidoc.Clean is left
// out.
func releaseListDocument(instance string, set release.Set, branches []removal.BasisBranch, heads []removal.WorktreeHead) releaseListDoc {
	doc := releaseListDoc{Schema: clidoc.KindReleaseList, Instance: cleanOrEmpty(instance), Releases: []releaseListEntry{}}
	for _, rel := range set.All() {
		entry, ok := releaseDocEntry(rel)
		if !ok {
			continue
		}
		doc.Releases = append(doc.Releases, releaseListEntry{Released: entry, Applies: releaseApplies(set, rel, branches, heads)})
	}
	return doc
}

// releaseApplies reports whether rel applies to its item's current commit:
// a branch's tip in branches, or the HEAD of its worktree in heads while
// that HEAD is still detached. An item neither holds was deleted, or is back
// on a branch, and its release applies to nothing.
func releaseApplies(set release.Set, rel release.Release, branches []removal.BasisBranch, heads []removal.WorktreeHead) bool {
	tip := ""
	switch rel.Item.Kind {
	case release.KindBranch:
		for _, b := range branches {
			if b.Repo == rel.Item.Repo && b.Name == rel.Item.Name {
				tip = b.Head
				break
			}
		}
	case release.KindDetached:
		for _, h := range heads {
			if h.Repo == rel.Item.Repo && h.Path == rel.Item.Name && h.Detached {
				tip = h.Head
				break
			}
		}
	}
	_, ok := set.Applies(rel.Item.Repo, rel.Item, tip)
	return ok
}

// writeReleaseList prints one line per release in set, saying whether it
// applies (releaseApplies).
func writeReleaseList(w io.Writer, instance string, set release.Set, branches []removal.BasisBranch, heads []removal.WorktreeHead) {
	if set.Len() == 0 {
		fmt.Fprintf(w, "niwa: instance %s holds no release\n", instance)
		return
	}
	for _, rel := range set.All() {
		check := "checked"
		if !rel.Checked {
			check = "unchecked (" + rel.Cause + ")"
		}
		applies := "doesn't apply"
		if releaseApplies(set, rel, branches, heads) {
			applies = "applies"
		}
		fmt.Fprintf(w, "%s %s %s at %s  %s%s  %s  %s\n",
			rel.Item.Repo, rel.Item.Kind, rel.Item.Name, rel.Commit, rel.Proof, releaseServer(rel.APIBase), check, applies)
	}
}

// releaseServer is " via <api base>" for a release recorded while
// NIWA_GITHUB_API_URL pointed niwa at a server other than GitHub's own API,
// so a person can see which server checked it, scrubbed for a terminal. It
// is "" when the release names no server or names GitHub's own.
func releaseServer(apiBase string) string {
	if apiBase == "" || strings.TrimRight(apiBase, "/") == github.DefaultAPIURL {
		return ""
	}
	return " via " + removal.ScrubEvidence(apiBase, 200)
}

func runReleaseWithdraw(cmd *cobra.Command, args []string) error {
	return runRelease(cmd, args, 1, 1, releaseWithdrawCommand)
}

func releaseWithdrawCommand(cmd *cobra.Command, args []string, jsonOut bool) error {
	wsValue, _ := cmd.Flags().GetString(releaseWorkspaceFlag)
	wsSet := cmd.Flags().Changed(releaseWorkspaceFlag)
	item, ok := releaseItemFlags(cmd)
	if !ok {
		return releaseUsage("niwa: error: release withdraw needs --%s and one of --%s or --%s", releaseRepoFlag, releaseBranchFlag, releaseDetachedFlag)
	}
	root, err := sessionWorkspaceRoot(verbRelease+" withdraw", releaseWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := releaseGuard(ctx, root, args[0], "withdraw a release of"); err != nil {
		return err
	}
	dir, err := releaseInstancePath(root, args[0])
	if err != nil {
		return err
	}
	if err := releaseWithdraw(enginebase.HomeDir(), root, dir, item); err != nil {
		return err
	}
	if jsonOut {
		return clidoc.Encode(cmd.OutOrStdout(), releaseWithdrawDoc{
			Schema:   clidoc.KindReleaseWithdraw,
			Instance: cleanOrEmpty(filepath.Base(dir)),
			Withdrawn: releaseItemDoc{
				Repo: cleanOrEmpty(item.Repo),
				Kind: string(item.Kind),
				Name: cleanOrEmpty(item.Name),
			},
		})
	}
	fmt.Fprintf(cmd.OutOrStdout(), "niwa: withdrew the release of %s in %s of instance %s; a removal judges it again\n",
		releaseItemLabel(item), item.Repo, filepath.Base(dir))
	return nil
}

// releaseWithdraw drops the release of item from the instance at dir under
// the instance lock. It asks the forge nothing. An item the instance holds
// no release for, including one whose release file isn't niwa's own, is
// refused with release-item-unknown and nothing is written.
func releaseWithdraw(home, root, dir string, item release.Item) error {
	instance := filepath.Base(dir)
	refuse := func(word, format string, args ...any) error {
		return &releaseRefusal{Verb: "withdraw a release of", Target: instance, Word: word, Detail: fmt.Sprintf(format, args...)}
	}
	if err := release.ValidateItem(item); err != nil {
		return refuse(releaseItemUnknown, "%v", err)
	}
	unlock, err := instancelock.Take(dir, "release withdraw")
	if err != nil {
		return err
	}
	defer unlock()
	created, err := removal.InstanceCreated(dir)
	if err != nil {
		return refuse(releaseItemUnknown, "instance %s records no creation time, so it holds no release", instance)
	}
	found, err := release.Withdraw(home, root, instance, created, item)
	if err != nil {
		return refuse(releaseUnwritten, "the release file couldn't be rewritten: %v", err)
	}
	if !found {
		return refuse(releaseItemUnknown, "instance %s holds no release of %s in repository %s; nothing was changed", instance, releaseItemLabel(item), item.Repo)
	}
	return nil
}

func runReleaseLog(cmd *cobra.Command, args []string) error {
	return runRelease(cmd, args, 0, 1, releaseLog)
}

func releaseLog(cmd *cobra.Command, args []string, jsonOut bool) error {
	wsValue, _ := cmd.Flags().GetString(releaseWorkspaceFlag)
	wsSet := cmd.Flags().Changed(releaseWorkspaceFlag)
	root, err := sessionWorkspaceRoot(verbRelease+" log", releaseWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	instance := ""
	if len(args) == 1 {
		instance = args[0]
	}
	recs, err := release.Removals(enginebase.HomeDir(), root, time.Now(), instance)
	if err != nil {
		return fmt.Errorf("niwa: error: reading the removal records: %w", err)
	}
	if jsonOut {
		return clidoc.Encode(cmd.OutOrStdout(), releaseLogDocument(recs))
	}
	writeReleaseLog(cmd.OutOrStdout(), recs)
	return nil
}

// releaseLogDocument is the niwa.release.log/v1 document for recs, in the
// order writeReleaseLog prints them. An item with a value that doesn't pass
// clidoc.Clean is left out.
func releaseLogDocument(recs []release.Removal) releaseLogDoc {
	doc := releaseLogDoc{Schema: clidoc.KindReleaseLog, Removals: []releaseLogRemoval{}}
	for _, r := range recs {
		rec := releaseLogRemoval{
			RemovedAt: r.RemovedAt.UTC().Format(time.RFC3339),
			Instance:  cleanOrEmpty(r.Instance),
			Released:  []releaseLogItem{},
		}
		for _, rel := range r.Released {
			entry, ok := releaseDocEntry(rel)
			if !ok {
				continue
			}
			rec.Released = append(rec.Released, releaseLogItem{Released: entry, ReleasedBy: cleanOrEmpty(rel.ReleasedBy.Kind)})
		}
		for _, w := range r.Waived {
			check, ok1 := clidoc.Clean(w.Check)
			evidence, ok2 := clidoc.Clean(w.Evidence)
			if !ok1 || !ok2 {
				continue
			}
			entry := clidoc.Waived{Check: check, Evidence: evidence}
			for _, p := range w.Paths {
				if v, ok := clidoc.Clean(p); ok {
					entry.Paths = append(entry.Paths, v)
				}
			}
			rec.Waived = append(rec.Waived, entry)
		}
		for _, c := range r.LetGo {
			repo, ok1 := clidoc.Clean(c.Repo)
			commit, ok2 := clidoc.Clean(c.Commit)
			reason, ok3 := clidoc.Clean(c.Reason)
			if ok1 && ok2 && ok3 {
				rec.LetGo = append(rec.LetGo, release.LetGo{Repo: repo, Commit: commit, Subject: cleanOrEmpty(c.Subject), Reason: reason})
			}
		}
		doc.Removals = append(doc.Removals, rec)
	}
	return doc
}

// writeReleaseLog prints one line per released item and per commit let go of
// every record, newest removal first.
func writeReleaseLog(w io.Writer, recs []release.Removal) {
	if len(recs) == 0 {
		fmt.Fprintln(w, "niwa: no removal let released work go, or a leftover commit, in the last 30 days")
		return
	}
	for _, r := range recs {
		for _, rel := range r.Released {
			check := "checked"
			if !rel.Checked {
				check = "unchecked (" + rel.Cause + ")"
			}
			fmt.Fprintf(w, "%s  instance %s  %s %s %s at %s  %s  %s  released by %s\n",
				r.RemovedAt.UTC().Format(time.RFC3339), r.Instance, rel.Item.Repo, rel.Item.Kind, rel.Item.Name,
				rel.Commit, rel.Proof, check, rel.ReleasedBy.Kind)
		}
		for _, c := range r.LetGo {
			fmt.Fprintf(w, "%s  instance %s  %s commit %s  let go: %s\n",
				r.RemovedAt.UTC().Format(time.RFC3339), r.Instance, removal.ScrubEvidence(c.Repo, 200), removal.ScrubEvidence(c.Commit, 64),
				removal.ScrubEvidence(c.Reason, 200))
		}
	}
}
