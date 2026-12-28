// Package fallbacknotice collects what a provisioning run's store fallback
// did that the operator has to hear about: values served from the store of
// last-resolved values, identities with nothing stored to fall back on, and
// store writes that could not happen. It also carries what the host plugin
// store's repair pass did about the releases instances link to, since that
// pass is the other store a provisioning run restores with nobody asking,
// and each time the host plugin store couldn't be used and a marketplace was
// fetched into the instance instead, and all of these have to reach the same
// surfaces: the terminal, dispatch's stderr and the SessionStart hook's
// context.
//
// It is a stdlib-only leaf. Its Identity is its own struct rather than
// vault.Identity, so the CLI can hold a collector without importing the
// vault packages, and no method accepts a secret value or provider output:
// nothing recorded here can carry a secret.
//
// The collector is caller-supplied and run-scoped, like keyreport.Collector:
// a command surface creates one, hands it to the applier, and drains it after
// the run returns, including when the run returns an error. It is a sibling
// of the key report rather than part of it, so strict mode and the
// required-key check, which read only the key report, can never count a
// notice as a shortfall.
//
// The tests in internal/cli/fallback_notice_test.go pin delivery on every
// surface: TestProvisioningCommandsRenderNoticesThroughWireKeyReport keeps
// create, apply, init and reset rendering through wireKeyReport, and the
// Dispatch, Watch and SessionStart tests there cover the other surfaces.
// A caller that leaves Applier.Notices nil still gets a rendering on the
// reporter (TestStoreFallbackUnwiredNoticesStillRender in
// internal/workspace).
//
// The package map in the vault package doc shows where this package
// sits among the others the store fallback spans.
package fallbacknotice

import (
	"sort"
	"sync"
	"time"
)

// Identity names the provider store a notice is about. It mirrors
// vault.Identity field for field. None of the fields is secret.
type Identity struct {
	Kind        string
	APIDomain   string
	ProjectID   string
	Environment string
	FolderPath  string
}

// Reason says why values were served from the store. The store-fallback
// session maps each vault.Reason to exactly one of these.
type Reason int

const (
	// ReasonLoggedOut: the provider's login was missing, expired or
	// rejected.
	ReasonLoggedOut Reason = iota + 1
	// ReasonTimedOut: the provider call, or the probe that classified
	// it, reached its time bound.
	ReasonTimedOut
	// ReasonUnreachable: the provider could not be reached for any other
	// reason.
	ReasonUnreachable
)

// String names the reason for tests and debugging.
func (r Reason) String() string {
	switch r {
	case ReasonLoggedOut:
		return "logged out"
	case ReasonTimedOut:
		return "timed out"
	case ReasonUnreachable:
		return "unreachable"
	}
	return "none"
}

// ServedNote is one identity whose values were served from the store:
// the first reason recorded for it in the run and the oldest resolution
// time among the values served.
type ServedNote struct {
	Identity Identity
	Reason   Reason
	// OldestResolvedAt is the earliest resolution time of any value
	// served for Identity.
	OldestResolvedAt time.Time
}

// Collector accumulates notices during a run. Build one with New. A nil
// *Collector is valid: every recording method is a no-op and every
// accessor reports that nothing was recorded. It is safe for concurrent
// use.
type Collector struct {
	now func() time.Time
	// showDomain is what a notice says for an identity's API domain. Nil, as it
	// is for niwa's commands: the domain itself.
	showDomain func(domain string) string

	mu            sync.Mutex
	served        map[Identity]*ServedNote
	misses        map[Identity]bool
	lockTimeouts  map[Identity]bool
	workTreeDir   string
	inWorkTree    bool
	unwritableDir string
	unwritable    bool
	releases      []ReleaseNote
	sweepReason   string
	sweepRemoved  int
	sweepSkipped  bool
	// storeFallbacks maps a (store, condition) pair to the set of
	// marketplaces that fell back from it.
	storeFallbacks map[storeFallbackKey]map[string]bool
}

// storeFallbackKey is the store and condition one fallback notice is about.
type storeFallbackKey struct {
	store, condition string
}

// New returns an empty collector. now is the clock ages are measured
// against when the notices are rendered; nil means time.Now.
func New(now func() time.Time) *Collector {
	if now == nil {
		now = time.Now
	}
	return &Collector{
		now:          now,
		served:       map[Identity]*ServedNote{},
		misses:       map[Identity]bool{},
		lockTimeouts: map[Identity]bool{},
	}
}

