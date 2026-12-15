package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
)

func TestReleaseRefusalNamesItsWord(t *testing.T) {
	err := releaseRefuse("inst", release.ReasonNotMerged, "pull request %d isn't merged", 8)
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != release.ReasonNotMerged {
		t.Fatalf("the refusal's word is lost: %v", err)
	}
	if !strings.Contains(err.Error(), "release-not-merged: pull request 8 isn't merged") {
		t.Fatalf("Error() = %q", err.Error())
	}
}

func TestReleaseForgeErrKeepsTheStatus(t *testing.T) {
	err := releaseForgeErr(&github.StatusError{StatusCode: 404, Message: "not found"})
	var se *release.StatusError
	if !errors.As(err, &se) || se.Code != 404 {
		t.Fatalf("releaseForgeErr = %v", err)
	}
	if releaseForgeErr(nil) != nil {
		t.Fatal("a nil error became an error")
	}
}

func TestWriteReleaseLogPrintsOneLinePerReleasedItem(t *testing.T) {
	var b bytes.Buffer
	writeReleaseLog(&b, nil)
	if !strings.Contains(b.String(), "no removal") {
		t.Fatalf("empty log = %q", b.String())
	}
	b.Reset()
	writeReleaseLog(&b, []release.Removal{{
		Instance:  "inst",
		RemovedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Released: []release.Release{{
			Item:       release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"},
			Commit:     strings.Repeat("a", 40),
			Proof:      "https://github.com/o/app/pull/7",
			Checked:    true,
			ReleasedBy: release.Attribution{Kind: release.AttributionUnknown},
		}},
	}})
	line := b.String()
	for _, want := range []string{"instance inst", "tools/app branch feature", strings.Repeat("a", 40), "pull/7", "checked"} {
		if !strings.Contains(line, want) {
			t.Errorf("log line %q doesn't hold %q", line, want)
		}
	}
}

func TestReleaseAttributionTakesThePlacement(t *testing.T) {
	prev := releasePlace
	t.Cleanup(func() { releasePlace = prev })
	sid := "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
	for _, tc := range []struct {
		place attribution.Attribution
		want  release.Attribution
	}{
		{attribution.Attribution{Kind: attribution.Agent, Session: sid, Evidence: "caller key"},
			release.Attribution{Kind: release.AttributionAgent, Session: sid, Evidence: []string{"caller key"}}},
		{attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"},
			release.Attribution{Kind: release.AttributionPerson, Evidence: []string{"controlling terminal, no agent ancestor"}}},
		{attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"},
			release.Attribution{Kind: release.AttributionUnknown, Evidence: []string{"no controlling terminal"}}},
		// A placement that can't stand in a record reads unknown.
		{attribution.Attribution{Kind: attribution.Agent, Session: "not a session id", Evidence: "caller key"},
			release.Attribution{Kind: release.AttributionUnknown, Evidence: []string{evidenceUnrecordablePlacement}}},
		{attribution.Attribution{Kind: "robot", Evidence: "x"},
			release.Attribution{Kind: release.AttributionUnknown, Evidence: []string{evidenceUnrecordablePlacement}}},
	} {
		releasePlace = func(string) attribution.Attribution { return tc.place }
		got := releaseAttribution("/ws")
		if got.Kind != tc.want.Kind || got.Session != tc.want.Session || strings.Join(got.Evidence, "|") != strings.Join(tc.want.Evidence, "|") {
			t.Errorf("releaseAttribution for %+v = %+v, want %+v", tc.place, got, tc.want)
		}
	}
}

const (
	stubItemCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	stubHeadCommit = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	stubBaseCommit = "cccccccccccccccccccccccccccccccccccccccc"
	stubPriorProof = "https://github.com/o/app/pull/3"
)

// stubReleaseForge answers the proof check from fixed values: a pull
// request merged into o/app's main whose last head descends from the
// item's commit, unless a case changes it.
type stubReleaseForge struct {
	repo    release.RepoInfo
	pull    release.PullInfo
	compare map[string]string
	cmpErr  error
}

func newStubReleaseForge() *stubReleaseForge {
	return &stubReleaseForge{
		pull: release.PullInfo{Merged: true, BaseRef: "main", BaseSHA: stubBaseCommit, BaseRepo: "o/app", BaseDefault: "main", HeadSHA: stubHeadCommit},
		compare: map[string]string{
			stubItemCommit + "..." + stubHeadCommit: "ahead",
			stubBaseCommit + "..." + stubItemCommit: "ahead",
		},
	}
}

func (f *stubReleaseForge) Repo(context.Context, string, string) (release.RepoInfo, error) {
	return f.repo, nil
}

func (f *stubReleaseForge) Pull(context.Context, string, string, int) (release.PullInfo, error) {
	return f.pull, nil
}

func (f *stubReleaseForge) Compare(_ context.Context, _, _, base, head string) (string, error) {
	if f.cmpErr != nil {
		return "", f.cmpErr
	}
	return f.compare[base+"..."+head], nil
}

