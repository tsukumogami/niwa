package functional

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// wake_limits_steps_test.go holds the steps for the wake pass's limits: a
// second dispatched worker, kept beside the retask worker, that the pass may
// wake while it holds the first.

func registerWakeLimitsSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the retask worker dispatched so far is kept as the second worker$`, theWorkerIsKeptAsTheSecondWorker)
	ctx.Step(`^the second worker is stopped with its job entry kept$`, theSecondWorkerIsStopped)
	ctx.Step(`^the last wake run woke the second worker (\d+) times?$`, theLastWakeRunWokeTheSecondWorker)
	ctx.Step(`^the second worker's transcript holds (\d+) wake turns?$`, theSecondWorkersTranscriptHoldsWakeTurns)
}

type wakeSecondWorkerKey struct{}

func secondWorkerOf(ctx context.Context) (*retaskScenario, error) {
	rs, ok := ctx.Value(wakeSecondWorkerKey{}).(*retaskScenario)
	if !ok {
		return nil, fmt.Errorf("no second worker was kept")
	}
	return rs, nil
}

// theWorkerIsKeptAsTheSecondWorker copies what the retask steps know about
// the worker dispatched so far, before the next dispatch writes over it.
func theWorkerIsKeptAsTheSecondWorker(ctx context.Context) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	kept := *rs
	return context.WithValue(ctx, wakeSecondWorkerKey{}, &kept), nil
}

// theSecondWorkerIsStopped ends the second worker's process as claude stop
// would, leaving its job entry and writing no stop note.
func theSecondWorkerIsStopped(ctx context.Context) (context.Context, error) {
	rs, err := secondWorkerOf(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, rs.stub.SetAlive(rs.handle, false, "")
}

// theLastWakeRunWokeTheSecondWorker counts the second worker's resumes since
// the last wake run started, by the mark that run set on the retask worker.
func theLastWakeRunWokeTheSecondWorker(ctx context.Context, want int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	second, err := secondWorkerOf(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	n := 0
	for _, c := range calls[rs.mark:] {
		if claudestub.HasPrefix(c, "--bg", "--resume") && len(c) > 2 && c[2] == second.sessionID {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the last wake run resumed the second worker's session %s %d times, want %d\nstdout:\n%s\nstderr:\n%s",
			second.sessionID, n, want, s.stdout, s.stderr)
	}
	return nil
}

func theSecondWorkersTranscriptHoldsWakeTurns(ctx context.Context, want int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	second, err := secondWorkerOf(ctx)
	if err != nil {
		return err
	}
	prompts, err := second.transcriptPrompts(s)
	if err != nil {
		return err
	}
	n := 0
	for _, p := range prompts {
		if strings.HasPrefix(wakeTask(p), "niwa wake: wait ") {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the second worker's transcript holds %d wake turns, want %d: %q", n, want, prompts)
	}
	return nil
}
