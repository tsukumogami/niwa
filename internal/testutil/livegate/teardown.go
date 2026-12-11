package livegate

import (
	"fmt"
	"sync"
	"time"
)

// StepCap is how long one teardown step may run before it is abandoned and
// reported, and teardown goes on to the next.
var StepCap = 60 * time.Second

type step struct {
	name string
	fn   func() error
}

// Teardown runs a run's registered steps in reverse order, once.
type Teardown struct {
	mu    sync.Mutex
	steps []step
	ran   bool
}

// Add registers a step. Steps run in reverse order of registration.
func (td *Teardown) Add(name string, fn func() error) {
	td.mu.Lock()
	defer td.mu.Unlock()
	td.steps = append(td.steps, step{name: name, fn: fn})
}

// Run runs every registered step, last registered first, each capped at
// StepCap, and returns one message per step that failed or was abandoned. A
// second call does nothing.
func (td *Teardown) Run() []string {
	td.mu.Lock()
	if td.ran {
		td.mu.Unlock()
		return nil
	}
	td.ran = true
	steps := td.steps
	td.mu.Unlock()

	var problems []string
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		done := make(chan error, 1)
		go func() {
			defer func() {
				if p := recover(); p != nil {
					done <- fmt.Errorf("panicked: %v", p)
				}
			}()
			done <- s.fn()
		}()
		select {
		case err := <-done:
			if err != nil {
				problems = append(problems, fmt.Sprintf("teardown step %q: %v", s.name, err))
			}
		case <-time.After(StepCap):
			problems = append(problems, fmt.Sprintf("teardown step %q didn't finish within %s; abandoned it and went on", s.name, StepCap))
		}
	}
	return problems
}
