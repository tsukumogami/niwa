package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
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
	repoErr error
	pull    release.PullInfo
	pullErr error
	compare map[string]string
	cmpErr  error
	calls   int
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
	f.calls++
	return f.repo, f.repoErr
}

func (f *stubReleaseForge) Pull(context.Context, string, string, int) (release.PullInfo, error) {
	f.calls++
	return f.pull, f.pullErr
}

func (f *stubReleaseForge) Compare(_ context.Context, _, _, base, head string) (string, error) {
	f.calls++
	if f.cmpErr != nil {
		return "", f.cmpErr
	}
	return f.compare[base+"..."+head], nil
}

// TestReleaseAddRefusesEachContradiction drives every contradiction the
// forge can give through release add's check and write, with and without
// --unchecked: each is refused with its own word, names the pull request,
// says nothing was recorded, writes no release and no removal record, and
// leaves a release already in place for the item byte for byte as it was.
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
	for _, unchecked := range []bool{false, true} {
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
				_, err := releaseCheckAndPut(context.Background(), releaseCheck{
					Forge: f, Home: home, Root: root, Instance: "inst", Created: created,
					Item: item, Commit: stubItemCommit, CloneURL: "https://github.com/o/app", Proof: "7", Unchecked: unchecked,
				})
				var rr refusalReasoner
				if !errors.As(err, &rr) || rr.RefusalReason() != tc.word {
					t.Errorf("%s (prior %v, unchecked %v): refusal %v, want word %s", tc.name, prior, unchecked, err, tc.word)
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
	}

	// The same stub with nothing changed passes and writes the release,
	// so the refusals above come from the contradictions alone.
	home := t.TempDir()
	rel, err := releaseCheckAndPut(context.Background(), releaseCheck{
		Forge: newStubReleaseForge(), Home: home, Root: "/ws", Instance: "inst", Created: created,
		Item: item, Commit: stubItemCommit, CloneURL: "https://github.com/o/app", Proof: "7",
	})
	if err != nil || rel.Proof != proof || !rel.Checked {
		t.Fatalf("the unchanged stub gave %+v, %v; want a checked release on %s", rel, err, proof)
	}
	if _, ok := release.Load(home, "/ws", "inst", created).Applies("tools/app", item, stubItemCommit); !ok {
		t.Fatal("the passing check wrote no release")
	}
}

