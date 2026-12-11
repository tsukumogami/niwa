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
	first []step
	steps []step
	ran   bool
}

// Add registers a step. Steps run in reverse order of registration.
func (td *Teardown) Add(name string, fn func() error) {
	td.mu.Lock()
	defer td.mu.Unlock()
	td.steps = append(td.steps, step{name: name, fn: fn})
}

// AddFirst registers a step that runs before every step Add registered,
// whenever it was registered. Steps added with AddFirst run in the order
// they were added.
func (td *Teardown) AddFirst(name string, fn func() error) {
	td.mu.Lock()
	defer td.mu.Unlock()
	td.first = append(td.first, step{name: name, fn: fn})
}

// Run runs the AddFirst steps in order, then every Add step, last registered first, each capped at
// StepCap, and returns one message per step that failed or was abandoned. A
// second call does nothing.
func (td *Teardown) Run() []string {
	td.mu.Lock()
	if td.ran {
		td.mu.Unlock()
		return nil
	}
	td.ran = true
	order := append([]step(nil), td.first...)
	for i := len(td.steps) - 1; i >= 0; i-- {
		order = append(order, td.steps[i])
	}
	td.mu.Unlock()

	var problems []string
	for _, s := range order {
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
