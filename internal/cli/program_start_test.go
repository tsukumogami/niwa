package cli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa's two start hooks mark a start of a session a program holds, each for
// its own place: a first start and a resume, and neither a clear nor a
// compaction. A first start is no resume in the session's state. A session no
// program holds gets no mark, and neither does a start with no id, as every start
// of a dispatched session is. The hooks print nothing about it.
func TestStartHooksMarkAHeldSessionsStarts(t *testing.T) {
	f := newStatePathFixture(t, false)
	inst := f.hookInstance(t)
	t.Setenv("CLAUDE_PROJECT_DIR", inst)
	if err := launchreg.WritePending(inst); err != nil {
		t.Fatal(err)
	}
	key, err := launchreg.NewCallerKey()
	if err != nil {
		t.Fatal(err)
	}
	const dispatchID = "0a0a0a0a-0a0a-4a0a-8a0a-0a0a0a0a0a0a"
	if err := launchreg.Register(t.Context(), launchreg.Registering{
		Root: f.root, Instance: inst, SessionID: lifecycleNewID, DispatchID: dispatchID,
		CallerKey: key, Agent: "claude", Program: holdTestProgram, CopyID: "copy-1",
	}); err != nil {
		t.Fatal(err)
	}
	both := []launchreg.Place{launchreg.PlaceFolder, launchreg.PlaceLaunch}
	var marks []string // every file the hooks should have left so far
	for i, c := range []struct {
		session, source string
		noID, marked    bool
	}{
		{session: lifecycleNewID, source: "startup", marked: true},
		{session: lifecycleNewID, source: "resume", marked: true},
		{session: lifecycleNewID, source: "clear"},
		{session: lifecycleNewID, source: "compact"},
		{session: lifecycleNewID, source: "startup", noID: true},
		{session: modeTestSession, source: "startup"},
	} {
		startID := strings.Repeat("0123456789abcdef"[i:i+1], 32)
		t.Setenv(config.StartIDEnv, startID)
		if c.noID {
			os.Unsetenv(config.StartIDEnv)
		}
		want := both
		check := func(hook string) {
			t.Helper()
			missing, err := launchreg.MissingMarks(f.root, inst, lifecycleNewID, dispatchID, startID)
			if err != nil || !slices.Equal(missing, want) {
				t.Errorf("%s of %s: after %s the marks missing are %q, %v; want %q", c.source, c.session, hook, missing, err, want)
			}
			// A mark left by mistake can be under any name.
			entries, err := os.ReadDir(filepath.Join(workspace.LaunchDir(f.root), launchreg.StartsDirName))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			var found []string
			for _, e := range entries {
				found = append(found, e.Name())
			}
			slices.Sort(marks)
			if !slices.Equal(found, marks) {
				t.Errorf("%s of %s: after %s the marks are %q, want %q", c.source, c.session, hook, found, marks)
			}
		}
		said := runInstanceContextCmd(t, inst, instanceHookPayload{HookEventName: "SessionStart", SessionID: c.session, Cwd: inst, Source: c.source})
		if strings.Contains(said, startID) {
			t.Errorf("the session is told its start's id:\n%s", said)
		}
		if c.marked {
			want = both[1:]
			marks = append(marks, c.session+"."+startID+".folder")
		}
		check("the folder's hook")
		var out bytes.Buffer
		payload := strings.Replace(resumePayload(c.session, inst), `"resume"`, `"`+c.source+`"`, 1)
		runResumedHook(t.Context(), strings.NewReader(payload), &out, time.Now())
		if out.Len() != 0 {
			t.Errorf("%s: the launch's hook says %q", c.source, out.String())
		}
		if c.marked {
			want = nil
			marks = append(marks, c.session+"."+startID+".launch")
		}
		check("the launch's hook")
		if _, resumed := hookLedger(t, f.root, c.session); resumed != (i >= 1) && c.session == lifecycleNewID {
			t.Errorf("after a %s the session's state is there: %v", c.source, resumed)
		}
	}
	if _, resumed := hookLedger(t, f.root, modeTestSession); resumed {
		t.Error("a first start is recorded as a resume")
	}
}
