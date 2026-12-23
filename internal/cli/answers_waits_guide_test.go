package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/wake"
)

// The guide's example waits command, copied as written and run against a
// koto stand-in: it prints the session's own wait when the harness-session
// read shows one, reads the review's anchor only when that read succeeds and
// shows no wait, and keeps a failed first read a failure.
func TestWaitsGuideExampleWorks(t *testing.T) {
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq isn't installed; the guide's example needs it")
	}
	sid := answerTestSession
	own := waitsTestDoc(sid)
	none := `{"armed":false,"needs":[],"reason":"none-declared","session":null,"v":1,"wait":null}`
	anchored := `{"v":1,"session":"anchor-` + sid + `","wait":{"id":"w-2","harness_session":null,"activity_hook":"host","ended_by":"niwa","items":[{"kind":"need","needs":["u/d2"],"met":true}],"ended_at":null},"needs":[]}`
	noAnchor := `{"error":{"code":"no_anchor","message":"no anchor for harness session"},"v":1}`
	cases := []struct {
		name       string
		harness    string
		harnessRC  int
		wantKind   wake.AnswerKind
		wantWait   string
		wantFailed bool
		wantAnchor bool
	}{
		{name: "the session's own wait", harness: own, wantKind: wake.InEffect, wantWait: "w-1"},
		{name: "no own wait, the review's anchor", harness: none, wantKind: wake.InEffect, wantWait: "w-2", wantAnchor: true},
		{name: "a failed first read", harness: noAnchor, harnessRC: 1, wantFailed: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			calls := filepath.Join(dir, "calls")
			fake := "#!/bin/sh\n" +
				"printf '%s\\n' \"$*\" >> '" + calls + "'\n" +
				"if [ \"$3\" = --harness-session ]; then printf '%s\\n' '" + c.harness + "'; exit " + strconv.Itoa(c.harnessRC) + "; fi\n" +
				"if [ \"$3\" = anchor-" + sid + " ]; then printf '%s\\n' '" + anchored + "'; exit 0; fi\n" +
				"exit 3\n"
			if err := os.WriteFile(filepath.Join(bin, "koto"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(jq, filepath.Join(bin, "jq")); err != nil {
				t.Fatal(err)
			}
			script := filepath.Join(dir, "waits.sh")
			if err := os.WriteFile(script, []byte(guideExample(t, "waits-command")), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(script)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
			cmd.Stdin = strings.NewReader(`{"schema":"niwa.session.question/v1","question":"waits","session_id":"` + sid + `"}`)
			var out bytes.Buffer
			cmd.Stdout = &out
			runErr := cmd.Run()
			logged, _ := os.ReadFile(calls)
			if got := strings.Contains(string(logged), "anchor-"+sid); got != c.wantAnchor {
				t.Fatalf("anchor read = %v, want %v; calls:\n%s", got, c.wantAnchor, logged)
			}
			if c.wantFailed {
				if runErr == nil || out.Len() != 0 {
					t.Fatalf("a failed first read gave %v and printed %q; want a failure that prints nothing", runErr, out.String())
				}
				return
			}
			if runErr != nil {
				t.Fatalf("the script failed: %v", runErr)
			}
			a := wake.ReadWaits(out.Bytes(), sid)
			if a.Kind != c.wantKind || a.WaitID != c.wantWait {
				t.Fatalf("read %+v from %q, want %v %s", a, out.String(), c.wantKind, c.wantWait)
			}
		})
	}
}
