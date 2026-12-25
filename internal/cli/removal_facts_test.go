package cli

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const factsSession = "01a60000-0000-7000-8000-0000000000f1"

// A Claude session is deleted only when the jobs root reads and holds no
// entry that is its: an entry named for it, or for a prefix of its id, whose
// state names it or can't be decoded keeps it not deleted, as does a jobs root
// that can't be read. A prefix entry naming another session isn't its.
func TestSessionDeletedNeedsAPlainlyAbsentEntry(t *testing.T) {
	claude := sessionlist.Candidate{SessionID: factsSession, Agent: "claude"}
	cases := map[string]struct {
		setup func(t *testing.T, jobs string) string
		want  bool
	}{
		"empty jobs root": {func(t *testing.T, jobs string) string { return jobs }, true},
		"entry by full id": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession, `{"sessionId":"`+factsSession+`"}`)
			return jobs
		}, false},
		"entry by prefix": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession[:8], `{"sessionId":"`+factsSession+`"}`)
			return jobs
		}, false},
		"prefix entry that doesn't decode": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession[:8], `{not json`)
			return jobs
		}, false},
		"prefix entry naming another session": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, factsSession[:8], `{"sessionId":"01a60000-0000-7000-8000-0000000000f2"}`)
			return jobs
		}, true},
		"other sessions only": {func(t *testing.T, jobs string) string {
			writeJobFixture(t, jobs, "0b000000", `{"sessionId":"0b000000-0000-7000-8000-000000000000"}`)
			return jobs
		}, true},
		"jobs root missing": {func(t *testing.T, jobs string) string { return filepath.Join(jobs, "absent") }, false},
		"jobs root is a file": {func(t *testing.T, jobs string) string {
			p := filepath.Join(jobs, "file")
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return p
		}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			jobs := tc.setup(t, emptyJobsRoot(t))
			if got := removalpass.SessionDeleted(jobs, claude); got != tc.want {
				t.Errorf("deleted %v; want %v", got, tc.want)
			}
		})
	}
	// An empty agent field is Claude Code, the default.
	if !removalpass.SessionDeleted(emptyJobsRoot(t), sessionlist.Candidate{SessionID: factsSession}) {
		t.Error("a session with no agent recorded: not deleted; want deleted, as Claude")
	}
}

// A Codex session, or one whose agent niwa doesn't know, is never deleted:
// its absence from Claude Code's jobs root says nothing.
func TestSessionDeletedNeverForCodex(t *testing.T) {
	jobs := emptyJobsRoot(t)
	for _, a := range []string{"codex", "something-else"} {
		if removalpass.SessionDeleted(jobs, sessionlist.Candidate{SessionID: factsSession, Agent: a}) {
			t.Errorf("agent %q: deleted; want never", a)
		}
	}
	if removalpass.SessionDeleted("", sessionlist.Candidate{SessionID: factsSession, Agent: "claude"}) {
		t.Error("no jobs root: deleted; want not")
	}
}

// The wait record reaches the rule as niwa's readers report it: absent,
// present with its reason and set time, or unreadable when the file is a
// symlink or doesn't parse, never as a wait with no record behind it.
func TestRemovalWaitReadsTheRecord(t *testing.T) {
	root := t.TempDir()
	if w := removalpass.RemovalWait(sessionlist.Hold(root, factsSession)); w != (removalWaitZero) {
		t.Errorf("no record: %+v; want none", w)
	}
	h, err := workspace.WriteHold(root, factsSession, "needs the release token")
	if err != nil {
		t.Fatal(err)
	}
	w := removalpass.RemovalWait(sessionlist.Hold(root, factsSession))
	if !w.Present || w.Unreadable || w.Reason != "needs the release token" || !w.SetAt.Equal(h.SetAt.Truncate(time.Second)) {
		t.Errorf("a record: %+v; want present with its reason and set time %v", w, h.SetAt)
	}

	path := filepath.Join(workspace.HoldDir(root), factsSession+".json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := removalpass.RemovalWait(sessionlist.Hold(root, factsSession)); !w.Unreadable || w.Present {
		t.Errorf("a malformed record: %+v; want unreadable, not present", w)
	}

	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"schema":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if w := removalpass.RemovalWait(sessionlist.Hold(root, factsSession)); !w.Unreadable || w.Present {
		t.Errorf("a symlinked record: %+v; want unreadable, not present", w)
	}

	if w := removalpass.RemovalWait(&clidoc.HeldForPerson{Reason: "r", SetAt: "yesterday"}); !w.Present || !w.SetAt.IsZero() {
		t.Errorf("a set time that doesn't parse: %+v; want present with no time", w)
	}
}

