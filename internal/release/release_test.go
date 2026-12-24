package release

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	commitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	commitB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	commitC = "cccccccccccccccccccccccccccccccccccccccc"
)

func sample(name string) Release {
	return Release{
		Item:        Item{Repo: "tools/app", Kind: KindBranch, Name: name},
		Commit:      commitA,
		Proof:       "https://github.com/o/app/pull/7",
		Checked:     true,
		ReleasedBy:  Attribution{Kind: AttributionUnknown},
		NiwaVersion: "dev",
		ReleasedAt:  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestSetAppliesOnlyToTheSameItemAtTheSameCommit(t *testing.T) {
	r := sample("feature")
	s := NewSet(r)
	if _, ok := s.Applies("tools/app", r.Item, commitA); !ok {
		t.Fatal("the release doesn't apply to its own item and commit")
	}
	for _, c := range []struct {
		repo string
		it   Item
		oid  string
	}{
		{"tools/app", r.Item, commitB},
		{"tools/other", Item{Repo: "tools/other", Kind: KindBranch, Name: "feature"}, commitA},
		{"tools/app", Item{Repo: "tools/app", Kind: KindBranch, Name: "other"}, commitA},
		{"tools/app", Item{Repo: "tools/app", Kind: KindDetached, Name: "feature"}, commitA},
	} {
		if _, ok := s.Applies(c.repo, c.it, c.oid); ok {
			t.Errorf("the release applies to %+v at %s", c.it, c.oid)
		}
	}
}

func TestPutAndLoadRoundTripBoundToTheInstance(t *testing.T) {
	home, root := t.TempDir(), "/ws"
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if err := Put(home, root, "inst", created, sample("feature")); err != nil {
		t.Fatal(err)
	}
	if err := Put(home, root, "inst", created, sample("other")); err != nil {
		t.Fatal(err)
	}
	// Replacing an item's release keeps one entry for it.
	again := sample("feature")
	again.Commit = commitB
	if err := Put(home, root, "inst", created, again); err != nil {
		t.Fatal(err)
	}
	s := Load(home, root, "inst", created)
	if s.Len() != 2 {
		t.Fatalf("Load holds %d releases, want 2: %+v", s.Len(), s.All())
	}
	if _, ok := s.Applies("tools/app", again.Item, commitB); !ok {
		t.Fatal("the replaced release isn't at its new commit")
	}
	info, err := os.Stat(FilePath(home, root, "inst"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("release file mode = %v, %v; want 0600", info.Mode(), err)
	}

	// Another instance of the same name, created later, holds nothing.
	if Load(home, root, "inst", created.Add(time.Second)).Len() != 0 {
		t.Fatal("a release outlived its instance's creation time")
	}
	if err := Remove(home, root, "inst"); err != nil {
		t.Fatal(err)
	}
	if Load(home, root, "inst", created).Len() != 0 {
		t.Fatal("a removed release file still releases")
	}
	if err := Remove(home, root, "inst"); err != nil {
		t.Fatalf("removing a missing file: %v", err)
	}
}

func TestLoadRefusesFilesNotNiwasOwn(t *testing.T) {
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	setup := func(t *testing.T) (string, string) {
		home := t.TempDir()
		if err := Put(home, "/ws", "inst", created, sample("feature")); err != nil {
			t.Fatal(err)
		}
		return home, FilePath(home, "/ws", "inst")
	}
	t.Run("wider mode", func(t *testing.T) {
		home, p := setup(t)
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
		if Load(home, "/ws", "inst", created).Len() != 0 {
			t.Fatal("a 0644 file was read")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		home, p := setup(t)
		real := filepath.Join(t.TempDir(), "real.json")
		data, _ := os.ReadFile(p)
		if err := os.WriteFile(real, data, 0o600); err != nil {
			t.Fatal(err)
		}
		os.Remove(p)
		if err := os.Symlink(real, p); err != nil {
			t.Fatal(err)
		}
		if Load(home, "/ws", "inst", created).Len() != 0 {
			t.Fatal("a symlinked file was read")
		}
	})
	t.Run("unknown field", func(t *testing.T) {
		home, p := setup(t)
		data, _ := os.ReadFile(p)
		data = []byte(strings.Replace(string(data), `"schema"`, `"extra": 1, "schema"`, 1))
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if Load(home, "/ws", "inst", created).Len() != 0 {
			t.Fatal("a file with an unknown field was read")
		}
	})
	t.Run("bad entry voids only itself", func(t *testing.T) {
		home, p := setup(t)
		var f map[string]any
		data, _ := os.ReadFile(p)
		if err := json.Unmarshal(data, &f); err != nil {
			t.Fatal(err)
		}
		bad := map[string]any{"repo": "../x", "kind": "branch", "name": "b", "commit": commitA}
		f["releases"] = append(f["releases"].([]any), bad)
		data, _ = json.Marshal(f)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if n := Load(home, "/ws", "inst", created).Len(); n != 1 {
			t.Fatalf("Load holds %d releases, want the one good entry", n)
		}
	})
}

func TestRemovalsListNewestFirstAndPruneOnlyOldRecords(t *testing.T) {
	home, root := t.TempDir(), "/ws"
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{now.Add(-31 * 24 * time.Hour), now.Add(-2 * time.Hour), now.Add(-time.Hour)} {
		name := "inst"
		if i == 1 {
			name = "other"
		}
		if _, err := WriteRemoval(home, root, Removal{Instance: name, Created: now.Add(-48 * time.Hour), RemovedAt: at, Released: []Release{sample("feature")}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := WriteRemoval(home, root, Removal{Instance: "inst", RemovedAt: now}); err == nil {
		t.Fatal("a removal record with no released item was written")
	}
	recs, err := Removals(home, root, now, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].Instance != "inst" || recs[1].Instance != "other" {
		t.Fatalf("Removals = %+v, want inst then other", recs)
	}
	if len(recs[0].Released) != 1 || recs[0].Released[0].Item.Name != "feature" {
		t.Fatalf("the record's released items = %+v", recs[0].Released)
	}
	only, err := Removals(home, root, now, "other")
	if err != nil || len(only) != 1 {
		t.Fatalf("Removals(other) = %+v, %v", only, err)
	}
}

func TestDropRemovalTakesBackTheRecordItWrote(t *testing.T) {
	home, root := t.TempDir(), "/ws"
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	kept, err := WriteRemoval(home, root, Removal{Instance: "other", RemovedAt: now.Add(-time.Hour), Released: []Release{sample("feature")}})
	if err != nil {
		t.Fatal(err)
	}
	name, err := WriteRemoval(home, root, Removal{Instance: "inst", RemovedAt: now, Released: []Release{sample("feature")}})
	if err != nil {
		t.Fatal(err)
	}
	if name == kept {
		t.Fatal("two records share a name")
	}
	if err := DropRemoval(home, root, name); err != nil {
		t.Fatal(err)
	}
	recs, err := Removals(home, root, now, "")
	if err != nil || len(recs) != 1 || recs[0].Instance != "other" {
		t.Fatalf("Removals after the drop = %+v, %v; want only the other record", recs, err)
	}
	if err := DropRemoval(home, root, name); err != nil {
		t.Errorf("dropping a record already gone: %v", err)
	}
	for _, bad := range []string{"", "../x.json", "sub/x.json", ".hidden.json", "x.txt"} {
		if err := DropRemoval(home, root, bad); err == nil {
			t.Errorf("DropRemoval(%q) wasn't refused", bad)
		}
	}
}

func TestRemovalsNeverPruneAnUnreadableRecord(t *testing.T) {
	home, root := t.TempDir(), "/ws"
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if _, err := WriteRemoval(home, root, Removal{Instance: "inst", RemovedAt: now.Add(-40 * 24 * time.Hour), Released: []Release{sample("feature")}}); err != nil {
		t.Fatal(err)
	}
	entries, _ := filepath.Glob(filepath.Join(home, ".niwa", "*", "removals", "*.json"))
	if len(entries) != 1 {
		t.Fatalf("found %d records", len(entries))
	}
	if err := os.Chmod(entries[0], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Removals(home, root, now, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(entries[0]); err != nil {
		t.Fatalf("an unreadable record was pruned: %v", err)
	}
}

func TestParseProof(t *testing.T) {
	cases := []struct {
		raw    string
		github bool
		url    string
		err    bool
	}{
		{"7", true, "https://github.com/o/app/pull/7", false},
		{"https://github.com/o/app/pull/7", true, "https://github.com/o/app/pull/7", false},
		{"https://github.com/o/app/pull/7/", true, "https://github.com/o/app/pull/7", false},
		{"https://gitlab.com/o/app/-/merge_requests/7", false, "https://gitlab.com/o/app/-/merge_requests/7", false},
		{"http://github.com/o/app/pull/7", false, "", true},
		{"https://github.com/o/app/issues/7", false, "", true},
		{"https://user@github.com/o/app/pull/7", false, "", true},
		{"https://github.com/o/app/pull/7?x=1", false, "", true},
		{"https://github.com/o/../pull/7", false, "", true},
		{"0", false, "", true},
		{"-1", false, "", true},
		{"pr7", false, "", true},
	}
	for _, c := range cases {
		p, err := ParseProof(c.raw, "o", "app")
		if (err != nil) != c.err {
			t.Errorf("ParseProof(%q) error = %v, want error %v", c.raw, err, c.err)
			continue
		}
		if err == nil && (p.GitHub != c.github || p.URL != c.url) {
			t.Errorf("ParseProof(%q) = %+v", c.raw, p)
		}
	}
}

// fakeForge answers from fixed values and logs its calls.
type fakeForge struct {
	repo    RepoInfo
	repoErr error
	pull    PullInfo
	pullErr error
	compare map[string]string
	cmpErr  error
	// cmpErrs answers one compare, keyed base...head, with an error.
	cmpErrs map[string]error
	// stall makes the pull request read wait for its context to end.
	stall bool
	calls []string
}

func (f *fakeForge) Repo(_ context.Context, owner, repo string) (RepoInfo, error) {
	f.calls = append(f.calls, "repo")
	return f.repo, f.repoErr
}

func (f *fakeForge) Pull(ctx context.Context, owner, repo string, n int) (PullInfo, error) {
	f.calls = append(f.calls, "pull")
	if f.stall {
		<-ctx.Done()
		return PullInfo{}, ctx.Err()
	}
	return f.pull, f.pullErr
}

func (f *fakeForge) Compare(_ context.Context, owner, repo, base, head string) (string, error) {
	f.calls = append(f.calls, "compare "+base[:1]+"..."+head[:1])
	if f.cmpErr != nil {
		return "", f.cmpErr
	}
	if err := f.cmpErrs[base+"..."+head]; err != nil {
		return "", err
	}
	return f.compare[base+"..."+head], nil
}

func mergedForge() *fakeForge {
	return &fakeForge{
		pull: PullInfo{Merged: true, BaseRef: "main", BaseSHA: commitC, BaseRepo: "o/app", BaseDefault: "main", HeadSHA: commitB},
		compare: map[string]string{
			commitA + "..." + commitB: "ahead",
			commitC + "..." + commitA: "ahead",
		},
	}
}

func TestVerifyPassesAMergedPullRequestHoldingTheCommit(t *testing.T) {
	f := mergedForge()
	v, err := Verify(context.Background(), f, "https://github.com/o/app", "7", commitA)
	if err != nil || !v.Passed() {
		t.Fatalf("Verify = %+v, %v; want passed", v, err)
	}
	if strings.Join(f.calls, ",") != "pull,compare a...b,compare c...a" {
		t.Fatalf("calls = %v", f.calls)
	}
	if v.Proof != "https://github.com/o/app/pull/7" {
		t.Fatalf("Proof = %q", v.Proof)
	}
}

func TestVerifyContradictions(t *testing.T) {
	cases := map[string]func(f *fakeForge){
		ReasonNotMerged: func(f *fakeForge) { f.pull.Merged = false },
		ReasonWrongBase: func(f *fakeForge) { f.pull.BaseRef = "release" },
		ReasonOtherRepository: func(f *fakeForge) {
			f.pull.BaseRepo = "x/app"
			f.repo = RepoInfo{DefaultBranch: "main"}
		},
		ReasonCommitNotInPR + " not ancestor": func(f *fakeForge) { f.compare[commitA+"..."+commitB] = "diverged" },
		ReasonCommitNotInPR + " in base":      func(f *fakeForge) { f.compare[commitC+"..."+commitA] = "behind" },
		ReasonCommitNotInPR + " unknown":      func(f *fakeForge) { f.cmpErr = &StatusError{Code: 422} },
	}
	for name, mutate := range cases {
		f := mergedForge()
		mutate(f)
		v, err := Verify(context.Background(), f, "https://github.com/o/app", "7", commitA)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := strings.SplitN(name, " ", 2)[0]
		if v.Contradiction != want {
			t.Errorf("%s: verdict %+v, want contradiction %s", name, v, want)
		}
	}
}

func TestVerifyForkParentIsTheClonesRepository(t *testing.T) {
	f := mergedForge()
	f.pull.BaseRepo = "up/app"
	f.repo = RepoInfo{DefaultBranch: "main", Fork: true, Parent: "up/app"}
	v, err := Verify(context.Background(), f, "https://github.com/o/app", "https://github.com/up/app/pull/7", commitA)
	if err != nil || !v.Passed() {
		t.Fatalf("Verify = %+v, %v; want passed through the fork parent", v, err)
	}
}

func TestVerifyCauses(t *testing.T) {
	cases := []struct {
		clone, proof string
		pullErr      error
		want         string
	}{
		{"https://gitlab.com/o/app", "7", nil, CauseNotGitHub},
		{"https://github.com/o/app", "https://gitlab.com/o/app/-/merge_requests/7", nil, CauseNotGitHub},
		{"https://github.com/o/app", "7", &StatusError{Code: 403}, CauseAccessDenied},
		{"https://github.com/o/app", "7", &StatusError{Code: 404}, CauseNotFound},
		{"https://github.com/o/app", "7", errors.New("timeout"), CauseForgeError},
	}
	for _, c := range cases {
		f := mergedForge()
		f.pullErr = c.pullErr
		v, err := Verify(context.Background(), f, c.clone, c.proof, commitA)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if v.Cause != c.want || v.Passed() {
			t.Errorf("%+v: verdict %+v, want cause %s", c, v, c.want)
		}
	}
	if _, err := Verify(context.Background(), mergedForge(), "https://github.com/o/app", "not a proof", commitA); !errors.Is(err, ErrProofInvalid) {
		t.Fatalf("an invalid proof gave %v", err)
	}
}

// TestVerifyCausesForEachForgeAnswer pins the cause each way the forge can
// fail to answer: a proof or clone off github.com makes no call, 401 and 403
// are access-denied, a 404 on the pull request or repository read is
// not-found, and any other status, a network error or a call past the time
// bound is forge-error. None of them is a contradiction.
func TestVerifyCausesForEachForgeAnswer(t *testing.T) {
	prev := CallTimeout
	t.Cleanup(func() { CallTimeout = prev })
	CallTimeout = 20 * time.Millisecond

	viaRepo := func(err error) func(f *fakeForge) {
		return func(f *fakeForge) { f.pull.BaseRepo = "up/app"; f.repoErr = err }
	}
	cases := []struct {
		name         string
		clone, proof string
		mutate       func(f *fakeForge)
		want         string
		noCalls      bool
	}{
		{"clone off github.com", "https://gitlab.com/o/app", "7", nil, CauseNotGitHub, true},
		{"clone off github.com, github proof", "https://gitlab.com/o/app", "https://github.com/o/app/pull/7", nil, CauseNotGitHub, true},
		{"proof off github.com", "https://github.com/o/app", "https://gitlab.example/o/r/-/merge_requests/4", nil, CauseNotGitHub, true},
		{"pull 401", "https://github.com/o/app", "7", func(f *fakeForge) { f.pullErr = &StatusError{Code: 401} }, CauseAccessDenied, false},
		{"pull 403", "https://github.com/o/app", "7", func(f *fakeForge) { f.pullErr = &StatusError{Code: 403} }, CauseAccessDenied, false},
		{"pull 404", "https://github.com/o/app", "7", func(f *fakeForge) { f.pullErr = &StatusError{Code: 404} }, CauseNotFound, false},
		{"pull 500", "https://github.com/o/app", "7", func(f *fakeForge) { f.pullErr = &StatusError{Code: 500} }, CauseForgeError, false},
		{"pull 422", "https://github.com/o/app", "7", func(f *fakeForge) { f.pullErr = &StatusError{Code: 422} }, CauseForgeError, false},
		{"pull network error", "https://github.com/o/app", "7", func(f *fakeForge) { f.pullErr = errors.New("dial tcp: connection refused") }, CauseForgeError, false},
		{"repo 401", "https://github.com/o/app", "7", viaRepo(&StatusError{Code: 401}), CauseAccessDenied, false},
		{"repo 404", "https://github.com/o/app", "7", viaRepo(&StatusError{Code: 404}), CauseNotFound, false},
		{"repo 503", "https://github.com/o/app", "7", viaRepo(&StatusError{Code: 503}), CauseForgeError, false},
		{"compare 401", "https://github.com/o/app", "7", func(f *fakeForge) { f.cmpErr = &StatusError{Code: 401} }, CauseAccessDenied, false},
		{"compare 500", "https://github.com/o/app", "7", func(f *fakeForge) { f.cmpErr = &StatusError{Code: 500} }, CauseForgeError, false},
		{"pull past the time bound", "https://github.com/o/app", "7", func(f *fakeForge) { f.stall = true }, CauseForgeError, false},
	}
	for _, c := range cases {
		f := mergedForge()
		if c.mutate != nil {
			c.mutate(f)
		}
		v, err := Verify(context.Background(), f, c.clone, c.proof, commitA)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if v.Cause != c.want || v.Contradiction != "" {
			t.Errorf("%s: verdict %+v, want cause %s and no contradiction", c.name, v, c.want)
		}
		if c.noCalls && len(f.calls) != 0 {
			t.Errorf("%s: the forge was called: %v", c.name, f.calls)
		}
	}
}

// TestVerifyContradictionsNameThePullRequest pins the cases the refusal's
// word rests on beyond TestVerifyContradictions: a compare the forge answers
// 404 as well as 422, on either compare call, and an identical base. Each
// contradiction's Detail names the pull request, and a contradiction is
// never also a cause.
func TestVerifyContradictionsNameThePullRequest(t *testing.T) {
	cases := map[string]func(f *fakeForge){
		"not merged":         func(f *fakeForge) { f.pull.Merged = false },
		"wrong base":         func(f *fakeForge) { f.pull.BaseRef = "release" },
		"other repository":   func(f *fakeForge) { f.pull.BaseRepo = "x/app"; f.repo = RepoInfo{DefaultBranch: "main"} },
		"head compare 404":   func(f *fakeForge) { f.cmpErrs = map[string]error{commitA + "..." + commitB: &StatusError{Code: 404}} },
		"head compare 422":   func(f *fakeForge) { f.cmpErrs = map[string]error{commitA + "..." + commitB: &StatusError{Code: 422}} },
		"base compare 404":   func(f *fakeForge) { f.cmpErrs = map[string]error{commitC + "..." + commitA: &StatusError{Code: 404}} },
		"base compare 422":   func(f *fakeForge) { f.cmpErrs = map[string]error{commitC + "..." + commitA: &StatusError{Code: 422}} },
		"base is the commit": func(f *fakeForge) { f.compare[commitC+"..."+commitA] = "identical" },
		"head behind commit": func(f *fakeForge) { f.compare[commitA+"..."+commitB] = "behind" },
	}
	want := map[string]string{
		"not merged": ReasonNotMerged, "wrong base": ReasonWrongBase, "other repository": ReasonOtherRepository,
	}
	for name, mutate := range cases {
		f := mergedForge()
		mutate(f)
		v, err := Verify(context.Background(), f, "https://github.com/o/app", "7", commitA)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		w, ok := want[name]
		if !ok {
			w = ReasonCommitNotInPR
		}
		if v.Contradiction != w || v.Cause != "" {
			t.Errorf("%s: verdict %+v, want contradiction %s and no cause", name, v, w)
		}
		if !strings.Contains(v.Detail, "https://github.com/o/app/pull/7") {
			t.Errorf("%s: detail %q doesn't name the pull request", name, v.Detail)
		}
	}

	// A compare that fails another way is a cause, not a contradiction.
	f := mergedForge()
	f.cmpErrs = map[string]error{commitA + "..." + commitB: &StatusError{Code: 500}}
	v, err := Verify(context.Background(), f, "https://github.com/o/app", "7", commitA)
	if err != nil || v.Contradiction != "" || v.Cause != CauseForgeError {
		t.Fatalf("a compare answered 500 gave %+v, %v; want cause %s", v, err, CauseForgeError)
	}
}

// releaseEntries returns the stored bytes of each entry in the instance's
// release file.
func releaseEntries(t *testing.T, p string) []json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Releases []json.RawMessage `json:"releases"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f.Releases
}

func TestWithdrawDropsOneReleaseAndKeepsTheOthersAsStored(t *testing.T) {
	home, root := t.TempDir(), "/ws"
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"first", "feature", "last"} {
		if err := Put(home, root, "inst", created, sample(name)); err != nil {
			t.Fatal(err)
		}
	}
	p := FilePath(home, root, "inst")
	before := releaseEntries(t, p)

	found, err := Withdraw(home, root, "inst", created, sample("feature").Item)
	if err != nil || !found {
		t.Fatalf("Withdraw = %v, %v; want true", found, err)
	}
	after := releaseEntries(t, p)
	if len(after) != 2 || string(after[0]) != string(before[0]) || string(after[1]) != string(before[2]) {
		t.Fatalf("the other releases changed:\nbefore %s\nafter %s", before, after)
	}
	s := Load(home, root, "inst", created)
	if _, ok := s.Applies("tools/app", sample("feature").Item, commitA); ok || s.Len() != 2 {
		t.Fatalf("after Withdraw the set is %+v", s.All())
	}
	if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("rewritten file mode = %v, %v; want 0600", info, err)
	}

	// A second withdraw of the same item finds nothing and writes nothing.
	data, _ := os.ReadFile(p)
	found, err = Withdraw(home, root, "inst", created, sample("feature").Item)
	if err != nil || found {
		t.Fatalf("a second Withdraw = %v, %v; want false", found, err)
	}
	if again, _ := os.ReadFile(p); string(again) != string(data) {
		t.Fatal("a Withdraw that found nothing rewrote the file")
	}

	// The last release going removes the file.
	for _, name := range []string{"first", "last"} {
		if found, err := Withdraw(home, root, "inst", created, sample(name).Item); err != nil || !found {
			t.Fatalf("Withdraw %s = %v, %v", name, found, err)
		}
	}
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatalf("the release file is still there after its last release went: %v", err)
	}
	if found, err := Withdraw(home, root, "inst", created, sample("first").Item); err != nil || found {
		t.Fatalf("Withdraw with no file = %v, %v; want false", found, err)
	}
}

func TestWithdrawLeavesAFileNotNiwasOwnUntouched(t *testing.T) {
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		created time.Time
		spoil   func(t *testing.T, p string)
	}{
		{"wider mode", created, func(t *testing.T, p string) {
			if err := os.Chmod(p, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"unknown field", created, func(t *testing.T, p string) {
			data, _ := os.ReadFile(p)
			data = []byte(strings.Replace(string(data), `"schema"`, `"extra": 1, "schema"`, 1))
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"an earlier instance of the same name", created.Add(time.Hour), func(*testing.T, string) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := Put(home, "/ws", "inst", created, sample("feature")); err != nil {
				t.Fatal(err)
			}
			p := FilePath(home, "/ws", "inst")
			tc.spoil(t, p)
			before, _ := os.ReadFile(p)
			infoBefore, _ := os.Stat(p)
			found, err := Withdraw(home, "/ws", "inst", tc.created, sample("feature").Item)
			if err != nil || found {
				t.Fatalf("Withdraw = %v, %v; want false", found, err)
			}
			after, err := os.ReadFile(p)
			infoAfter, _ := os.Stat(p)
			if err != nil || string(after) != string(before) || infoAfter.Mode() != infoBefore.Mode() {
				t.Fatalf("a file not niwa's own was changed: %v", err)
			}
		})
	}
}

// A record may list commits let go alone, and reads back what it wrote.
func TestRemovalRecordHoldsCommitsLetGo(t *testing.T) {
	home, root := t.TempDir(), "/ws"
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	want := LetGo{Repo: "tools/app", Commit: strings.Repeat("a", 40), Subject: "work", Reason: "a person discarded it"}
	if _, err := WriteRemoval(home, root, Removal{Instance: "inst", RemovedAt: now, LetGo: []LetGo{want}}); err != nil {
		t.Fatalf("a record of commits let go alone: %v", err)
	}
	recs, err := Removals(home, root, now, "")
	if err != nil || len(recs) != 1 || len(recs[0].LetGo) != 1 || recs[0].LetGo[0] != want {
		t.Fatalf("records %+v, %v; want one with %+v", recs, err, want)
	}
}

// A record may list waived items alone, and reads back what it wrote.
func TestRemovalRecordHoldsWaivedItems(t *testing.T) {
	home, root := t.TempDir(), "/ws"
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	want := []Waived{
		{Check: "repository", Evidence: "app: local tags: tag v1", Paths: []string{"app"}},
		{Check: "outside", Evidence: "files outside every repository: notes.txt"},
	}
	if _, err := WriteRemoval(home, root, Removal{Instance: "inst", RemovedAt: now, Waived: want}); err != nil {
		t.Fatalf("a record of waived items alone: %v", err)
	}
	recs, err := Removals(home, root, now, "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("records %+v, %v; want one", recs, err)
	}
	got := recs[0].Waived
	if len(got) != 2 || got[0].Check != "repository" || got[0].Paths[0] != "app" || got[1].Evidence != want[1].Evidence || len(got[1].Paths) != 0 {
		t.Errorf("waived = %+v, want %+v", got, want)
	}
}
