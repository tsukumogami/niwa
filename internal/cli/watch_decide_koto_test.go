package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

const decideKotoTemplate = `---
name: draft
version: "1.0"
initial_state: write
states:
  write:
    accepts:
      ready:
        type: boolean
        required: true
    transitions:
      - target: done
        when:
          ready: true
  done:
    terminal: true
---

## write

Write the draft.

## done

Done.
`

// A whole decide with a real koto in the supported range, when one is
// installed: the staged session's workflows and its question are koto's own.
// koto status then names the template it reads each workflow with, and for
// decided/ that is the copy's own, with live/ gone.
func TestDecideWithInstalledKoto(t *testing.T) {
	bin, err := exec.LookPath("koto")
	if err != nil {
		t.Skip("no koto on PATH")
	}
	for _, verb := range []string{"accept", "discard"} {
		t.Run(verb, func(t *testing.T) {
			f := setupDecide(t)
			env := kotoEnv{Home: f.home, KotoHome: f.store.Live, WorkflowsDir: t.TempDir(), Dir: f.inst}
			koto := func(args ...string) string {
				t.Helper()
				out, code, err := runKotoFixed(context.Background(), bin, env, args...)
				if err != nil || code != 0 {
					t.Fatalf("koto %s: exit %d, %v\n%s", strings.Join(args, " "), code, err, out)
				}
				return string(out)
			}
			stubKotoVersion(t, strings.TrimSpace(koto("version")))
			if err := watch.CheckKotoVersion(context.Background()); err != nil {
				t.Skipf("the installed koto is outside the range: %v", err)
			}
			lookKoto = func() (string, error) { return bin, nil }
			decideRunKoto = runKotoFixed

			for _, dir := range []string{"sessions", "cache"} {
				if err := os.RemoveAll(filepath.Join(f.store.Live, dir)); err != nil {
					t.Fatal(err)
				}
			}
			template := filepath.Join(f.inst, "work.md")
			writeDecideFile(t, template, decideKotoTemplate)
			staged := f.rec.StagedSession
			koto("init", staged, "--template", template)
			koto("init", decideTestRaiser, "--template", template, "--dispatched-by", staged)
			koto("decisions", "record", decideTestRaiser, "--kind", "escalate", "--outcome", "escalated",
				"--subject", "question=draft", "--subject", "text=Is the draft ready?",
				"--subject", "recipient=session:"+staged, "--by", "session")

			if _, _, err := runDecide(t, false, decideTestHandle, verb); err != nil {
				t.Fatalf("decide: %v", err)
			}
			if f.loadRec(t).Decided == nil {
				t.Fatal("the staged record isn't marked decided")
			}

			unsealDecide(f.store.Live)
			if err := os.RemoveAll(f.store.Live); err != nil {
				t.Fatal(err)
			}
			env.KotoHome = f.store.Decided()
			for _, session := range []string{staged, decideTestRaiser} {
				var got struct {
					TemplatePath string `json:"template_path"`
				}
				if err := json.Unmarshal([]byte(koto("status", session)), &got); err != nil {
					t.Fatal(err)
				}
				if dir := filepath.Dir(got.TemplatePath); dir != filepath.Join(f.store.Decided(), "cache") {
					t.Errorf("koto reads %s with the template %s, want one in decided/cache", session, got.TemplatePath)
				}
			}
		})
	}
}
