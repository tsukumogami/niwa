package livegate

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// StepCap is how long one teardown step may run before it is abandoned and
// reported, and teardown goes on to the next. A step keeps the value StepCap
// had when it was registered, so a test that lowers it for one step leaves
// the steps registered before that alone.
var StepCap = 60 * time.Second

type step struct {
	name string
	cap  time.Duration
	fn   func() error
}

// Teardown runs a run's registered steps in reverse order, once.
type Teardown struct {
	mu    sync.Mutex
	first []step
	steps []step
	ran   bool
	done  chan struct{}
}

// Add registers a step. Steps run in reverse order of registration.
func (td *Teardown) Add(name string, fn func() error) {
	td.mu.Lock()
	defer td.mu.Unlock()
	td.steps = append(td.steps, step{name: name, cap: StepCap, fn: fn})
}

// AddFirst registers a step that runs before every step Add registered,
// whenever it was registered. Steps added with AddFirst run in the order
// they were added.
func (td *Teardown) AddFirst(name string, fn func() error) {
	td.mu.Lock()
	defer td.mu.Unlock()
	td.first = append(td.first, step{name: name, cap: StepCap, fn: fn})
}

// Run runs the AddFirst steps in order, then every Add step, last registered
// first, each under its own cap, and returns one message per step that failed
// or was abandoned. Only the first call runs the steps: a later call returns
// nil once that first call has finished, so the signal hook and t.Cleanup can
// both call it and neither moves on while the other is still tearing down.
func (td *Teardown) Run() []string {
	td.mu.Lock()
	if td.done == nil {
		td.done = make(chan struct{})
	}
	done := td.done
	if td.ran {
		td.mu.Unlock()
		<-done
		return nil
	}
	td.ran = true
	order := append([]step(nil), td.first...)
	for i := len(td.steps) - 1; i >= 0; i-- {
		order = append(order, td.steps[i])
	}
	td.mu.Unlock()
	defer close(done)

	var problems []string
	for _, s := range order {
		result := make(chan error, 1)
		go func() {
			defer func() {
				if p := recover(); p != nil {
					result <- fmt.Errorf("panicked: %v", p)
				}
			}()
			result <- s.fn()
		}()
		select {
		case err := <-result:
			if err != nil {
				problems = append(problems, fmt.Sprintf("teardown step %q: %v", s.name, err))
			}
		case <-time.After(s.cap):
			problems = append(problems, fmt.Sprintf("teardown step %q didn't finish within %s; abandoned it and went on", s.name, s.cap))
		}
	}
	return problems
}

// addRootSteps registers the steps that clear a root at the end of a run:
// stop every process still under it, remove it, then check that no process
// under it is left. Registered before a run's other steps, they run after
// them, so the supervisor and every server are stopped before any leftover
// process is signalled.
func addRootSteps(td *Teardown, root Root) {
	td.Add("check for processes left under the temp root", func() error { return CheckNoneUnder(root.Path) })
	td.Add("remove the temp root", func() error { return os.RemoveAll(root.Path) })
	td.Add("stop processes left under the temp root", func() error {
		procs, err := Under(root.Path)
		if err != nil {
			return err
		}
		Stop(procs)
		return nil
	})
}

// The registry holds every live run's teardown, for the signal hook.
var (
	registryMu sync.Mutex
	registry   = map[*Teardown]struct{}{}
)

// register puts td in the registry the signal hook walks.
func register(td *Teardown) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[td] = struct{}{}
	hookFollowRegistry()
}

// unregister takes td out of the registry once it has run.
func unregister(td *Teardown) {
	registryMu.Lock()
	defer registryMu.Unlock()
	delete(registry, td)
	hookFollowRegistry()
}

// runRegistered runs every registered teardown and returns their problems.
func runRegistered() []string {
	registryMu.Lock()
	tds := make([]*Teardown, 0, len(registry))
	for td := range registry {
		tds = append(tds, td)
	}
	registryMu.Unlock()
	var problems []string
	for _, td := range tds {
		problems = append(problems, td.Run()...)
		unregister(td)
	}
	return problems
}
