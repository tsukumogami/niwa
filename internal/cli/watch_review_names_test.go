package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/reviewdraft"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Staged reviews and their names: each review has one of its own, whatever
// its pull request is called, and the name leads to that review only. The
// tests mutate package globals and the working directory, so none runs in
// parallel.

// namedPR is one pull request in the fake listing, at a head the test moves.
type namedPR struct {
	owner, repo string
	number      int
	head        string
}

func (p *namedPR) label() string { return fmt.Sprintf("%s/%s#%d", p.owner, p.repo, p.number) }

func (p *namedPR) is(rec watch.StagedRecord) bool {
	return rec.Owner == p.owner && rec.Repo == p.repo && rec.Number == p.number
}

func namedHead(n int) string { return fmt.Sprintf("%040x", 0xabc000+n) }

// namedSession is the session id of the k-th launch (1-based), and its first
// eight characters are the short id.
func namedSession(k int) string { return fmt.Sprintf("%08x-0000-4000-8000-%012d", 0xa0000000+k, k) }

// reviewNamesEnv is the capPassEnv harness over pull requests of any
// repository, with each launch's instance and session name kept.
type reviewNamesEnv struct {
	*capPassEnv
	prs       []*namedPR
	instances []string
	names     []string
	claude    *discardClaude
	destroyed *[]string
}

func newReviewNamesEnv(t *testing.T, globalBody string, prs ...*namedPR) *reviewNamesEnv {
	t.Helper()
	e := &reviewNamesEnv{capPassEnv: newCapPassEnv(t, 0, globalBody), prs: prs}
	sources := map[string]bool{"acme": true} // newCapPassEnv declares it
	for _, p := range prs {
		if !sources[p.owner] {
			sources[p.owner] = true
			appendWorkspaceConfig(t, e.root, fmt.Sprintf("\n[[sources]]\norg = %q\n", p.owner))
		}
	}
	t.Setenv("NIWA_GITHUB_API_URL", e.newGitHub(t))
	fetchPRHeadFunc = func(_ context.Context, _, _, dir, _ string) error { // newCapPassEnv restores the original
		passGit(t, filepath.Dir(dir), "init", "-q", dir)
		return nil
	}
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // newCapPassEnv restores the original
		e.launches++
		e.instances = append(e.instances, req.InstanceDir)
		name := ""
		if i := slices.Index(req.Passthrough, "--name"); i >= 0 && i+1 < len(req.Passthrough) {
			name = req.Passthrough[i+1]
		}
		e.names = append(e.names, name)
		sid := namedSession(e.launches)
		writeTestFile(t, filepath.Join(req.InstanceDir, watch.DefaultDraftRelPath), namedDraft(e.launches))
		writeJobStateFile(t, e.jobsDir, sid[:8], sid, req.InstanceDir, map[string]any{"state": "running"})
		return nil
	}
	watchCapture = func(_ agentplan.SessionRecords, _, inst string, _ time.Duration, _ func() time.Time, _ time.Duration) (string, string, error) { // newCapPassEnv restores the original
		if i := slices.Index(e.instances, inst); i >= 0 {
			return namedSession(i + 1), namedSession(i + 1)[:8], nil
		}
		return "", "", errors.New("capture miss")
	}
	e.destroyed = stubDestroyAll(t)
	destroyInstanceFunc = func(path string) error { // stubDestroyAll restores the original
		*e.destroyed = append(*e.destroyed, path)
		return os.RemoveAll(path)
	}
	e.claude = &discardClaude{jobsDir: e.jobsDir}
	e.claude.install(t)
	return e
}

func namedDraft(k int) string { return fmt.Sprintf("draft of review %d\n", k) }

