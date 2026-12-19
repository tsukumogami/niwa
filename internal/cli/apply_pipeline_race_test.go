package cli

import (
	"sync"
	"testing"

	"github.com/spf13/cobra"
)

// Concurrent dispatches each filter roles, and each filter walks the command
// tree. cobra's Commands sorts a command's children in place the first time
// it's called after a change, so two walks at once race on that sort. Adding
// a command leaves the root unsorted, as at start-up, and the walks then run
// together. Run under -race, the test fails without the walk's lock.
func TestApplyPipelineCommandNamesConcurrentWalks(t *testing.T) {
	probe := &cobra.Command{Use: "zz-walk-race-probe"}
	rootCmd.AddCommand(probe)
	t.Cleanup(func() { rootCmd.RemoveCommand(probe) })

	const walkers = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < walkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = applyPipelineCommandNames()
		}()
	}
	close(start)
	wg.Wait()
}
