package cli

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The niwa instance state-path tests run in the mode fixture's workspace: one
// dispatched session (modeTestSession), here given a caller key, and a
// second one (modeTestOther) with a key of its own.

const (
	statePathOwnKey   = "1111111111111111111111111111111111111111111111111111111111111111"
	statePathOtherKey = "2222222222222222222222222222222222222222222222222222222222222222"
	// statePathNewID is an id no mapping records: a session resumed under
	// a new id before niwa resume re-keys it.
	statePathNewID = "eeeeeeee-1111-4222-8333-444444444444"
)

// newStatePathFixture is the mode fixture with each session's mapping
// recording the hash of its caller key (keyless leaves modeTestSession's
// out), and the working directory at the workspace root.
func newStatePathFixture(t *testing.T, keyless bool) *modeFixture {
	t.Helper()
	f := newModeFixture(t, "auto")
	m, err := workspace.ReadSessionMapping(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if !keyless {
		m.CallerKeySHA256 = callerKeyHash(statePathOwnKey)
	}
	sessionsMapping(t, f.root, m)
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID:       modeTestOther,
		InstanceName:    "inst-other",
		InstancePath:    filepath.Join(f.root, "inst-other"),
		Agent:           "claude",
		Created:         modeTestWrittenAt,
		Origin:          workspace.MappingOriginDispatch,
		DispatchMode:    "auto",
		CallerKeySHA256: callerKeyHash(statePathOtherKey),
	})
	t.Setenv(config.ResumedFromEnv, "")
	t.Setenv(config.CallerKeyEnv, "")
	t.Chdir(f.root)
	return f
}

// writeState gives id a state file with a ledger entry.
func (f *modeFixture) writeState(t *testing.T, id string) string {
	t.Helper()
	if err := workspace.AppendSessionLedger(t.Context(), f.root, id, "test", workspace.LedgerKindRetask, modeTestWrittenAt); err != nil {
		t.Fatal(err)
	}
	p, _ := workspace.SessionStatePath(f.root, id)
	return p
}

func (f *modeFixture) stateFile(id string) string {
	p, _ := workspace.SessionStatePath(f.root, id)
	return p
}

