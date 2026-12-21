package watch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	needTestSession = "0f0e0d0c-0b0a-4908-8706-050403020100"
	needTestDigest  = "1111111111111111111111111111111111111111111111111111111111111111"
	needTestDigest2 = "2222222222222222222222222222222222222222222222222222222222222222"
	needTestCommit  = "3333333333333333333333333333333333333333"
)

func testReviewNeed(digest string) ReviewNeed {
	return ReviewNeed{Handle: "watch_acme_widget_7", Owner: "acme", Repo: "widget", Number: 7,
		DraftedCommit: needTestCommit, Digest: digest}
}

// realNeedClient is a client over the koto on PATH, with its store under the
// test's own directory and an environment of exactly what niwa gives koto.
func realNeedClient(t *testing.T) NeedClient {
	t.Helper()
	bin, err := exec.LookPath("koto")
	if err != nil {
		t.Skip("koto isn't installed")
	}
	if !KotoMeetsReviewNeedVersion(context.Background()) {
		t.Skipf("the installed koto is older than %s", KotoReviewNeedMinVersion)
	}
	home := t.TempDir()
	store := filepath.Join(home, ".koto")
	workflows := filepath.Join(home, "workflows")
	for _, d := range []string{store, workflows} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(ctx context.Context, args ...string) ([]byte, int, error) {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = []string{"HOME=" + home, "KOTO_HOME=" + store, "KOTO_WORKFLOWS_DIR=" + workflows}
		cmd.Dir = store
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Logf("koto %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), ee.ExitCode(), stdout.String(), stderr.String())
			return stdout.Bytes(), ee.ExitCode(), nil
		}
		return stdout.Bytes(), 0, err
	}
	return NeedClient{Run: run, Anchor: ReviewAnchor(needTestSession), ScratchDir: home}
}

