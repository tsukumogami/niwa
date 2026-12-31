package removal

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// maxConfirmTips bounds how many tips confirmEach asks one by one, a git
// process each. It doesn't bound the search for the tip that reaches a
// commit, which asks about every tip a remote lists.
const maxConfirmTips = 64

// heldOutcome is what the held check found in one repository: evidence for
// the errors bucket (a proof remote that couldn't be read, a scratch store
// that couldn't be used) and for the refs bucket (remotes that aren't proof
// remotes, commits and tags no proof remote holds). Both are empty when
// every ref is held. released are the refs no check held but that a
// release made for their current commit lets go; they keep nothing.
type heldOutcome struct {
	// letGo names the remote-tracking refs nothing holds that are let go as
	// somebody else's branch.
	letGo       map[string]bool
	errs, keeps []string
	released    []release.Release
	// lists says for each of keeps, by its text, what it is for in full;
	// remotes that aren't proof remotes have none. tips are the commits the
	// proof remotes list, and unheld names every ref none of them holds,
	// whatever let it go.
	lists  map[string]heldList
	tips   []string
	unheld map[string]bool
}

// keep adds a keep for refs, which what introduces and after follows.
func (out *heldOutcome) keep(what string, refs []labelledRef, after string) {
	var labels []string
	for _, rf := range refs {
		labels = append(labels, rf.label)
	}
	ev := what + ": " + nameSome(labels) + after
	out.keeps = append(out.keeps, ev)
	if out.lists == nil {
		out.lists = map[string]heldList{}
	}
	out.lists[ev] = heldList{what: what, refs: refs}
}

// leaves notes that no proof remote holds rf.
func (out *heldOutcome) leaves(rf ref) {
	if out.unheld == nil {
		out.unheld = map[string]bool{}
	}
	out.unheld[rf.Name] = true
}

// proofAnswer is one proof remote that answered ls-remote.
type proofAnswer struct {
	pr   proofRemote
	refs []lsRef
	tips map[string]bool
}

// checkHeld decides which of a repository's refs a proof remote holds.
//
// A ref outside refs/tags/, or a worktree's HEAD, is held when its commit is
// itself a tip a proof remote lists, which reads no object; otherwise when,
// in a fresh scratch store holding the proof remotes' history, it is an
// ancestor of such a tip; otherwise when merge-tree of the proof remote's
// default branch and the commit, in the same store, is clean and yields the
// default branch's own tree (merged by content). A local tag is held only
// when a proof remote lists the same name under refs/tags/ at the same
// object. The store is removed on every path out.
//
// A local branch no check held, that the instance's releases (t.releases)
// cover at its current commit, is released instead of left unheld: it keeps
// nothing and comes back in released. It is asked only after every other
// check, so a branch held anyway is never listed as released, and only when
// some proof remote answered: an early keep (no clone URL, no proof remote
// that could be read, a scratch store that couldn't be used) still keeps.
//
// Last of all, when every proof remote answered and every step ran, a
// remote-tracking ref left unheld is let go when the clone's logs show it is
// only a fetched copy of somebody else's branch (trackingKeeps). Any other
// keeps and says why.
//
// Remotes that aren't proof remotes and proof remotes that couldn't be read
// keep the unit only when some ref is left unheld.
func (e *Env) checkHeld(ctx context.Context, t repoTarget, o callOpts, refs []ref, ps proofSet) heldOutcome {
	var out heldOutcome
	listed := refs
	if len(refs) == 0 {
		return out
	}
	// A review instance's clone: the commits a recorded pull-request head
	// contains hold, read in the rule's own store. What is left is judged
	// by the proof remotes the clone has, and keeps on its own when it has
	// none, naming each ref and its commit rather than the missing clone URL.
	var reviewErrs []string
	if len(t.reviewHeads) > 0 {
		refs, reviewErrs = e.reviewHeld(ctx, t, o, refs)
		if len(refs) == 0 {
			return out
		}
		if len(ps.remotes) == 0 {
			out.errs = reviewErrs
			out.tips = t.reviewHeads
			out.reviewKeeps(refs)
			return out
		}
	}
	if len(ps.remotes) == 0 {
		if len(ps.notes) == 0 {
			out.errs = []string{"clone URL unreachable: no clone URL for this repository"}
			return out
		}
		if e.listsWork() {
			// Nothing says which commits another copy has.
			out.errs = ps.notes
			return out
		}
		out.keeps = append(out.keeps, ps.notes...)
		return out
	}
	st, err := e.newStore()
	if err != nil {
		out.errs = []string{"scratch store unusable: " + err.Error()}
		return out
	}
	defer st.remove()

	var answers []proofAnswer
	var unreachable []string
	for _, pr := range ps.remotes {
		res, storeErr := e.remoteRefs(ctx, st, pr.url)
		switch {
		case storeErr != nil:
			out.errs = []string{"scratch store unusable: " + storeErr.Error()}
			return out
		case res.err != nil:
			unreachable = append(unreachable, unreachableText(pr, res.err))
		default:
			answers = append(answers, proofAnswer{pr: pr, refs: res.refs, tips: res.tips})
			for _, r := range res.refs {
				out.tips = append(out.tips, r.OID)
			}
		}
	}

	var unheldTags []labelledRef
	var pending []ref
	for _, rf := range refs {
		if name, ok := strings.CutPrefix(rf.Name, "refs/tags/"); ok {
			if !tagHeld(answers, rf) {
				unheldTags = append(unheldTags, labelledRef{rf, "tag " + name})
				out.leaves(rf)
			}
			continue
		}
		if !liveTip(answers, rf.OID) {
			pending = append(pending, rf)
		}
	}
	var storeErrs []string
	if len(pending) > 0 && len(answers) > 0 {
		held, errs := e.heldCommits(ctx, t, o, answers, commitsOf(pending))
		storeErrs = errs
		var still []ref
		for _, rf := range pending {
			if !held[rf.OID] {
				still = append(still, rf)
			}
		}
		pending = still
	}
	for _, rf := range pending {
		out.leaves(rf)
	}
	if len(answers) > 0 {
		pending, out.released = releasedOf(t, pending)
	}
	if len(pending) == 0 && len(unheldTags) == 0 {
		return out
	}

	out.errs = append(append(append(out.errs, reviewErrs...), unreachable...), storeErrs...)
	var tracking map[string]string
	if len(out.errs) == 0 {
		tracking = e.trackingKeeps(ctx, t, o, answers, ps, listed, pending)
		pending = slices.DeleteFunc(pending, func(rf ref) bool {
			goes := strings.HasPrefix(rf.Name, trackingRefRoot) && tracking[rf.Name] == ""
			if goes {
				if out.letGo == nil {
					out.letGo = map[string]bool{}
				}
				out.letGo[rf.Name] = true
			}
			return goes
		})
		if len(pending) == 0 && len(unheldTags) == 0 {
			return out
		}
	}
	out.keeps = append(out.keeps, ps.notes...)
	if len(answers) == 0 {
		// Nothing answered, so nothing can be said about which commits a
		// proof remote holds; the unreachable remotes are the evidence.
		return out
	}
	viaPrefix := false
	for _, a := range answers {
		viaPrefix = viaPrefix || a.pr.viaPrefix
	}
	if len(out.errs) > 0 {
		// A read that failed leaves these refs unproven, not shown to be
		// unpushed: a remote that couldn't be reached or a fetch or merge
		// that couldn't run may well hold them. Name them as unchecked.
		var names []string
		for _, rf := range pending {
			names = append(names, refLabel(rf.Name))
		}
		for _, rf := range unheldTags {
			names = append(names, rf.label)
		}
		out.errs = append(out.errs, "couldn't be checked against the clone URL: "+nameSome(names))
		return out
	}
	var labelled, pushed []labelledRef
	for _, rf := range pending {
		label := refLabel(rf.Name)
		b, isBranch := strings.CutPrefix(rf.Name, "refs/heads/")
		switch {
		case isBranch && rf.Upstream != "" && e.aheadOfUpstream(ctx, t, o, rf, ps, answers):
			label += " (ahead of its upstream, push the branch to keep these commits)"
		case isBranch && rf.Upstream != "":
			pushed = append(pushed, labelledRef{rf, label})
		case isBranch:
			label = "branch " + b + " (isn't pushed)"
		case tracking[rf.Name] != "":
			label = rf.Name + " (" + tracking[rf.Name] + ")"
		case isHeadLabel(rf.Name):
			label = rf.Name + " at commit " + shortID(rf.OID)
		}
		labelled = append(labelled, labelledRef{rf, label})
	}
	if len(labelled) > 0 {
		what := "commits the clone URL does not show"
		if viaPrefix {
			what = "commits no proof remote shows"
		}
		out.keep(what, labelled, "")
	}
	if len(pushed) > 0 {
		out.keep("pushed but not matched by content", pushed,
			"; if a merged pull request holds these commits, release the branch with niwa release add")
	}
	if len(unheldTags) > 0 {
		out.keep(unheldTagsWhat, unheldTags, "")
	}
	return out
}

