package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// documentSourceName is the document source's name in the pass's output,
// the same word its staged records carry and niwa watch discard --source
// takes.
const documentSourceName = watch.SourceDocuments

// errDocumentSourceFailed is the pass's error when the document source
// reported a failure (a repository it couldn't poll, a staging it couldn't
// finish) after the rest of the pass ran. The lines naming each failure were
// already printed.
var errDocumentSourceFailed = errors.New("niwa watch: the document source reported a failure; see the lines above")

// documentLiveKey is a document record's key in the pass's liveness map. It
// can't collide with a review's owner/repo#N identity.
func documentLiveKey(handle string) string { return "document:" + handle }

// documentForge is the forge the document source reads through, a seam for
// tests. Production uses the pass's API client.
var documentForge = func(c *github.APIClient) watch.DocForge { return c }

// documentSource stages a contained session for a watched document merged
// as Accepted on the default branch of a repository the workspace lists. It
// is off unless the workspace config sets [watch] documents = true and gives
// the layout ([watch.document_session] and [[watch.document_kinds]]) that
// says which documents are watched and what a staged session runs.
type documentSource struct {
	cmd    *cobra.Command
	out    io.Writer
	layout *watch.DocumentLayout
	root   string
	cwd    string
	client *github.APIClient
	forge  watch.DocForge
	plan   reviewPlan
	repos  []string // sorted owner/repo keys the source polls

	state *watch.DocState
	// failed is set when a repository's poll or a staging failed.
	failed bool
	// jobsDir is Claude Code's jobs directory, which Decide reads to tell
	// whether a staged record's session is live.
	jobsDir string
}

var _ watch.PassSource = (*documentSource)(nil)

