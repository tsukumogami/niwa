package workspace

import (
	"context"
	"sync"

	"github.com/tsukumogami/niwa/internal/config"
)

// ensureMirrors runs the whole mirror step for classified before it returns,
// the way the pipeline ran it before each clone waited only on its own
// mirror, and returns the borrow choices by repo name: nil when the Applier
// has no DeveloperHome or there is nothing to clone. The mirror suites use it
// to drive the step without cloning anything. Its tasks run at once, as in
// the pipeline, and their results are recorded and reported in repo order,
// the checks before the seeds, so a test reads the same warnings in the same
// order every run. started is called with each repo that has mirror work,
// before any task starts.
func (a *Applier) ensureMirrors(ctx context.Context, cfg *config.WorkspaceConfig, classified []ClassifiedRepo, instanceRoot, command string, started func(name string)) map[string]borrowChoice {
	p := a.planMirrors(cfg, classified, instanceRoot, command)
	if p == nil {
		return nil
	}
	if started != nil {
		for _, t := range p.tasks {
			started(t.repo.ID)
		}
	}
	done := make([]mirrorDone, len(p.tasks))
	var wg sync.WaitGroup
	for i, t := range p.tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done[i] = p.run(ctx, t)
		}()
	}
	wg.Wait()
	for _, d := range done {
		if !d.seeded {
			p.finish(d)
		}
	}
	for _, d := range done {
		if d.seeded {
			p.finish(d)
		}
	}
	return p.choices
}