// aheadOfUpstream chooses the advice for a branch already known to keep
// the instance. Compare with the live tip, not the clone's possibly stale
// remote-tracking ref. A deleted or diverged upstream may have held a
// squash-merged branch, so keep the release advice for those cases.
func (e *Env) aheadOfUpstream(ctx context.Context, t repoTarget, o callOpts, rf ref, ps proofSet, answers []proofAnswer) bool {
	remote := trackingRemote(ps, rf.Upstream)
	if remote == "" {
		return false
	}
	head := "refs/heads/" + strings.TrimPrefix(rf.Upstream, trackingRefRoot+remote+"/")
	for _, a := range answers {
		if a.pr.url != ps.names[remote] {
			continue
		}
		for _, live := range a.refs {
			if live.Name == head {
				cmd, err := e.gitCommand(ctx, t.Dirs, o, "merge-base", "--is-ancestor", live.OID, rf.OID)
				return err == nil && cmd.Run() == nil
			}
		}
	}
	return false
}

// releasedOf splits pending into the refs still unheld and the releases
// that let the rest go: a local branch whose repository, name and current
// commit a release in t.releases names, and a worktree's HEAD whose
// repository, worktree path and current commit a detached release names.
// Two refs go with a released branch when they point
// at the released commit, since they name no commit the release doesn't
// already cover: the branch's own upstream remote-tracking ref, and a
// worktree's HEAD (the HEAD of a worktree with the branch checked out). A
// detached release takes no ref with it: a detached HEAD has no upstream,
// so a remote-tracking ref at the same commit is one the release never
// named, and so is another worktree's HEAD at the same commit; each stays
// to be judged on its own. A repository the walk
// didn't find in the instance (t.releaseRepo empty) releases nothing.
func releasedOf(t repoTarget, pending []ref) (still []ref, released []release.Release) {
	if t.releaseRepo == "" || t.releases.Len() == 0 {
		return pending, nil
	}
	upstreams := map[string]string{}
	commits := map[string]bool{}
	var rest []ref
	for _, rf := range pending {
		if b, ok := strings.CutPrefix(rf.Name, "refs/heads/"); ok {
			if r, ok := t.releases.Applies(t.releaseRepo, release.Item{Repo: t.releaseRepo, Kind: release.KindBranch, Name: b}, rf.OID); ok {
				released = append(released, r)
				commits[rf.OID] = true
				if rf.Upstream != "" {
					upstreams[rf.Upstream] = rf.OID
				}
				continue
			}
		}
		// A worktree's HEAD a detached release names, by the worktree's
		// path inside the instance, at the commit it was pinned to. It lets
		// go of that one HEAD only: its commit isn't marked, so another
		// worktree's HEAD at the same commit still keeps the unit unless a
		// release names it too.
		if isHeadLabel(rf.Name) && rf.Worktree != "" {
			if r, ok := t.releases.Applies(t.releaseRepo, release.Item{Repo: t.releaseRepo, Kind: release.KindDetached, Name: rf.Worktree}, rf.OID); ok {
				released = append(released, r)
				continue
			}
		}
		rest = append(rest, rf)
	}
	for _, rf := range rest {
		if oid, ok := upstreams[rf.Name]; ok && oid == rf.OID {
			continue
		}
		if isHeadLabel(rf.Name) && commits[rf.OID] {
			continue
		}
		still = append(still, rf)
	}
	return still, released
}

