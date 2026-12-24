package callerplace

import (
	"os"
	"testing"
)

// StopAncestryAt ends a walk at the process it names, as if that were the top
// of the tree, and at none for a pid of 0 or less.
func TestStopAncestryAt(t *testing.T) {
	t.Cleanup(func() { StopAncestryAt(0) })
	self, err := ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		stop int
		ppid int
	}{{0, self.PPid}, {-1, self.PPid}, {self.PPid, self.PPid}, {os.Getpid(), 0}} {
		StopAncestryAt(c.stop)
		if got, err := walkReader()(os.Getpid()); err != nil || got.PPid != c.ppid {
			t.Errorf("with a stop at %d, this process reads as %+v, %v, want the parent %d", c.stop, got, err, c.ppid)
		}
	}
	StopAncestryAt(self.PPid)
	if got := EnvAncestry("NO_PROCESS_HAS_THIS"); got.Verdict != AncestryNone {
		t.Errorf("a walk that stops at the parent gave %+v, want none", got)
	}
}
