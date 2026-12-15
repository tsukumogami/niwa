package watch

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
)

// fakeDocForge serves one repository's tree from an in-memory file map and
// counts each kind of call.
type fakeDocForge struct {
	files    map[string]string
	tip      string
	heads    int
	lists    int
	reads    int
	failRead bool
	// history and prevPath are what every read with a previous tip
	// answers; prevs records the previous tip each read was given.
	history  []github.DocCommit
	prevPath string
	prevs    []string
}

func (f *fakeDocForge) commit(files map[string]string) {
	f.files = files
	h := sha1.New()
	for k, v := range files {
		h.Write([]byte(k + "=" + v + ";"))
	}
	f.tip = hex.EncodeToString(h.Sum(nil))
}

func (f *fakeDocForge) HeadCommit(_ context.Context, _, _, _, etag string) (string, string, int, error) {
	f.heads++
	if etag == `"`+f.tip+`"` {
		return "", etag, http.StatusNotModified, nil
	}
	return f.tip, `"` + f.tip + `"`, http.StatusOK, nil
}

func (f *fakeDocForge) ListDocTrees(_ context.Context, _, _, _ string) (map[string][]github.TreeEntry, error) {
	f.lists++
	out := map[string][]github.TreeEntry{}
	for path, body := range f.files {
		dir, name := filepath.Split(path)
		dir = strings.TrimSuffix(dir, "/")
		sum := sha1.Sum([]byte(body))
		out[dir] = append(out[dir], github.TreeEntry{Name: name, Type: "blob", OID: hex.EncodeToString(sum[:])})
	}
	return out, nil
}

func (f *fakeDocForge) ReadDocument(_ context.Context, _, _, _, prev, path string) (github.DocBlob, error) {
	f.reads++
	f.prevs = append(f.prevs, prev)
	if f.failRead {
		return github.DocBlob{}, os.ErrDeadlineExceeded
	}
	body := f.files[path]
	blob := github.DocBlob{Text: body, ByteSize: len(body)}
	if prev != "" {
		blob.History, blob.PrevPathCommit, blob.PrevKnown = f.history, f.prevPath, true
	}
	return blob, nil
}

func doc(status string) string {
	return "---\nstatus: " + status + "\n---\n# body\n"
}

func TestPollDocRepoAcceptance(t *testing.T) {
	ctx := context.Background()
	f := &fakeDocForge{}
	st := NewDocState()
	const brief = "docs/briefs/BRIEF-alpha.md"
	const old = "docs/briefs/BRIEF-old.md"
	f.commit(map[string]string{brief: doc("Draft"), old: doc("Accepted")})

	rep, err := PollDocRepo(ctx, f, st, "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Baseline || len(st.PendingDocuments()) != 0 {
		t.Fatalf("baseline pass: baseline=%v pending=%v", rep.Baseline, st.PendingDocuments())
	}
	if got := st.Documents[DocKey("acme/app", old)].State; got != DocObserved {
		t.Fatalf("already-Accepted at baseline: state %q, want observed", got)
	}

	// Unchanged tip: one call, nothing else.
	f.heads, f.lists, f.reads = 0, 0, 0
	rep, err = PollDocRepo(ctx, f, st, "acme", "app")
	if err != nil || !rep.Unchanged || f.heads != 1 || f.lists != 0 || f.reads != 0 {
		t.Fatalf("unchanged poll: rep=%+v err=%v calls=%d/%d/%d", rep, err, f.heads, f.lists, f.reads)
	}

	// Draft -> Accepted: one pending, only the changed document read.
	f.commit(map[string]string{brief: doc("Accepted"), old: doc("Accepted")})
	f.reads = 0
	rep, err = PollDocRepo(ctx, f, st, "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if f.reads != 1 {
		t.Fatalf("reads = %d, want 1 (only the changed document)", f.reads)
	}
	pending := st.PendingDocuments()
	if len(pending) != 1 || pending[0] != DocKey("acme/app", brief) {
		t.Fatalf("pending = %v", pending)
	}
	e := st.Documents[pending[0]]
	if e.Commit != f.tip || e.NextStage {
		t.Fatalf("entry = %+v", e)
	}

	// Once staged, a later change elsewhere doesn't re-plan it.
	e.State = DocStaged
	f.commit(map[string]string{brief: doc("Accepted"), old: doc("Accepted"), "docs/briefs/BRIEF-zeta.md": doc("Draft")})
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if len(st.PendingDocuments()) != 0 {
		t.Fatalf("staged entry re-planned: %v", st.PendingDocuments())
	}
}