// TestReleaseAddRefusesEachCauseUnlessAcknowledged drives every cause niwa
// can't check a proof for through release add's check and write. Without
// --unchecked each is refused with release-unchecked, names the cause, the
// pull request and the flag, says nothing was recorded, and writes nothing,
// leaving a release already in place as it was. With it, the release is
// written unchecked with that cause.
func TestReleaseAddRefusesEachCauseUnlessAcknowledged(t *testing.T) {
	prev := releasePlace
	t.Cleanup(func() { releasePlace = prev })
	releasePlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Person, Evidence: "test"}
	}
	prevTimeout := release.CallTimeout
	t.Cleanup(func() { release.CallTimeout = prevTimeout })
	release.CallTimeout = 50 * time.Millisecond

	item := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"}
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	const github = "https://github.com/o/app"

	cases := []struct {
		name    string
		clone   string
		proof   string
		cause   string
		named   string // the pull request the refusal names
		noCalls bool
		mutate  func(*stubReleaseForge)
	}{
		{"clone not on github.com", "https://gitlab.com/o/app", "7", release.CauseNotGitHub, "7", true, nil},
		{"proof not on github.com", github, "https://gitlab.example/o/app/-/merge_requests/4", release.CauseNotGitHub, "https://gitlab.example/o/app/-/merge_requests/4", true, nil},
		{"pull read 401", github, "7", release.CauseAccessDenied, github + "/pull/7", false, func(f *stubReleaseForge) { f.pullErr = &release.StatusError{Code: 401} }},
		{"pull read 403", github, "7", release.CauseAccessDenied, github + "/pull/7", false, func(f *stubReleaseForge) { f.pullErr = &release.StatusError{Code: 403} }},
		{"pull read 404", github, "7", release.CauseNotFound, github + "/pull/7", false, func(f *stubReleaseForge) { f.pullErr = &release.StatusError{Code: 404} }},
		{"repository read 404", github, "7", release.CauseNotFound, github + "/pull/7", false, func(f *stubReleaseForge) {
			f.pull.BaseRepo = "up/app"
			f.repoErr = &release.StatusError{Code: 404}
		}},
		{"repository read 403", github, "7", release.CauseAccessDenied, github + "/pull/7", false, func(f *stubReleaseForge) {
			f.pull.BaseRepo = "up/app"
			f.repoErr = &release.StatusError{Code: 403}
		}},
		{"pull read 500", github, "7", release.CauseForgeError, github + "/pull/7", false, func(f *stubReleaseForge) { f.pullErr = &release.StatusError{Code: 500} }},
		{"pull read 502", github, "7", release.CauseForgeError, github + "/pull/7", false, func(f *stubReleaseForge) { f.pullErr = &release.StatusError{Code: 502} }},
		{"network error", github, "7", release.CauseForgeError, github + "/pull/7", false, func(f *stubReleaseForge) { f.pullErr = errors.New("dial tcp: connection refused") }},
		{"timeout", github, "7", release.CauseForgeError, github + "/pull/7", false, func(f *stubReleaseForge) { f.pullErr = context.DeadlineExceeded }},
		{"compare 500", github, "7", release.CauseForgeError, github + "/pull/7", false, func(f *stubReleaseForge) { f.cmpErr = &release.StatusError{Code: 500} }},
		{"compare 403", github, "7", release.CauseAccessDenied, github + "/pull/7", false, func(f *stubReleaseForge) { f.cmpErr = &release.StatusError{Code: 403} }},
	}
	for _, tc := range cases {
		for _, prior := range []bool{false, true} {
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
			if tc.mutate != nil {
				tc.mutate(f)
			}
			in := releaseCheck{
				Forge: f, Home: home, Root: root, Instance: "inst", Created: created,
				Item: item, Commit: stubItemCommit, CloneURL: tc.clone, Proof: tc.proof,
			}
			_, err := releaseCheckAndPut(context.Background(), in)
			var rr refusalReasoner
			if !errors.As(err, &rr) || rr.RefusalReason() != releaseUnchecked {
				t.Errorf("%s (prior %v): refusal %v, want word %s", tc.name, prior, err, releaseUnchecked)
				continue
			}
			msg := err.Error()
			for _, want := range []string{tc.cause, "pull request " + tc.named, "nothing was recorded", "--unchecked"} {
				if !strings.Contains(msg, want) {
					t.Errorf("%s: refusal %q doesn't hold %q", tc.name, msg, want)
				}
			}
			if tc.noCalls && f.calls != 0 {
				t.Errorf("%s: the forge was called %d times, want none", tc.name, f.calls)
			}
			after, readErr := os.ReadFile(release.FilePath(home, root, "inst"))
			switch {
			case !prior && !os.IsNotExist(readErr):
				t.Errorf("%s: a refused release wrote the release file: %v", tc.name, readErr)
			case prior && (readErr != nil || !bytes.Equal(before, after)):
				t.Errorf("%s: the release already in place changed: %v", tc.name, readErr)
			}

			// The same call acknowledged records the release unchecked
			// with the cause, replacing one already in place.
			in.Unchecked = true
			rel, err := releaseCheckAndPut(context.Background(), in)
			if err != nil || rel.Checked || rel.Cause != tc.cause {
				t.Errorf("%s (prior %v): acknowledged gave %+v, %v; want unchecked with %s", tc.name, prior, rel, err, tc.cause)
				continue
			}
			got, ok := release.Load(home, root, "inst", created).Applies("tools/app", item, stubItemCommit)
			if !ok || got.Checked || got.Cause != tc.cause {
				t.Errorf("%s: the stored release is %+v, %v; want unchecked with %s", tc.name, got, ok, tc.cause)
			}
		}
	}
}

