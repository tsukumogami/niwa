package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const resumeNoticePrompt = "carry on with the release"

// newResumeNoticeFixture is a stopped worker whose instance is present, with
// one authority change it hasn't been told of.
func newResumeNoticeFixture(t *testing.T) *retaskFixture {
	t.Helper()
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	rf := &retaskFixture{resumeFixture: f}
	writeChangedRecord(t, rf)
	return rf
}

// lastResumePrompt is the prompt the n-th resume launch carried: its last
// argument.
func lastResumePrompt(t *testing.T, f *resumeFixture, n int) string {
	t.Helper()
	calls := f.calls(t)
	if len(calls) <= n {
		t.Fatalf("stub claude called %d times, want more than %d", len(calls), n)
	}
	// The stub logs one line per argument, so a prompt over several lines
	// comes back as an "arg:" line followed by lines of its own.
	var args []string
	for _, l := range calls[n] {
		switch {
		case strings.HasPrefix(l, "arg:"):
			args = append(args, strings.TrimPrefix(l, "arg:"))
		case strings.HasPrefix(l, "mapping:"), strings.HasPrefix(l, "env:"),
			strings.HasPrefix(l, "wake:"), strings.HasPrefix(l, "wake-on:"):
		case len(args) > 0:
			args[len(args)-1] += "\n" + l
		}
	}
	if len(args) == 0 {
		t.Fatalf("resume launch %d carried no arguments", n)
	}
	return args[len(args)-1]
}

func isNotice(s string) bool {
	return strings.HasPrefix(s, "niwa changed the authority this session holds.") &&
		strings.Contains(s, "Authorities held now: merge-pr, close-issue") &&
		strings.Contains(s, "added close-issue")
}

// A resume puts a pending notice ahead of its prompt, advances noticed in
// both copies, and a later resume carries the prompt alone.
func TestResumeCarriesAPendingNoticeAheadOfItsPrompt(t *testing.T) {
	rf := newResumeNoticeFixture(t)
	if _, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	got := lastResumePrompt(t, rf.resumeFixture, 0)
	notice, prompt, ok := strings.Cut(got, "\n\n"+resumeNoticePrompt)
	if !ok || prompt != "" || !isNotice(notice) {
		t.Errorf("the resume's prompt doesn't carry the notice ahead of the prompt:\n%s", got)
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d after the resume, want 1", n)
	}

	if _, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt); err != nil {
		t.Fatalf("second resume: %v\nstderr:\n%s", err, stderr)
	}
	if got := lastResumePrompt(t, rf.resumeFixture, 1); got != resumeNoticePrompt {
		t.Errorf("the second resume carried %q, want the prompt alone", got)
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d after the second resume, want 1", n)
	}
}

// A resume with no prompt sends the notice as its prompt, and records it in
// the session's ledger first, as it would a prompt of its own.
func TestResumeWithNoPromptSendsTheNoticeAlone(t *testing.T) {
	rf := newResumeNoticeFixture(t)
	if _, stderr, err := runResumeCmd(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if got := lastResumePrompt(t, rf.resumeFixture, 0); !isNotice(got) {
		t.Errorf("the resume's prompt isn't the notice:\n%s", got)
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d after the resume, want 1", n)
	}
	st, err := workspace.ReadSessionState(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatalf("reading the session state: %v", err)
	}
	found := false
	for _, e := range st.Ledger {
		found = found || e.Kind == workspace.LedgerKindResume
	}
	if !found {
		t.Errorf("the notice was sent with no resume entry in the ledger: %+v", st.Ledger)
	}
}

// A launch that fails puts noticed back, so the next wake tells the session.
func TestResumeRollsBackTheNoticeOnAFailedLaunch(t *testing.T) {
	rf := newResumeNoticeFixture(t)
	prev := resumeLaunchFunc
	resumeLaunchFunc = func(context.Context, string, []string, string, []string) error {
		return errors.New("the launcher exited 1")
	}
	t.Cleanup(func() { resumeLaunchFunc = prev })

	if _, _, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt); err == nil {
		t.Fatal("resume succeeded with a failing launch")
	}
	if n := noticed(t, rf); n != 0 {
		t.Errorf("noticed = %d after a failed launch, want 0", n)
	}

	resumeLaunchFunc = prev
	if _, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt); err != nil {
		t.Fatalf("resume after the failure: %v\nstderr:\n%s", err, stderr)
	}
	notice, _, ok := strings.Cut(lastResumePrompt(t, rf.resumeFixture, 0), "\n\n"+resumeNoticePrompt)
	if !ok || !isNotice(notice) {
		t.Errorf("the resume after the failure didn't carry the notice")
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d after the resume, want 1", n)
	}
}

// A notice whose rewrite reached the root copy and not the instance's is
// taken: the root copy is where every later wake reads noticed, so the
// session is told now rather than told twice.
func TestResumeTakesTheNoticeWhenOnlyTheInstanceCopyFails(t *testing.T) {
	rf := newResumeNoticeFixture(t)
	prev := rewriteAuthorityRecordFunc
	rewriteAuthorityRecordFunc = func(root, _, id string, change func(*authority.Record) error) error {
		if err := workspace.RewriteAuthorityRecord(root, "", id, change); err != nil {
			return err
		}
		return &workspace.InstanceCopyError{Err: errors.New("the instance's .niwa refused the write")}
	}
	t.Cleanup(func() { rewriteAuthorityRecordFunc = prev })

	if _, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	notice, _, ok := strings.Cut(lastResumePrompt(t, rf.resumeFixture, 0), "\n\n"+resumeNoticePrompt)
	if !ok || !isNotice(notice) {
		t.Errorf("the resume didn't carry the notice")
	}
	cp, found, err := workspace.ReadAuthorityCopy(rf.root, resumeTestDispatchID)
	if err != nil || !found || cp.Change == nil || cp.Change.Noticed != 1 {
		t.Errorf("root copy's noticed after the resume: %+v, found %v, %v", cp.Change, found, err)
	}
}

// A record that can't be rewritten costs the notice, not the resume: the
// prompt goes alone and the notice stays pending.
func TestResumeWithAnUnwritableRecordSendsThePromptAlone(t *testing.T) {
	rf := newResumeNoticeFixture(t)
	prev := rewriteAuthorityRecordFunc
	rewriteAuthorityRecordFunc = func(string, string, string, func(*authority.Record) error) error {
		return errors.New("disk full")
	}
	t.Cleanup(func() { rewriteAuthorityRecordFunc = prev })

	_, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if got := lastResumePrompt(t, rf.resumeFixture, 0); got != resumeNoticePrompt {
		t.Errorf("the resume carried %q, want the prompt alone", got)
	}
	if !strings.Contains(stderr, "stays pending") {
		t.Errorf("stderr doesn't say the notice stays pending:\n%s", stderr)
	}
	if n := noticed(t, rf); n != 0 {
		t.Errorf("noticed = %d, want 0", n)
	}
}