// removalWaitZero is the wait of a session with no record.
var removalWaitZero = removalpass.RemovalWait(nil)

// A mode record that is there but fails its read reaches the rule as
// unreadable with no value, so it keeps rather than reading as no mode.
func TestRemovalModeReadsAnUnreadableRecord(t *testing.T) {
	root := t.TempDir()
	c := sessionlist.Candidate{SessionID: factsSession, WorkspaceRoot: root}
	if m := removalpass.RemovalMode(sessionlist.ModeFact(root, c)); m.Unreadable || m.SetBy != "not-recorded" {
		t.Errorf("no record and no launch record: %+v; want a readable mode nobody recorded", m)
	}
	path, err := workspace.SessionStatePath(root, factsSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := removalpass.RemovalMode(sessionlist.ModeFact(root, c)); !m.Unreadable || m.Value != "" {
		t.Errorf("a malformed record: %+v; want unreadable with no value", m)
	}

	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"schema":"x","session_id":"`+factsSession+`","mode":{"value":"auto","set_by":"person"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if m := removalpass.RemovalMode(sessionlist.ModeFact(root, c)); !m.Unreadable || m.Value != "" {
		t.Errorf("a symlinked record: %+v; want unreadable with no value", m)
	}
}

// A Codex unit whose rollout record is gone entirely still keeps for its
// wait record: the session is never read as deleted, and its activity, which
// can't be read, adds nothing.
func TestCodexSessionWithNoRolloutKeepsForItsWait(t *testing.T) {
	root := t.TempDir()
	if _, err := workspace.WriteHold(root, factsSession, "needs a review"); err != nil {
		t.Fatal(err)
	}
	c := sessionlist.Candidate{SessionID: factsSession, Agent: "codex", WorkspaceRoot: root}
	now := time.Now()
	facts := removal.SessionFacts{
		ID:       c.SessionID,
		Deleted:  removalpass.SessionDeleted(t.TempDir(), c),
		Mode:     removalpass.RemovalMode(sessionlist.ModeFact(root, c)),
		Wait:     removalpass.RemovalWait(sessionlist.Hold(root, c.SessionID)),
		Activity: removalpass.RemovalActivity(sessionlist.Activity(c, now)),
	}
	if facts.Deleted || !facts.Wait.Present || !facts.Activity.IsZero() {
		t.Fatalf("facts %+v; want not deleted, a wait, no activity", facts)
	}
	u := removal.Unit{InstancePath: t.TempDir(), Liveness: removal.LivenessGone, Sessions: []removal.SessionFacts{facts}}
	v := removal.Evaluate(context.Background(), u, removal.Policy{Processes: &removal.Listing{}, Now: now})
	if first, _ := v.First(); v.Kind != removal.Keep || len(v.Checks) != 1 || !strings.Contains(first.Evidence, `waiting on a person: "needs a review"`) {
		t.Errorf("verdict %s %+v; want kept for the wait record", v.Kind, v.Checks)
	}
}

// Only an activity reading with a time reaches the rule as a time; none and
// unknown are zero, so they never keep.
func TestRemovalActivityKeepsOnlyAKnownTime(t *testing.T) {
	at := time.Date(2026, 12, 19, 8, 30, 0, 0, time.UTC)
	if got := removalpass.RemovalActivity(clidoc.Activity{State: clidoc.ActivityAt, At: at.Format(time.RFC3339)}); !got.Equal(at) {
		t.Errorf("at: %v; want %v", got, at)
	}
	for _, a := range []clidoc.Activity{
		{State: clidoc.ActivityNone},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAgentUnsupported},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonBeyondRead},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAmbiguousClaim},
		{State: clidoc.ActivityAt, At: "not a time"},
	} {
		if got := removalpass.RemovalActivity(a); !got.IsZero() {
			t.Errorf("%+v: %v; want zero", a, got)
		}
	}
}

