package watch

import "sort"

// SourceGitHub is the name of the pull-request source, and what a staged
// record with no source field reads as.
const SourceGitHub = "github"

// Source describes one place staged reviews come from. It is data, not a
// command: a second source adds an entry to the registry, and every command
// that takes a source name (the staged list, and later discard and pause)
// looks it up here.
type Source struct {
	// Name is the registry key and the word records and commands use.
	Name string
	// HasDraft says whether the source's requests carry a draft flag. Only a
	// source that has one lets a record's Draft field move it in the order.
	HasDraft bool
	// Identity is the request identity of a record from this source, the text
	// the staged list shows and the key other per-request state uses.
	Identity func(rec StagedRecord) string
	// DiscardsSession is the source's discard step: each of its staged
	// reviews runs in a Claude Code session that niwa watch discard stops
	// and removes from the agent view before the record's instance and the
	// record go.
	DiscardsSession bool
}

// SourceDocuments is the name of the document source: staged sessions, each
// running the command the workspace's [watch.document_session] names, for
// accepted documents (see RecordKindDocument).
const SourceDocuments = "documents"

// githubIdentity is the PR source's request identity: "owner/repo#number".
func githubIdentity(rec StagedRecord) string {
	return HandledIdentity(rec.Owner, rec.Repo, rec.Number)
}

// documentIdentity is the document source's request identity:
// "owner/repo:path", the key the document state uses (DocKey).
func documentIdentity(rec StagedRecord) string {
	return DocKey(rec.Owner+"/"+rec.Repo, rec.Path)
}

// sources is the registry: the pull-request source and the document source.
var sources = map[string]Source{
	SourceGitHub:    {Name: SourceGitHub, HasDraft: true, Identity: githubIdentity, DiscardsSession: true},
	SourceDocuments: {Name: SourceDocuments, Identity: documentIdentity, DiscardsSession: true},
}

// RecordsOf returns the records among recs that belong to the source named
// name, in their input order.
func RecordsOf(recs []StagedRecord, name string) []StagedRecord {
	var out []StagedRecord
	for _, r := range recs {
		if SourceOf(r) == name {
			out = append(out, r)
		}
	}
	return out
}

// LookupSource returns the registered source named name.
func LookupSource(name string) (Source, bool) {
	s, ok := sources[name]
	return s, ok
}

// SourceNames returns every registered source name, sorted, for flag help and
// refusal text.
func SourceNames() []string {
	names := make([]string, 0, len(sources))
	for n := range sources {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// SourceOf is the source a record belongs to. A document record (its Kind) is
// always the document source's, whatever its Source field says, so no
// document record is ever read as a pull request. Any other record written
// before the field existed has none and came from github, the only source
// there was.
func SourceOf(rec StagedRecord) string {
	if rec.IsDocument() {
		return SourceDocuments
	}
	if rec.Source == "" {
		return SourceGitHub
	}
	return rec.Source
}

// RequestIdentity is the request identity of rec through its source. A record
// naming a source this version doesn't register (a hand-edited file) falls
// back to the PR identity shape, so listing it never fails.
func RequestIdentity(rec StagedRecord) string {
	if s, ok := LookupSource(SourceOf(rec)); ok && s.Identity != nil {
		return s.Identity(rec)
	}
	return githubIdentity(rec)
}

// recordIsDraft is whether rec counts as a draft in the order: its Draft field,
// when its source carries a draft flag. An unregistered source's record is
// taken at its field.
func recordIsDraft(rec StagedRecord) bool {
	if s, ok := LookupSource(SourceOf(rec)); ok {
		return s.HasDraft && rec.Draft
	}
	return rec.Draft
}

// WaitingKey is the key per-request state uses across sources: the source
// name, a "|", and the request identity. Pause's waiting map is keyed this
// way, so the same request seen by several paused passes is one entry and
// two sources can't collide on an identity.
func WaitingKey(source, identity string) string {
	return source + "|" + identity
}