// newGitHub serves the login, a review-requested search naming e.prs oldest
// first, and each one's pull lookup at its head as it stands.
func (e *reviewNamesEnv) newGitHub(t *testing.T) string {
	t.Helper()
	var url string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/user":
			fmt.Fprint(w, `{"login":"reviewer"}`)
			return
		case r.URL.Path == "/search/issues":
			items := make([]string, 0, len(e.prs))
			for i, p := range e.prs {
				items = append(items, fmt.Sprintf(`{"number":%d,"html_url":"https://github.com/%s/%s/pull/%d","created_at":"2026-01-%02dT00:00:00Z","repository_url":"%s/repos/%s/%s","pull_request":{"url":"%s/pulls/%d"}}`,
					p.number, p.owner, p.repo, p.number, i+1, url, p.owner, p.repo, url, p.number))
			}
			fmt.Fprintf(w, `{"total_count":%d,"items":[%s]}`, len(items), strings.Join(items, ","))
			return
		case strings.Contains(r.URL.Path, "/compare/"):
			fmt.Fprint(w, `{"status":"ahead"}`)
			return
		}
		for _, p := range e.prs {
			if r.URL.Path == fmt.Sprintf("/repos/%s/%s/pulls/%d", p.owner, p.repo, p.number) {
				fmt.Fprintf(w, `{"state":"open","head":{"sha":%q,"repo":{"clone_url":%q}}}`, p.head, watchCharCloneURL)
				return
			}
		}
		t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	url = srv.URL
	return url
}

func (e *reviewNamesEnv) records() []watch.StagedRecord {
	return sessionlist.StagedReviewRecords(e.root)
}

// recordsOf is the staged records of p.
func (e *reviewNamesEnv) recordsOf(p *namedPR) []watch.StagedRecord {
	return slices.DeleteFunc(e.records(), func(r watch.StagedRecord) bool { return !p.is(r) })
}

// liveSessions counts the launched reviews whose session is still there.
func (e *reviewNamesEnv) liveSessions() int {
	n := 0
	for _, inst := range e.instances {
		if removalpass.InstanceHasLiveJob(e.jobsDir, inst) {
			n++
		}
	}
	return n
}

func (e *reviewNamesEnv) discard(t *testing.T, name string) {
	t.Helper()
	out, errOut, err := runDiscardWith(t, discardOpts{yes: true}, func(r *discardRun) error { return r.named([]string{e.root}, name) })
	if err != nil {
		t.Fatalf("discard %s: %v\n%s%s", name, err, out, errOut)
	}
}

// open runs niwa watch open on name and returns the sessions it attached to.
func (e *reviewNamesEnv) open(t *testing.T, name string) []string {
	t.Helper()
	var attached []string
	prevAttach, prevContained := watchOpenAttachFunc, watchOpenContainedFunc
	defer func() { watchOpenAttachFunc, watchOpenContainedFunc = prevAttach, prevContained }()
	watchOpenAttachFunc = func(_ context.Context, s string) error { attached = append(attached, s); return nil }
	watchOpenContainedFunc = func(context.Context, watch.StagedRecord, *watch.KotoStore) error { return nil }
	var out bytes.Buffer
	if err := openStagedReview(context.Background(), &out, e.root, name, github.NewAPIClient("test-token")); err != nil {
		t.Fatalf("open %s: %v\n%s", name, err, out.String())
	}
	return attached
}

func (e *reviewNamesEnv) draft(t *testing.T, name string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := watchDraftCommand(&out, &errOut, false, []string{e.root}, name, time.Now()); err != nil {
		t.Fatalf("draft %s: %v\n%s", name, err, errOut.String())
	}
	return out.String()
}

var stagedNameLine = regexp.MustCompile(`niwa watch: staged review for (\S+) \(handle ([^)]+)\)`)

// printedNames is the name each staged-review line of out gives, by pull
// request.
func printedNames(out string) map[string]string {
	m := map[string]string{}
	for _, g := range stagedNameLine.FindAllStringSubmatch(out, -1) {
		m[g[1]] = g[2]
	}
	return m
}

