// Package childproc makes commands so that a test can see each one made here and
// the context it got. PrepareInstance is meant to start its children through it.
// The places that start one some other way are listed in the root package's
// source_test.go, each with why the call doesn't get there.
package childproc

import (
	"context"
	"os/exec"
	"slices"
	"sync/atomic"
)

// Watcher is told of a command as it's made: its context, and the program with
// its arguments. It can be called from several goroutines at once.
type Watcher func(ctx context.Context, argv []string)

var watcher atomic.Pointer[Watcher]

// Watch has w told of every command until the function it returns is called.
// Only tests call it.
func Watch(w Watcher) (stop func()) {
	before := watcher.Swap(&w)
	return func() { watcher.Store(before) }
}

// Command is exec.CommandContext(ctx, name, args...).
//
// A child that the end of a command mustn't stop gets context.WithoutCancel(ctx):
// that context still says whether the child's output is kept apart
// (childoutput.Apart), and it ends nothing.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	if w := watcher.Load(); w != nil {
		(*w)(ctx, append([]string{name}, slices.Clone(args)...))
	}
	return exec.CommandContext(ctx, name, args...)
}
