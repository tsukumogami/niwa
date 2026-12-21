package functional

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// standInRunner runs the koto stand-in script the way niwa runs koto for a
// review's needs: by absolute path, in KOTO_HOME, with exactly HOME, KOTO_HOME
// and a workflows directory in its environment.
func standInRunner(t *testing.T, bin, home string) watch.KotoRunner {
	t.Helper()
	wf := t.TempDir()
	return func(ctx context.Context, args ...string) ([]byte, int, error) {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = []string{"HOME=" + home, "KOTO_HOME=" + filepath.Join(home, ".koto"), "KOTO_WORKFLOWS_DIR=" + wf}
		cmd.Dir = filepath.Join(home, ".koto")
		var out bytes.Buffer
		cmd.Stdout = &out
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out.Bytes(), ee.ExitCode(), nil
		}
		if err != nil {
			return nil, -1, err
		}
		return out.Bytes(), 0, nil
	}
}

func newStandIn(t *testing.T) (home string, run watch.KotoRunner, client watch.NeedClient) {
	t.Helper()
	home = t.TempDir()
	bin := t.TempDir()
	if err := installKotoStandIn(bin, home); err != nil {
		t.Fatal(err)
	}
	run = standInRunner(t, filepath.Join(bin, "koto"), home)
	client = watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(standInSID), ScratchDir: t.TempDir()}
	return home, run, client
}

const standInSID = "0f0f0f0f-1111-4222-8333-444444444444"

func draftNeed(n int) watch.ReviewNeed {
	return watch.ReviewNeed{Handle: "r7", Owner: "acme", Repo: "widget", Number: 7,
		DraftedCommit: "0123456789abcdef0123456789abcdef01234567", Digest: strings.Repeat("ab", 31) + strings.Repeat("0", 1) + string(rune('0'+n))}
}

// The stand-in answers niwa's own need client as koto 0.58.0 does: the
// anchor and its observed key, a raise and its listing, the wait and what
// the person's answer leaves of it, a withdrawal, the clear, and the version
// forms niwa reads.
func TestKotoStandInAnswersTheNeedClient(t *testing.T) {
	ctx := context.Background()
	home, run, c := newStandIn(t)

	out, code, err := run(ctx, "version")
	if err != nil || code != 0 || !strings.HasPrefix(string(out), "koto "+kotoStandInVersion+" ") {
		t.Fatalf("version = %q, %d, %v", out, code, err)
	}
	if _, code, _ := run(ctx, "session", "dispatcher", "set"); code != 3 {
		t.Fatalf("an unknown verb exited %d, want 3", code)
	}

	if err := c.Open(ctx, standInSID, "reap-key-1", home); err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := c.Open(ctx, standInSID, "another-key", home); !errors.Is(err, watch.ErrAnchorForeign) {
		t.Fatalf("a second open with another key = %v, want the anchor foreign", err)
	}
	id1, err := c.Raise(ctx, draftNeed(1))
	if err != nil {
		t.Fatalf("raise: %v", err)
	}
	if err := c.SetWait(ctx, [][]string{{id1}}); err != nil {
		t.Fatalf("wait set: %v", err)
	}
	w, err := c.Wait(ctx)
	if err != nil || !w.InEffect || !slices.Equal(w.Names, []string{id1}) {
		t.Fatalf("wait = %+v, %v", w, err)
	}

	if err := settleStandInNeed(home, c.Anchor, 0, "Not ready"); err != nil {
		t.Fatal(err)
	}
	needs, err := c.Raised(ctx)
	if err != nil || len(needs) != 1 || needs[0].Identity != id1 || needs[0].State != watch.KotoNeedSettled ||
		needs[0].Option != watch.ReviewOptionNotReady || needs[0].Meaning != "declined" {
		t.Fatalf("raised = %+v, %v", needs, err)
	}
	if w, _ := c.Wait(ctx); !w.InEffect {
		t.Fatal("an answer ended the wait; koto leaves it for niwa to end")
	}
	if err := c.Withdraw(ctx, needs[0], "replaced"); err == nil {
		t.Fatal("a settled need was withdrawn")
	}
	if err := c.SetWait(ctx, [][]string{{id1}}); err == nil {
		t.Fatal("a wait naming a settled need was set")
	}

	id2, err := c.Raise(ctx, draftNeed(2))
	if err != nil || id2 == id1 {
		t.Fatalf("second raise = %q, %v", id2, err)
	}
	needs, _ = c.Raised(ctx)
	if err := c.Withdraw(ctx, needs[1], "replaced"); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if err := c.ClearWait(ctx); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if w, err := c.Wait(ctx); err != nil || w.InEffect {
		t.Fatalf("after the clear: %+v, %v", w, err)
	}
	a, _, err := readStandInAnchor(home, c.Anchor)
	if err != nil || len(a.Sets) != 1 || a.Wait != nil || a.Needs[0].NeedFile == "" {
		t.Fatalf("store = %+v, %v", a, err)
	}
}

// A plan makes the stand-in refuse a verb, after taking the calls it
// allows, and a refused escalate past koto's limit reads as too many needs.
func TestKotoStandInRefusesByPlan(t *testing.T) {
	ctx := context.Background()
	home, _, c := newStandIn(t)
	if err := c.Open(ctx, standInSID, "reap-key-1", home); err != nil {
		t.Fatal(err)
	}
	if err := setStandInPlan(home, "wait clear", standInPlan{Allow: 1, Refuse: true}); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearWait(ctx); err != nil {
		t.Fatalf("the allowed clear: %v", err)
	}
	if err := c.ClearWait(ctx); err == nil {
		t.Fatal("the clear past the plan's allowance was taken")
	}
	calls, err := readStandInCalls(home, c.Anchor)
	if err != nil || len(calls) < 2 || calls[len(calls)-1].Verb != "wait clear" || !calls[len(calls)-1].Refused || calls[len(calls)-2].Refused {
		t.Fatalf("calls = %+v, %v", calls, err)
	}
	if err := clearStandInPlans(home); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < standInMaxOpenNeeds; i++ {
		d := draftNeed(1)
		d.Digest = strings.Repeat("c", 62) + string(rune('a'+i/16)) + "0123456789abcdef"[i%16:i%16+1]
		if _, err := c.Raise(ctx, d); err != nil {
			t.Fatalf("raise %d: %v", i, err)
		}
	}
	if _, err := c.Raise(ctx, draftNeed(3)); !errors.Is(err, watch.ErrTooManyNeeds) {
		t.Fatalf("raise past the limit = %v, want too many needs", err)
	}
}

// A probe makes each call count the prompts in a transcript, so a scenario
// can tell a clear from the turn that follows it.
func TestKotoStandInCountsTheProbedTranscript(t *testing.T) {
	ctx := context.Background()
	home, _, c := newStandIn(t)
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	if err := setStandInProbe(home, c.Anchor, transcript); err != nil {
		t.Fatal(err)
	}
	if err := c.Open(ctx, standInSID, "k", home); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte(`{"prompt":"one"}`+"\n"+`{"other":1}`+"\n"+`{"prompt":"two"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearWait(ctx); err != nil {
		t.Fatal(err)
	}
	calls, _ := readStandInCalls(home, c.Anchor)
	if len(calls) != 3 || calls[0].Prompts != 0 || calls[2].Verb != "wait clear" || calls[2].Prompts != 2 {
		t.Fatalf("calls = %+v", calls)
	}
}