// factReaders are the functions that read a session's facts, and the ones
// that turn those facts into a keep: a caller of any of them can keep a unit
// for its sessions or show what would. The pass's entry points are here too,
// since every pass reads the facts: a command that runs a pass reaches them
// indirectly. Destroy, cleanup and reset must reach none of them, so every
// use outside the reader itself is listed below.
var factReaders = map[string]bool{
	"sessionlist.ModeFact":             true,
	"sessionlist.Hold":                 true,
	"sessionlist.Activity":             true,
	"sessionlist.LastPersonTurn":       true,
	"sessionlist.ScanPersonTurn":       true,
	"buildSessionFacts":                true,
	"sessionFactsWith":                 true,
	"observedActivity":                 true,
	"observedTurns":                    true,
	"removalpass.UnitSessionFacts":     true,
	"removalpass.UnitSessionFactsFunc": true,
	"keptByRule":                       true,
	"keptUnitsByRule":                  true,
	"judgeByRule":                      true,
	"removalpass.JudgeByRule":          true,
	"removalpass.Run":                  true,
	"runPass":                          true,
	"removalpass.VerdictPassFunc":      true,
	"removalpass.Verdicts":             true,
	"reapWorkspaceResolved":            true,
	"reapWorkspacePass":                true,
	"reapOpportunistically":            true,
	"reapBeforeDispatch":               true,
	"reapBackstop":                     true,
}

// factReaderUses is every use of a fact reader outside the reader itself,
// as "file:user:reader", and why. A package-level declaration is its own
// user. A new use has to be added here on purpose, which is the point:
// destroy and reset must never start reading the facts that keep a unit.
var factReaderUses = map[string]string{
	"removalpass/removal_facts.go:UnitSessionFacts:sessionlist.ModeFact":             "the removal rule's facts for the pass and the cleanups",
	"removalpass/removal_facts.go:UnitSessionFacts:sessionlist.Hold":                 "the removal rule's facts for the pass and the cleanups",
	"removalpass/removal_facts.go:UnitSessionFacts:sessionlist.LastPersonTurn":       "the removal rule's facts for the pass and the cleanups",
	"sessionlist/activity.go:Activity:sessionlist.LastPersonTurn":                    "the activity document is the person-turn read's answer",
	"sessionlist/activity.go:LastPersonTurn:sessionlist.ScanPersonTurn":              "the person-turn read without its scan",
	"wake_hooks.go:wakePersonTurnOf:sessionlist.ScanPersonTurn":                      "the wake pass restarts its count and holds a quiet period at a person's turn",
	"removalpass/removal_facts.go:UnitSessionFactsFunc:removalpass.UnitSessionFacts": "the seam a test uses to cut the facts read short",
	"removalpass/pass_act.go:TakeUnit:removalpass.UnitSessionFactsFunc":              "the reap pass judges each unit with its sessions' facts",
	"removalpass/pass_act.go:rereadFacts:removalpass.UnitSessionFactsFunc":           "the reap pass reads the facts again before it removes",
	"removalpass/pass_act.go:reread:removalpass.UnitSessionFactsFunc":                "a reap on a mark reads the mark again, voided by session activity",
	"removalpass/pass_over.go:askStoppedUnit:removalpass.UnitSessionFactsFunc":       "the over question's mark is voided by session activity",
	"removalpass/pass_trim.go:trimStoppedUnit:removalpass.UnitSessionFactsFunc":      "the trim judges a stopped unit with its sessions' facts",
	"reap.go:reapWorkspace:runPass":                                                  "the reap pass",
	"reap.go:reapWorkspacePass:runPass":                                              "the reap pass",
	"reap.go:reapWorkspaceResolved:reapWorkspacePass":                                "the reap pass",
	"reap.go:runPass:removalpass.Run":                                                "the reap pass, with the command's own streams",
	"removalpass/verdict_ask.go:VerdictPassFunc:removalpass.Run":                     "the seam a test uses to hand back verdicts of its own",
	"removalpass/verdict_ask.go:Verdicts:removalpass.VerdictPassFunc":                "the one way to a removal verdict",
	"reap.go:runReapVerdicts:removalpass.Verdicts":                                   "niwa reap --verdict-only's preview",
	"reap.go:runReap:reapWorkspacePass":                                              "niwa reap",
	"reap.go:reapOpportunistically:reapWorkspaceResolved":                            "the reap a create or watch runs first",
	"reap.go:reapBeforeDispatch:reapWorkspacePass":                                   "the reap a dispatch runs first",
	"admission_wayout.go:wayOutBlock:runPass":                                        "the admission refusal's preview of what a reap would free",
	"create.go:runCreate:reapOpportunistically":                                      "niwa create reaps first",
	"dispatch.go:runDispatch:reapBeforeDispatch":                                     "niwa dispatch reaps first",
	"watch.go:stageReview:reapOpportunistically":                                     "a watch stage reaps first",
	"removalpass/rollback_rule.go:JudgeByRule:removalpass.UnitSessionFactsFunc":      "the cleanups judge a unit with its sessions' facts",
	"rollback_rule.go:judgeByRule:removalpass.JudgeByRule":                           "the cleanups judge a unit with its sessions' facts",
	"rollback_rule.go:keptByRule:keptUnitsByRule":                                    "the cleanups judge a unit with its sessions' facts",
	"rollback_rule.go:keptUnitsByRule:judgeByRule":                                   "the cleanups judge a unit with its sessions' facts",
	"watch_discard.go:ruleKeeps:judgeByRule":                                         "a watch discard keeps a unit in use, before it stops the session and again before the destroy",
	"dispatch.go:runDispatch:keptByRule":                                             "a failed dispatch's rollback keeps a unit in use",
	"watch.go:discardStagedRecord:keptByRule":                                        "a watch pass's discard keeps a unit in use",
	"watch.go:discardStagedRecord:keptUnitsByRule":                                   "a watch pass keeps a document session whose instance is in use, and words the line itself",
	"watch.go:stageReview:keptByRule":                                                "a watch stage that fails keeps a unit in use",
	"watch_documents.go:Stage:reapOpportunistically":                                 "a watch document stage reaps first, as a review stage does",
	"watch_documents.go:Stage:keptByRule":                                            "a watch document stage that fails keeps a unit in use",
	"session_facts.go:sessionFactsWith:sessionlist.ModeFact":                         "the facts document niwa session facts prints",
	"session_facts.go:sessionFactsWith:sessionlist.Hold":                             "the facts document niwa session facts prints",
	"session_facts.go:buildSessionFacts:sessionFactsWith":                            "the facts document niwa session facts prints",
	"session_facts.go:buildSessionFacts:sessionlist.Activity":                        "the facts document niwa session facts prints",
	"session_facts.go:sessionFactsCommand:buildSessionFacts":                         "niwa session facts",
	"session_facts.go:reviewFactsCommand:sessionlist.Activity":                       "the facts document niwa sessions <target> prints for a staged review",
	"sessionlist/rows.go:ListWorkspaceSessions:sessionlist.Hold":                     "niwa sessions rows",
	"sessionlist/rows.go:ListWorkspaceSessions:sessionlist.ModeFact":                 "niwa sessions rows",
	"sessionlist/rows.go:ListWorkspaceSessions:sessionlist.Activity":                 "niwa sessions rows",
	"observe.go:observerFacts:sessionFactsWith":                                      "the observer's per-session record",
	"observe.go:observerFacts:observedActivity":                                      "the observer's per-session record",
	"observe.go:observerBringBackFacts:sessionFactsWith":                             "the observer's record of a stopped or stalled session",
	"observe.go:observerBringBackFacts:observedActivity":                             "the observer leaves a stopped or stalled session alone after a person's turn",
	"observe.go:observedActivity:observedTurns":                                      "a session's turns under each of its two ids",
	"observe.go:observedTurns:sessionlist.ScanPersonTurn":                            "a session's turns under one id",
	"answers_mode.go:modeOwnFacts:sessionlist.ModeFact":                              "the workspace mode command's request carries niwa's own record",
	"answers_mode.go:modeOwnFacts:observedActivity":                                  "the workspace mode command's request carries a person's activity",
	"stop.go:stopCommand:sessionlist.Hold":                                           "niwa stop reports a wait record it leaves in place",
	"resume.go:runResume:sessionlist.Hold":                                           "niwa resume reports a wait record",
}

