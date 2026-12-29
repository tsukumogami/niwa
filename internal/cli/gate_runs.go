package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// The gate reads a re-run's or a dispatch's workflow from GitHub inside its
// own watchdog. Every lookup for one command shares one deadline:
// gateRunLookupBudget after the first starts, and never later than
// gateRunLookupReserve before the watchdog ends, however long the work
// before it took and whatever the budget is. The reserve is for ending gh,
// deciding the line again and printing the verdict. A gh call past
// gateRunLookupMax isn't made. A lookup that can't finish leaves the command
// unresolved, with a reason that says why.
//
// The hint of gate.ReasonRunTimeLimit and docs/guides/gate-policy.md give the
// budget as a number, and the guide the reserve and the number of calls:
// change them with it. No command needs more than four calls today, so
// gateRunLookupMax only guards against a read added later.
var (
	gateRunLookupBudget  = time.Second
	gateRunLookupReserve = 200 * time.Millisecond
	gateRunLookupMax     = 6
)

// ghRunLookup returns a lookup that reads runs with the gh on PATH, the one
// the command itself would run, for a gate call that began at called.
// It only reads: GETs, and one GraphQL query (ghWorkflowFileQuery).
func ghRunLookup(called time.Time) gate.RunLookup {
	deadline := time.Now().Add(gateRunLookupBudget)
	if last := called.Add(gateWatchdog - gateRunLookupReserve); last.Before(deadline) {
		deadline = last
	}
	calls := 0
	seen := map[shellops.RunTarget]gate.RunInfo{}
	return func(t shellops.RunTarget) (gate.RunInfo, bool) {
		info, ok := seen[t]
		if !ok {
			info = readRunTarget(t, &calls, deadline)
			seen[t] = info
		}
		return info, info.Reason == ""
	}
}

// readRunTarget reads the workflow t names. Reads that don't need each
// other's answer run side by side, so a job takes two round trips and a run
// or a dispatch one. A re-run takes one more when the repository's list
// doesn't give its workflow. A read that fails ends the lookup with its
// reason, except the list's; the others are ended and waited for, so no gh
// started here outlives the call.
func readRunTarget(t shellops.RunTarget, calls *int, deadline time.Time) gate.RunInfo {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	r := &ghReader{ctx: ctx, target: t, calls: calls, deadline: deadline}
	defer r.running.Wait()
	defer cancel()
	if t.Workflow != "" {
		return r.dispatch()
	}
	return r.rerun()
}

// ghWorkflow is a workflow as GitHub's REST API answers with it, alone or in
// the repository's list. name is the workflow's own, or its path when the
// file gives none.
type ghWorkflow struct {
	ID   json.Number `json:"id"`
	Name string      `json:"name"`
	Path string      `json:"path"`
}

// rerun reads the workflow of a run, or of a job's run. The workflow is the
// one the run's workflow_id names, and its own path and name are what
// decide; neither the job's workflow_name nor the run's path clears it alone. A
// run's name is its run-name, which the workflow can set to anything, so it
// isn't read. The run's path, without its ref, has to be the workflow's.
//
// The name the job reports counts too. When two names of one run differ, the
// stricter one decides, so this can only make a re-run a release.
func (r *ghReader) rerun() gate.RunInfo {
	type jobReply struct {
		ID           json.Number `json:"id"`
		RunID        json.Number `json:"run_id"`
		WorkflowName string      `json:"workflow_name"`
	}
	var list struct {
		Workflows []ghWorkflow `json:"workflows"`
	}
	var run struct {
		ID         json.Number `json:"id"`
		WorkflowID json.Number `json:"workflow_id"`
		Path       string      `json:"path"`
	}
	var job jobReply
	listed := r.get("actions/workflows?per_page=100", &list)
	runID := r.target.ID
	if r.target.Job {
		if why := r.get("actions/jobs/"+r.target.ID, &job).wait(); why != "" {
			return gate.RunInfo{Reason: why}
		}
		runID = job.RunID.String()
		if job.ID.String() != r.target.ID || !allDigitsID(runID) {
			return unsettledRun
		}
		if why := r.get("actions/runs/"+runID, &run).wait(); why != "" {
			return gate.RunInfo{Reason: why}
		}
	} else {
		var jobs struct {
			Jobs []jobReply `json:"jobs"`
		}
		ran := r.get("actions/runs/"+runID, &run)
		held := r.get("actions/runs/"+runID+"/jobs?per_page=1", &jobs)
		if why := ran.wait(); why != "" {
			return gate.RunInfo{Reason: why}
		}
		if why := held.wait(); why != "" {
			return gate.RunInfo{Reason: why}
		}
		if len(jobs.Jobs) == 0 {
			return unsettledRun
		}
		job = jobs.Jobs[0]
	}
	workflowID := run.WorkflowID.String()
	if run.ID.String() != runID || job.RunID.String() != runID || job.WorkflowName == "" || !allDigitsID(workflowID) {
		return unsettledRun
	}

	// A repository with more than a hundred workflows can leave this one
	// off the list, and a list that can't be read leaves it out too: then
	// it's read by its id, one more round trip.
	var found []ghWorkflow
	if listed.wait() == "" {
		for _, w := range list.Workflows {
			if w.ID.String() == workflowID {
				found = append(found, w)
			}
		}
	}
	if len(found) == 0 {
		var w ghWorkflow
		if why := r.get("actions/workflows/"+workflowID, &w).wait(); why != "" {
			return gate.RunInfo{Reason: why}
		}
		found = append(found, w)
	}
	w := found[0]
	// A run's path can name its ref after an @.
	runPath, _, _ := strings.Cut(run.Path, "@")
	if len(found) != 1 || w.ID.String() != workflowID || w.Path == "" || w.Name == "" || runPath != w.Path {
		return unsettledRun
	}
	return gate.RunInfo{Path: w.Path, Name: w.Name, Also: []string{job.WorkflowName}}
}

