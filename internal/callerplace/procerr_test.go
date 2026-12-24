package callerplace

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Only a process that doesn't exist gives ErrNoProcess.
func TestReadProcNoProcess(t *testing.T) {
	if _, err := ReadProc(os.Getpid()); err != nil {
		t.Fatalf("reading this process: %v", err)
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProc(cmd.Process.Pid); !errors.Is(err, ErrNoProcess) {
		t.Errorf("reading an ended process gives %v; want ErrNoProcess", err)
	}
	failed := errors.New("the read failed")
	if err := noProcess(os.Getpid(), failed); errors.Is(err, ErrNoProcess) || err != failed {
		t.Errorf("a failed read of a live process gives %v", err)
	}
	err := noProcess(cmd.Process.Pid, failed)
	if !errors.Is(err, ErrNoProcess) || !errors.Is(err, failed) || err.Error() != failed.Error() {
		t.Errorf("a failed read of an ended process gives %v", err)
	}
}

func TestCompareProcStart(t *testing.T) {
	info, err := ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	at, ok := ProcStartWall(info.Start)
	if !ok {
		t.Fatal("no wall time for this process's start")
	}
	if d := time.Since(at); d < -2*time.Second || d > time.Hour {
		t.Errorf("this process started %v ago", d)
	}
	for text, want := range map[string]StartMatch{
		formatProcStart(info.Start):                              StartSame,
		at.Format(procStartLayoutPadded):                         StartSame,
		at.Add(-time.Minute).Format(procStartLayoutPadded):       StartOther,
		formatProcStart(info.Start - procStartUnitsPerSecond*60): StartOther,
		"":          StartUnknown,
		"yesterday": StartUnknown,
	} {
		if got := CompareProcStart(text, info.Start); got != want {
			t.Errorf("CompareProcStart(%q) = %v, want %v", text, got, want)
		}
	}
	if !procStartDecimal {
		if got := CompareProcStart("12345", info.Start); got != StartUnknown {
			t.Errorf("a number this system doesn't compare gives %v", got)
		}
	}
}