func TestNeedClientAgainstKoto(t *testing.T) {
	c := realNeedClient(t)
	ctx := context.Background()
	if err := c.Open(ctx, needTestSession, "reap-1", c.ScratchDir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := c.Open(ctx, needTestSession, "reap-1", c.ScratchDir); err != nil {
		t.Fatalf("Open again: %v", err)
	}
	if err := c.Open(ctx, needTestSession, "reap-2", c.ScratchDir); !errors.Is(err, ErrAnchorForeign) {
		t.Fatalf("Open with another reap key = %v, want ErrAnchorForeign", err)
	}
	if w, err := c.Wait(ctx); err != nil || w.InEffect {
		t.Fatalf("Wait on a new anchor = %+v, %v", w, err)
	}
	first, err := c.Raise(ctx, testReviewNeed(needTestDigest))
	if err != nil {
		t.Fatalf("Raise: %v", err)
	}
	needs, err := c.Raised(ctx)
	if err != nil || len(needs) != 1 {
		t.Fatalf("Raised = %+v, %v", needs, err)
	}
	if n := needs[0]; n.Identity != first || n.State != KotoNeedOpen || n.Kind != "review" || n.Question != testReviewNeed(needTestDigest).Question() {
		t.Errorf("raised need = %+v", n)
	}
	if err := c.SetWait(ctx, [][]string{{first}}); err != nil {
		t.Fatalf("SetWait: %v", err)
	}
	w, err := c.Wait(ctx)
	if err != nil || !w.InEffect || len(w.Names) != 1 || w.Names[0] != first {
		t.Fatalf("Wait = %+v, %v", w, err)
	}
	if err := c.Withdraw(ctx, needs[0], "replaced"); err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if err := c.Withdraw(ctx, needs[0], "replaced"); err == nil {
		t.Error("withdrawing a closed need succeeded")
	}
	if needs, err = c.Raised(ctx); err != nil || needs[0].State != KotoNeedWithdrawn {
		t.Errorf("after the withdrawal Raised = %+v, %v", needs, err)
	}
	if err := c.SetWait(ctx, [][]string{{first}}); err == nil {
		t.Error("koto took a wait on a withdrawn need")
	}
	if err := c.ClearWait(ctx); err != nil {
		t.Fatalf("ClearWait: %v", err)
	}
	if w, err := c.Wait(ctx); err != nil || w.InEffect {
		t.Errorf("after the clear Wait = %+v, %v", w, err)
	}
}

// How koto reads an item two needs share as each is closed without an answer:
// the replacement's wait rests on it. A person's answer can't be made here, so
// the settled half is covered by a stand-in in internal/cli.
func TestSharedWaitItemAgainstKoto(t *testing.T) {
	closers := map[string]func(NeedClient, context.Context, KotoNeed) error{
		"withdrawn": func(c NeedClient, ctx context.Context, n KotoNeed) error { return c.Withdraw(ctx, n, "test") },
		"moot": func(c NeedClient, ctx context.Context, n KotoNeed) error {
			_, err := c.call(ctx, "decisions moot", "decisions", "moot", n.Session, n.ID, "--in", c.Anchor, "--reason", "test", "--by", "session")
			return err
		},
		"dismissed": func(c NeedClient, ctx context.Context, n KotoNeed) error {
			_, err := c.call(ctx, "decisions dismiss", "decisions", "dismiss", n.Identity, "--in", c.Anchor, "--disposition", "obsolete", "--reason", "test", "--by", "session")
			return err
		},
	}
	for name, closeNeed := range closers {
		t.Run(name, func(t *testing.T) {
			c := realNeedClient(t)
			ctx := context.Background()
			if err := c.Open(ctx, needTestSession, "reap-1", c.ScratchDir); err != nil {
				t.Fatal(err)
			}
			oldNeed, err := c.Raise(ctx, testReviewNeed(needTestDigest))
			if err != nil {
				t.Fatal(err)
			}
			newNeed, err := c.Raise(ctx, testReviewNeed(needTestDigest2))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.SetWait(ctx, [][]string{{oldNeed, newNeed}}); err != nil {
				t.Fatal(err)
			}
			met := func() string {
				out, err := c.call(ctx, "wait show", "wait", "show", c.Anchor, "--format", "v1")
				if err != nil {
					t.Fatal(err)
				}
				return string(out)
			}
			needs, err := c.Raised(ctx)
			if err != nil {
				t.Fatal(err)
			}
			err = closeNeed(c, ctx, needs[0])
			if name == "dismissed" {
				// No session is responsible for a review's anchor, so koto takes
				// a dismissal from none, and leaves the need open.
				after, rerr := c.Raised(ctx)
				if err == nil || rerr != nil || after[0].State != KotoNeedOpen {
					t.Errorf("dismissing the anchor's own need: %v; then %+v, %v", err, after, rerr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := met(); !strings.Contains(got, `"met":false`) {
				t.Errorf("with one of two needs closed: %s", got)
			}
			if err := closeNeed(c, ctx, needs[1]); err != nil {
				t.Fatal(err)
			}
			got := met()
			if !strings.Contains(got, `"met":true`) || !strings.Contains(got, `"ended_at":null`) {
				t.Errorf("with both needs closed: %s", got)
			}
			needs, _ = c.Raised(ctx)
			t.Logf("states %s %s; wait %s", needs[0].State, needs[1].State, got)
		})
	}
}

func TestRaiseRefusesAtTheOpenNeedLimit(t *testing.T) {
	c := NeedClient{Anchor: "anchor-x", ScratchDir: t.TempDir(), Run: func(_ context.Context, args ...string) ([]byte, int, error) {
		if strings.Contains(strings.Join(args, " "), "escalate") {
			return []byte(`{"code":"invalid_decision","field":"subject.recipient","error":"too many"}`), 2, nil
		}
		return []byte(`{"v":1,"session":"anchor-x","decision":{"id":"d1","session":{"id":"s1"}}}`), 0, nil
	}}
	if _, err := c.Raise(context.Background(), testReviewNeed(needTestDigest)); !errors.Is(err, ErrTooManyNeeds) {
		t.Errorf("Raise = %v, want ErrTooManyNeeds", err)
	}
}

// A need holds only fields niwa derived, each of a checked shape.
func TestRaiseRefusesFieldsNiwaDidNotDerive(t *testing.T) {
	c := NeedClient{Anchor: "anchor-x", ScratchDir: t.TempDir(), Run: func(context.Context, ...string) ([]byte, int, error) {
		t.Error("koto was called")
		return nil, 0, nil
	}}
	for name, mutate := range map[string]func(*ReviewNeed){
		"handle": func(n *ReviewNeed) { n.Handle = "a b" },
		"owner":  func(n *ReviewNeed) { n.Owner = "acme; rm" },
		"repo":   func(n *ReviewNeed) { n.Repo = "" },
		"number": func(n *ReviewNeed) { n.Number = 0 },
		"commit": func(n *ReviewNeed) { n.DraftedCommit = "HEAD" },
		"digest": func(n *ReviewNeed) { n.Digest = "draft text" },
	} {
		need := testReviewNeed(needTestDigest)
		mutate(&need)
		if _, err := c.Raise(context.Background(), need); err == nil {
			t.Errorf("%s: raised", name)
		}
	}
}

func TestNeedDecodersRefuse(t *testing.T) {
	for name, doc := range map[string]string{
		"not JSON":        `nope`,
		"v 2":             `{"v":2,"session":"anchor-x","needs":[]}`,
		"another session": `{"v":1,"session":"anchor-y","needs":[]}`,
		"no needs key":    `{"v":1,"session":"anchor-x"}`,
		"unknown state":   `{"v":1,"session":"anchor-x","needs":[{"identity":"u/1","session":"anchor-x","id":"1","state":"paused"}]}`,
		"a bad identity":  `{"v":1,"session":"anchor-x","needs":[{"identity":"--x","session":"anchor-x","id":"1","state":"open"}]}`,
	} {
		if _, err := parseRaised([]byte(doc), "anchor-x"); err == nil {
			t.Errorf("raised, %s: accepted", name)
		}
	}
	for name, doc := range map[string]string{
		"not JSON":        `nope`,
		"v 2":             `{"v":2,"session":"anchor-x","wait":null}`,
		"another session": `{"v":1,"session":"anchor-y","wait":null}`,
		"no wait key":     `{"v":1,"session":"anchor-x"}`,
		"no id":           `{"v":1,"session":"anchor-x","wait":{"items":[]}}`,
	} {
		if _, err := parseWait([]byte(doc), "anchor-x"); err == nil {
			t.Errorf("wait, %s: accepted", name)
		}
	}
	if w, err := parseWait([]byte(`{"v":1,"session":"anchor-x","wait":{"id":"w-1","ended_at":"2026-12-20T00:00:00Z","items":[]}}`), "anchor-x"); err != nil || w.InEffect {
		t.Errorf("an ended wait = %+v, %v", w, err)
	}
}