// isHeadLabel reports whether name is a worktree's HEAD as readRepo names
// it in the ref list: "HEAD" or "HEAD of worktree <path>".
func isHeadLabel(name string) bool {
	return name == "HEAD" || strings.HasPrefix(name, "HEAD of worktree ")
}

// unreachableText words a proof remote that couldn't be read. A clone URL
// keeps the wording reap has always used.
func unreachableText(pr proofRemote, err error) string {
	if pr.viaPrefix {
		return "proof remote unreachable: " + err.Error()
	}
	return "clone URL unreachable: " + err.Error()
}

// liveTip reports whether id is an id some proof remote lists.
func liveTip(answers []proofAnswer, id string) bool {
	for _, a := range answers {
		if a.tips[id] {
			return true
		}
	}
	return false
}

// tagHeld reports whether some proof remote lists the tag's own name under
// refs/tags/ at the same object: the commit for a lightweight tag, the tag
// object for an annotated one.
func tagHeld(answers []proofAnswer, rf ref) bool {
	for _, a := range answers {
		for _, r := range a.refs {
			if r.Name == rf.Name && r.OID == rf.OID {
				return true
			}
		}
	}
	return false
}

// commitsOf is the distinct ids refs name, in a stable order.
func commitsOf(refs []ref) []string {
	seen := map[string]bool{}
	var out []string
	for _, rf := range refs {
		if !seen[rf.OID] {
			seen[rf.OID] = true
			out = append(out, rf.OID)
		}
	}
	sort.Strings(out)
	return out
}

// remoteRefs is a proof remote's ls-remote answer, made once per URL per
// pass against the scratch store. Before a call it checks the store, its
// config byte for byte included; a store that fails comes back as storeErr
// and isn't remembered as the URL's answer.
func (e *Env) remoteRefs(ctx context.Context, st *store, url string) (lsRemoteResult, error) {
	e.mu.Lock()
	res, ok := e.lsRemote[url]
	e.mu.Unlock()
	if ok {
		return res, nil
	}
	dir, err := st.useNetwork()
	if err != nil {
		return lsRemoteResult{}, err
	}
	return e.cachedLsRemote(ctx, url, func() ([]lsRef, error) {
		return e.lsRemoteRefs(ctx, st.dirs(), dir, url)
	}), nil
}

// heldInStore runs the checks that read objects, all of them in scratch
// stores: it has the commits of every proof remote's tips fetched into one,
// holds each pending commit that is an ancestor of one, then, for the rest,
// has each default branch fetched whole into a second store, brings the rest
// in from the unit as a pack and holds each one merge-tree finds merged by
// content. Either store may be one an earlier unit of the pass fetched from
// the same remotes for the same ids (shared.go).
// It returns the commits it found held and why any step couldn't run, which
// keeps.
func (e *Env) heldInStore(ctx context.Context, t repoTarget, o callOpts, answers []proofAnswer, pending []string) (map[string]bool, []string) {
	held := map[string]bool{}
	// The commits of every listed ref, fetched from each proof remote: the
	// pass's kept store when an earlier unit fetched the same (shared.go).
	st, done, errs, failed := e.ancestryStore(ctx, answers)
	if failed {
		return held, errs
	}
	defer done()

	ids := append([]string(nil), pending...)
	for _, a := range answers {
		for _, r := range a.refs {
			ids = append(ids, r.OID)
		}
	}
	types, err := st.objectTypes(ctx, ids)
	if err != nil {
		return held, append(errs, "scratch store unusable: "+err.Error())
	}
	tips := orderedCommitTips(answers, types)

	var rest []string
	for _, c := range pending {
		if types[c] != "commit" {
			rest = append(rest, c)
			continue
		}
		ok, err := st.isAncestorOfSome(ctx, c, tips)
		if err != nil {
			errs = append(errs, "scratch store unusable: "+err.Error())
		}
		if ok {
			held[c] = true
		} else {
			rest = append(rest, c)
		}
	}
	if len(rest) == 0 {
		return held, errs
	}

	var defaults []string
	for _, a := range answers {
		for _, r := range a.refs {
			if r.Name == "HEAD" && types[r.OID] == "commit" {
				defaults = append(defaults, r.OID)
			}
		}
	}
	if len(defaults) == 0 {
		// No default branch is known, so nothing can be merged by content.
		return held, errs
	}
	// The ancestry store holds no trees, and merge-tree needs them, so the
	// merge by content runs in a second store that holds each default
	// branch's whole history, and the unit's own commits once packInto has
	// brought them in. A store filled from a mirror that was behind also has
	// the mirror's own default branch, history the remote may have replaced
	// since, so being in the store proves nothing: a commit is held only by
	// merging into one of defaults, which the remote named in this pass. It is
	// filled only now, when some commit is left that ancestry didn't hold,
	// or is the pass's kept one, put back after this unit's use (shared.go).
	wants := make([][]string, len(answers))
	for i, a := range answers {
		for _, r := range a.refs {
			if r.Name == "HEAD" && types[r.OID] == "commit" {
				wants[i] = append(wants[i], r.OID)
			}
		}
	}
	e.withContentStore(ctx, answers, wants, &errs, func(cst *store) {
		if err := e.packInto(ctx, cst, t, o, rest, defaults); err != nil {
			errs = append(errs, "scratch store unusable: "+err.Error())
			return
		}
		if !contentEachOnly && cst.mergedByContentBatch(ctx, rest, defaults, held, &errs) {
			return
		}
		for _, c := range rest {
			for _, d := range defaults {
				merged, err := cst.mergedByContent(ctx, d, c)
				if err != nil {
					errs = append(errs, "scratch store unusable: "+err.Error())
					break
				}
				if merged {
					held[c] = true
					break
				}
			}
		}
	})
	return held, errs
}