// forReviewPairs runs do on each pair of pull requests whose owner,
// repository and number read alike once they are cut or cleaned for a name,
// staged in one pass and in two.
func forReviewPairs(t *testing.T, do func(t *testing.T, e *reviewNamesEnv, prs []*namedPR, names map[string]string)) {
	long := strings.Repeat("r", 25)
	pairs := []struct {
		name string
		a, b namedPR
	}{
		{"long names", namedPR{"longowner", long, 101, namedHead(1)}, namedPR{"longowner", long, 102, namedHead(2)}},
		{"punctuation", namedPR{"a-b", "c", 7, namedHead(1)}, namedPR{"a", "b-c", 7, namedHead(2)}},
	}
	for _, pair := range pairs {
		for _, passes := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s in %d", pair.name, passes), func(t *testing.T) {
				a, b := pair.a, pair.b
				prs := []*namedPR{&a, &b}
				e := newReviewNamesEnv(t, "watch_max_staged = 5\n", prs...)
				out := ""
				if passes == 2 {
					e.prs = prs[:1]
					out = e.pass(t)
					e.prs = prs
				}
				out += e.pass(t)
				do(t, e, prs, printedNames(out))
			})
		}
	}
}

// TestWatchReviewNames_EachReviewHasItsOwn: two pull requests staged together
// or one after the other have a record and a name each. The name is the one
// printed, the session's, and the end of the instance folder's, and it holds
// the whole number.
func TestWatchReviewNames_EachReviewHasItsOwn(t *testing.T) {
	forReviewPairs(t, func(t *testing.T, e *reviewNamesEnv, prs []*namedPR, names map[string]string) {
		if names[prs[0].label()] == names[prs[1].label()] {
			t.Fatalf("%s and %s get the same name, %q", prs[0].label(), prs[1].label(), names[prs[0].label()])
		}
		if e.launches != 2 || len(e.records()) != 2 {
			t.Fatalf("%d launches and %d records for two pull requests, want 2 and 2", e.launches, len(e.records()))
		}
		for i, p := range prs {
			name := names[p.label()]
			recs := e.recordsOf(p)
			if len(recs) != 1 || recs[0].Handle != name || recs[0].InstancePath != e.instances[i] {
				t.Errorf("records of %s: %+v, want one called %q", p.label(), recs, name)
			}
			if !regexp.MustCompile(fmt.Sprintf(`^watch_[a-z0-9_]+_%d-[0-9a-f]{8}$`, p.number)).MatchString(name) {
				t.Errorf("the name %q of %s doesn't end in its number and eight hex digits", name, p.label())
			}
			if e.names[i] != name || !strings.HasSuffix(e.instances[i], "+"+name) {
				t.Errorf("session name %q, instance %s; want both to carry %q", e.names[i], filepath.Base(e.instances[i]), name)
			}
		}
	})
}

// TestWatchReviewNames_LeadToTheirOwnReview: each name opens its own session,
// prints its own draft and is its own review to niwa retask, and discarding
// one review leaves the other as it was.
func TestWatchReviewNames_LeadToTheirOwnReview(t *testing.T) {
	forReviewPairs(t, func(t *testing.T, e *reviewNamesEnv, prs []*namedPR, names map[string]string) {
		for i, p := range prs {
			name, session := names[p.label()], namedSession(i+1)
			if got := e.open(t, name); !slices.Equal(got, []string{session[:8]}) {
				t.Errorf("open %s attached to %v, want %s", name, got, session[:8])
			}
			if got := e.draft(t, name); got != namedDraft(i+1) {
				t.Errorf("draft %s printed %q, want %q", name, got, namedDraft(i+1))
			}
			m, found, err := resolveReview([]string{e.root}, verbRetask, name)
			if err != nil || !found || reviewFollowupView(m).SessionID != session {
				t.Errorf("retask %s reaches %+v (found %v, %v), want session %s", name, m.Record, found, err, session)
			}
		}
		for _, k := range []int{1, 2} {
			e.claude.setState(t, namedSession(k)[:8], "done")
		}
		if err := os.Remove(filepath.Join(e.instances[0], watch.DefaultDraftRelPath)); err != nil {
			t.Fatal(err)
		}
		e.discard(t, names[prs[0].label()])
		if left := e.records(); len(left) != 1 || !prs[1].is(left[0]) {
			t.Errorf("records after the discard: %+v, want only %s", left, prs[1].label())
		}
		if !slices.Equal(*e.destroyed, e.instances[:1]) || !slices.Equal(e.claude.rms, []string{namedSession(1)[:8]}) {
			t.Errorf("destroyed %v and removed sessions %v, want only the first review's", *e.destroyed, e.claude.rms)
		}
		if got := e.draft(t, names[prs[1].label()]); got != namedDraft(2) {
			t.Errorf("the other review's draft is now %q", got)
		}
	})
}

