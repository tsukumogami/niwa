package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// DocumentsStateRelPath is the document source's state file, relative to the
// workspace root. It sits in the staged-record directory, so
// ListStagedHandles skips it by name. It exists only while the source is
// enabled: a pass with the source off removes it, so a later pass that finds
// no file is a baseline pass.
const DocumentsStateRelPath = ".niwa/watch/documents.json"

// documentsStateName is DocumentsStateRelPath's file name, which no staged
// record's handle can take.
const documentsStateName = "documents.json"

// DocumentsStateSchema is the state file's schema version.
const DocumentsStateSchema = 1

// DocState is what the document source keeps between passes: per repository,
// the ETag and tip its last successful poll saw and whether that repository
// has had its baseline pass; per watched document, keyed by DocKey, the last
// status a pass observed and where its acceptance stands.
type DocState struct {
	Schema       int                      `json:"schema"`
	Repositories map[string]*DocRepoState `json:"repositories"`
	Documents    map[string]*DocEntry     `json:"documents"`
}

// DocRepoState is one repository's poll state. ETag and Tip are written only
// when a poll of the repository succeeds in full, and Baselined is set by the
// first such poll, so a repository whose baseline poll failed gets its
// baseline on its next successful one.
type DocRepoState struct {
	ETag      string `json:"etag,omitempty"`
	Tip       string `json:"tip,omitempty"`
	Baselined bool   `json:"baselined"`
}

// DocEntryState is where one document's acceptance stands.
type DocEntryState string

const (
	// DocObserved is a document the source has seen and owes nothing: a
	// Draft, an unparseable one, one already Accepted when its repository's
	// baseline ran, or an acceptance whose next stage already exists.
	DocObserved DocEntryState = "observed"
	// DocPending is an acceptance a poll saw that no pass has staged yet. The
	// source plans every pending entry on every pass, from its stored state,
	// so a deferral or a failed launch is retried without a forge call.
	DocPending DocEntryState = "pending"
	// DocLaunching is an acceptance whose staging started: the handle is
	// minted and the staged record may exist. The next pass settles it.
	DocLaunching DocEntryState = "launching"
	// DocStaged is an acceptance with a staged session. A later pass that
	// finds the document still Accepted stages nothing new for it.
	DocStaged DocEntryState = "staged"
)

// DocEntry is one watched document's state. Status is the frontmatter status
// the last read found, empty when Unparseable. Blob is the object id the last
// read was of, so a pass reads a document again only when its content
// changed. Commit is the tip at which the pending acceptance was seen.
// NextStage records whether a later stage's document existed at the tip the
// entry was last listed at. Handle names the staged record of the latest
// staging, if any.
type DocEntry struct {
	Repo        string        `json:"repo"`
	Path        string        `json:"path"`
	Status      string        `json:"status,omitempty"`
	Unparseable bool          `json:"unparseable,omitempty"`
	Blob        string        `json:"blob"`
	State       DocEntryState `json:"state"`
	Commit      string        `json:"commit,omitempty"`
	NextStage   bool          `json:"next_stage,omitempty"`
	Handle      string        `json:"handle,omitempty"`
	// HeadRef and HeadOID are the head branch and head commit of the merged
	// pull request that made a pending acceptance, kept so a retried staging
	// still looks up its eligible coordinator. Empty unless exactly one
	// commit since the previous tip touched the document and it has exactly
	// one merged pull request.
	HeadRef string `json:"head_ref,omitempty"`
	HeadOID string `json:"head_oid,omitempty"`
}

// DocKey is a watched document's key in DocState.Documents: "owner/repo:path".
func DocKey(repoKey, path string) string { return repoKey + ":" + path }

// statusAccepted is the one status the document source acts on.
const statusAccepted = "Accepted"

// docKind is one stage a watched or next-stage document belongs to: the
// directories it can live in and its file-name prefix. The kinds are listed
// in stage order, which the next-stage check reads as "a later stage's
// document for the same topic exists". That order is the only thing niwa
// knows about stages; which stage a staged session drafts is the workflow
// plugin's call.
type docKind struct {
	prefix  string
	dirs    []string
	watched bool
}

// DocumentLayout is what the workspace config says the document source
// watches and what a staged session runs: the plugin and its command, and
// the document kinds in stage order. niwa has none of its own; a pass with
// no layout in the config runs no document source. Build one with
// NewDocumentLayout, which checks every value again.
type DocumentLayout struct {
	plugin  string
	command string
	kinds   []docKind
}

