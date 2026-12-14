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
	if got := SourceNames(); !slices.Equal(got, []string{"github"}) {
		t.Fatalf("SourceNames = %v", got)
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
