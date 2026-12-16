package functional

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
)

// registerReapHelperSteps wires the steps the niwa helper scenarios use: a
// background process started in the dispatch instance, by the suite itself
// (a child of the process that then runs niwa helper) or by a shell the
// suite started (not its child), its pid record, and what the reap did to
// both.
func registerReapHelperSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a background process the suite started is running in the dispatch instance$`, aChildProcessRunsInTheInstance)
	ctx.Step(`^a background process the suite didn't start is running in the dispatch instance$`, aGrandchildProcessRunsInTheInstance)
	ctx.Step(`^I run niwa helper for that process from inside the dispatch instance$`, iRunNiwaHelperForThatProcess)
	ctx.Step(`^a pid record for that process is written by hand in the dispatch instance$`, aPidRecordIsWrittenByHand)
	ctx.Step(`^the dispatch instance holds a pid record for that process$`, theInstanceHoldsAPidRecord)
	ctx.Step(`^the dispatch instance holds no pid record and no ledger entry for that process$`, theInstanceHoldsNoPidRecord)
	ctx.Step(`^the error output says that process isn't a child of the calling process$`, theErrorOutputSaysNotAChild)
	ctx.Step(`^the error output names that process as keeping the unit$`, theErrorOutputNamesThatProcess)
	ctx.Step(`^that process is still running$`, thatProcessIsStillRunning)
	ctx.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if p, ok := ctx.Value(helperProcessKey{}).(*helperProcess); ok {
			p.stop()
		}
		return ctx, err
	})
}

type helperProcessKey struct{}

// helperProcess is the background process a scenario started: pid is the
// process the steps name, cmd what the suite started (the process itself,
// or the shell above it).
type helperProcess struct {
	pid   int
	cmd   *exec.Cmd
	ended chan struct{}
}

func (p *helperProcess) stop() {
	_ = syscall.Kill(p.pid, syscall.SIGKILL)
	_ = p.cmd.Process.Kill()
	<-p.ended
}

func helperFrom(ctx context.Context) (*testState, *helperProcess, error) {
	s := getState(ctx)
	if s == nil {
		return nil, nil, fmt.Errorf("no test state")
	}
	p, ok := ctx.Value(helperProcessKey{}).(*helperProcess)
	if !ok {
		return nil, nil, fmt.Errorf("no background process was started")
	}
	return s, p, nil
}

func helperInstance(s *testState) (string, error) {
	if s.lastDispatchInstancePath == "" {
		return "", fmt.Errorf("no dispatch instance path recorded")
	}
	return s.lastDispatchInstancePath, nil
}

func startHelperProcess(ctx context.Context, grandchild bool) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	inst, err := helperInstance(s)
	if err != nil {
		return ctx, err
	}
	var cmd *exec.Cmd
	if grandchild {
		cmd = exec.Command("sh", "-c", "sleep 300 & echo $!; wait")
	} else {
		cmd = exec.Command("sleep", "300")
	}
	cmd.Dir = inst
	var out *bufio.Reader
	if grandchild {
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			return ctx, err
		}
		out = bufio.NewReader(pipe)
	}
	if err := cmd.Start(); err != nil {
		return ctx, err
	}
	p := &helperProcess{pid: cmd.Process.Pid, cmd: cmd, ended: make(chan struct{})}
	if grandchild {
		line, err := out.ReadString('\n')
		if err == nil {
			p.pid, err = strconv.Atoi(strings.TrimSpace(line))
		}
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return ctx, fmt.Errorf("reading the background process's pid: %w", err)
		}
	}
	go func() { _ = cmd.Wait(); close(p.ended) }()
	return context.WithValue(ctx, helperProcessKey{}, p), nil
}

func aChildProcessRunsInTheInstance(ctx context.Context) (context.Context, error) {
	return startHelperProcess(ctx, false)
}

func aGrandchildProcessRunsInTheInstance(ctx context.Context) (context.Context, error) {
	return startHelperProcess(ctx, true)
}