// ErrNoDocumentLayout is NewDocumentLayout's error for a config that names
// no layout.
var ErrNoDocumentLayout = errors.New("the workspace config has no [watch.document_session] and [[watch.document_kinds]], which say what a staged document session runs and which documents stage one")

// NewDocumentLayout builds the layout the config's [watch] table gives,
// checking every value against its fixed form (config.ValidateDocumentWatch)
// once more, so nothing reaches a prompt, a forge query or a launch
// unchecked whatever built the table. A table with no layout is
// ErrNoDocumentLayout.
func NewDocumentLayout(w config.WatchConfig) (*DocumentLayout, error) {
	if !w.HasDocumentLayout() {
		return nil, ErrNoDocumentLayout
	}
	if err := config.ValidateDocumentWatch(w); err != nil {
		return nil, err
	}
	l := &DocumentLayout{plugin: w.DocumentSession.Plugin, command: w.DocumentSession.Command}
	for _, k := range w.DocumentKinds {
		l.kinds = append(l.kinds, docKind{prefix: k.Prefix, dirs: slices.Clone(k.Directories), watched: k.Watched})
	}
	return l, nil
}

// Plugin is the plugin a staged document session is launched with.
func (l *DocumentLayout) Plugin() string { return l.plugin }

// Command is the plugin's command the session's prompt opens with.
func (l *DocumentLayout) Command() string { return l.command }

// Dirs is every directory a kind names, each once, in the order the kinds
// and their directories are listed: the directories a poll lists.
func (l *DocumentLayout) Dirs() []string {
	var dirs []string
	for _, k := range l.kinds {
		for _, d := range k.dirs {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	return dirs
}

// TopicPattern is the form a document's topic must have to be staged. The
// topic is the file name between the kind prefix and ".md".
var TopicPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// commitPattern is a full 40-character commit object id.
var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// repoPartPattern is the forge's form for an owner or a repository name.
var repoPartPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// DocumentTopic returns the topic of a watched document's path and whether
// the path is a watched document at all: <directory>/<prefix><topic>.md for
// a watched kind's prefix and one of its directories. The topic is returned
// as the file name gives it; ValidDocumentIdentifiers checks its form.
func (l *DocumentLayout) DocumentTopic(path string) (string, bool) {
	dir, name := filepath.Split(path)
	dir = strings.TrimSuffix(dir, "/")
	for _, k := range l.kinds {
		if !k.watched || !contains(k.dirs, dir) {
			continue
		}
		if topic, ok := topicOf(name, k.prefix); ok {
			return topic, true
		}
	}
	return "", false
}

// ValidDocumentIdentifiers checks every identifier a staged document's
// prompt carries against its fixed form, and returns a message naming the
// first one that fails. A document that fails is reported and never staged.
func (l *DocumentLayout) ValidDocumentIdentifiers(repoKey, path, commit string) (topic string, problem string) {
	owner, repo, ok := strings.Cut(repoKey, "/")
	if !ok || !repoPartPattern.MatchString(owner) || !repoPartPattern.MatchString(repo) {
		return "", "the repository isn't in owner/name form"
	}
	topic, ok = l.DocumentTopic(path)
	if !ok {
		return "", "the path isn't a watched document"
	}
	if !TopicPattern.MatchString(topic) {
		return "", "the topic in its file name doesn't match " + TopicPattern.String()
	}
	if !commitPattern.MatchString(commit) {
		return "", "the commit isn't a 40-character object id"
	}
	return topic, ""
}

func topicOf(name, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return "", false
	}
	topic, ok := strings.CutSuffix(rest, ".md")
	if !ok || topic == "" {
		return "", false
	}
	return topic, true
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// LoadDocState reads the document source's state. A missing file returns a
// nil state and no error: the source has no record of any pass, so every
// repository gets a baseline pass.
func LoadDocState(workspaceRoot string) (*DocState, error) {
	data, err := os.ReadFile(filepath.Join(workspaceRoot, DocumentsStateRelPath))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", DocumentsStateRelPath, err)
	}
	var st DocState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", DocumentsStateRelPath, err)
	}
	if st.Schema != DocumentsStateSchema {
		return nil, fmt.Errorf("%s has schema %d; this niwa reads schema %d", DocumentsStateRelPath, st.Schema, DocumentsStateSchema)
	}
	st.ensure()
	return &st, nil
}