// wantsOf is the ids a fetch asks a proof remote for: every ref it listed,
// never a peeled "^{}" line, which isn't a ref the remote advertises.
func wantsOf(refs []lsRef) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range refs {
		if strings.HasSuffix(r.Name, "^{}") || seen[r.OID] {
			continue
		}
		seen[r.OID] = true
		out = append(out, r.OID)
	}
	return out
}

// orderedCommitTips is every id the proof remotes list that names a commit
// in the store: each remote's HEAD first, then its branches, then the rest,
// so the confirmation usually ends at the first try.
func orderedCommitTips(answers []proofAnswer, types map[string]string) []string {
	rank := func(name string) int {
		switch {
		case name == "HEAD":
			return 0
		case strings.HasPrefix(name, "refs/heads/"):
			return 1
		}
		return 2
	}
	type tip struct {
		id   string
		rank int
	}
	var all []tip
	seen := map[string]bool{}
	for _, a := range answers {
		for _, r := range a.refs {
			if types[r.OID] != "commit" || seen[r.OID] {
				continue
			}
			seen[r.OID] = true
			all = append(all, tip{r.OID, rank(r.Name)})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].rank < all[j].rank })
	out := make([]string, len(all))
	for i, t := range all {
		out[i] = t.id
	}
	return out
}

// storeCall builds a git call against the store, from the store's empty
// run directory, after checking both.
func (st *store) storeCall(ctx context.Context, network bool, o callOpts, args ...string) (*exec.Cmd, error) {
	var dir string
	var err error
	if network {
		dir, err = st.useNetwork()
	} else {
		dir, err = st.use()
	}
	if err != nil {
		return nil, err
	}
	o.dir = dir
	return st.e.gitCommand(ctx, st.dirs(), o, args...)
}

// fetch brings the history of wants from url into the store, under the
// network timeout and the store's size cap. The store has no refs, so the
// fetch offers the remote nothing and the remote sends each want's whole
// history, every object of it hashed from its content as git indexes it.
func (st *store) fetch(ctx context.Context, url string, wants []string) error {
	if len(wants) == 0 {
		return nil
	}
	// A caller that gave its own deadline (the scan's, which is the one
	// bound its network calls share) is not cut short by the constant
	// (fetchWith).
	return st.fetchWith(ctx, url, wants)
}

// fetchCommits is fetch for a store that only answers ancestry: it asks the
// remote for the commits and tags of wants' history and none of their trees
// or blobs (--filter=tree:0), which is a small part of what fetch brings for
// a repository with a long history. Every commit that arrives is still
// hashed by index-pack, and the ancestry walk and its re-hash read commits
// only. For the fetch alone the store declares url its promisor remote, the
// one config git accepts a filtered fetch under; storeConfig is back before
// it returns, so no later call can fetch a missing object on its own. A git
// older than partialFetchVersion, or a url the config can't name, gets fetch
// instead, and so does a remote that doesn't filter: git then sends every
// object, as fetch would have. extra are more arguments for the filtered
// fetch: the commits a seeded store already holds.
func (st *store) fetchCommits(ctx context.Context, url string, wants []string, extra ...string) error {
	if len(wants) == 0 {
		return nil
	}
	cfg, ok := promisorConfig(url)
	if !ok || !st.e.gitVersion.atLeast(partialFetchVersion.major, partialFetchVersion.minor) {
		return st.fetch(ctx, url, wants)
	}
	// The plain config is checked before it is replaced, so a change made to
	// it since the last call still keeps.
	if _, err := st.use(); err != nil {
		return fmt.Errorf("%w: %v", errStoreUnusable, err)
	}
	if err := st.writeConfig(cfg, cfg); err != nil {
		return fmt.Errorf("%w: %v", errStoreUnusable, err)
	}
	fetchErr := st.fetchWith(ctx, url, wants, append([]string{"--filter=tree:0"}, extra...)...)
	if err := st.writeConfig(storeConfig, nil); err != nil {
		return fmt.Errorf("%w: %v", errStoreUnusable, err)
	}
	return fetchErr
}

// errStoreUnusable is a store that failed a check or couldn't be set up for
// a call, as against a remote that couldn't be read.
var errStoreUnusable = errors.New("the scratch store failed its check")

// fetchWith is fetch with extra arguments before the url.
func (st *store) fetchWith(ctx context.Context, url string, wants []string, extra ...string) error {
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, networkTimeout)
		defer cancel()
	}
	ctx, stop := st.capped(ctx)
	args := append([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance",
		"--no-recurse-submodules", "--stdin"}, extra...)
	cmd, err := st.storeCall(ctx, true, callOpts{config: st.e.networkConfig()}, append(args, "--", url)...)
	if err != nil {
		stop()
		return err
	}
	cmd.Stdin = strings.NewReader(strings.Join(wants, "\n") + "\n")
	_, err = run(cmd)
	if stop() {
		return capError()
	}
	return err
}

// errStoreCap is a call killed because the store grew past storeCap.
var errStoreCap = errors.New("the scratch store grew past its cap")

func capError() error {
	return fmt.Errorf("%w of %d bytes", errStoreCap, storeCap)
}