// runStatePath runs niwa instance state-path with args and returns standard
// output, standard error and the error.
func runStatePath(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := newInstanceStatePathCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// statePathJSON runs the command under --json and decodes its document.
func statePathJSON(t *testing.T) (statePathDoc, string) {
	t.Helper()
	out, errOut, err := runStatePath(t, "--json")
	if err != nil {
		t.Fatalf("state-path: %v (%s)", err, out)
	}
	if !strings.HasPrefix(out, `{"schema":"niwa.instance.statepath/v1",`) {
		t.Fatalf("not a niwa.instance.statepath/v1 document with schema first: %q", out)
	}
	var doc statePathDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	return doc, errOut
}

func wantStatePath(t *testing.T, doc statePathDoc, own, path, resumedFrom string, exists bool) {
	t.Helper()
	want := statePathDoc{Schema: clidoc.KindStatePath, SessionID: own, Path: path, ResumedFrom: resumedFrom, Exists: exists}
	if doc != want {
		t.Errorf("document = %+v\nwant       %+v", doc, want)
	}
}

// A session reads its own file when it has one, whatever the variable names.
func TestStatePathOwnFileWins(t *testing.T) {
	f := newStatePathFixture(t, false)
	own := f.writeState(t, modeTestSession)
	f.writeState(t, modeTestOther)
	t.Setenv(waitSessionEnv(), modeTestSession)
	t.Setenv(config.ResumedFromEnv, modeTestOther)
	t.Setenv(config.CallerKeyEnv, statePathOtherKey)
	doc, _ := statePathJSON(t)
	wantStatePath(t, doc, modeTestSession, own, "", true)

	out, _, err := runStatePath(t)
	if err != nil || out != own+"\n" {
		t.Errorf("text output = %q, %v; want the path on one line", out, err)
	}
}

// A session resumed under a new id that holds the recorded session's caller
// key reads the recorded id's file until resume moves it, then its own.
func TestStatePathFollowsTheVariableWithTheKey(t *testing.T) {
	f := newStatePathFixture(t, false)
	from := f.writeState(t, modeTestSession)
	t.Setenv(waitSessionEnv(), statePathNewID)
	t.Setenv(config.ResumedFromEnv, modeTestSession)
	t.Setenv(config.CallerKeyEnv, statePathOwnKey)
	doc, errOut := statePathJSON(t)
	wantStatePath(t, doc, statePathNewID, from, modeTestSession, true)
	if errOut != "" {
		t.Errorf("a followed variable printed %q on standard error", errOut)
	}

	// Once resume has moved the file, the session's own file is the answer.
	if err := workspace.MoveSessionState(t.Context(), f.root, modeTestSession, statePathNewID, "test"); err != nil {
		t.Fatal(err)
	}
	doc, _ = statePathJSON(t)
	wantStatePath(t, doc, statePathNewID, f.stateFile(statePathNewID), "", true)
}

// The variable names a session whose file is missing: the caller's own
// file, missing too, is the answer.
func TestStatePathMissingResumedFileFallsBackToOwn(t *testing.T) {
	f := newStatePathFixture(t, false)
	t.Setenv(waitSessionEnv(), statePathNewID)
	t.Setenv(config.ResumedFromEnv, modeTestSession)
	t.Setenv(config.CallerKeyEnv, statePathOwnKey)
	doc, _ := statePathJSON(t)
	wantStatePath(t, doc, statePathNewID, f.stateFile(statePathNewID), "", false)
}

// A forged NIWA_RESUMED_FROM naming another mapped session is ignored, and
// the caller's own file is printed: with the caller's own key, with a key
// no mapping records, with no key, and with a value that isn't an id.
func TestStatePathIgnoresAForgedVariable(t *testing.T) {
	cases := []struct {
		name, own, from, key, note string
	}{
		{"the caller's own key", modeTestSession, modeTestOther, statePathOwnKey, "another session"},
		{"a resumed caller's own key", statePathNewID, modeTestOther, statePathOwnKey, "another session"},
		{"a key no mapping records", statePathNewID, modeTestOther, strings.Repeat("3", 64), "matches no session"},
		{"a key of the wrong shape", statePathNewID, modeTestOther, "not-a-key", "isn't one niwa dispatch mints"},
		{"no key", statePathNewID, modeTestOther, "", "no caller key is set"},
		{"not a session id", statePathNewID, "../" + modeTestOther, statePathOwnKey, "doesn't hold a session id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatePathFixture(t, false)
			f.writeState(t, modeTestOther)
			t.Setenv(waitSessionEnv(), tc.own)
			t.Setenv(config.ResumedFromEnv, tc.from)
			t.Setenv(config.CallerKeyEnv, tc.key)
			doc, errOut := statePathJSON(t)
			wantStatePath(t, doc, tc.own, f.stateFile(tc.own), "", false)
			if !strings.Contains(errOut, config.ResumedFromEnv+" is ignored") || !strings.Contains(errOut, tc.note) {
				t.Errorf("standard error = %q, want a note naming %q", errOut, tc.note)
			}
		})
	}
}

// A keyless caller gets its own file, with no fallback through the resume
// tie, even where the agent's record ties its new id to the recorded one.
func TestStatePathKeylessCallerGetsItsOwnFile(t *testing.T) {
	f := newStatePathFixture(t, true)
	f.writeState(t, modeTestSession)
	inst := filepath.Join(f.root, "inst-mode")
	if err := os.MkdirAll(inst, 0o700); err != nil {
		t.Fatal(err)
	}
	resumedRecordDir(t, modeTestSession, statePathNewID, inst)
	// The resume tie holds: niwa's writers would find the recorded id.
	if original, _, ok := resumedTie(statePathNewID, inst, f.root); !ok || original != modeTestSession {
		t.Fatalf("resumedTie = %q, %v; the fixture should tie the new id to the recorded one", original, ok)
	}
	t.Setenv(waitSessionEnv(), statePathNewID)
	t.Setenv(config.ResumedFromEnv, modeTestSession)
	doc, errOut := statePathJSON(t)
	wantStatePath(t, doc, statePathNewID, f.stateFile(statePathNewID), "", false)
	if !strings.Contains(errOut, "no caller key is set") {
		t.Errorf("standard error = %q, want the missing key named", errOut)
	}
}