// NewDocState returns an empty state, the one a baseline pass starts from.
func NewDocState() *DocState {
	st := &DocState{Schema: DocumentsStateSchema}
	st.ensure()
	return st
}

func (st *DocState) ensure() {
	if st.Repositories == nil {
		st.Repositories = map[string]*DocRepoState{}
	}
	if st.Documents == nil {
		st.Documents = map[string]*DocEntry{}
	}
}

// SaveDocState writes the state atomically (a temp file, then a rename), so a
// crash mid-write leaves the previous state, never a torn one.
func SaveDocState(workspaceRoot string, st *DocState) error {
	path := filepath.Join(workspaceRoot, DocumentsStateRelPath)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding document state: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".docs-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", DocumentsStateRelPath, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("writing %s: %w", DocumentsStateRelPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("writing %s: %w", DocumentsStateRelPath, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("writing %s: %w", DocumentsStateRelPath, err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("writing %s: %w", DocumentsStateRelPath, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("writing %s: %w", DocumentsStateRelPath, err)
	}
	return nil
}

// RemoveDocState deletes the state file, which a pass with the source off
// does, so the workspace looks as it did before the source existed and a
// later enabled pass is a baseline pass. A missing file is not an error.
func RemoveDocState(workspaceRoot string) error {
	err := os.Remove(filepath.Join(workspaceRoot, DocumentsStateRelPath))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", DocumentsStateRelPath, err)
	}
	return nil
}

// DocForge is the forge reads the document poll makes: the tip check, the
// directory listing and one document read. ListDocTrees lists the
// directories it is given, the layout's, in one call.
type DocForge interface {
	HeadCommit(ctx context.Context, owner, repo, ref, etag string) (oid, newETag string, statusCode int, err error)
	ListDocTrees(ctx context.Context, owner, repo, commit string, dirs []string) (map[string][]github.TreeEntry, error)
	ReadDocument(ctx context.Context, owner, repo, commit, prev, path string) (github.DocBlob, error)
}

// DocPollReport is what one repository's poll found worth saying.
type DocPollReport struct {
	// Unchanged is true when the tip hadn't moved, and the poll stopped
	// after one call.
	Unchanged bool
	// Baseline is true when this poll was the repository's baseline: every
	// document was recorded and none planned.
	Baseline bool
	// Tip is the tip the poll read, empty when Unchanged.
	Tip string
	// Unparseable lists the watched documents whose status couldn't be read,
	// by path, each with why.
	Unparseable []DocProblem
	// Accepted lists the paths this poll saw become Accepted.
	Accepted []string
}

// DocProblem names one document and what was wrong with it.
type DocProblem struct {
	Path   string
	Reason string
}

// PollDocRepo polls one repository for the layout's documents and folds
// what it read into st. It makes one forge call when the default branch's
// tip hasn't moved since the last successful poll, and when it has, one
// listing plus one read per watched document whose content changed. A
// failed call returns an error and leaves st as it was, so the repository's
// next poll starts from the same state.
func (l *DocumentLayout) PollDocRepo(ctx context.Context, forge DocForge, st *DocState, owner, repo string) (DocPollReport, error) {
	var rep DocPollReport
	st.ensure()
	repoKey := RepoKey(owner, repo)
	rs := st.Repositories[repoKey]
	if rs == nil {
		rs = &DocRepoState{}
	}
	etag := ""
	if rs.Baselined {
		etag = rs.ETag
	}
	tip, newETag, code, err := forge.HeadCommit(ctx, owner, repo, "HEAD", etag)
	if err != nil {
		return rep, fmt.Errorf("reading the default branch tip: %w", err)
	}
	if code == http.StatusNotModified || (rs.Baselined && tip == rs.Tip) {
		if code != http.StatusNotModified && newETag != "" && newETag != rs.ETag {
			updated := *rs
			updated.ETag = newETag
			st.Repositories[repoKey] = &updated
		}
		rep.Unchanged = true
		return rep, nil
	}
	if !commitPattern.MatchString(tip) {
		return rep, fmt.Errorf("the forge returned a default branch tip that isn't a commit id")
	}
	trees, err := forge.ListDocTrees(ctx, owner, repo, tip, l.Dirs())
	if err != nil {
		return rep, fmt.Errorf("listing the document directories: %w", err)
	}

	baseline := !rs.Baselined
	rep.Baseline = baseline
	rep.Tip = tip

	// Topics with a document at each stage, for the next-stage check.
	stageTopics := make([]map[string]bool, len(l.kinds))
	type watchedDoc struct {
		path, oid string
		kind      int
	}
	var watched []watchedDoc
	for i, k := range l.kinds {
		stageTopics[i] = map[string]bool{}
		for _, dir := range k.dirs {
			for _, e := range trees[dir] {
				if e.Type != "blob" {
					continue
				}
				topic, ok := topicOf(e.Name, k.prefix)
				if !ok {
					continue
				}
				stageTopics[i][topic] = true
				if k.watched {
					watched = append(watched, watchedDoc{path: dir + "/" + e.Name, oid: e.OID, kind: i})
				}
			}
		}
	}
	sort.Slice(watched, func(a, b int) bool { return watched[a].path < watched[b].path })
	nextStage := func(kind int, path string) bool {
		topic, _ := topicOf(filepath.Base(path), l.kinds[kind].prefix)
		for j := kind + 1; j < len(l.kinds); j++ {
			if stageTopics[j][topic] {
				return true
			}
		}
		return false
	}

	// Read every changed document before touching st, so a failed read
	// leaves the repository's state as it was.
	updates := map[string]*DocEntry{}
	for _, d := range watched {
		key := DocKey(repoKey, d.path)
		prev := st.Documents[key]
		if prev != nil && prev.Blob == d.oid {
			e := *prev
			e.NextStage = nextStage(d.kind, d.path)
			updates[key] = &e
			continue
		}
		prevTip := ""
		if !baseline {
			prevTip = rs.Tip
		}
		blob, err := forge.ReadDocument(ctx, owner, repo, tip, prevTip, d.path)
		if err != nil {
			return rep, fmt.Errorf("reading %s: %w", d.path, err)
		}
		status, scanErr := scanBlob(blob)
		if scanErr != nil {
			rep.Unparseable = append(rep.Unparseable, DocProblem{Path: d.path, Reason: scanErr.Error()})
		}
		e := observeDocument(prev, status, scanErr == nil, baseline, tip)
		// The pull request head is kept only for an acceptance this read
		// made: a pending entry read again changed in a later commit, so two
		// commits touched it since it was seen Accepted.
		e.HeadRef, e.HeadOID = "", ""
		if e.State == DocPending && (prev == nil || prev.State != DocPending) {
			e.HeadRef, e.HeadOID = docPullHead(blob)
		}
		e.Repo = repoKey
		e.Path = d.path
		e.Blob = d.oid
		e.NextStage = nextStage(d.kind, d.path)
		if e.State == DocPending && (prev == nil || prev.State != DocPending) {
			rep.Accepted = append(rep.Accepted, d.path)
		}
		updates[key] = e
	}

	// Commit: entries this repository no longer lists are dropped unless a
	// staging still holds them, then every update lands, then the tip.
	for key, e := range st.Documents {
		if e.Repo != repoKey {
			continue
		}
		if _, listed := updates[key]; listed {
			continue
		}
		if e.State == DocLaunching || e.State == DocStaged {
			continue
		}
		delete(st.Documents, key)
	}
	for key, e := range updates {
		st.Documents[key] = e
	}
	st.Repositories[repoKey] = &DocRepoState{ETag: newETag, Tip: tip, Baselined: true}
	return rep, nil
}

// docPullHead is the head of the merged pull request behind a read, or
// empty. It counts the history commits newer than the previous tip's newest
// commit on the path: the history holds at most two, so a boundary not
// among them counts as two, which over-counts and names nobody. Only
// exactly one newer commit with exactly one merged pull request, whose head
// ref and oid are well formed, gives a head. An unknown previous tip (a
// baseline, or a tip the forge no longer resolves) gives none.
func docPullHead(blob github.DocBlob) (ref, oid string) {
	if !blob.PrevKnown {
		return "", ""
	}
	newer := len(blob.History)
	for i, c := range blob.History {
		if blob.PrevPathCommit != "" && c.OID == blob.PrevPathCommit {
			newer = i
			break
		}
	}
	if newer == len(blob.History) && blob.PrevPathCommit != "" {
		newer = 2
	}
	if newer != 1 || len(blob.History[0].MergedPulls) != 1 {
		return "", ""
	}
	head := blob.History[0].MergedPulls[0]
	if ValidHeadRef(head.HeadRef) != nil || !commitPattern.MatchString(head.HeadOID) {
		return "", ""
	}
	return head.HeadRef, head.HeadOID
}

// scanBlob reads a document's status, refusing one the forge returned no
// text for or that is larger than the scanner reads.
func scanBlob(blob github.DocBlob) (string, error) {
	if blob.ByteSize > MaxDocumentBytes {
		return "", ErrDocumentTooLarge
	}
	if blob.IsBinary {
		return "", ErrNoFrontmatter
	}
	return ScanStatus([]byte(blob.Text))
}

// observeDocument applies one read of a document to its previous entry and
// returns the new entry. The acceptance rule: a move to Accepted from any
// other observed status (an unparseable one included) is an acceptance, and
// so is a document first seen Accepted on a pass that isn't its repository's
// baseline. An acceptance becomes pending, at the tip it was seen at. A
// pending entry read again still Accepted stays pending at the new tip; one
// read with any other status stops being pending. An entry a staging holds
// (launching or staged) keeps its state and handle until a new acceptance
// makes it pending again.
func observeDocument(prev *DocEntry, status string, parsed, baseline bool, tip string) *DocEntry {
	e := &DocEntry{State: DocObserved}
	if prev != nil {
		cp := *prev
		e = &cp
	}
	accepted := parsed && status == statusAccepted
	wasAccepted := prev != nil && !prev.Unparseable && prev.Status == statusAccepted
	if parsed {
		e.Status, e.Unparseable = status, false
	} else {
		e.Status, e.Unparseable = "", true
	}
	switch {
	case !accepted:
		if e.State == DocPending {
			e.State = DocObserved
			e.Commit = ""
		}
	case prev == nil && baseline:
		e.State = DocObserved
	case prev == nil, !wasAccepted:
		e.State = DocPending
		e.Commit = tip
	case e.State == DocPending:
		e.Commit = tip
	}
	return e
}

// PendingDocuments returns the keys of every pending entry, ordered by
// repository and then path, the order the document source offers them in.
func (st *DocState) PendingDocuments() []string {
	var keys []string
	for key, e := range st.Documents {
		if e.State == DocPending {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(a, b int) bool {
		ea, eb := st.Documents[keys[a]], st.Documents[keys[b]]
		if ea.Repo != eb.Repo {
			return ea.Repo < eb.Repo
		}
		return ea.Path < eb.Path
	})
	return keys
}

// LaunchingDocuments returns the keys of every entry a staging started and
// no pass settled, sorted.
func (st *DocState) LaunchingDocuments() []string {
	var keys []string
	for key, e := range st.Documents {
		if e.State == DocLaunching {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// AppliedRepos reads the repositories the workspace's instances were applied
// with: the repos recorded in each instance's .niwa/instance.json, as
// "owner/repo" from each repository's URL through ownerRepo. It is how the
// document source learns the repositories a whole-org source brought in
// without an organization listing call; WorkspaceScope.DocumentRepos keeps
// only those the scope contains.
//
// An instance niwa watch staged (one a staged record names, or one whose
// state carries the review marker) is skipped, since the session in it can
// write its own instance.json. An instance whose instance.json can't be read
// or parsed is skipped too, and named in skipped; nothing else fails. When
// the staged records can't be read, no instance can be ruled out, so none is
// read and skipped says why.
func AppliedRepos(root string, ownerRepo func(url string) (owner, repo string, ok bool)) (repos, skipped []string) {
	staged, err := stagedInstances(root)
	if err != nil {
		return nil, []string{fmt.Sprintf("no instance's repositories were read: %v", err)}
	}
	dirs, err := workspace.EnumerateInstances(root)
	if err != nil {
		return nil, []string{fmt.Sprintf("no instance's repositories were read: %v", err)}
	}
	if workspace.IsSingleInstanceLayout(root) {
		dirs = append(dirs, root)
	}
	for _, dir := range dirs {
		if staged[filepath.Clean(dir)] {
			continue
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil && staged[real] {
			continue
		}
		st, err := workspace.LoadState(dir)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", filepath.Base(dir), err))
			continue
		}
		if st.ReviewInstance {
			continue
		}
		for _, r := range st.Repos {
			if owner, repo, ok := ownerRepo(r.URL); ok {
				repos = append(repos, owner+"/"+repo)
			}
		}
	}
	sort.Strings(repos)
	return repos, skipped
}
