package livegate

import (
	"os"
	"testing"
)

// Main is the start of each live-gate package's TestMain. When the test
// binary was started as one of the run's helper processes (a precheck's
// connect or write child, or the MCP stub), it does that job and returns its
// exit code without running any test; otherwise it runs the tests.
//
//	func TestMain(m *testing.M) { os.Exit(livegate.Main(m)) }
func Main(m *testing.M) int {
	if addr := os.Getenv(precheckConnectVar); addr != "" {
		return precheckConnect(addr)
	}
	if path := os.Getenv(precheckWriteVar); path != "" {
		return precheckWrite(path)
	}
	if dir := os.Getenv(mcpStubDirVar); dir != "" {
		return RunMCPStub(dir, os.Stdin, os.Stdout)
	}
	return m.Run()
}
