package livegate

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// sleepVar, when set in a started test binary's environment, makes Main
// sleep until it is killed; the value "ignore-term" makes it ignore SIGTERM
// too. The offline tests start it with a root's path among its arguments, as
// a process whose command line names that root.
const sleepVar = "NIWA_WATCH_LIVE_SLEEP"

// Main is the start of each live-gate package's TestMain. When the test
// binary was started as one of the run's helper processes (a precheck's
// connect or write child, or the MCP stub), it does that job and returns its
// exit code without running any test; otherwise it installs the signal hook,
// so SIGINT or SIGTERM during a live run tears down every live run before the
// binary exits, and runs the tests. The hook listens only while a run is
// live, so the package's other tests keep their own signal handling.
//
//	func TestMain(m *testing.M) { os.Exit(livegate.Main(m)) }
//
// m is the *testing.M, or a wrapper around it whose Run does a package's own
// setup: a helper process never gets that far.
func Main(m interface{ Run() int }) int {
	if addr := os.Getenv(precheckConnectVar); addr != "" {
		return precheckConnect(addr)
	}
	if path := os.Getenv(precheckWriteVar); path != "" {
		return precheckWrite(path)
	}
	if dir := os.Getenv(mcpStubDirVar); dir != "" {
		return RunMCPStub(dir, os.Stdin, os.Stdout)
	}
	if v := os.Getenv(sleepVar); v != "" {
		if v == "ignore-term" {
			signal.Ignore(syscall.SIGTERM)
		}
		for {
			time.Sleep(time.Hour)
		}
	}
	InstallSignalHook()
	return m.Run()
}
