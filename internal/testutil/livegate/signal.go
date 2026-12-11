package livegate

import (
	"fmt"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
)

var (
	hookOnce sync.Once
	// hookCh is the hook's signal channel; nil until InstallSignalHook runs.
	hookCh chan os.Signal
	// hookStopping is set once a signal starts the teardown, so the runs
	// leaving the registry don't stop the hook before a second signal.
	hookStopping atomic.Bool
)

// hookSignals are the signals the hook handles.
var hookSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM}

// InstallSignalHook makes SIGINT and SIGTERM tear down every live run before
// the test binary exits: the first signal runs each registered teardown and
// then exits non-zero; a second signal while that teardown is still running
// exits at once. A run cut short by Ctrl-C or a kill still clears its temp
// root. A `go test -timeout` panic sends no signal, so the hook never sees
// it; the internal deadline and the next run's sweep cover that exit.
// Calling it again does nothing.
//
// The hook listens only while a live run is registered. A package whose own
// tests signal the test binary (internal/cli's interrupt tests do) keeps
// those signals for its own handlers whenever no live run is in progress.
func InstallSignalHook() {
	hookOnce.Do(func() {
		registryMu.Lock()
		defer registryMu.Unlock()
		hookCh = make(chan os.Signal, 2)
		go handleSignals(hookCh)
		if len(registry) > 0 {
			signal.Notify(hookCh, hookSignals...)
		}
	})
}

// hookFollowRegistry starts the hook listening when the first run registers
// and stops it when the last one leaves, unless a signal's teardown is under
// way. The caller holds registryMu.
func hookFollowRegistry() {
	if hookCh == nil || hookStopping.Load() {
		return
	}
	if len(registry) > 0 {
		signal.Notify(hookCh, hookSignals...)
	} else {
		signal.Stop(hookCh)
	}
}

func handleSignals(c <-chan os.Signal) {
	sig := <-c
	hookStopping.Store(true)
	fmt.Fprintf(os.Stderr, "livegate: %v received; tearing down live runs (send it again to exit at once)\n", sig)
	done := make(chan []string, 1)
	go func() { done <- runRegistered() }()
	select {
	case problems := <-done:
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "livegate: "+p)
		}
		os.Exit(exitCode(sig))
	case again := <-c:
		fmt.Fprintf(os.Stderr, "livegate: %v received again; exiting without finishing teardown\n", again)
		os.Exit(exitCode(again))
	}
}

// exitCode is the shell's code for a process ended by sig.
func exitCode(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return 1
}