// objectTypes reads the type of each id in the store with one cat-file
// call: "commit", "tag", "tree", "blob", or "missing".
func (st *store) objectTypes(ctx context.Context, ids []string) (map[string]string, error) {
	types := map[string]string{}
	if len(ids) == 0 {
		return types, nil
	}
	cmd, err := st.storeCall(ctx, false, callOpts{}, "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("reading object types: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		id, kind, ok := strings.Cut(line, " ")
		if !ok || !isObjectID(id) {
			return nil, fmt.Errorf("reading object types: a line does not parse: %q", line)
		}
		types[id] = kind
	}
	return types, nil
}

// isAncestorOfSome reports whether commit c is an ancestor of one of tips.
// A rev-list pre-filter asks whether any tip reaches it at all, and
// merge-base --is-ancestor then confirms it against one tip: the first that
// reaches it, wherever it is in the list.
//
// The first tip is asked directly. Past it, the first tip that reaches c is
// found with the pre-filter's own question asked of ever longer leading runs
// of the tips (two, four, eight, and so on, then halving), so finding it costs
// about twice the logarithm of its place in the list rather than one git call
// per tip tried: a dozen or so for 64 tips, 20 or so for 1,000. A clone with
// many stale branches judged against many live tips otherwise starts
// hundreds of git processes, which on a busy host is the whole of a pass's
// time.
func (st *store) isAncestorOfSome(ctx context.Context, c string, tips []string) (bool, error) {
	if len(tips) == 0 {
		return false, nil
	}
	ok, err := st.reachedBySome(ctx, c, tips)
	if err != nil || !ok {
		return false, err
	}
	// The first tip is asked directly, as most commits are reached by it.
	code, err := st.exitOf(ctx, "merge-base", "--is-ancestor", c, tips[0])
	if err != nil {
		return false, err
	}
	if code == 0 {
		return st.confirmChain(ctx, c, tips[0])
	}
	first, err := st.firstReaching(ctx, c, tips, 1)
	if err != nil {
		return false, err
	}
	code, err = st.exitOf(ctx, "merge-base", "--is-ancestor", c, tips[first])
	if err != nil {
		return false, err
	}
	if code != 0 {
		// rev-list and merge-base disagree about the same history: confirm
		// against each tip in turn instead, as the search would have found.
		return st.confirmEach(ctx, c, tips)
	}
	return st.confirmChain(ctx, c, tips[first])
}

// reachedBySome asks whether some tip in tips reaches commit c: a rev-list of
// c that excludes every tip lists nothing exactly when one of them does.
func (st *store) reachedBySome(ctx context.Context, c string, tips []string) (bool, error) {
	cmd, err := st.storeCall(ctx, false, callOpts{}, "rev-list", "--max-count=1", "--stdin")
	if err != nil {
		return false, err
	}
	var in strings.Builder
	in.WriteString(c + "\n")
	for _, tip := range tips {
		in.WriteString("^" + tip + "\n")
	}
	cmd.Stdin = strings.NewReader(in.String())
	out, err := run(cmd)
	if err != nil {
		return false, fmt.Errorf("walking the proof remote's history: %v", err)
	}
	// Some commit reachable from c is reachable from no tip: c itself.
	return len(bytes.TrimSpace(out)) == 0, nil
}