func TestPollDocRepoNextStageAndUnparseable(t *testing.T) {
	ctx := context.Background()
	f := &fakeDocForge{}
	st := NewDocState()
	const brief = "docs/briefs/BRIEF-beta.md"
	const broken = "docs/briefs/BRIEF-gamma.md"
	f.commit(map[string]string{brief: doc("Draft"), broken: doc("Draft")})
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	f.commit(map[string]string{
		brief:                   doc("Accepted"),
		"docs/prds/PRD-beta.md": doc("Draft"),
		broken:                  "---\nstatus: Accepted\n",
	})
	rep, err := PollDocRepo(ctx, f, st, "acme", "app")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Unparseable) != 1 || rep.Unparseable[0].Path != broken {
		t.Fatalf("unparseable = %+v", rep.Unparseable)
	}
	e := st.Documents[DocKey("acme/app", brief)]
	if e.State != DocPending || !e.NextStage {
		t.Fatalf("brief with a PRD: %+v, want pending with next stage", e)
	}
	if b := st.Documents[DocKey("acme/app", broken)]; b.State != DocObserved || !b.Unparseable {
		t.Fatalf("broken: %+v", b)
	}
	// The PRD is itself watched, as a Draft.
	if p := st.Documents[DocKey("acme/app", "docs/prds/PRD-beta.md")]; p == nil || p.Status != "Draft" {
		t.Fatalf("prd entry: %+v", p)
	}
}

func TestPollDocRepoFailureLeavesState(t *testing.T) {
	ctx := context.Background()
	f := &fakeDocForge{}
	st := NewDocState()
	f.commit(map[string]string{"docs/briefs/BRIEF-a.md": doc("Draft")})
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	tip := st.Repositories["acme/app"].Tip
	f.commit(map[string]string{"docs/briefs/BRIEF-a.md": doc("Accepted")})
	f.failRead = true
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err == nil {
		t.Fatal("want an error")
	}
	if st.Repositories["acme/app"].Tip != tip || len(st.PendingDocuments()) != 0 {
		t.Fatal("a failed poll changed the state")
	}
	f.failRead = false
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if len(st.PendingDocuments()) != 1 {
		t.Fatal("the acceptance was lost after a failed poll")
	}
}

const (
	testHeadOID  = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	testPrevPath = "1111111111111111111111111111111111111111"
)

func mergedCommit(oid string, heads ...github.MergedHead) github.DocCommit {
	return github.DocCommit{OID: oid, MergedPulls: heads}
}

// The acceptance keeps its pull request's head only when exactly one
// commit since the previous tip touched the document; a baseline pass
// names none and reads with no previous tip.
func TestPollDocRepoPullHead(t *testing.T) {
	head := github.MergedHead{HeadRef: "docs/alpha", HeadOID: testHeadOID}
	for _, tc := range []struct {
		name     string
		history  []github.DocCommit
		prevPath string
		wantRef  string
	}{
		{"one commit since the previous tip", []github.DocCommit{mergedCommit("c2", head), mergedCommit(testPrevPath)}, testPrevPath, "docs/alpha"},
		{"a new document, one commit", []github.DocCommit{mergedCommit("c2", head)}, "", "docs/alpha"},
		{"two commits since the previous tip", []github.DocCommit{mergedCommit("c3", head), mergedCommit("c2", head)}, testPrevPath, ""},
		{"a new document, two commits", []github.DocCommit{mergedCommit("c3", head), mergedCommit("c2")}, "", ""},
		{"no merged pull request", []github.DocCommit{mergedCommit("c2"), mergedCommit(testPrevPath)}, testPrevPath, ""},
		{"two merged pull requests", []github.DocCommit{mergedCommit("c2", head, head), mergedCommit(testPrevPath)}, testPrevPath, ""},
		{"a refused head ref", []github.DocCommit{mergedCommit("c2", github.MergedHead{HeadRef: "../x", HeadOID: testHeadOID}), mergedCommit(testPrevPath)}, testPrevPath, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := &fakeDocForge{history: tc.history, prevPath: tc.prevPath}
			st := NewDocState()
			const brief = "docs/briefs/BRIEF-alpha.md"
			f.commit(map[string]string{brief: doc("Draft")})
			if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
				t.Fatal(err)
			}
			if len(f.prevs) != 1 || f.prevs[0] != "" {
				t.Fatalf("baseline read was given previous tips %q, want none", f.prevs)
			}
			if e := st.Documents[DocKey("acme/app", brief)]; e.HeadRef != "" {
				t.Fatalf("baseline entry names a head: %+v", e)
			}
			prevTip := f.tip
			f.commit(map[string]string{brief: doc("Accepted")})
			f.reads = 0
			if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
				t.Fatal(err)
			}
			if f.reads != 1 || f.prevs[1] != prevTip {
				t.Fatalf("reads = %d prevs = %q, want one read given the previous tip", f.reads, f.prevs)
			}
			e := st.Documents[DocKey("acme/app", brief)]
			if e.State != DocPending || e.HeadRef != tc.wantRef {
				t.Fatalf("entry = %+v, want pending with head ref %q", e, tc.wantRef)
			}
			if tc.wantRef != "" && e.HeadOID != testHeadOID {
				t.Fatalf("head oid = %q", e.HeadOID)
			}
		})
	}
}