// newDocumentSource returns the document source when the workspace turns it
// on, and nil when it doesn't. A pass with the source off removes the
// source's state file, so turning it on later starts from a baseline pass.
func newDocumentSource(cmd *cobra.Command, root, cwd string, client *github.APIClient, plan reviewPlan, scope *watch.WorkspaceScope) (*documentSource, error) {
	configPath, _, err := config.Discover(cwd)
	if err != nil {
		return nil, err
	}
	res, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	if !res.Config.Watch.Documents {
		if err := watch.RemoveDocState(root); err != nil {
			return nil, err
		}
		return nil, nil
	}
	out := cmd.OutOrStdout()
	// niwa has no layout of its own: with documents on and none in the
	// config, the source stays off, says why on every pass, and keeps no
	// state, as it does when switched off.
	layout, err := watch.NewDocumentLayout(res.Config.Watch)
	if errors.Is(err, watch.ErrNoDocumentLayout) {
		fmt.Fprintf(out, "niwa watch: documents: off: [watch] documents = true, but %s; no document is polled or staged\n", err)
		if err := watch.RemoveDocState(root); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The workspace's exact repositories are watched, and so are the
	// repositories a whole-org source brought in, read from what the
	// instances were applied with rather than from an org-wide listing,
	// which would cost a call on every pass. An instance whose state can't
	// be read is skipped and said; it fails nothing.
	applied, skipped := watch.AppliedRepos(root, ownerRepoFromGitURL)
	for _, why := range skipped {
		fmt.Fprintf(out, "niwa watch: documents: skipped an instance's repositories: %s\n", watch.SanitizeErrorLine(why))
	}
	repos := scope.DocumentRepos(applied)
	return &documentSource{
		cmd:     cmd,
		out:     out,
		layout:  layout,
		root:    root,
		cwd:     cwd,
		client:  client,
		forge:   documentForge(client),
		plan:    plan,
		repos:   repos,
		jobsDir: defaultJobsDir(),
	}, nil
}

func (s *documentSource) Name() string { return documentSourceName }

// Poll polls each listed repository in turn. One repository's failure is
// reported and leaves that repository's state as it was; the others are
// polled and saved. Poll returns an error only when no state can be read or
// written at all, or when any repository failed.
func (s *documentSource) Poll(ctx context.Context) error {
	st, err := watch.LoadDocState(s.root)
	if err != nil {
		return err
	}
	if st == nil {
		st = watch.NewDocState()
	}
	s.state = st
	var failed []string
	for _, key := range s.repos {
		owner, repo, _ := strings.Cut(key, "/")
		rep, err := s.layout.PollDocRepo(ctx, s.forge, st, owner, repo)
		if err != nil {
			fmt.Fprintf(s.out, "niwa watch: documents: couldn't poll %s: %s\n", key, watch.SanitizeErrorLine(err.Error()))
			failed = append(failed, key)
			continue
		}
		for _, p := range rep.Unparseable {
			fmt.Fprintf(s.out, "niwa watch: documents: %s:%s has no readable status (%s); nothing staged for it\n", key, watch.SanitizeErrorLine(p.Path), p.Reason)
		}
		if rep.Baseline {
			fmt.Fprintf(s.out, "niwa watch: documents: recorded the baseline for %s at %s; documents already Accepted there are not staged\n", key, shortSHA(rep.Tip))
		}
	}
	if err := watch.SaveDocState(s.root, st); err != nil {
		return err
	}
	if len(failed) > 0 {
		s.failed = true
		return fmt.Errorf("documents: %d repositor%s couldn't be polled", len(failed), plural(len(failed), "y", "ies"))
	}
	return nil
}

// docPlan is a document plan's payload.
type docPlan struct {
	key   string
	entry watch.DocEntry
	topic string
	// reason is why a Noop stages nothing, printed when it's committed.
	reason string
}

// Decide settles any staging an earlier pass cut short, then plans every
// pending document: Noop when a later stage's document already exists or an
// identifier fails its form, Defer while an earlier session for the same
// document is still live, and Fresh otherwise.
func (s *documentSource) Decide(_ context.Context) ([]watch.SourcePlan, error) {
	if s.state == nil {
		return nil, nil
	}
	if err := s.settleLaunching(); err != nil {
		return nil, err
	}
	pending := s.state.PendingDocuments()
	// A failed staging's record goes once its document is no longer
	// pending: staged, observed, or gone from the state.
	keep := make(map[string]bool, len(pending))
	for _, key := range pending {
		keep[key] = true
	}
	if err := watch.DocumentLaunchFailures.Prune(s.root, keep); err != nil {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "niwa watch: warning: pruning the failed document staging record: %s\n", watch.SanitizeErrorLine(err.Error()))
	}
	var plans []watch.SourcePlan
	for _, key := range pending {
		e := *s.state.Documents[key]
		p := docPlan{key: key, entry: e}
		kind := watch.Fresh
		topic, problem := s.layout.ValidDocumentIdentifiers(e.Repo, e.Path, e.Commit)
		p.topic = topic
		switch {
		case problem != "":
			kind = watch.Noop
			p.reason = fmt.Sprintf("not staged: %s", problem)
		case e.NextStage:
			kind = watch.Noop
			p.reason = "not staged: a later stage's document for this topic already exists"
		case e.Handle != "" && s.recordLive(e.Handle):
			kind = watch.Defer
		}
		plans = append(plans, watch.SourcePlan{Source: documentSourceName, Key: key, Kind: kind, Item: p})
	}
	return plans, nil
}

// recordLive reports whether a staged record exists for handle and its
// session is live.
func (s *documentSource) recordLive(handle string) bool {
	rec, err := watch.LoadStagedRecord(s.root, handle)
	if err != nil {
		return false
	}
	return removalpass.InstanceHasLiveJob(s.jobsDir, rec.InstancePath)
}

// settleLaunching resolves every entry an earlier pass left launching: a
// record whose launch returned (or whose session is running) makes it
// staged; a record whose launch never returned and has no session is
// removed with its instance, and the entry goes back to pending; no record
// at all sends it back to pending.
func (s *documentSource) settleLaunching() error {
	keys := s.state.LaunchingDocuments()
	var gate *removalpass.RemovalGate
	for _, key := range keys {
		if err := s.settleEntry(s.state.Documents[key], &gate); err != nil {
			return err
		}
	}
	if len(keys) > 0 {
		return watch.SaveDocState(s.root, s.state)
	}
	return nil
}