// TestWatchReviewNames_NoMoreSessionsThanTheCap: with new commits on both pull
// requests before every pass, no pass runs more sessions than
// watch_max_staged.
func TestWatchReviewNames_NoMoreSessionsThanTheCap(t *testing.T) {
	a, b := &namedPR{"a-b", "c", 7, namedHead(1)}, &namedPR{"a", "b-c", 7, namedHead(2)}
	e := newReviewNamesEnv(t, "watch_max_staged = 2\n", a, b)
	for i := 1; i <= 5; i++ {
		e.pass(t)
		if live := e.liveSessions(); live != 2 {
			t.Fatalf("pass %d leaves %d sessions running, want 2", i, live)
		}
		a.head, b.head = namedHead(10+2*i), namedHead(11+2*i)
	}
}

// TestWatchReviewNames_RecaptureIsForOneReview: capturing one review's draft
// again leaves the other's edited text and verdict as they were.
func TestWatchReviewNames_RecaptureIsForOneReview(t *testing.T) {
	forReviewPairs(t, func(t *testing.T, e *reviewNamesEnv, prs []*namedPR, names map[string]string) {
		plainTerminalEnv(t)
		prevAuth, prevAnc, prevProcs, prevAccount := decideCallerAuthority, decideStagedAncestry, reviewProcessListingFunc, reviewAccountFunc
		t.Cleanup(func() {
			decideCallerAuthority, decideStagedAncestry, reviewProcessListingFunc, reviewAccountFunc = prevAuth, prevAnc, prevProcs, prevAccount
		})
		decideCallerAuthority = func(string, string) (decideCallerAnswer, error) {
			return decideCallerAnswer{State: authority.StateNotDispatched, Reason: authority.ReasonNoMapping}, nil
		}
		decideStagedAncestry = func() callerplace.AncestryVerdict {
			return callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
		}
		reviewProcessListingFunc = func(context.Context, string) *removal.Listing { return &removal.Listing{} }
		reviewAccountFunc = func(context.Context) (string, error) { return "reviewer", nil }

		ctx, roots := context.Background(), []string{e.root}
		for i, p := range prs {
			e.claude.setState(t, namedSession(i + 1)[:8], "done")
			writeTestFile(t, filepath.Join(e.instances[i], reviewdraft.DraftFileName),
				fmt.Sprintf(`{"schema":"niwa.review-draft/v1","reviewed_commit":%q,"verdict":"APPROVE","body":"Draft %d.","comments":[]}`, p.head, i+1))
			if _, err := watchReviewOpen(ctx, roots, names[p.label()], false); err != nil {
				t.Fatalf("open %s: %v", p.label(), err)
			}
		}
		for i, p := range prs {
			name, other := names[p.label()], names[prs[1-i].label()]
			body := fmt.Sprintf("Edited %d.", i+1)
			text := fmt.Sprintf(`{"reviewed_commit":%q,"verdict":"COMMENT","body":%q,"comments":[]}`, p.head, body)
			for _, req := range []reviewEdit{{Stdin: strings.NewReader(text)}, {Stdin: strings.NewReader(""), Verdict: "REQUEST_CHANGES"}} {
				req.Stdout, req.Stderr = io.Discard, io.Discard
				if _, err := watchReviewEdit(ctx, roots, name, req); err != nil {
					t.Fatalf("edit %s: %v", p.label(), err)
				}
			}
			again, err := watchReviewOpen(ctx, roots, other, true)
			if err != nil || again.Body != fmt.Sprintf("Draft %d.", 2-i) {
				t.Errorf("recapture of %s gives %q (%v)", prs[1-i].label(), again.Body, err)
			}
			doc, err := watchReviewOpen(ctx, roots, name, false)
			if err != nil || doc.Number != p.number || doc.Repository != p.repo || doc.Body != body || doc.Verdict != "REQUEST_CHANGES" {
				t.Errorf("%s holds %+v (%v) after the other's recapture, want the edited text and verdict", p.label(), doc, err)
			}
		}
	})
}