// ShowDomains has the notices say show(domain) for an identity's API domain.
// What is recorded stays as it is. Call it before anything is recorded.
func (c *Collector) ShowDomains(show func(domain string) string) { c.showDomain = show }

// Now returns the collector's clock reading. On a nil collector it is
// time.Now().
func (c *Collector) Now() time.Time {
	if c == nil {
		return time.Now()
	}
	return c.now()
}

// Served records that values for id were served from the store. The
// first reason recorded for id is kept, and the earliest resolvedAt.
func (c *Collector) Served(id Identity, reason Reason, resolvedAt time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	note, ok := c.served[id]
	if !ok {
		c.served[id] = &ServedNote{Identity: id, Reason: reason, OldestResolvedAt: resolvedAt}
		return
	}
	if resolvedAt.Before(note.OldestResolvedAt) {
		note.OldestResolvedAt = resolvedAt
	}
}

// NothingToFallBackOn records that a key of id could not be resolved and
// the store held no value for it.
func (c *Collector) NothingToFallBackOn(id Identity) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.misses[id] = true
}

// LockTimeout records that the store update for id was skipped because
// another process held the identity's lock too long.
func (c *Collector) LockTimeout(id Identity) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lockTimeouts[id] = true
}

// StoreInWorkTree records that the store directory sits inside a git work
// tree, so the run wrote nothing to it. Only the first call in a run is
// kept.
func (c *Collector) StoreInWorkTree(dir string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.inWorkTree {
		c.inWorkTree = true
		c.workTreeDir = dir
	}
}

// StoreUnwritable records that the store could not be used. dir is empty
// when the store directory itself could not be located. Only the first
// call in a run is kept.
func (c *Collector) StoreUnwritable(dir string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.unwritable {
		c.unwritable = true
		c.unwritableDir = dir
	}
}

// ServedNotes returns every served identity, sorted by identity.
func (c *Collector) ServedNotes() []ServedNote {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ServedNote, 0, len(c.served))
	for _, n := range c.served {
		out = append(out, *n)
	}
	sort.Slice(out, func(i, j int) bool { return lessIdentity(out[i].Identity, out[j].Identity) })
	return out
}

// Misses returns every identity with nothing to fall back on, sorted.
func (c *Collector) Misses() []Identity {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedIdentities(c.misses)
}

// LockTimeouts returns every identity whose update hit the lock bound,
// sorted.
func (c *Collector) LockTimeouts() []Identity {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedIdentities(c.lockTimeouts)
}

// WorkTreeDir returns the store directory recorded by StoreInWorkTree and
// whether it was recorded.
func (c *Collector) WorkTreeDir() (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.workTreeDir, c.inWorkTree
}

// UnwritableDir returns the store directory recorded by StoreUnwritable
// and whether it was recorded. The directory is empty when it could not be
// located.
func (c *Collector) UnwritableDir() (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unwritableDir, c.unwritable
}

// Empty reports whether nothing was recorded.
func (c *Collector) Empty() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.served) == 0 && len(c.misses) == 0 && len(c.lockTimeouts) == 0 && !c.inWorkTree && !c.unwritable && len(c.releases) == 0 && !c.sweepSkipped && len(c.storeFallbacks) == 0
}

// StoreFallbackNote is one host plugin store that couldn't be used, for one
// condition, and every marketplace that fetched its own copy instead.
type StoreFallbackNote struct {
	// Store is the store's plugins directory.
	Store string
	// Condition is why it couldn't be used, as printed ("unwritable", say).
	Condition string
	// Marketplaces are the marketplace names that fell back, sorted, each
	// once.
	Marketplaces []string
}

// PluginStoreFallback records that the host plugin store at store couldn't
// be used, for condition, so marketplace was fetched into the instance
// instead. Records for one store and condition gather into one note, each
// marketplace named once. The store path is niwa's own, the condition is one
// of the store's fixed words and the marketplace name comes from the
// workspace config; none carries a secret.
func (c *Collector) PluginStoreFallback(store, condition, marketplace string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.storeFallbacks == nil {
		c.storeFallbacks = map[storeFallbackKey]map[string]bool{}
	}
	key := storeFallbackKey{store: store, condition: condition}
	if c.storeFallbacks[key] == nil {
		c.storeFallbacks[key] = map[string]bool{}
	}
	c.storeFallbacks[key][marketplace] = true
}