// settleEntry is settleLaunching for one entry. It holds the instance's lock
// from before the look for a session until the record, the instance and the
// store are gone, so what it saw can't change under it. A lock it can't get
// leaves the entry launching, as a protected instance does.
func (s *documentSource) settleEntry(e *watch.DocEntry, gate **removalpass.RemovalGate) error {
	rec, err := watch.LoadStagedRecord(s.root, e.Handle)
	if err != nil {
		e.State = watch.DocPending
		return nil
	}
	if rec.InstancePath != "" {
		release, err := instancelock.Take(rec.InstancePath, "watch")
		if err != nil {
			reportStays(s.out, rec.InstancePath, removalpass.FailedWhy(instancelock.Reason(err)))
			return nil
		}
		defer release()
	}
	if rec.Launched || removalpass.InstanceHasLiveJob(s.jobsDir, rec.InstancePath) {
		if !rec.Launched {
			rec.Launched = true
			if err := saveStagedRecordFunc(s.root, rec); err != nil {
				return err
			}
		}
		e.State = watch.DocStaged
		return nil
	}
	if rec.InstancePath != "" && protectedStays(s.out, s.root, rec.InstancePath) {
		return nil
	}
	// The instance is one an earlier pass made and no session started in,
	// so its removal is niwa's own judgment: it goes through the same
	// gated discard a dead staged review does. When the instance stays,
	// whether the workspace's pre-removal command refused, the removal
	// rule kept it or its destroy failed, the record stays and so does
	// the entry, and the next pass asks again.
	if *gate == nil {
		*gate = removalpass.NewRemovalGate(s.root, removeStepWatchDiscard, s.out)
	}
	discardStagedRecord(s.out, s.root, e.Handle, rec, "its staging was cut short before the session launched", *gate)
	if _, err := watch.LoadStagedRecord(s.root, e.Handle); err == nil {
		return nil
	}
	// No session ever ran in the store, so it goes with the record. Only
	// the store niwa would name for this handle is removed, never a path
	// the record merely claims.
	if rec.KotoRoot != "" {
		if home, err := os.UserHomeDir(); err == nil {
			if store, err := watch.NewKotoStore(home, s.root, watch.DeveloperKotoHome(os.Getenv, home), e.Handle); err == nil && store.Dir() == rec.KotoRoot {
				_ = store.Remove()
			}
		}
	}
	e.State = watch.DocPending
	return nil
}

