package clidoc

import (
	"bytes"
	"strings"
	"testing"
)

func TestKindConstants(t *testing.T) {
	cases := map[string]string{
		KindRetask:         "niwa.retask/v1",
		KindResume:         "niwa.resume/v1",
		KindStop:           "niwa.stop/v1",
		KindCleanup:        "niwa.cleanup/v1",
		KindWorkspaceList:  "niwa.workspace.list/v1",
		KindSessionList:    "niwa.session.list/v1",
		KindWorkspaceCheck: "niwa.workspace.check/v1",
		KindDispatch:       "niwa.dispatch/v1",
		KindWait:           "niwa.wait/v1",
		KindRefusal:        "niwa.refusal/v1",
		KindSessionFacts:   "niwa.session.facts/v1",
		KindSessionMessage: "niwa.session.message/v1",
		KindMode:           "niwa.mode/v1",
		KindCreateProgress: "niwa.create.progress/v1",
		KindWorkspaceMake:  "niwa.workspace.make/v1",
		KindWorkspaceRetry: "niwa.workspace.retry/v1",
		KindVerdicts:       "niwa.verdicts/v1",
		KindGateRecord:     "niwa.gate.record/v1",
		KindRetire:         "niwa.retire/v1",

		KindWatchScheduleStatus: "niwa.watch.schedule.status/v1",
		KindWatchStaged:         "niwa.watch.staged/v1",
		KindStatePath:           "niwa.instance.statepath/v1",
		KindWatchDecide:         "niwa.watch.decide/v1",
		KindReleaseAdd:          "niwa.release.add/v1",
		KindReleaseList:         "niwa.release.list/v1",
		KindReleaseWithdraw:     "niwa.release.withdraw/v1",
		KindReleaseLog:          "niwa.release.log/v1",
		KindDestroy:             "niwa.destroy/v1",
		KindWorktreeDestroy:     "niwa.worktree.destroy/v1",
		KindAuthorityChange:     "niwa.authority.change/v1",
		KindKeptClear:           "niwa.kept.clear/v1",
		KindWatchDraft:          "niwa.watch.draft/v1",
		KindWatchReview:         "niwa.watch.review/v1",
		KindWatchDiscard:        "niwa.watch.discard/v1",
		KindProtected:           "niwa.protected/v1",
	}
	if len(cases) != 35 {
		t.Fatalf("want 35 distinct kinds, got %d", len(cases))
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("kind constant = %q, want %q", got, want)
		}
	}
	if len(Kinds()) != len(cases) {
		t.Fatalf("Kinds() lists %d kinds, want %d", len(Kinds()), len(cases))
	}
	for _, k := range Kinds() {
		if _, ok := cases[k]; !ok {
			t.Errorf("Kinds() lists %q, which isn't a kind constant", k)
		}
	}
}

func encodeString(t *testing.T, doc any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Encode(&buf, doc); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return buf.String()
}

func TestSessionLeavesOutWhatItDoesntKnow(t *testing.T) {
	if got := encodeString(t, Session{}); got != "{}\n" {
		t.Errorf("empty Session = %q, want {}", got)
	}
	partial := Session{ShortID: "11111111", InstanceName: "ws+a-0123abcd", Agent: "claude"}
	want := `{"short_id":"11111111","instance_name":"ws+a-0123abcd","agent":"claude"}` + "\n"
	if got := encodeString(t, partial); got != want {
		t.Errorf("partial Session = %q, want %q", got, want)
	}
	full := Session{
		DispatchID:    "a",
		SessionID:     "b",
		ShortID:       "c",
		SessionName:   "d",
		InstanceName:  "e",
		InstancePath:  "f",
		WorkspaceRoot: "g",
		Agent:         "h",
	}
	wantFull := `{"dispatch_id":"a","session_id":"b","short_id":"c","session_name":"d",` +
		`"instance_name":"e","instance_path":"f","workspace_root":"g","agent":"h"}` + "\n"
	if got := encodeString(t, full); got != wantFull {
		t.Errorf("full Session = %q, want %q", got, wantFull)
	}
}

func TestSessionCarriesAHoldOnlyWhenItHasOne(t *testing.T) {
	held := Session{ShortID: "c", HeldForPerson: &HeldForPerson{Reason: "needs a person", SetAt: "2026-01-02T03:04:05Z"}}
	want := `{"short_id":"c","held_for_person":{"reason":"needs a person","set_at":"2026-01-02T03:04:05Z"}}` + "\n"
	if got := encodeString(t, held); got != want {
		t.Errorf("held Session = %q, want %q", got, want)
	}
	unreadable := Session{ShortID: "c", HeldForPerson: &HeldForPerson{Unreadable: true}}
	want = `{"short_id":"c","held_for_person":{"unreadable":true}}` + "\n"
	if got := encodeString(t, unreadable); got != want {
		t.Errorf("unreadable hold = %q, want %q", got, want)
	}
}