// StoreFallbacks returns the store fallback notes, sorted by store and then
// condition, each with its marketplaces sorted.
func (c *Collector) StoreFallbacks() []StoreFallbackNote {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]StoreFallbackNote, 0, len(c.storeFallbacks))
	for key, set := range c.storeFallbacks {
		names := make([]string, 0, len(set))
		for name := range set {
			names = append(names, name)
		}
		sort.Strings(names)
		out = append(out, StoreFallbackNote{Store: key.store, Condition: key.condition, Marketplaces: names})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Store != out[j].Store {
			return out[i].Store < out[j].Store
		}
		return out[i].Condition < out[j].Condition
	})
	return out
}

// ReleaseOutcome is what the plugin store's repair pass did about one
// release an instance on disk links to.
type ReleaseOutcome int

const (
	// ReleaseRestored: the release was missing or unmarked and is held again.
	ReleaseRestored ReleaseOutcome = iota + 1
	// ReleaseRefused: its commit is not shown to be in its source's own
	// history, so nothing was fetched and its links were left as they are.
	ReleaseRefused
	// ReleaseUndeclared: its source is no longer declared by the workspace,
	// so it was left alone.
	ReleaseUndeclared
	// ReleaseNotRestored: the restore failed this time; nothing was marked
	// held for it.
	ReleaseNotRestored
	// ReleaseTampered: the release was held but its tree was changed after
	// it was placed, so it was fetched again and is held again.
	ReleaseTampered
)

// ReleaseNote is one plugin release the repair pass reports.
type ReleaseNote struct {
	Outcome ReleaseOutcome
	// Release is "github.com/<owner>/<repo>@<commit>".
	Release string
	// Instances are the instance directories whose links name it.
	Instances []string
	// Reason is why it was refused or not restored; empty otherwise.
	Reason string
}

// PluginRelease records what the plugin store's repair pass did about one
// release. The release name and instance paths are niwa's own, and the
// reason is an error message; none carries a secret.
func (c *Collector) PluginRelease(n ReleaseNote) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n.Instances = append([]string(nil), n.Instances...)
	c.releases = append(c.releases, n)
}

// ReleaseNotes returns the plugin release records in the order they were
// recorded.
func (c *Collector) ReleaseNotes() []ReleaseNote {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ReleaseNote, len(c.releases))
	copy(out, c.releases)
	return out
}

// PluginSweepSkipped records that the plugin store's sweep of unused
// releases deleted nothing this run, and why: the scan of the instances on
// disk failed, or the store couldn't be listed. The reason is an error
// message naming the path; it carries no secret. Only the first call in a
// run is kept.
func (c *Collector) PluginSweepSkipped(reason string) {
	c.PluginSweepStopped(reason, 0)
}

// PluginSweepStopped records that the plugin store's sweep stopped early,
// and why, after it had already removed removed unused releases. A sweep
// that fails its rescan partway through has deleted some releases before it
// stops, and the notice must not say nothing was deleted. With removed at 0
// it is PluginSweepSkipped. Only the first call in a run is kept.
func (c *Collector) PluginSweepStopped(reason string, removed int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.sweepSkipped {
		c.sweepSkipped = true
		c.sweepReason = reason
		c.sweepRemoved = removed
	}
}

// SweepRemovedBeforeStop returns how many releases the sweep recorded by
// PluginSweepStopped had removed before it stopped, 0 when none were or no
// sweep stopped.
func (c *Collector) SweepRemovedBeforeStop() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sweepRemoved
}

// SweepSkipped returns the reason recorded by PluginSweepSkipped and whether
// one was recorded.
func (c *Collector) SweepSkipped() (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sweepReason, c.sweepSkipped
}

func sortedIdentities(set map[Identity]bool) []Identity {
	out := make([]Identity, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return lessIdentity(out[i], out[j]) })
	return out
}

func lessIdentity(a, b Identity) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.APIDomain != b.APIDomain {
		return a.APIDomain < b.APIDomain
	}
	if a.ProjectID != b.ProjectID {
		return a.ProjectID < b.ProjectID
	}
	if a.Environment != b.Environment {
		return a.Environment < b.Environment
	}
	return a.FolderPath < b.FolderPath
}