// Stage provisions a contained instance for one accepted document and
// launches a detached session in it whose prompt carries only identifiers.
// The entry is marked launching, and the staged record saved, before the
// launch, so a pass cut short mid-stage is settled by the next one rather
// than staged twice.
//
// The session runs on the review path: its instance is provisioned on the
// review allowlist, its settings are the review settings under the OS
// sandbox, and its launch is a review launch. Its one difference is its koto
// store, ~/.niwa/w-<key>/watch-koto/<handle>/live/, the only place it may
// write outside its instance (see watch.KotoStore). Every refusal that
// doesn't depend on the instance (no sandbox plan, an installed koto outside
// the supported range, a handle or session name off its form) comes before
// anything is created.
//
// A stage that fails after its instance was provisioned, and whose rollback
// removed that instance, is recorded in watch.DocumentLaunchFailures at the
// document's accepted commit, the record and backoff a refused review launch
// gets. While that backoff runs, Stage provisions nothing and returns
// launchBackoffError.
func (s *documentSource) Stage(ctx context.Context, sp watch.SourcePlan) (retErr error) {
	p := sp.Item.(docPlan)
	cmd := s.cmd
	stderr := cmd.ErrOrStderr()
	owner, repo, _ := strings.Cut(p.entry.Repo, "/")

	// A document session holds a write path outside its instance, its koto
	// store, and only the sandbox confines it. A pass always has a sandboxed
	// plan (resolveReviewPlan); this holds for a caller that brings another.
	if !s.plan.sandbox {
		return errors.New("a document session needs the OS sandbox, and this plan has none")
	}
	// A host without claude can't launch the session, so the stage fails
	// with the launch's setup error before the entry is marked or anything
	// is provisioned: the entry stays pending, nothing is recorded, and the
	// pass fails naming the cause (runDocumentPlans).
	if err := preflightLaunchBinary(claudeLaunchSpec()); err != nil {
		return err
	}
	// A document whose staging failed at this accepted commit before waits
	// out the failure's backoff before anything is provisioned again.
	failures, err := watch.DocumentLaunchFailures.Load(s.root)
	if err != nil {
		return err
	}
	if f, ok := failures[p.key]; ok && f.Waiting(p.entry.Commit, timeNow()) {
		return &launchBackoffError{failure: f}
	}
	// The store's deny list names koto's files as the supported releases keep
	// them; a koto outside that range is refused before anything is created.
	if err := watch.CheckKotoVersion(ctx); err != nil {
		return err
	}

	slug := provision.Slug("doc-" + p.topic)
	namePrefix, err := provision.NameSuffix(slug)
	if err != nil {
		return fmt.Errorf("generating instance name: %w", err)
	}
	// The handle is the instance's name prefix, so it is unique per staging.
	handle := namePrefix
	// The koto session name the session's workflow addresses its acceptance
	// question to, which decide answers as.
	stagedSession := "niwa-staged-" + handle
	if !config.ValidKotoSessionName(stagedSession) {
		return fmt.Errorf("the staged session name %q isn't a koto session name", stagedSession)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("finding the home directory for the koto store: %w", err)
	}
	store, err := watch.NewKotoStore(home, s.root, watch.DeveloperKotoHome(os.Getenv, home), handle)
	if err != nil {
		return err
	}
	reapOpportunistically(s.root)
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return fmt.Errorf("error: loading %s: %w", globalConfigPathForError(), err)
	}
	if err := admitWatchStage(stderr, gc, s.root); err != nil {
		return err
	}
	model, modelWarning := launchplan.ResolveModel(claudeLaunchSpec(), gc.Global.DispatchModel)
	if modelWarning != "" {
		fmt.Fprintf(stderr, "niwa watch: %s\n", modelWarning)
	}

	// Record the handle on the entry, marked launching, before anything is
	// provisioned.
	entry := s.state.Documents[p.key]
	entry.State = watch.DocLaunching
	entry.Handle = handle
	if err := watch.SaveDocState(s.root, s.state); err != nil {
		return err
	}
	success := false
	recordSaved := false
	storeCreated := false
	var instancePath string
	defer func() {
		if success {
			return
		}
		if instancePath != "" {
			release, stays := lockForUndo(stderr, s.root, instancePath, "watch")
			defer release()
			if stays {
				// The record, the instance and the store stay together, and the
				// entry stays launching, so the next pass settles them
				// (settleLaunching). Without a record there's nothing to settle:
				// the entry is left observed, as for an instance the rule keeps.
				withdrawKeptReviewTrust(instancePath)
				then := "its record and its store stay too, and the next pass looks again"
				if !recordSaved {
					entry.State = watch.DocObserved
					entry.Commit, entry.Handle = "", ""
					then = "the document won't be staged again until it is accepted again"
					// Nothing would find the store again, and no session used it.
					if storeCreated {
						_ = store.Remove()
					}
				}
				if err := watch.SaveDocState(s.root, s.state); err != nil {
					fmt.Fprintf(stderr, "niwa watch: warning: couldn't record what became of the failed stage of %s:%s: %v\n",
						p.entry.Repo, p.entry.Path, err)
				}
				fmt.Fprintf(stderr, "niwa watch: kept the failed stage's instance %s for %s:%s; %s\n",
					filepath.Base(instancePath), p.entry.Repo, p.entry.Path, then)
				return
			}
		}
		// Nothing launched: drop the record and the koto store, and remove
		// the instance unless the removal rule keeps it. A removed instance
		// puts the entry back to pending, so a later pass stages it again.
		// A kept one has its trust grants withdrawn, as the destroy would
		// have withdrawn them, and the entry is left observed, as stageReview
		// records a kept review's head handled: a later pass doesn't stage a
		// second instance beside it, and only a new acceptance of the
		// document stages it again.
		if recordSaved {
			_ = watch.DeleteStagedRecord(s.root, handle)
		}
		if storeCreated {
			_ = store.Remove()
		}
		entry.State = watch.DocPending
		kept, removed := false, false
		if instancePath != "" {
			// Not JustCreated: a session store that can't be read still keeps it.
			if keptByRule(stderr, s.root, rollbackUnit{InstancePath: instancePath, Liveness: removal.LivenessGone, RegisteredOnly: true}) {
				kept = true
				withdrawKeptReviewTrust(instancePath)
				entry.State = watch.DocObserved
				entry.Commit, entry.Handle = "", ""
			} else {
				_ = destroyInstanceFunc(instancePath)
				removed = true
			}
			removeLaunchSettings(instancePath)
		}
		if err := watch.SaveDocState(s.root, s.state); err != nil && kept {
			fmt.Fprintf(stderr, "niwa watch: warning: kept the failed stage's instance for %s:%s, but could not record the document as handled, so a later pass may stage it again: %v\n",
				p.entry.Repo, p.entry.Path, err)
			return
		}
		if kept {
			fmt.Fprintf(stderr, "niwa watch: kept the failed stage's instance for %s:%s; the document won't be staged again until it is accepted again\n",
				p.entry.Repo, p.entry.Path)
		}
		// The document is pending again and its instance is gone, so a
		// later pass would provision a new one for the same refusal: record
		// the failure, so the backoff spaces those passes out. A launch the
		// host's setup stopped is not a refusal and is never recorded or
		// backed off: the pass fails on it at once (runDocumentPlans).
		var setup *launchSetupError
		if removed && !errors.As(retErr, &setup) {
			recordFailedStaging(stderr, s.root, p, retErr)
		}
	}()

	// The review provisioning: the instance gets no workspace env but the
	// model credentials, and no env-output file.
	instancePath, err = provisionContainedInstance(ctx, stderr, s.root, s.cwd, namePrefix)
	if err != nil {
		return err
	}

	if err := markReviewInstance(stderr, instancePath); err != nil {
		return err
	}
	// The prompt runs the workflow plugin's command, so the launch carries
	// that plugin, from the copy apply placed for this instance. Without one
	// the session couldn't run its prompt, so the stage is refused here,
	// naming the plugin, and the rollback removes the instance.
	pluginDir, err := documentPluginDir(s.layout, instancePath, store.StoresRoot)
	if err != nil {
		return err
	}
	if err := writeWatchAuthorityRecordFunc(stderr, s.root, instancePath); err != nil {
		return err
	}
	if err := store.Create(); err != nil {
		return err
	}
	storeCreated = true
	seedReviewInstanceTrust(stderr, instancePath, true)
	creds, err := withholdContainedSecrets(stderr, instancePath, p.entry.Repo+":"+p.entry.Path)
	if err != nil {
		return err
	}
	places, err := newSessionPlaces(ctx, s.root, instancePath, true, &store, pluginDir, s.layout.Plugin())
	if err != nil {
		return err
	}
	if err := watch.ApplyDocumentSettings(instancePath, store, places, s.layout.Plugin()); err != nil {
		return err
	}
	if err := watch.MakeBuildCacheDir(instancePath); err != nil {
		return err
	}
	if err := checkInstanceForSession(ctx, instancePath); err != nil {
		return err
	}
	settingsDigest, err := watch.ReviewSettingsDigest(instancePath)
	if err != nil {
		return fmt.Errorf("recording the document instance's settings digest: %w", err)
	}
	prompt := s.layout.BuildDocumentPrompt(p.topic, p.entry.Repo, p.entry.Path, p.entry.Commit)
	reapKey, err := launchreg.NewDispatchID(provision.RandReader)
	if err != nil {
		return fmt.Errorf("generating the document session's reap key: %w", err)
	}

	// A review launch, with the session's koto store as its KOTO_HOME and the
	// staged-session marker naming the session decide answers as. It is built
	// before the record is saved, since that writes the settings file whose
	// hash the record keeps.
	env := watchLaunchEnv(s.root, reapKey)
	env.StagedSession = stagedSession
	env.KotoHome = store.Live
	req, err := watchDocumentLaunch(instancePath, slug, prompt, model, pluginDir, store, places, creds, env)
	if err != nil {
		return err
	}

	rec := watch.StagedRecord{
		Handle:         handle,
		Owner:          owner,
		Repo:           repo,
		InstancePath:   instancePath,
		ReapKey:        reapKey,
		SettingsDigest: settingsDigest,
		GuardPath:      watch.GuardPath(),
		ReadPlaces:     places,
		Kind:           watch.RecordKindDocument,
		Source:         watch.SourceDocuments,
		Path:           p.entry.Path,
		Commit:         p.entry.Commit,
		Topic:          p.topic,
		KotoRoot:       store.Dir(),
		StagedSession:  stagedSession,
	}
	rec.EligibleCoordinator = lookupEligibleCoordinator(stderr, s.root, owner, repo, p.entry)
	if err := saveStagedRecordFunc(s.root, rec); err != nil {
		return err
	}
	recordSaved = true

	// A refused launch fails the stage like any refusal after provisioning:
	// the rollback removes the instance, puts the entry back to pending and
	// records the failure at the accepted commit, so a launch refused on
	// every pass is retried on the backoff a refused review launch gets
	// rather than costing a clone each pass. When the removal rule keeps a
	// document's instance, the entry is left observed and only a new
	// acceptance stages it again. A launch the host's setup stopped
	// (launchSetupError, wrapped here) is rolled back the same way but never
	// recorded, so nothing backs it off.
	if err := launchContainedSession(ctx, req, places); err != nil {
		return fmt.Errorf("launching document session: %w", err)
	}
	success = true
	if err := watch.DocumentLaunchFailures.Clear(s.root, p.key); err != nil {
		fmt.Fprintf(stderr, "niwa watch: warning: the document session for %s:%s launched, but its earlier failed staging couldn't be cleared from the record: %s\n",
			p.entry.Repo, p.entry.Path, watch.SanitizeErrorLine(err.Error()))
	}

	rec.SessionID, rec.ShortID = captureReviewSession(instancePath)
	rec.Launched = true
	if err := saveStagedRecordFunc(s.root, rec); err != nil {
		// The session is running; the next pass settles the entry from the
		// record written before the launch and the live session.
		fmt.Fprintf(stderr, "niwa watch: warning: the document session for %s:%s launched, but its record couldn't be updated: %v\n", p.entry.Repo, p.entry.Path, err)
	}
	fmt.Fprintf(s.out, "niwa watch: staged document session for %s:%s at %s (handle %s)%s\n",
		p.entry.Repo, p.entry.Path, shortSHA(p.entry.Commit), handle, reviewWritePosture(true))
	printOpenHint(s.out, handle)
	return nil
}