func iRunNiwaHelperForThatProcess(ctx context.Context) (context.Context, error) {
	s, p, err := helperFrom(ctx)
	if err != nil {
		return ctx, err
	}
	inst, err := helperInstance(s)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, inst, "niwa helper "+strconv.Itoa(p.pid)+" --purpose watch-for-review-comments")
}

func helperRecordPath(inst string, pid int) string {
	return filepath.Join(inst, ".niwa", "pids", strconv.Itoa(pid)+".json")
}

// aPidRecordIsWrittenByHand writes a well-formed niwa.pid/v1 record for the
// process, with the start time the operating system reports for it, and no
// ledger entry: the missing entry is the only thing wrong with it.
func aPidRecordIsWrittenByHand(ctx context.Context) error {
	s, p, err := helperFrom(ctx)
	if err != nil {
		return err
	}
	inst, err := helperInstance(s)
	if err != nil {
		return err
	}
	info, err := removal.NewProcessEnv(os.Getenv("PATH"), s.workspaceRoot).ReadProcess(ctx, p.pid)
	if err != nil {
		return fmt.Errorf("reading process %d: %w", p.pid, err)
	}
	if err := os.MkdirAll(filepath.Join(inst, ".niwa", "pids"), 0o700); err != nil {
		return err
	}
	body := fmt.Sprintf(`{"schema":"niwa.pid/v1","pid":%d,"started":%q,"command":"sleep","purpose":"by hand","written_at":%q}`+"\n",
		p.pid, info.Start.UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano))
	return os.WriteFile(helperRecordPath(inst, p.pid), []byte(body), 0o600)
}

func theInstanceHoldsAPidRecord(ctx context.Context) error {
	s, p, err := helperFrom(ctx)
	if err != nil {
		return err
	}
	inst, err := helperInstance(s)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(helperRecordPath(inst, p.pid))
	if err != nil {
		return fmt.Errorf("no pid record: %w\nstderr:\n%s", err, s.stderr)
	}
	if !strings.Contains(string(b), `"schema": "niwa.pid/v1"`) || !strings.Contains(string(b), `"pid": `+strconv.Itoa(p.pid)) {
		return fmt.Errorf("pid record:\n%s", b)
	}
	return nil
}

func theInstanceHoldsNoPidRecord(ctx context.Context) error {
	s, p, err := helperFrom(ctx)
	if err != nil {
		return err
	}
	inst, err := helperInstance(s)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(helperRecordPath(inst, p.pid)); !os.IsNotExist(err) {
		return fmt.Errorf("a pid record is there: %v", err)
	}
	ledger := hostdir.LedgerPath(s.homeDir, s.workspaceRoot, filepath.Base(inst))
	if b, err := os.ReadFile(ledger); err == nil && strings.Contains(string(b), "pids/") {
		return fmt.Errorf("the ledger holds a pid record entry:\n%s", b)
	}
	return nil
}

func theErrorOutputSaysNotAChild(ctx context.Context) error {
	s, p, err := helperFrom(ctx)
	if err != nil {
		return err
	}
	want := "niwa: cannot record " + strconv.Itoa(p.pid) + ": it is not a child of the calling process"
	if !strings.Contains(s.stderr, want) {
		return fmt.Errorf("stderr lacks %q:\n%s", want, s.stderr)
	}
	return nil
}

func theErrorOutputNamesThatProcess(ctx context.Context) error {
	s, p, err := helperFrom(ctx)
	if err != nil {
		return err
	}
	want := "a live process has its working directory in the instance: pid " + strconv.Itoa(p.pid)
	if !strings.Contains(s.stderr, "niwa: kept") || !strings.Contains(s.stderr, want) {
		return fmt.Errorf("stderr lacks a keep naming %q:\n%s", want, s.stderr)
	}
	return nil
}

// thatProcessIsStillRunning checks nothing ended the process: niwa never
// signals a helper.
func thatProcessIsStillRunning(ctx context.Context) error {
	_, p, err := helperFrom(ctx)
	if err != nil {
		return err
	}
	select {
	case <-p.ended:
		return fmt.Errorf("process %d ended: %v", p.pid, p.cmd.ProcessState)
	case <-time.After(200 * time.Millisecond):
	}
	return syscall.Kill(p.pid, 0)
}