// TestReleaseAddRefusesEachContradiction drives every contradiction the
// forge can give through release add's check and write: each is refused
// with its own word, names the pull request, says nothing was recorded,
// writes no release and no removal record, and leaves a release already in
// place for the item byte for byte as it was.
func TestReleaseAddRefusesEachContradiction(t *testing.T) {
	prev := releasePlace
	t.Cleanup(func() { releasePlace = prev })
	releasePlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Person, Evidence: "test"}
	}
	item := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"}
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	const proof = "https://github.com/o/app/pull/7"

	cases := []struct {
		name   string
		word   string
		mutate func(*stubReleaseForge)
	}{
		{"not merged", release.ReasonNotMerged, func(f *stubReleaseForge) { f.pull.Merged = false }},
		{"wrong base", release.ReasonWrongBase, func(f *stubReleaseForge) { f.pull.BaseRef = "release" }},
		{"other repository", release.ReasonOtherRepository, func(f *stubReleaseForge) {
			f.pull.BaseRepo = "x/app"
			f.repo = release.RepoInfo{DefaultBranch: "main"}
		}},
		{"other repository than the fork parent", release.ReasonOtherRepository, func(f *stubReleaseForge) {
			f.pull.BaseRepo = "x/app"
			f.repo = release.RepoInfo{DefaultBranch: "main", Fork: true, Parent: "up/app"}
		}},
		{"head doesn't descend from the commit", release.ReasonCommitNotInPR, func(f *stubReleaseForge) {
			f.compare[stubItemCommit+"..."+stubHeadCommit] = "diverged"
		}},
		{"base already holds the commit", release.ReasonCommitNotInPR, func(f *stubReleaseForge) {
			f.compare[stubBaseCommit+"..."+stubItemCommit] = "behind"
		}},
		{"base is the commit", release.ReasonCommitNotInPR, func(f *stubReleaseForge) {
			f.compare[stubBaseCommit+"..."+stubItemCommit] = "identical"
		}},
		{"compare answered 404", release.ReasonCommitNotInPR, func(f *stubReleaseForge) {
			f.cmpErr = &release.StatusError{Code: 404}
		}},
		{"compare answered 422", release.ReasonCommitNotInPR, func(f *stubReleaseForge) {
			f.cmpErr = &release.StatusError{Code: 422}
		}},
	}
	for _, prior := range []bool{false, true} {
		for _, tc := range cases {
			home, root := t.TempDir(), "/ws"
			var before []byte
			if prior {
				old := release.Release{
					Item: item, Commit: stubItemCommit, Proof: stubPriorProof, Checked: true,
					ReleasedBy:  release.Attribution{Kind: release.AttributionPerson},
					NiwaVersion: "dev", ReleasedAt: created.Add(time.Hour),
				}
				if err := release.Put(home, root, "inst", created, old); err != nil {
					t.Fatal(err)
				}
				var err error
				if before, err = os.ReadFile(release.FilePath(home, root, "inst")); err != nil {
					t.Fatal(err)
				}
			}
			f := newStubReleaseForge()
			tc.mutate(f)
			_, err := releaseCheckAndPut(context.Background(), f, home, root, "inst", created, item, stubItemCommit, "https://github.com/o/app", "7")
			var rr refusalReasoner
			if !errors.As(err, &rr) || rr.RefusalReason() != tc.word {
				t.Errorf("%s (prior %v): refusal %v, want word %s", tc.name, prior, err, tc.word)
				continue
			}
			msg := err.Error()
			if !strings.Contains(msg, proof) || !strings.Contains(msg, "nothing was recorded") {
				t.Errorf("%s: refusal %q doesn't name %s and say nothing was recorded", tc.name, msg, proof)
			}
			after, readErr := os.ReadFile(release.FilePath(home, root, "inst"))
			switch {
			case !prior && !os.IsNotExist(readErr):
				t.Errorf("%s: a refused release wrote the release file: %v", tc.name, readErr)
			case prior && (readErr != nil || !bytes.Equal(before, after)):
				t.Errorf("%s: the release already in place changed: %v\nbefore %s\nafter %s", tc.name, readErr, before, after)
			}
			if prior {
				s := release.Load(home, root, "inst", created)
				if r, ok := s.Applies("tools/app", item, stubItemCommit); !ok || r.Proof != stubPriorProof {
					t.Errorf("%s: the prior release no longer applies: %+v", tc.name, s.All())
				}
			}
			recs, err := release.Removals(home, root, time.Now(), "")
			if err != nil || len(recs) != 0 {
				t.Errorf("%s: removal records %+v, %v; want none", tc.name, recs, err)
			}
		}
	}

	// The same stub with nothing changed passes and writes the release,
	// so the refusals above come from the contradictions alone.
	home := t.TempDir()
	rel, err := releaseCheckAndPut(context.Background(), newStubReleaseForge(), home, "/ws", "inst", created, item, stubItemCommit, "https://github.com/o/app", "7")
	if err != nil || rel.Proof != proof || !rel.Checked {
		t.Fatalf("the unchanged stub gave %+v, %v; want a checked release on %s", rel, err, proof)
	}
	if _, ok := release.Load(home, "/ws", "inst", created).Applies("tools/app", item, stubItemCommit); !ok {
		t.Fatal("the passing check wrote no release")
	}
}