// Commit records a plan in the document state: a staged Fresh plan's entry
// becomes staged, a Noop's becomes observed (with its reason printed), and a
// Defer is reported and stays pending.
func (s *documentSource) Commit(_ context.Context, sp watch.SourcePlan) error {
	p := sp.Item.(docPlan)
	e := s.state.Documents[p.key]
	if e == nil {
		return nil
	}
	switch sp.Kind {
	case watch.Fresh:
		e.State = watch.DocStaged
	case watch.Noop:
		e.State = watch.DocObserved
		// The path came from the forge and may not have passed the identifier
		// check, so it's printed through the sanitizer.
		fmt.Fprintf(s.out, "niwa watch: documents: %s:%s is Accepted; %s\n", e.Repo, watch.SanitizeErrorLine(e.Path), p.reason)
	case watch.Defer:
		fmt.Fprintf(s.out, "niwa watch: documents: %s:%s is Accepted again; waiting for its earlier session (handle %s) to finish\n", e.Repo, e.Path, e.Handle)
		return nil
	}
	return watch.SaveDocState(s.root, s.state)
}

// docPassResult is what the document plans did to the pass.
type docPassResult struct {
	capBlocked bool
	failed     bool
	// waits are the documents left alone while an earlier failed staging's
	// backoff runs.
	waits []docWait
}

