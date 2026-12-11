package livegate

import (
	"os"
	"testing"
)

// Main is the start of each live-gate package's TestMain. When the test
// binary was started as one of the run's helper processes (the precheck's
// connect child), it does that job and returns its exit code without running
// any test; otherwise it runs the tests.
//
//	func TestMain(m *testing.M) { os.Exit(livegate.Main(m)) }
func Main(m *testing.M) int {
	if addr := os.Getenv(precheckConnectVar); addr != "" {
		return precheckConnect(addr)
	}
	return m.Run()
}