func TestStatePathRefusals(t *testing.T) {
	t.Run("no session id", func(t *testing.T) {
		newStatePathFixture(t, false)
		out, _, err := runStatePath(t, "--json")
		assertStatePathRefused(t, err, out, clidoc.ReasonUnboundSession)
	})
	t.Run("a malformed session id", func(t *testing.T) {
		newStatePathFixture(t, false)
		t.Setenv(waitSessionEnv(), "../x")
		out, _, err := runStatePath(t, "--json")
		assertStatePathRefused(t, err, out, clidoc.ReasonUnboundSession)
	})
	t.Run("outside a workspace", func(t *testing.T) {
		newStatePathFixture(t, false)
		t.Setenv(waitSessionEnv(), modeTestSession)
		t.Chdir(canonicalTempDir(t))
		out, _, err := runStatePath(t, "--json")
		assertStatePathRefused(t, err, out, clidoc.ReasonNotInWorkspace)
	})
	t.Run("an argument", func(t *testing.T) {
		newStatePathFixture(t, false)
		t.Setenv(waitSessionEnv(), modeTestSession)
		out, _, err := runStatePath(t, "--json", "extra")
		assertStatePathRefused(t, err, out, clidoc.ReasonUsage)
		if wsExitCode(err) != 2 {
			t.Errorf("exit %d, want 2", wsExitCode(err))
		}
	})
	t.Run("an unknown flag", func(t *testing.T) {
		newStatePathFixture(t, false)
		t.Setenv(waitSessionEnv(), modeTestSession)
		out, _, err := runStatePath(t, "--json", "--nope")
		assertStatePathRefused(t, err, out, clidoc.ReasonUsage)
		if wsExitCode(err) != 2 {
			t.Errorf("exit %d, want 2", wsExitCode(err))
		}
	})
}

func assertStatePathRefused(t *testing.T, err error, out, word string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no refusal, output %q", out)
	}
	doc := decodeRefusal(t, []byte(out))
	if doc.Command != statePathCommand || doc.Reason != word {
		t.Errorf("refusal = %+v, want command %q, reason %q", doc, statePathCommand, word)
	}
}

// No writer resolves its target through NIWA_RESUMED_FROM or state-path. A
// mode write from a caller that names another session in the variable, and
// holds that session's key, writes its own session's file; a retask's ledger
// entry goes to the session it targets; a caller whose id has no mapping is
// refused, whatever the variable names, and writes nothing.
func TestNoWriterFollowsTheResumeVariable(t *testing.T) {
	t.Run("a mapped caller writes its own file", func(t *testing.T) {
		f := newStatePathFixture(t, false)
		other := f.writeState(t, modeTestOther)
		before, _ := os.ReadFile(other)
		// A person switches the session to interactive from outside, so the
		// session's own switch to auto below changes something.
		if out, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
			t.Fatalf("mode set from outside: %v (%s)", err, out)
		}
		t.Setenv(waitSessionEnv(), modeTestSession)
		t.Setenv(config.ResumedFromEnv, modeTestOther)
		t.Setenv(config.CallerKeyEnv, statePathOtherKey)
		out, err := f.set(t, "auto", "--json")
		if err != nil {
			t.Fatalf("mode set auto: %v (%s)", err, out)
		}
		if doc := decodeModeDoc(t, out); !doc.Changed || doc.Session.SessionID != modeTestSession {
			t.Errorf("document = %+v, want the caller's own session changed", doc)
		}
		st, err := workspace.ReadSessionState(f.root, modeTestSession)
		if err != nil || st.Mode == nil || st.Mode.Value != "auto" {
			t.Errorf("the caller's own state = %+v, %v; want mode auto", st, err)
		}
		if after, _ := os.ReadFile(other); !bytes.Equal(before, after) {
			t.Errorf("the session the variable names was written:\nbefore %s\nafter  %s", before, after)
		}
	})
	t.Run("a retask ledger entry goes to the target's own file", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		// Another dispatched session with a key and a state file of its own,
		// which the variable names and whose key the caller holds.
		sessionsMapping(t, rf.root, workspace.SessionMapping{
			SessionID:       modeTestOther,
			InstanceName:    "inst-other",
			InstancePath:    filepath.Join(rf.root, "inst-other"),
			Agent:           "claude",
			Created:         modeTestWrittenAt,
			Origin:          workspace.MappingOriginDispatch,
			CallerKeySHA256: callerKeyHash(statePathOtherKey),
		})
		if err := workspace.AppendSessionLedger(t.Context(), rf.root, modeTestOther, "test", workspace.LedgerKindObserve, modeTestWrittenAt); err != nil {
			t.Fatal(err)
		}
		other, _ := workspace.SessionStatePath(rf.root, modeTestOther)
		before, _ := os.ReadFile(other)
		t.Setenv(config.ResumedFromEnv, modeTestOther)
		t.Setenv(config.CallerKeyEnv, statePathOtherKey)
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
		}
		ledger := ledgerOf(t, rf.root, resumeTestSessionID)
		if len(ledger) != 1 || ledger[0].Kind != workspace.LedgerKindRetask {
			t.Errorf("the target's ledger = %+v, want one retask entry", ledger)
		}
		if after, _ := os.ReadFile(other); !bytes.Equal(before, after) {
			t.Errorf("the session the variable names was written:\nbefore %s\nafter  %s", before, after)
		}
	})
	t.Run("an unmapped caller writes nothing", func(t *testing.T) {
		f := newStatePathFixture(t, false)
		from := f.writeState(t, modeTestSession)
		before, _ := os.ReadFile(from)
		t.Setenv(waitSessionEnv(), statePathNewID)
		t.Setenv(config.ResumedFromEnv, modeTestSession)
		t.Setenv(config.CallerKeyEnv, statePathOwnKey)
		out, err := f.set(t, "auto", "--json")
		assertModeRefused(t, err, out, clidoc.ReasonUnboundSession)
		if after, _ := os.ReadFile(from); !bytes.Equal(before, after) {
			t.Errorf("the session the variable names was written:\nbefore %s\nafter  %s", before, after)
		}
		if _, err := os.Lstat(f.stateFile(statePathNewID)); err == nil {
			t.Error("a refused write created a state file under the caller's id")
		}
	})
}