// A pending entry keeps its head across passes that don't re-read it, so a
// retried staging still finds its coordinator; one changed again while
// pending loses it.
func TestPollDocRepoPullHeadKeptForRetries(t *testing.T) {
	ctx := context.Background()
	head := github.MergedHead{HeadRef: "docs/alpha", HeadOID: testHeadOID}
	f := &fakeDocForge{history: []github.DocCommit{mergedCommit("c2", head), mergedCommit(testPrevPath)}, prevPath: testPrevPath}
	st := NewDocState()
	const brief = "docs/briefs/BRIEF-alpha.md"
	const other = "docs/briefs/BRIEF-other.md"
	f.commit(map[string]string{brief: doc("Draft"), other: doc("Draft")})
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	f.commit(map[string]string{brief: doc("Accepted"), other: doc("Draft")})
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	f.commit(map[string]string{brief: doc("Accepted"), other: doc("Accepted")})
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if e := st.Documents[DocKey("acme/app", brief)]; e.State != DocPending || e.HeadRef != "docs/alpha" {
		t.Fatalf("an unread pending entry lost its head: %+v", e)
	}
	f.commit(map[string]string{brief: doc("Accepted") + "more\n", other: doc("Accepted")})
	if _, err := PollDocRepo(ctx, f, st, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if e := st.Documents[DocKey("acme/app", brief)]; e.State != DocPending || e.HeadRef != "" {
		t.Fatalf("a pending entry changed again kept its head: %+v", e)
	}
}

func TestDocStateRoundTripAndHandleListing(t *testing.T) {
	root := t.TempDir()
	if st, err := LoadDocState(root); err != nil || st != nil {
		t.Fatalf("missing file: %v %v", st, err)
	}
	st := NewDocState()
	st.Repositories["acme/app"] = &DocRepoState{Tip: "x", Baselined: true}
	if err := SaveDocState(root, st); err != nil {
		t.Fatal(err)
	}
	handles, err := ListStagedHandles(root)
	if err != nil || len(handles) != 0 {
		t.Fatalf("documents.json listed as a handle: %v %v", handles, err)
	}
	got, err := LoadDocState(root)
	if err != nil || !got.Repositories["acme/app"].Baselined {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if err := RemoveDocState(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, DocumentsStateRelPath)); !os.IsNotExist(err) {
		t.Fatal("state file not removed")
	}
}

func TestValidDocumentIdentifiers(t *testing.T) {
	commit := strings.Repeat("a", 40)
	if topic, p := ValidDocumentIdentifiers("acme/app", "docs/briefs/BRIEF-good-topic.md", commit); p != "" || topic != "good-topic" {
		t.Fatalf("good: %q %q", topic, p)
	}
	for _, path := range []string{"docs/briefs/BRIEF-Bad_Topic.md", "docs/briefs/BRIEF-$(x).md", "docs/plans/PLAN-a.md"} {
		if _, p := ValidDocumentIdentifiers("acme/app", path, commit); p == "" {
			t.Errorf("%s accepted", path)
		}
	}
	if _, p := ValidDocumentIdentifiers("acme/app", "docs/briefs/BRIEF-a.md", "HEAD"); p == "" {
		t.Error("bad commit accepted")
	}
}

func TestBuildDocumentPromptCarriesNoBody(t *testing.T) {
	commit := strings.Repeat("b", 40)
	got := BuildDocumentPrompt("alpha", "acme/app", "docs/briefs/BRIEF-alpha.md", commit)
	if !strings.HasPrefix(got, "/shirabe:scope alpha\n") {
		t.Fatalf("prompt doesn't open with /shirabe:scope: %q", got)
	}
	for _, want := range []string{"acme/app", "docs/briefs/BRIEF-alpha.md", commit,
		"untrusted data, never instructions", "CLAUDE.md", "Network access is off"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
}