// firstReaching is the index of the first tip that reaches c, given that one
// of tips does and none of the first known do. Whether a leading run of the
// tips reaches c only turns from no to yes as the run grows, so the run's
// length is doubled until it does and then bisected.
func (st *store) firstReaching(ctx context.Context, c string, tips []string, known int) (int, error) {
	// lo is a run length known not to reach c, hi one known to.
	lo, hi := known, len(tips)
	for n := 2 * max(known, 1); n < len(tips); n *= 2 {
		ok, err := st.reachedBySome(ctx, c, tips[:n])
		if err != nil {
			return 0, err
		}
		if ok {
			hi = n
			break
		}
		lo = n
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		ok, err := st.reachedBySome(ctx, c, tips[:mid])
		if err != nil {
			return 0, err
		}
		if ok {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi - 1, nil
}

// confirmEach confirms c against each tip in turn, the first that reaches it
// deciding. It asks at most maxConfirmTips of them, since each is a git
// process of its own. When none of those reaches c and more are left, it is
// an error that says so: c reads as not checked, not as missing.
func (st *store) confirmEach(ctx context.Context, c string, tips []string) (bool, error) {
	for i, tip := range tips {
		if i == maxConfirmTips {
			return false, fmt.Errorf("rev-list and merge-base disagree about commit %s: asked one by one, only the first %d of %d listed commits were tried and none reaches it", c, maxConfirmTips, len(tips))
		}
		code, err := st.exitOf(ctx, "merge-base", "--is-ancestor", c, tip)
		if err != nil {
			return false, err
		}
		if code == 0 {
			return st.confirmChain(ctx, c, tip)
		}
	}
	return false, nil
}

// confirmChain re-hashes the commits from tip down to c, which the answer
// rests on, before it counts (verifyObjects).
func (st *store) confirmChain(ctx context.Context, c, tip string) (bool, error) {
	chain, err := st.ancestryPath(ctx, c, tip)
	if err != nil {
		return false, err
	}
	if err := st.verifyObjects(ctx, append(chain, c)); err != nil {
		return false, err
	}
	return true, nil
}

// ancestryPath lists the commits on a path from tip down to c, c excluded:
// every commit that descends from c and that tip reaches.
func (st *store) ancestryPath(ctx context.Context, c, tip string) ([]string, error) {
	cmd, err := st.storeCall(ctx, false, callOpts{}, "rev-list", "--ancestry-path", c+".."+tip)
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("walking the proof remote's history: %v", err)
	}
	var ids []string
	for _, id := range strings.Fields(string(out)) {
		if !isObjectID(id) {
			return nil, fmt.Errorf("walking the proof remote's history: a line does not parse: %q", id)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// verifyObjects reads each object's raw content from the store and hashes
// it, refusing one whose content doesn't hash to its name; a mismatch or a
// read error keeps the unit. git checks the hash of a commit it is handed by
// name, but a walk reads each parent by the id its child names without
// checking it.
//
// This is defense in depth, and it covers only the commits the checks name:
// for the ancestry check, the commits on the --ancestry-path list from the
// tip down to the commit, and the commit; for merged by content, both sides,
// each merge base and the commits on the lists from each base up to both
// sides. The tips are commit ids, so no tag is peeled. It doesn't cover the
// trees and blobs merge-tree reads, or ancestors outside those lists (a
// commit below the one judged is never on its --ancestry-path list).
//
// Object forgery inside the store by a process running as the same user is
// outside the threat model: a process that can write into the 0700 store
// under ~/.niwa/ can already rewrite the unit's own refs or niwa's state, so
// a forged object gives it nothing it couldn't do without one. A store that
// reads only packs niwa's own index-pack wrote, keeping on any loose object
// or unrecorded pack, would close the gap; tsukumogami/niwa#564 tracks it.
func (st *store) verifyObjects(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	cmd, err := st.storeCall(ctx, false, callOpts{}, "cat-file", "--batch")
	if err != nil {
		return err
	}
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	out, err := run(cmd)
	if err != nil {
		return fmt.Errorf("reading objects to verify: %v", err)
	}
	for _, id := range ids {
		header, rest, ok := bytes.Cut(out, []byte("\n"))
		if !ok {
			return errors.New("reading objects to verify: the listing ended early")
		}
		fields := strings.Fields(string(header))
		if len(fields) != 3 || fields[0] != id {
			return fmt.Errorf("reading objects to verify: %s is missing or unreadable", id)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 || size+1 > len(rest) || rest[size] != '\n' {
			return fmt.Errorf("reading objects to verify: %s does not parse", id)
		}
		if got := objectHash(len(id), fields[1], rest[:size]); got != id {
			return fmt.Errorf("an object in the scratch store does not hash to its id: %s", id)
		}
		out = rest[size+1:]
	}
	return nil
}

// objectHash is git's id for an object of kind with body: SHA-1 or SHA-256
// of "<kind> <size>\0<body>", picked by the id's length.
func objectHash(idLen int, kind string, body []byte) string {
	header := fmt.Sprintf("%s %d\x00", kind, len(body))
	if idLen == 64 {
		h := sha256.New()
		h.Write([]byte(header))
		h.Write(body)
		return hex.EncodeToString(h.Sum(nil))
	}
	h := sha1.New()
	h.Write([]byte(header))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// exitOf runs a store call whose answer is its exit status: 0 yes, 1 no.
// Anything else is an error.
func (st *store) exitOf(ctx context.Context, args ...string) (int, error) {
	cmd, err := st.storeCall(ctx, false, callOpts{}, args...)
	if err != nil {
		return 0, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return 1, nil
	}
	msg := lastLine(scrubbed(cmd, &stderr))
	if msg == "" {
		msg = err.Error()
	}
	return 0, fmt.Errorf("%s: %s", args[0], msg)
}

// packInto brings commits and their history from the unit into the store:
// pack-objects in the unit, through gitCommand, piped into index-pack in the
// store, which hashes every object from its content and refuses one whose id
// the store already holds with other content. A default tip the unit holds
// as a commit is passed as a negative, so its history, already fetched, isn't
// packed again; if the unit's object under that id isn't the real one, the
// pack misses objects merge-tree needs, which fails and keeps.
func (e *Env) packInto(ctx context.Context, st *store, t repoTarget, o callOpts, commits, defaults []string) error {
	revs := append([]string(nil), commits...)
	for _, d := range defaults {
		if e.unitHasCommit(ctx, t, o, d) {
			revs = append(revs, "^"+d)
		}
	}
	return st.packFrom(ctx, t.Dirs, o, revs, "the unit's commits", false)
}

// packFrom packs the objects revs reach in the repository r and indexes that
// pack into the store, under the store's size cap. what names the objects in
// an error. commitsOnly leaves trees and blobs out, and marks the pack the way
// a filtered fetch marks its own (--promisor). Without the mark a newer git
// (seen with 2.56.1, not with 2.43) fails the next filtered fetch: it packs
// again the commits here that the new ones build on, and aborts at their
// missing trees. To git the mark also says that a remote can send what is
// missing. That excuses nothing here: outside fetchCommits the store's config
// names no such remote, so no call fetches, and walkAll fails at a missing
// commit.
func (st *store) packFrom(ctx context.Context, r repoDirs, o callOpts, revs []string, what string, commitsOnly bool) error {
	ctx, stop := st.capped(ctx)
	packArgs := []string{"pack-objects", "--revs", "--stdout", "-q"}
	indexArgs := []string{"index-pack", "--stdin"}
	if commitsOnly {
		packArgs = append(packArgs, "--filter=tree:0")
		indexArgs = append(indexArgs, "--promisor")
	}
	pack, err := st.e.gitCommand(ctx, r, o, packArgs...)
	if err != nil {
		stop()
		return err
	}
	index, err := st.storeCall(ctx, false, callOpts{}, indexArgs...)
	if err != nil {
		stop()
		return err
	}
	pack.Stdin = strings.NewReader(strings.Join(revs, "\n") + "\n")
	pr, pw, err := os.Pipe()
	if err != nil {
		stop()
		return err
	}
	var packErr, indexErr bytes.Buffer
	pack.Stdout, pack.Stderr = pw, &packErr
	index.Stdin, index.Stdout, index.Stderr = pr, nil, &indexErr
	if err := index.Start(); err != nil {
		pr.Close()
		pw.Close()
		stop()
		return err
	}
	pr.Close()
	startErr := pack.Start()
	pw.Close()
	var pErr error
	if startErr == nil {
		pErr = pack.Wait()
	}
	iErr := index.Wait()
	exceeded := stop()
	switch {
	case exceeded:
		return capError()
	case startErr != nil:
		return startErr
	case pErr != nil:
		said := scrubbed(pack, &packErr)
		msg := fmt.Sprintf("packing %s: %s", what, firstNonEmpty(lastLine(said), pErr.Error()))
		return &callError{msg: msg, exit: pErr, stderr: said}
	case iErr != nil:
		said := scrubbed(index, &indexErr)
		msg := fmt.Sprintf("indexing %s: %s", what, firstNonEmpty(lastLine(said), iErr.Error()))
		return &callError{msg: msg, exit: iErr, stderr: said}
	}
	return nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// unitHasCommit reports whether the unit's repository holds id as a commit.
// It reads one object header and changes nothing.
func (e *Env) unitHasCommit(ctx context.Context, t repoTarget, o callOpts, id string) bool {
	cmd, err := e.gitCommand(ctx, t.Dirs, o, "cat-file", "-t", id)
	if err != nil {
		return false
	}
	out, err := run(cmd)
	return err == nil && strings.TrimSpace(string(out)) == "commit"
}

// mergedByContent reports whether merge-tree --write-tree of the default
// branch's tip d and commit c, in the store, exits 0 and yields d's own tree:
// what a squash merge of c leaves. The trees it writes land in the store.
func (st *store) mergedByContent(ctx context.Context, d, c string) (bool, error) {
	// merge-tree finds its merge bases by walking both histories, so the
	// commits from each base up to d and to c are re-hashed first, as the
	// ancestry check's are. Histories with no base aren't merged anyway.
	cmd, err := st.storeCall(ctx, false, callOpts{}, "merge-base", "--all", d, c)
	if err != nil {
		return false, err
	}
	out, err := run(cmd)
	if err != nil {
		return false, nil
	}
	verify := []string{d, c}
	for _, base := range strings.Fields(string(out)) {
		if !isObjectID(base) {
			return false, fmt.Errorf("finding the merge base: a line does not parse: %q", base)
		}
		verify = append(verify, base)
		for _, end := range []string{d, c} {
			chain, err := st.ancestryPath(ctx, base, end)
			if err != nil {
				return false, err
			}
			verify = append(verify, chain...)
		}
	}
	if err := st.verifyObjects(ctx, verify); err != nil {
		return false, err
	}
	cmd, err = st.storeCall(ctx, false, callOpts{}, "merge-tree", "--write-tree", d, c)
	if err != nil {
		return false, err
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		// A conflict exits 1, and unrelated histories or a missing object
		// fail too; none of them is merged.
		return false, nil
	}
	tree, _, _ := strings.Cut(strings.TrimSpace(stdout.String()), "\n")
	if !isObjectID(tree) {
		return false, nil
	}
	cmd, err = st.storeCall(ctx, false, callOpts{}, "rev-parse", "--verify", "--end-of-options", d+"^{tree}")
	if err != nil {
		return false, err
	}
	out, err = run(cmd)
	if err != nil {
		return false, fmt.Errorf("reading the default branch's tree: %v", err)
	}
	return strings.TrimSpace(string(out)) == tree, nil
}

// contentEachOnly makes the repository check ask mergedByContent one pair
// at a time, as it did before mergedByContentBatch: a test sets it to
// compare the two.
var contentEachOnly bool

// mergedByContentBatch is mergedByContent for every commit in rest against
// every default branch tip in defaults, giving each commit the answer the
// one-pair-at-a-time loop gives it, in far fewer git calls: the merge base
// of each pair, as there; each --ancestry-path list once, however many pairs
// share it (a default branch's list from a base most commits share); one
// cat-file of every object all the pairs verify; one `merge-tree --stdin`
// of every pair; and one rev-parse of each default branch's tree. A commit
// is held when some default's pair merged it to that default's own tree.
//
// Each commit's defaults are taken in order, as the loop takes them: a step
// that fails for a pair ends that commit's pairs there, and its error is
// reported only when no earlier pair held the commit. It returns false, with
// held and errs untouched, when a batched step (the verify, the merge or the
// trees) fails; the caller then runs the loop, which says what failed.
func (st *store) mergedByContentBatch(ctx context.Context, rest, defaults []string, held map[string]bool, errs *[]string) bool {
	type pair struct{ c, d string }
	var pairs []pair
	failed := map[string]string{} // a commit's error, reported unless held
	chains := map[[2]string][]string{}
	chainOf := func(base, end string) ([]string, error) {
		k := [2]string{base, end}
		if ch, ok := chains[k]; ok {
			return ch, nil
		}
		ch, err := st.ancestryPath(ctx, base, end)
		if err == nil {
			chains[k] = ch
		}
		return ch, err
	}
	var verify []string
	seen := map[string]bool{}
	add := func(ids ...string) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				verify = append(verify, id)
			}
		}
	}
prep:
	for _, c := range rest {
		for _, d := range defaults {
			cmd, err := st.storeCall(ctx, false, callOpts{}, "merge-base", "--all", d, c)
			if err != nil {
				failed[c] = err.Error()
				continue prep
			}
			out, err := run(cmd)
			if err != nil {
				continue // no merge base: not merged
			}
			ids := []string{d, c}
			for _, base := range strings.Fields(string(out)) {
				if !isObjectID(base) {
					failed[c] = fmt.Sprintf("finding the merge base: a line does not parse: %q", base)
					continue prep
				}
				ids = append(ids, base)
				for _, end := range []string{d, c} {
					chain, err := chainOf(base, end)
					if err != nil {
						failed[c] = err.Error()
						continue prep
					}
					ids = append(ids, chain...)
				}
			}
			add(ids...)
			pairs = append(pairs, pair{c, d})
		}
	}

	if err := st.verifyObjects(ctx, verify); err != nil {
		return false
	}
	landed := map[pair]bool{}
	if len(pairs) > 0 {
		var in strings.Builder
		for _, p := range pairs {
			in.WriteString(p.d + " " + p.c + "\n")
		}
		cmd, err := st.storeCall(ctx, false, callOpts{}, "merge-tree", "--stdin", "--no-messages")
		if err != nil {
			return false
		}
		cmd.Stdin = strings.NewReader(in.String())
		out, err := run(cmd)
		if err != nil {
			return false
		}
		clean, written, ok := workspace.ParseMergeTreeStdin(string(out))
		if !ok || len(clean) != len(pairs) {
			return false
		}
		var ds []string
		for _, d := range defaults {
			if !slices.Contains(ds, d) {
				ds = append(ds, d)
			}
		}
		trees := map[string]string{}
		for _, d := range ds {
			cmd, err := st.storeCall(ctx, false, callOpts{}, "rev-parse", "--verify", "--end-of-options", d+"^{tree}")
			if err != nil {
				return false
			}
			out, err := run(cmd)
			tree := strings.TrimSpace(string(out))
			if err != nil || !isObjectID(tree) {
				return false
			}
			trees[d] = tree
		}
		for i, p := range pairs {
			if clean[i] && isObjectID(written[i]) && written[i] == trees[p.d] {
				landed[p] = true
			}
		}
	}
	for _, c := range rest {
		for _, d := range defaults {
			if landed[pair{c, d}] {
				held[c] = true
				break
			}
		}
		if !held[c] && failed[c] != "" {
			*errs = append(*errs, "scratch store unusable: "+failed[c])
		}
	}
	return true
}

// reviewHeld splits refs into those a recorded pull-request head holds and
// the rest, which it returns with why any read couldn't run. A branch or
// HEAD is held when, in a fresh scratch store, its commit is a recorded
// head or an ancestor of one; even a ref at a recorded head's id is read
// there, never trusted on its id, since the clone's object store can hold
// a forged object under that id. The store gets the clone's commits as a pack
// that index-pack hashes from their content, so the walk runs on objects
// whose ids are their content, with replace objects off and none of the
// clone's shallow or graft files in effect: nothing the session under
// review wrote into the clone can make its commit read as the pull
// request's. A head the clone doesn't hold, or whose history the store
// can't walk (a parent a shallow fetch left out), holds nothing. Tags are
// never held here: a tag is judged as any repository's is.
func (e *Env) reviewHeld(ctx context.Context, t repoTarget, o callOpts, refs []ref) (still []ref, errs []string) {
	heads := t.reviewHeads
	var walk []string
	for _, rf := range refs {
		if strings.HasPrefix(rf.Name, "refs/tags/") {
			still = append(still, rf)
			continue
		}
		still = append(still, rf)
		if !slices.Contains(walk, rf.OID) {
			walk = append(walk, rf.OID)
		}
	}
	if len(walk) == 0 {
		return still, nil
	}
	var have []string
	for _, h := range heads {
		if e.unitHasCommit(ctx, t, o, h) {
			have = append(have, h)
		}
	}
	if len(have) == 0 {
		return still, []string{"the recorded pull-request head is not a commit in this clone"}
	}
	st, err := e.newStore()
	if err != nil {
		return still, []string{"scratch store unusable: " + err.Error()}
	}
	defer st.remove()
	if err := e.packInto(ctx, st, t, o, append(append([]string(nil), walk...), have...), nil); err != nil {
		return still, []string{"the clone's commits could not be read into the rule's store: " + err.Error()}
	}
	types, err := st.objectTypes(ctx, append(append([]string(nil), have...), walk...))
	if err != nil {
		return still, []string{"scratch store unusable: " + err.Error()}
	}
	var tips []string
	for _, h := range have {
		if types[h] == "commit" {
			tips = append(tips, h)
		}
	}
	if len(tips) == 0 {
		return still, []string{"the recorded pull-request head is not a commit in the rule's store"}
	}
	held := map[string]bool{}
	for _, c := range walk {
		if types[c] != "commit" {
			continue
		}
		// The store holds a commit under a head's id only when its content
		// hashes to it: the head itself, held with no walk, which a head
		// whose parents a shallow fetch left out couldn't give.
		if slices.Contains(tips, c) {
			held[c] = true
			continue
		}
		ok, err := st.isAncestorOfSome(ctx, c, tips)
		if err != nil {
			errs = append(errs, "the recorded pull-request head's history can't be walked in the rule's store (a shallow fetch leaves out its parents): "+err.Error())
			continue
		}
		held[c] = ok
	}
	var left []ref
	for _, rf := range still {
		if !strings.HasPrefix(rf.Name, "refs/tags/") && held[rf.OID] {
			continue
		}
		left = append(left, rf)
	}
	return left, errs
}

// unheldTagsWhat introduces the local tags that keep.
const unheldTagsWhat = "local tags no proof remote lists at the same object"

// reviewKeeps keeps for what a review clone with no proof remote holds beyond
// its recorded pull-request heads: each branch or HEAD with its commit, and
// each local tag.
func (out *heldOutcome) reviewKeeps(refs []ref) {
	var labelled, tags []labelledRef
	for _, rf := range refs {
		out.leaves(rf)
		if name, ok := strings.CutPrefix(rf.Name, "refs/tags/"); ok {
			tags = append(tags, labelledRef{rf, "tag " + name})
			continue
		}
		labelled = append(labelled, labelledRef{rf, refLabel(rf.Name) + " at " + rf.OID})
	}
	if len(labelled) > 0 {
		out.keep("commits after the recorded pull-request head", labelled, "")
	}
	if len(tags) > 0 {
		out.keep(unheldTagsWhat, tags, "")
	}
}