// TestReleaseUncheckedNeverDowngradesAConfirmedProof gives --unchecked with a
// proof the forge confirms: the release is checked.
func TestReleaseUncheckedNeverDowngradesAConfirmedProof(t *testing.T) {
	prev := releasePlace
	t.Cleanup(func() { releasePlace = prev })
	releasePlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Person, Evidence: "test"}
	}
	home := t.TempDir()
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	item := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"}
	rel, err := releaseCheckAndPut(context.Background(), releaseCheck{
		Forge: newStubReleaseForge(), Home: home, Root: "/ws", Instance: "inst", Created: created,
		Item: item, Commit: stubItemCommit, CloneURL: "https://github.com/o/app", Proof: "7", Unchecked: true,
	})
	if err != nil || !rel.Checked || rel.Cause != "" {
		t.Fatalf("--unchecked on a confirmed proof gave %+v, %v; want a checked release", rel, err)
	}
	if got, ok := release.Load(home, "/ws", "inst", created).Applies("tools/app", item, stubItemCommit); !ok || !got.Checked {
		t.Fatalf("the stored release is %+v, %v; want checked", got, ok)
	}
}

// TestReleaseUncheckedHoldsForTheOneItem acknowledges an uncheckable proof
// for one branch; a second branch of the same instance against the same
// proof, without the flag, is still refused, and the first stays released.
func TestReleaseUncheckedHoldsForTheOneItem(t *testing.T) {
	prev := releasePlace
	t.Cleanup(func() { releasePlace = prev })
	releasePlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Person, Evidence: "test"}
	}
	home := t.TempDir()
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	first := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"}
	second := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "other"}
	f := newStubReleaseForge()
	f.pullErr = &release.StatusError{Code: 404}
	in := releaseCheck{
		Forge: f, Home: home, Root: "/ws", Instance: "inst", Created: created,
		Item: first, Commit: stubItemCommit, CloneURL: "https://github.com/o/app", Proof: "7", Unchecked: true,
	}
	if _, err := releaseCheckAndPut(context.Background(), in); err != nil {
		t.Fatalf("acknowledged release: %v", err)
	}
	in.Item, in.Commit, in.Unchecked = second, stubHeadCommit, false
	_, err := releaseCheckAndPut(context.Background(), in)
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != releaseUnchecked {
		t.Fatalf("the second item without --unchecked gave %v, want %s", err, releaseUnchecked)
	}
	s := release.Load(home, "/ws", "inst", created)
	if _, ok := s.Applies("tools/app", second, stubHeadCommit); ok {
		t.Fatal("the second item was released")
	}
	if r, ok := s.Applies("tools/app", first, stubItemCommit); !ok || r.Cause != release.CauseNotFound || s.Len() != 1 {
		t.Fatalf("the release set is %+v; want the first item alone, unchecked with %s", s.All(), release.CauseNotFound)
	}
}

// TestReleaseVerdictContradictionWinsOverTheAcknowledgement hands the
// decision a verdict carrying both a contradiction and a cause, which Verify
// never returns, so the order of the two checks is what the answer rests on:
// moving the uncheckable or acknowledged path ahead of the contradiction
// refusal turns this red.
func TestReleaseVerdictContradictionWinsOverTheAcknowledgement(t *testing.T) {
	for _, word := range []string{release.ReasonNotMerged, release.ReasonWrongBase, release.ReasonOtherRepository, release.ReasonCommitNotInPR} {
		for _, unchecked := range []bool{false, true} {
			v := release.Verdict{
				Proof: "https://github.com/o/app/pull/7", Contradiction: word, Cause: release.CauseNotFound,
				Detail: "pull request https://github.com/o/app/pull/7 contradicts it",
			}
			cause, err := releaseVerdictAllows("inst", v, unchecked)
			var rr refusalReasoner
			if !errors.As(err, &rr) || rr.RefusalReason() != word || cause != "" {
				t.Errorf("%s (unchecked %v): got cause %q, %v; want refusal %s", word, unchecked, cause, err, word)
			}
		}
	}
	if cause, err := releaseVerdictAllows("inst", release.Verdict{Proof: "p"}, true); err != nil || cause != "" {
		t.Fatalf("a passed verdict with --unchecked gave %q, %v; want checked", cause, err)
	}
}