// The write paths resolve their target through mappings and the resume tie
// only: in niwa's own code, NIWA_RESUMED_FROM is read by state-path alone,
// and nothing outside state-path calls into it. The variable is otherwise
// only defined, set on a prompted resume's launch and dropped from every
// inherited environment. The scan also catches the name built up from parts
// (any literal holding NIWA_RESUMED or RESUMED_FROM, as an environment walk
// matching a prefix would). A new reference anywhere fails this test, so a
// writer can't start following the variable unnoticed.
func TestNoWriterResolvesThroughTheResumeVariable(t *testing.T) {
	allowed := map[string]bool{
		// The definition.
		"internal/config/session.go: (package level)": true,
		// Set on a prompted resume's launch.
		"internal/cli/resume.go: runResume": true,
		// Dropped from every inherited environment.
		"internal/cli/dispatch_env.go: shapeLaunchEnv": true,
		// state-path itself: its registration, its help text, the command
		// and the reader.
		"internal/cli/instance_state_path.go: init":                    true,
		"internal/cli/instance_state_path.go: newInstanceStatePathCmd": true,
		"internal/cli/instance_state_path.go: runInstanceStatePath":    true,
		"internal/cli/instance_state_path.go: instanceStatePath":       true,
		"internal/cli/instance_state_path.go: resolveStatePath":        true,
	}
	moduleRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(moduleRoot, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(moduleRoot, path)
			for _, use := range resumeVariableUses(t, path) {
				found = append(found, filepath.ToSlash(rel)+": "+use)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(found)
	seen := map[string]bool{}
	for _, f := range found {
		seen[f] = true
		if !allowed[f] {
			t.Errorf("%s refers to NIWA_RESUMED_FROM or state-path; a writer must resolve its target through mappings and the resume tie only", f)
		}
	}
	for _, want := range []string{
		"internal/cli/instance_state_path.go: instanceStatePath",
		"internal/cli/resume.go: runResume",
		"internal/cli/dispatch_env.go: shapeLaunchEnv",
	} {
		if !seen[want] {
			t.Errorf("found no reference in %s; the scan is broken or the code moved (found %v)", want, found)
		}
	}
}

// stateReaderNames are the identifiers that lead into state-path's reading:
// the variable's constant and the command's functions.
var stateReaderNames = map[string]bool{
	"ResumedFromEnv":          true,
	"resolveStatePath":        true,
	"instanceStatePath":       true,
	"runInstanceStatePath":    true,
	"newInstanceStatePathCmd": true,
}

// resumeVariableUses names the function holding each reference in the file
// at path to one of stateReaderNames, or each string literal holding
// NIWA_RESUMED or RESUMED_FROM; references outside any function read
// "(package level)".
func resumeVariableUses(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var uses []string
	enclosing := func(pos token.Pos) string {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Pos() <= pos && pos < fn.End() {
				return fn.Name.Name
			}
		}
		return "(package level)"
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.Ident:
			if stateReaderNames[v.Name] {
				uses = append(uses, enclosing(v.Pos()))
			}
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				if s, err := strconv.Unquote(v.Value); err == nil && (strings.Contains(s, "NIWA_RESUMED") || strings.Contains(s, "RESUMED_FROM")) {
					uses = append(uses, enclosing(v.Pos()))
				}
			}
		}
		return true
	})
	return uses
}

// An entry counts as present only when niwa could look at it: a path in a
// directory niwa can't search reads as absent, not as a file that's there.
func TestStatePathPresentNeedsALook(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "x.json")
	if statePathPresent(file) {
		t.Error("a missing file reads as present")
	}
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !statePathPresent(file) {
		t.Error("a file that is there reads as absent")
	}
	if os.Geteuid() == 0 {
		t.Skip("permissions don't hold for root")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if statePathPresent(file) {
		t.Error("a file niwa can't look at reads as present")
	}
}
