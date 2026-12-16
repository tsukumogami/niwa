package watch

import (
	"slices"
	"testing"
)

func TestLookupSource_GitHub(t *testing.T) {
	s, ok := LookupSource("github")
	if !ok {
		t.Fatal("github is not registered")
	}
	if s.Name != SourceGitHub || !s.HasDraft || s.Identity == nil {
		t.Fatalf("github source = %+v", s)
	}
	if got := s.Identity(StagedRecord{Owner: "acme", Repo: "api", Number: 42}); got != "acme/api#42" {
		t.Fatalf("github identity = %q", got)
	}
}

func TestLookupSource_Unknown(t *testing.T) {
	if _, ok := LookupSource("slack"); ok {
		t.Fatal("unregistered source found")
	}
	if _, ok := LookupSource(""); ok {
		t.Fatal("empty name found; only SourceOf maps empty to github")
	}
}

func TestSourceOf(t *testing.T) {
	if got := SourceOf(StagedRecord{}); got != SourceGitHub {
		t.Fatalf("SourceOf(empty) = %q", got)
	}
	if got := SourceOf(StagedRecord{Source: "other"}); got != "other" {
		t.Fatalf("SourceOf(other) = %q", got)
	}
}

func TestSourceNames(t *testing.T) {
	if got := SourceNames(); !slices.Equal(got, []string{"documents", "github"}) {
		t.Fatalf("SourceNames = %v", got)
	}
}

// A document record is the documents source's, whatever its Source field
// says, and its identity is the document's key, never a pull request's.
func TestSourceOf_DocumentRecord(t *testing.T) {
	doc := StagedRecord{Kind: RecordKindDocument, Owner: "acme", Repo: "app", Path: "docs/briefs/BRIEF-a.md"}
	for _, src := range []string{"", SourceGitHub, SourceDocuments} {
		rec := doc
		rec.Source = src
		if got := SourceOf(rec); got != SourceDocuments {
			t.Errorf("SourceOf(document, Source=%q) = %q, want documents", src, got)
		}
	}
	if got := RequestIdentity(doc); got != "acme/app:docs/briefs/BRIEF-a.md" {
		t.Fatalf("RequestIdentity(document) = %q", got)
	}
	s, ok := LookupSource(SourceDocuments)
	if !ok || s.HasDraft || !s.DiscardsSession {
		t.Fatalf("documents source = %+v, ok=%v", s, ok)
	}
	recs := []StagedRecord{{Handle: "r", Owner: "acme", Repo: "api", Number: 1}, func() StagedRecord { d := doc; d.Handle = "d"; return d }()}
	if got := RecordsOf(recs, SourceGitHub); len(got) != 1 || got[0].Handle != "r" {
		t.Fatalf("RecordsOf github = %+v", got)
	}
	if got := RecordsOf(recs, SourceDocuments); len(got) != 1 || got[0].Handle != "d" {
		t.Fatalf("RecordsOf documents = %+v", got)
	}
}

// A record naming a source this version doesn't know still has an identity
// and its own draft flag, so listing it never fails.
func TestRequestIdentity_UnregisteredSource(t *testing.T) {
	rec := StagedRecord{Source: "other", Owner: "acme", Repo: "api", Number: 7, Draft: true}
	if got := RequestIdentity(rec); got != "acme/api#7" {
		t.Fatalf("RequestIdentity = %q", got)
	}
	if !recordIsDraft(rec) {
		t.Fatal("unregistered source's draft field ignored")
	}
}

func TestRecordsOf(t *testing.T) {
	recs := []StagedRecord{{Handle: "a"}, {Handle: "b", Source: SourceGitHub}, {Handle: "c", Source: "other"}}
	got := RecordsOf(recs, SourceGitHub)
	if len(got) != 2 || got[0].Handle != "a" || got[1].Handle != "b" {
		t.Fatalf("RecordsOf github = %+v", got)
	}
	if s, _ := LookupSource(SourceGitHub); !s.DiscardsSession {
		t.Fatal("github's discard step doesn't stop and remove the session")
	}
}