func TestWriteReleaseLogPrintsAnUncheckedReleaseWithItsCause(t *testing.T) {
	var b bytes.Buffer
	writeReleaseLog(&b, []release.Removal{{
		Instance:  "inst",
		RemovedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Released: []release.Release{{
			Item:       release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"},
			Commit:     strings.Repeat("a", 40),
			Proof:      "https://github.com/o/app/pull/7",
			Cause:      release.CauseNotFound,
			ReleasedBy: release.Attribution{Kind: release.AttributionUnknown},
		}},
	}})
	if !strings.Contains(b.String(), "unchecked (not-found)") {
		t.Fatalf("log line %q doesn't say unchecked (not-found)", b.String())
	}
}

func TestWriteReleaseListSaysWhetherEachReleaseApplies(t *testing.T) {
	var b bytes.Buffer
	writeReleaseList(&b, "inst", release.Set{}, nil)
	if b.String() != "niwa: instance inst holds no release\n" {
		t.Fatalf("empty list = %q", b.String())
	}

	rel := func(name, proof, cause string) release.Release {
		return release.Release{
			Item:    release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: name},
			Commit:  stubItemCommit,
			Proof:   proof,
			Checked: cause == "",
			Cause:   cause,
		}
	}
	set := release.NewSet(
		rel("applying", "https://github.com/o/app/pull/7", ""),
		rel("moved", "https://github.com/o/app/pull/8", ""),
		rel("deleted", "https://github.com/o/app/pull/9", ""),
		// A bare-number proof, recorded unchecked off github.com, prints as
		// stored.
		rel("offsite", "12", release.CauseNotGitHub),
	)
	branches := []removal.BasisBranch{
		{Repo: "tools/app", Name: "applying", Head: stubItemCommit},
		{Repo: "tools/app", Name: "moved", Head: stubHeadCommit},
		{Repo: "tools/app", Name: "offsite", Head: stubItemCommit},
		// The same branch name in another repository is another branch.
		{Repo: "tools/other", Name: "deleted", Head: stubItemCommit},
	}
	b.Reset()
	writeReleaseList(&b, "inst", set, branches)
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	want := []string{
		"tools/app branch applying at " + stubItemCommit + "  https://github.com/o/app/pull/7  checked  applies",
		"tools/app branch moved at " + stubItemCommit + "  https://github.com/o/app/pull/8  checked  doesn't apply",
		"tools/app branch deleted at " + stubItemCommit + "  https://github.com/o/app/pull/9  checked  doesn't apply",
		"tools/app branch offsite at " + stubItemCommit + "  12  unchecked (not-github)  applies",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("list =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// withdrawInstance makes an instance directory with a creation time and
// three releases, and returns the directory, the home and the creation
// time.
func withdrawInstance(t *testing.T) (string, string, time.Time) {
	t.Helper()
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "inst")
	if err := os.MkdirAll(filepath.Join(dir, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".niwa", "instance.json"), []byte(`{"created":"2026-11-01T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := removal.InstanceCreated(dir); err != nil || !got.Equal(created) {
		t.Fatalf("instance creation time = %v, %v", got, err)
	}
	home := t.TempDir()
	for _, name := range []string{"first", "feature", "last"} {
		r := release.Release{
			Item: release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: name}, Commit: stubItemCommit,
			Proof: "https://github.com/o/app/pull/7", Checked: true,
			ReleasedBy: release.Attribution{Kind: release.AttributionPerson}, NiwaVersion: "dev", ReleasedAt: created.Add(time.Hour),
		}
		if err := release.Put(home, "/ws", "inst", created, r); err != nil {
			t.Fatal(err)
		}
	}
	return dir, home, created
}

func TestReleaseWithdrawRemovesOneReleaseUnderTheLockAndAsksNoForge(t *testing.T) {
	prevForge := releaseForge
	t.Cleanup(func() { releaseForge = prevForge })
	releaseForge = func(func() string) release.Forge {
		t.Error("withdraw built a forge")
		return newStubReleaseForge()
	}
	dir, home, created := withdrawInstance(t)
	p := release.FilePath(home, "/ws", "inst")
	item := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"}
	before, _ := os.ReadFile(p)

	lock := &fakeInstanceLock{}
	acquired := 0
	lock.onAcquire = func(string) {
		// Nothing is written before the lock is held.
		acquired++
		if now, _ := os.ReadFile(p); acquired == 1 && !bytes.Equal(now, before) {
			t.Error("the release file changed before the lock was taken")
		}
	}
	installFakeInstanceLock(t, lock)
	if err := releaseWithdraw(home, "/ws", dir, item); err != nil {
		t.Fatal(err)
	}
	if lock.attempts[filepath.Clean(dir)] != 1 || lock.releases != 1 {
		t.Fatalf("lock attempts %v, releases %d; want the instance's lock taken and released once", lock.attempts, lock.releases)
	}
	s := release.Load(home, "/ws", "inst", created)
	if s.Len() != 2 {
		t.Fatalf("after withdraw the instance holds %+v", s.All())
	}
	if _, ok := s.Applies("tools/app", item, stubItemCommit); ok {
		t.Fatal("the withdrawn release still applies")
	}

	// A second withdraw of the same item is refused and writes nothing.
	mid, _ := os.ReadFile(p)
	err := releaseWithdraw(home, "/ws", dir, item)
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != releaseItemUnknown {
		t.Fatalf("a second withdraw = %v; want %s", err, releaseItemUnknown)
	}
	if !strings.Contains(err.Error(), "cannot withdraw a release of") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("refusal = %q", err.Error())
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(after, mid) {
		t.Fatal("a refused withdraw rewrote the release file")
	}

	// A held lock refuses before anything is read or written.
	held := &fakeInstanceLock{errFor: func(string) error { return workspace.ErrLockHeld }}
	installFakeInstanceLock(t, held)
	other := release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "first"}
	if err := releaseWithdraw(home, "/ws", dir, other); !errors.Is(err, workspace.ErrLockHeld) {
		t.Fatalf("withdraw under a held lock = %v", err)
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(after, mid) {
		t.Fatal("a withdraw that couldn't take the lock rewrote the release file")
	}
}

func TestReleaseWithdrawRefusesAFileNotNiwasOwn(t *testing.T) {
	dir, home, _ := withdrawInstance(t)
	installFakeInstanceLock(t, &fakeInstanceLock{})
	p := release.FilePath(home, "/ws", "inst")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(p)
	err := releaseWithdraw(home, "/ws", dir, release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"})
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != releaseItemUnknown {
		t.Fatalf("withdraw against a 0644 file = %v; want %s", err, releaseItemUnknown)
	}
	after, _ := os.ReadFile(p)
	info, _ := os.Stat(p)
	if !bytes.Equal(after, before) || info.Mode().Perm() != 0o644 {
		t.Fatal("withdraw rewrote a file that isn't niwa's own")
	}
	var b bytes.Buffer
	writeReleaseList(&b, "inst", release.Load(home, "/ws", "inst", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)), nil)
	if !strings.Contains(b.String(), "holds no release") {
		t.Fatalf("a file not niwa's own listed as %q", b.String())
	}
}