// readerPackages are the engine packages that define fact readers. A reader
// of one is listed with its package's name, which its own files leave out.
var readerPackages = []string{"removalpass", "sessionlist"}

// Every use of a fact reader in the non-test code of the package and its
// engines, in a function body or a package-level declaration, is on the list
// above, and every entry on the list is still used.
func TestSessionFactReadersHaveOnlyKnownCallers(t *testing.T) {
	uses := factReaderUsesIn(t, commandSources(t))
	for _, key := range bypassReaderEntries(factReaderUses) {
		t.Errorf("factReaderUses lists %s; destroy, reset and cleanup must never read the facts that keep a unit", key)
	}
	for key := range uses {
		if _, ok := factReaderUses[key]; !ok {
			t.Errorf("%s uses %s, which reads the session facts that keep a unit, and isn't on factReaderUses; destroy and reset must never read them", key[:strings.LastIndex(key, ":")], key[strings.LastIndex(key, ":")+1:])
		}
	}
	for key := range factReaderUses {
		if !uses[key] {
			t.Errorf("factReaderUses lists %s, which is no longer used", key)
		}
	}
}

// The guard sees a use wherever it sits: a stray caller of each reader, in a
// function body, a method, a closure and a package-level value, is reported
// with its file and function, and nothing on the allowlist covers it.
// bypassReaderEntries returns the allowlist entries that would let destroy,
// reset or cleanup read the facts: the file or the function names one of
// them, in any case.
func bypassReaderEntries(uses map[string]string) []string {
	var found []string
	for key := range uses {
		parts := strings.SplitN(key, ":", 3)
		if len(parts) != 3 {
			found = append(found, key)
			continue
		}
		file, fn := strings.ToLower(path.Base(parts[0])), strings.ToLower(parts[1])
		for _, bypass := range []string{"destroy", "reset", "cleanup"} {
			if strings.HasPrefix(file, bypass) || strings.Contains(fn, bypass) {
				found = append(found, key)
				break
			}
		}
	}
	return found
}