// docWait is a document a pass left alone while an earlier failed staging's
// backoff runs: its repository and path, and the failure record at its
// accepted commit.
type docWait struct {
	name    string
	failure watch.LaunchFailure
}

// docWaitError is the error of a pass that waited out a failed document
// staging's backoff and staged nothing: each document whose staging still
// fails at its accepted commit, with how many stagings failed there and when
// the next retry is due. It keeps the pass failing while the failure lasts,
// so the failure notice fires, as refusalWaitError does for reviews.
func docWaitError(waits []docWait) error {
	parts := make([]string, len(waits))
	for i, w := range waits {
		parts[i] = fmt.Sprintf("%s (failed %d time(s), next retry after %s)",
			w.name, w.failure.Attempts, w.failure.NextRetry().UTC().Format(time.RFC3339))
	}
	return fmt.Errorf("niwa watch: documents: staging still fails for %d document(s) at the same accepted commit: %s", len(waits), strings.Join(parts, ", "))
}

// runDocumentPlans runs the document source's plans against what the
// reviews left of the budget, adding its stagings to res.
func runDocumentPlans(ctx context.Context, out io.Writer, docs *documentSource, plans []watch.SourcePlan, st *passStaging, res *watchPassResult) docPassResult {
	var dr docPassResult
	// setupFailed is set once a launch the host's setup stopped: every
	// later document would fail the same way, so none is provisioned.
	setupFailed := false
	for _, p := range plans {
		if p.Kind != watch.Fresh {
			if err := docs.Commit(ctx, p); err != nil {
				fmt.Fprintf(out, "niwa watch: documents: %s\n", watch.SanitizeErrorLine(err.Error()))
				dr.failed = true
			}
			continue
		}
		dp := p.Item.(docPlan)
		// Left uncommitted, so its entry stays pending for a later pass.
		if setupFailed {
			fmt.Fprintf(out, "niwa watch: documents: not staging %s:%s this pass: the host can't launch Claude Code; left pending\n", dp.entry.Repo, dp.entry.Path)
			continue
		}
		// Reviews were offered the budget first, so res.staged already
		// counts them. A document with nothing left is deferred: it isn't
		// committed, so its entry stays pending with its head, and the next
		// pass with room stages it.
		if !st.room(res) {
			if !st.limitBinds {
				fmt.Fprintf(out, "niwa watch: documents: deferred %s:%s: the staged-agent cap and the per-pass bound leave no room this pass; left pending for a later pass\n", dp.entry.Repo, dp.entry.Path)
			}
			dr.capBlocked = true
			continue
		}
		// With watch_daily_stage_limit set, a document counts toward the
		// limit as a review does: one ledger entry under its source and key.
		entry, ok := st.reserve(watch.SourceDocuments, p.Key)
		if !ok {
			dr.capBlocked = true
			continue
		}
		if err := docs.Stage(ctx, p); err != nil {
			st.release(docs.cmd.ErrOrStderr(), entry, dp.entry.Repo+":"+dp.entry.Path)
			var def *admissionDeferred
			if errors.Is(err, errAdmissionDeferred) && errors.As(err, &def) {
				v := def.Verdict
				fmt.Fprintf(out, "niwa watch: documents: deferred %s:%s: %s %.1f GiB available, floor %d GiB\n",
					dp.entry.Repo, dp.entry.Path, v.Input, v.AvailableGiB(), v.FloorGiB)
				res.deferred++
				continue
			}
			// An earlier failed staging's backoff still runs: nothing was
			// provisioned and the entry stays pending. The source didn't fail
			// this pass, but the wait is kept, so a pass that staged nothing
			// fails on it, as a review waiting out a refused launch does.
			var wait *launchBackoffError
			if errors.As(err, &wait) {
				fmt.Fprintln(out, docBackoffLine(dp.entry, wait.failure))
				res.launchRetryWaiting++
				dr.waits = append(dr.waits, docWait{name: dp.entry.Repo + ":" + dp.entry.Path, failure: wait.failure})
				continue
			}
			// The host's setup stopped the launch: the source fails at once
			// naming the cause, with nothing recorded and no backoff.
			var setup *launchSetupError
			if errors.As(err, &setup) {
				fmt.Fprintf(out, "niwa watch: documents: staging %s:%s failed: the host can't launch Claude Code: %s; fix the host's setup, and a later pass stages it again\n",
					dp.entry.Repo, dp.entry.Path, watch.SanitizeErrorLine(setup.Error()))
				dr.failed = true
				setupFailed = true
				continue
			}
			fmt.Fprintf(out, "niwa watch: documents: staging %s:%s failed: %s\n", dp.entry.Repo, dp.entry.Path, watch.SanitizeErrorLine(err.Error()))
			dr.failed = true
			continue
		}
		res.staged++
		if err := docs.Commit(ctx, p); err != nil {
			fmt.Fprintf(out, "niwa watch: documents: %s\n", watch.SanitizeErrorLine(err.Error()))
			dr.failed = true
		}
	}
	return dr
}

