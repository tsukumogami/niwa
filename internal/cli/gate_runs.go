package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// The gate reads a re-run's or a dispatch's workflow from GitHub inside its
// own watchdog (1.5 s, up to 2.7 s with a look through a folder): every lookup
// of one call shares gateRunLookupBudget, and a gh call past gateRunLookupMax
// isn't made. A lookup that can't finish in time fails, and the command is
// decided as it was before the lookup existed.
var (
	gateRunLookupBudget = time.Second
	gateRunLookupMax    = 6
)

// ghRunLookup returns a lookup that reads runs with the gh on PATH, the one
// the command itself would run. It reads only: GET on a job, a run and a
// workflow.
func ghRunLookup() gate.RunLookup {
	deadline := time.Now().Add(gateRunLookupBudget)
	calls := 0
	type result struct {
		info gate.RunInfo
		ok   bool
	}
	seen := map[shellops.RunTarget]result{}
	// read finds the workflow a target names and reads it. A run's own name
	// is its run-name, which the workflow can set to anything, so the name
	// that's matched is the workflow's, read from the workflow itself.
	read := func(t shellops.RunTarget) (gate.RunInfo, bool) {
		workflow := t.Workflow
		if workflow == "" {
			runID := t.ID
			if t.Job {
				var job struct {
					RunID json.Number `json:"run_id"`
				}
				if !ghAPIGet(t, "actions/jobs/"+t.ID, &calls, deadline, &job) {
					return gate.RunInfo{}, false
				}
				runID = job.RunID.String()
				if !allDigitsID(runID) {
					return gate.RunInfo{}, false
				}
			}
			var run struct {
				WorkflowID json.Number `json:"workflow_id"`
			}
			if !ghAPIGet(t, "actions/runs/"+runID, &calls, deadline, &run) {
				return gate.RunInfo{}, false
			}
			workflow = run.WorkflowID.String()
			if !allDigitsID(workflow) {
				return gate.RunInfo{}, false
			}
		}
		var wf struct {
			Path string `json:"path"`
			Name string `json:"name"`
		}
		if !ghAPIGet(t, "actions/workflows/"+workflow, &calls, deadline, &wf) || wf.Path == "" {
			return gate.RunInfo{}, false
		}
		return gate.RunInfo{Path: wf.Path, Name: wf.Name}, true
	}
	return func(t shellops.RunTarget) (gate.RunInfo, bool) {
		if r, ok := seen[t]; ok {
			return r.info, r.ok
		}
		info, ok := read(t)
		seen[t] = result{info, ok}
		return info, ok
	}
}

func allDigitsID(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ghAPIGet runs gh api on repos/<repo>/<rest>, {owner}/{repo} when the
// target names no repository, and decodes its reply into v.
func ghAPIGet(t shellops.RunTarget, rest string, calls *int, deadline time.Time, v any) bool {
	if *calls >= gateRunLookupMax || !time.Now().Before(deadline) {
		return false
	}
	*calls++
	gh, err := exec.LookPath("gh")
	if err != nil {
		return false
	}
	repo := t.Repo
	if repo == "" {
		repo = "{owner}/{repo}"
	}
	args := []string{"api", "--method", "GET"}
	if t.Host != "" {
		args = append(args, "--hostname", t.Host)
	}
	args = append(args, "repos/"+repo+"/"+rest)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, args...)
	if t.Repo == "" {
		cmd.Dir = t.Dir
	}
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 100 * time.Millisecond
	var out bytes.Buffer
	cmd.Stdout = &limitedBuffer{b: &out, max: 1 << 20}
	if cmd.Run() != nil {
		return false
	}
	dec := json.NewDecoder(&out)
	dec.UseNumber()
	return dec.Decode(v) == nil
}

// limitedBuffer keeps at most max bytes and fails the write past that, so a
// reply can't grow without bound.
type limitedBuffer struct {
	b   *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > l.max {
		return 0, os.ErrInvalid
	}
	return l.b.Write(p)
}