func TestBypassReaderEntriesNamesTheFunctionNotOnlyTheFile(t *testing.T) {
	uses := map[string]string{
		"instance_remove.go:runDestroy:removalpass.UnitSessionFactsFunc":    "",
		"apply.go:resetStale:keptByRule":                                    "",
		"cleanup.go:runCleanup:sessionlist.Hold":                            "",
		"main.go:CleanupAll:sessionlist.ModeFact":                           "",
		"removalpass/destroy.go:Scan:sessionlist.ModeFact":                  "",
		"removalpass/pass_act.go:TakeUnit:removalpass.UnitSessionFactsFunc": "",
	}
	got := map[string]bool{}
	for _, k := range bypassReaderEntries(uses) {
		got[k] = true
	}
	for k := range uses {
		want := k != "removalpass/pass_act.go:TakeUnit:removalpass.UnitSessionFactsFunc"
		if got[k] != want {
			t.Errorf("bypassReaderEntries on %s: reported %v, want %v", k, got[k], want)
		}
	}
}

func TestSessionFactReadersGuardFindsAStrayCaller(t *testing.T) {
	uses := factReaderUsesIn(t, []string{filepath.Join("testdata", "fact_reader_guard", "stray.go")})
	stray := filepath.Join("testdata", "fact_reader_guard", "stray.go")
	for _, key := range []string{
		stray + ":destroyLike:sessionlist.ModeFact",
		stray + ":destroyLike:sessionlist.Hold",
		stray + ":resetLike:sessionlist.Activity",
		stray + ":resetLike:buildSessionFacts",
		stray + ":closureLike:removalpass.UnitSessionFacts",
		stray + ":cleanupLike:removalpass.UnitSessionFactsFunc",
		stray + ":cleanupLike:runPass",
		stray + ":passLike:reapWorkspaceResolved",
		stray + ":passLike:reapOpportunistically",
		stray + ":strayValue:keptByRule",
		stray + ":strayBackstop:reapBackstop",
	} {
		if !uses[key] {
			t.Errorf("the guard missed %s; it found %v", key, uses)
		}
		if _, ok := factReaderUses[key]; ok {
			t.Errorf("%s is on the allowlist", key)
		}
	}
}

// factReaderUsesIn is every use of a fact reader in files, as
// "file:user:reader", outside the reader's own declaration. A file of an
// engine's package is named with its directory, and its readers as this
// package names them.
func factReaderUsesIn(t *testing.T, files []string) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	uses := map[string]bool{}
	var check func(file, user string, node ast.Node)
	check = func(file, user string, node ast.Node) {
		// own is the package of readerPackages that file is of, if any.
		own := path.Dir(file)
		if !slices.Contains(readerPackages, own) {
			own = ""
		}
		ast.Inspect(node, func(n ast.Node) bool {
			name := ""
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := n.X.(*ast.Ident); ok && slices.Contains(readerPackages, pkg.Name) {
					name = pkg.Name + "." + n.Sel.Name
				}
				if own != "" {
					// The selected name is another package's, or a field:
					// a reader of own is called by its bare name here.
					if factReaders[name] {
						uses[file+":"+user+":"+name] = true
					}
					check(file, user, n.X)
					return false
				}
			case *ast.KeyValueExpr:
				if _, ok := n.Key.(*ast.Ident); ok && own != "" {
					check(file, user, n.Value)
					return false
				}
			case *ast.Ident:
				name = n.Name
				if own != "" {
					name = own + "." + name
				}
			}
			if factReaders[name] && name != user && name != own+"."+user {
				uses[file+":"+user+":"+name] = true
			}
			return true
		})
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(filepath.ToSlash(name), "../")
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body != nil {
					check(name, d.Name.Name, d.Body)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, n := range vs.Names {
						if i < len(vs.Values) {
							check(name, n.Name, vs.Values[i])
						}
					}
				}
			}
		}
	}
	return uses
}
