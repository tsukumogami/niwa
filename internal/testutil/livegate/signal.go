package livegate

import (
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

var hookOnce sync.Once

// InstallSignalHook makes SIGINT and SIGTERM tear down every live run before
// the test binary exits: the first signal runs each registered teardown and
// then exits non-zero; a second signal while that teardown is still running
// exits at once. A run cut short by Ctrl-C or a kill still clears its temp
// root. A `go test -timeout` panic sends no signal, so the hook never sees
// it; the internal deadline and the next run's sweep cover that exit.
// Calling it again does nothing.
func InstallSignalHook() {
	hookOnce.Do(func() {
		c := make(chan os.Signal, 2)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		go handleSignals(c)
	})
}

func handleSignals(c <-chan os.Signal) {
	sig := <-c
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