// recordFailedStaging records a document staging that failed after its
// instance was provisioned and removed, at the document's accepted commit,
// and says on w when a later pass retries it. A record that can't be written
// is reported too; without one the next pass simply retries.
func recordFailedStaging(w io.Writer, root string, p docPlan, stageErr error) {
	reason := "the stage failed"
	if stageErr != nil {
		reason = stageErr.Error()
	}
	f, err := watch.DocumentLaunchFailures.Record(root, p.key, p.entry.Commit, reason, "", timeNow())
	if err != nil {
		fmt.Fprintf(w, "niwa watch: warning: could not record the failed staging for %s:%s: %s\n", p.entry.Repo, p.entry.Path, watch.SanitizeErrorLine(err.Error()))
		return
	}
	retry := "the next pass retries it"
	if f.Attempts > 1 {
		retry = fmt.Sprintf("it failed %d times at this commit, so a pass retries it after %s", f.Attempts, f.NextRetry().UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(w, "niwa watch: documents: removed the failed stage's instance for %s:%s; the document stays pending and %s\n", p.entry.Repo, p.entry.Path, retry)
}

// docBackoffLine is the pass's line for a document left alone while an
// earlier failed staging's backoff runs.
func docBackoffLine(e watch.DocEntry, f watch.LaunchFailure) string {
	return fmt.Sprintf("niwa watch: documents: %s:%s: staging failed %d time(s) at commit %s (last: %s); the next retry is after %s",
		e.Repo, e.Path, f.Attempts, shortSHA(f.Head), f.Error, f.NextRetry().UTC().Format(time.RFC3339))
}

// lookupEligibleCoordinator names the coordinator that may decide the
// document besides the developer: the dispatcher of the one dispatched
// session whose clone of the repository holds the merged pull request's
// head. An entry with no head, or a lookup that doesn't find exactly one
// such session with a dispatcher, names none. It says on stderr what it
// found, and never fails the staging.
func lookupEligibleCoordinator(stderr io.Writer, root, owner, repo string, entry watch.DocEntry) *watch.EligibleCoordinator {
	if entry.HeadRef == "" || entry.HeadOID == "" {
		return nil
	}
	c, why := watch.FindEligibleCoordinator(watch.CoordinatorLookup{
		Root: root, HeadRef: entry.HeadRef, HeadOID: entry.HeadOID,
		CloneDir: func(inst string) (string, error) {
			rel, err := decideCloneRel(root, inst, owner, repo)
			if err != nil {
				return "", err
			}
			return filepath.Join(inst, rel), nil
		},
	})
	if c == nil {
		fmt.Fprintf(stderr, "niwa watch: %s:%s names no eligible coordinator (%s); only the developer may decide it\n", entry.Repo, entry.Path, why)
		return nil
	}
	name := c.SessionName
	if name == "" {
		name = c.SessionID
	}
	fmt.Fprintf(stderr, "niwa watch: %s:%s may also be decided by coordinator %s, the dispatcher of dispatch %s\n", entry.Repo, entry.Path, name, c.DispatchID)
	return c
}