func TestRefusalPutsSchemaFirst(t *testing.T) {
	doc := Refusal{
		Schema:  KindRefusal,
		Command: "cleanup",
		Request: map[string]string{"target": "ws+a-0123abcd"},
		Reason:  "cleanup-incomplete",
		Detail:  "removing the instance failed",
		Losses:  []Loss{{Repo: "niwa", Kind: "unpushed commits", Detail: "2 commits"}},
		Records: []RecordOutcome{
			{Name: "agent-entry", Outcome: "removed"},
			{Name: "instance", Outcome: "failed", Reason: "permission denied"},
			{Name: "session-record", Outcome: "not-attempted"},
		},
		Root: "/home/u/ws",
	}
	got := encodeString(t, doc)
	if !strings.HasPrefix(got, `{"schema":"niwa.refusal/v1",`) {
		t.Fatalf("schema isn't the first key: %s", got)
	}
	for _, key := range []string{
		`"command":"cleanup"`,
		`"request":{"target":"ws+a-0123abcd"}`,
		`"reason":"cleanup-incomplete"`,
		`"detail":"removing the instance failed"`,
		`"losses":[{"repo":"niwa","kind":"unpushed commits","detail":"2 commits"}]`,
		`"records":[{"name":"agent-entry","outcome":"removed"},{"name":"instance","outcome":"failed","reason":"permission denied"},{"name":"session-record","outcome":"not-attempted"}]`,
		`"root":"/home/u/ws"`,
	} {
		if !strings.Contains(got, key) {
			t.Errorf("document lacks %s: %s", key, got)
		}
	}
}

func TestRefusalCarriesASessionMember(t *testing.T) {
	doc := Refusal{
		Schema:  KindRefusal,
		Command: "dispatch",
		Request: map[string]string{},
		Reason:  ReasonSessionUnknown,
		Detail:  "niwa: error: capturing dispatch session id: no record",
		Session: &Session{
			DispatchID:   "abababab-abab-4bab-abab-abababababab",
			InstanceName: "ws+-abababab",
			InstancePath: "/home/u/ws/ws+-abababab",
		},
	}
	got := encodeString(t, doc)
	if !strings.HasPrefix(got, `{"schema":"niwa.refusal/v1",`) {
		t.Fatalf("schema isn't the first key: %s", got)
	}
	want := `"session":{"dispatch_id":"abababab-abab-4bab-abab-abababababab","instance_name":"ws+-abababab","instance_path":"/home/u/ws/ws+-abababab"}}`
	if !strings.HasSuffix(strings.TrimSuffix(got, "\n"), want) {
		t.Errorf("document lacks %s as its last member: %s", want, got)
	}
}

func TestRefusalLeavesOutUnsetOptionalMembers(t *testing.T) {
	got := encodeString(t, Refusal{Schema: KindRefusal, Command: "stop", Request: map[string]string{}, Reason: "usage"})
	want := `{"schema":"niwa.refusal/v1","command":"stop","request":{},"reason":"usage","detail":""}` + "\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEncodeWritesOneObjectWithoutHTMLEscaping(t *testing.T) {
	got := encodeString(t, map[string]string{"detail": "a <b> & c"})
	if got != `{"detail":"a <b> & c"}`+"\n" {
		t.Errorf("got %q", got)
	}
	if strings.Count(got, "\n") != 1 {
		t.Errorf("want exactly one newline, got %q", got)
	}
	for _, escaped := range []string{"\\u003c", "\\u003e", "\\u0026"} {
		if strings.Contains(got, escaped) {
			t.Errorf("output escapes HTML: %q", got)
		}
	}
}

func TestReasonWord(t *testing.T) {
	for _, w := range []string{"unknown-target", "ambiguous-target", "usage", "failed", "busy", "cleanup-incomplete", "detach-required", "session-unknown", "disk-floor"} {
		if got := ReasonWord(w); got != w {
			t.Errorf("ReasonWord(%q) = %q, want it unchanged", w, got)
		}
	}
	for _, w := range []string{"", "not-a-reason", "Unknown-Target", "ok", "root-missing"} {
		if got := ReasonWord(w); got != ReasonFailed {
			t.Errorf("ReasonWord(%q) = %q, want %q", w, got, ReasonFailed)
		}
	}
}

func TestReasonSetIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Reasons() {
		if seen[r.Word] {
			t.Errorf("reason %q is listed twice", r.Word)
		}
		seen[r.Word] = true
		if strings.TrimSpace(r.Meaning) == "" || strings.Contains(r.Meaning, "\n") {
			t.Errorf("reason %q needs a one-line meaning, got %q", r.Word, r.Meaning)
		}
		if got := ReasonMeaning(r.Word); got != r.Meaning {
			t.Errorf("ReasonMeaning(%q) = %q, want %q", r.Word, got, r.Meaning)
		}
	}
	if ReasonMeaning("not-a-reason") != ReasonMeaning(ReasonFailed) {
		t.Errorf("an unlisted word's meaning isn't failed's")
	}
	// The words the design's reason table names, so none is dropped by
	// accident.
	for _, w := range []string{
		"unknown-target", "ambiguous-target", "usage", "failed",
		"agent-unsupported", "short-id-shared", "stop-failed", "settle-timeout",
		"state-unknown", "concurrency",
		"session-running", "instance-shared", "instance-in-use", "removal-gate", "unpushed-work", "cleanup-incomplete",
		"workspace-unknown",
		"detach-required", "session-unknown", "disk-floor",
		"global-config-unreadable", "global-config-invalid",
		"folder-missing", "mid-refresh", "not-workspace-root", "not-in-workspace", "config-unreadable", "config-syntax", "config-invalid",
	} {
		if !seen[w] {
			t.Errorf("reason set lacks %q", w)
		}
	}
}

func TestClean(t *testing.T) {
	cases := []struct {
		name string
		in   string
		ok   bool
	}{
		{"plain", "ws+review_pr-0123abcd", true},
		{"spaces and punctuation", "my session: /a/b <c> & d", true},
		{"empty", "", true},
		{"non-ASCII letters", "café", true},
		{"newline", "a\nb", false},
		{"escape", "a\x1b[31mb", false},
		{"nul", "a\x00b", false},
		{"delete", "a\x7fb", false},
		{"C1 control", "a\u0085b", false},
		{"invalid UTF-8", "a\xffb", false},
		{"truncated UTF-8", "a\xe2\x80", false},
		// The bidirectional characters are spelled as UTF-8 bytes so the
		// source holds none of them.
		{"right-to-left override", "a\xe2\x80\xaeb", false},
		{"left-to-right embedding", "a\xe2\x80\xaab", false},
		{"first strong isolate", "a\xe2\x81\xa8b", false},
		{"right-to-left mark", "a\xe2\x80\x8fb", false},
		{"arabic letter mark", "a\xd8\x9cb", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Clean(c.in)
			if ok != c.ok {
				t.Fatalf("Clean(%q) ok = %v, want %v", c.in, ok, c.ok)
			}
			if ok && got != c.in {
				t.Errorf("Clean(%q) = %q, want the value unchanged", c.in, got)
			}
			if !ok && got != "" {
				t.Errorf("Clean(%q) = %q, want empty on failure", c.in, got)
			}
		})
	}
}

func TestFormatChecks(t *testing.T) {
	// Values niwa writes today: the short id the retask tests' Claude stub
	// lists, and a dispatch id in the shape the lineage tests use and dispatch
	// mints.
	const (
		fixtureShortID    = "11111111"
		fixtureDispatchID = "e0000000-0000-4000-8000-00000000000e"
		fixtureName       = "review_pr-0123abcd"
	)
	cases := []struct {
		name  string
		check func(string) bool
		in    string
		want  bool
	}{
		{"short id fixture", ValidShortID, fixtureShortID, true},
		{"short id with letters", ValidShortID, "a1b2c3d4", true},
		{"short id empty", ValidShortID, "", false},
		{"short id path separator", ValidShortID, "1111/111", false},
		{"short id dot-dot", ValidShortID, "..", false},
		{"short id space", ValidShortID, "1111 111", false},
		{"short id too long", ValidShortID, strings.Repeat("a", 129), false},

		{"dispatch id fixture", ValidDispatchID, fixtureDispatchID, true},
		{"dispatch id path separator", ValidDispatchID, "e0000000-0000-4000-8000/00000000000e", false},
		{"dispatch id uppercase", ValidDispatchID, "E0000000-0000-4000-8000-00000000000E", false},
		{"dispatch id not version 4", ValidDispatchID, "e0000000-0000-1000-8000-00000000000e", false},
		{"dispatch id empty", ValidDispatchID, "", false},

		{"session name fixture", ValidSessionName, fixtureName, true},
		{"session name with allowed punctuation", ValidSessionName, "Fix the build: step 2/3 v1.2", true},
		{"session name at the cap", ValidSessionName, strings.Repeat("n", MaxSessionNameLen), true},
		{"session name over the cap", ValidSessionName, strings.Repeat("n", MaxSessionNameLen+1), false},
		{"session name empty", ValidSessionName, "", false},
		{"session name outside the set", ValidSessionName, "name;rm", false},
		{"session name quote", ValidSessionName, `say "hi"`, false},
		{"session name newline", ValidSessionName, "a\nb", false},
		{"session name non-ASCII", ValidSessionName, "café", false},
	}
	for _, c := range cases {
		if got := c.check(c.in); got != c.want {
			t.Errorf("%s: check(%q) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
}

func TestRowStatesAreNotReasons(t *testing.T) {
	// mid-refresh is both a row state and a folder-check refusal; every other
	// row state describes a row only.
	for _, s := range RowStates() {
		if s == RowMidRefresh {
			continue
		}
		if ReasonWord(s) != ReasonFailed {
			t.Errorf("row state %q is also a reason word", s)
		}
	}
}