// dispatch reads the workflow a dispatch names by its file: the workflow
// GitHub knows by that file, and the file on the branch or tag the dispatch
// names, the default branch when it names none.
//
// Here a dispatch is decided by the file its run will use, so the gate reads
// that file's name. A dispatch whose file or name it can't read is refused.
//
// A ref can be a branch and a tag at once, so every file it could mean is
// read and each one's name counts. A file with no name goes by its path.
func (r *ghReader) dispatch() gate.RunInfo {
	path := ".github/workflows/" + r.target.Workflow
	var w ghWorkflow
	type object struct {
		Type      string  `json:"__typename"`
		Text      *string `json:"text"`
		Truncated *bool   `json:"isTruncated"`
	}
	var files struct {
		Data struct {
			Repository map[string]*object `json:"repository"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	known := r.get("actions/workflows/"+r.target.Workflow, &w)
	read := r.files(path, &files)
	if why := known.wait(); why != "" {
		return gate.RunInfo{Reason: why}
	}
	if why := read.wait(); why != "" {
		return gate.RunInfo{Reason: why}
	}
	if !allDigitsID(w.ID.String()) || w.Path != path || w.Name == "" || len(files.Errors) > 0 {
		return unsettledRun
	}
	info := gate.RunInfo{Path: w.Path, Name: w.Name}
	for _, as := range []string{"branch", "tag", "ref"} {
		o, answered := files.Data.Repository[as]
		if !answered {
			return unsettledRun
		}
		if o == nil {
			continue
		}
		if o.Type != "Blob" || o.Text == nil || o.Truncated == nil || *o.Truncated {
			return unsettledRun
		}
		name, ok := gate.WorkflowName(*o.Text)
		if !ok {
			return unsettledRun
		}
		if name == "" {
			name = path
		}
		info.Also = append(info.Also, name)
	}
	if len(info.Also) == 0 {
		return gate.RunInfo{Reason: gate.ReasonRunNotFound, NoFile: true}
	}
	return info
}

// unsettledRun is the answer for replies that don't say for certain which
// workflow it is: a field missing or not what was asked for, or two replies
// that disagree.
var unsettledRun = gate.RunInfo{Reason: gate.ReasonRunAnswer}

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

// ghReader starts one lookup's gh calls. Only the lookup's own goroutine
// starts them, so the count of calls needs no lock; each call then runs in a
// goroutine of its own.
type ghReader struct {
	ctx      context.Context
	target   shellops.RunTarget
	calls    *int
	deadline time.Time
	running  sync.WaitGroup
}

// ghRead is a call on its way. What it decodes into may be read only once
// wait has returned "".
type ghRead struct {
	done chan struct{}
	why  string
}

// wait returns why the call gave no answer, a gate reason, or "".
func (p *ghRead) wait() string {
	<-p.done
	return p.why
}

// get starts gh api on repos/<repo>/<rest>, {owner}/{repo} when the target
// names no repository, and decodes its reply into v.
func (r *ghReader) get(rest string, v any) *ghRead {
	repo := r.target.Repo
	if repo == "" {
		repo = "{owner}/{repo}"
	}
	return r.start(v, "--method", "GET", "repos/"+repo+"/"+rest)
}

// ghWorkflowFileQuery reads one file as a branch, a tag and a ref written
// out have it. An object that doesn't exist answers null.
const ghWorkflowFileQuery = `query($owner:String!,$name:String!,$branch:String!,$tag:String!,$ref:String!){repository(owner:$owner,name:$name){` +
	`branch:object(expression:$branch){...file} tag:object(expression:$tag){...file} ref:object(expression:$ref){...file}}} ` +
	`fragment file on GitObject{__typename ... on Blob{text isTruncated}}`

// files starts the query for path on the ref the target names, or on HEAD,
// the default branch, when it names none.
func (r *ghReader) files(path string, v any) *ghRead {
	branch, tag, ref := "HEAD", "HEAD", "HEAD"
	if r.target.Ref != "" {
		branch, tag, ref = "refs/heads/"+r.target.Ref, "refs/tags/"+r.target.Ref, r.target.Ref
	}
	args := []string{"graphql"}
	if owner, name, ok := strings.Cut(r.target.Repo, "/"); ok {
		args = append(args, "-f", "owner="+owner, "-f", "name="+name)
	} else {
		// gh fills these in from the directory's repository, for -F only.
		args = append(args, "-F", "owner={owner}", "-F", "name={repo}")
	}
	return r.start(v, append(args, "-f", "branch="+branch+":"+path, "-f", "tag="+tag+":"+path, "-f", "ref="+ref+":"+path,
		"-f", "query="+ghWorkflowFileQuery)...)
}

// start runs gh api with args beside the caller, inside the lookup's
// deadline.
func (r *ghReader) start(v any, args ...string) *ghRead {
	p := &ghRead{done: make(chan struct{})}
	switch {
	case !time.Now().Before(r.deadline):
		p.why = gate.ReasonRunTimeLimit
	case *r.calls >= gateRunLookupMax:
		p.why = gate.ReasonRunLimit
	}
	if p.why != "" {
		close(p.done)
		return p
	}
	*r.calls++
	full := []string{"api"}
	if r.target.Host != "" {
		full = append(full, "--hostname", r.target.Host)
	}
	full = append(full, args...)
	r.running.Add(1)
	go func() {
		defer r.running.Done()
		defer close(p.done)
		p.why = r.run(v, full)
	}()
	return p
}

// run is one gh call, decoded into v. It returns why it gave no answer, or
// "". An answer that comes after the deadline is no answer.
func (r *ghReader) run(v any, args []string) string {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return gate.ReasonRunLookup
	}
	cmd := exec.CommandContext(r.ctx, gh, args...)
	if r.target.Repo == "" {
		cmd.Dir = r.target.Dir
	}
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	cmd.Stdin = nil
	// The whole group is ended at the deadline, so a child of a gh
	// still running goes with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 100 * time.Millisecond
	// The output is read until it ends or the deadline passes, not until gh
	// exits: a gh being started beside this one can hold the pipe open for a
	// moment longer.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return gate.ReasonRunLookup
	}
	if err := cmd.Start(); err != nil {
		// It isn't started once the deadline has passed.
		if !time.Now().Before(r.deadline) {
			return gate.ReasonRunTimeLimit
		}
		return gate.ReasonRunLookup
	}
	out := &limitedBuffer{max: 1 << 20}
	read := make(chan struct{})
	go func() {
		defer close(read)
		io.Copy(out, stdout)
	}()
	select {
	case <-read:
	case <-r.ctx.Done():
	}
	// Closing it ends a read still waiting, and a gh still writing past the
	// buffer's limit.
	stdout.Close()
	err = cmd.Wait()
	<-read
	switch {
	case !time.Now().Before(r.deadline):
		return gate.ReasonRunTimeLimit
	case out.full:
		return gate.ReasonRunAnswer
	case err != nil && ghNotFound(out.b.Bytes()):
		return gate.ReasonRunNotFound
	case err != nil:
		return gate.ReasonRunLookup
	}
	dec := json.NewDecoder(&out.b)
	dec.UseNumber()
	if dec.Decode(v) != nil {
		return gate.ReasonRunAnswer
	}
	if _, err := dec.Token(); err != io.EOF {
		return gate.ReasonRunAnswer
	}
	return ""
}

// ghNotFound reports whether body, what a failed gh api printed, is GitHub's
// answer that the thing asked for doesn't exist, or that the login can't see
// it. It only words the refusal.
func ghNotFound(body []byte) bool {
	var e struct {
		Status string `json:"status"`
	}
	return json.Unmarshal(body, &e) == nil && e.Status == "404"
}

// limitedBuffer keeps at most max bytes and fails the write past that, so a
// reply can't grow without bound.
type limitedBuffer struct {
	b    bytes.Buffer
	max  int
	full bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > l.max {
		l.full = true
		return 0, os.ErrInvalid
	}
	return l.b.Write(p)
}
