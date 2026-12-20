//go:build linux

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// On Linux a watcher whose program file an upgrade removed still answers:
// /proc/<pid>/exe runs the binary the process started from, so its version
// is learned and it is replaced as any older watcher.
func TestARemovedProgramStillAnswersOnLinux(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(`package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("niwa version 0.59.1")
		return
	}
	time.Sleep(time.Minute)
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(dir, "niwa-0.59.1", "niwa")
	build := exec.Command(gobin, "build", "-o", prog, src)
	build.Dir = dir
	build.Env = append(os.Environ(), "GO111MODULE=off", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("can't build the stand-in: %v: %s", err, out)
	}
	cmd := exec.Command(prog, "observe", "run")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	// The process has to have run its program before /proc shows it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, argv, err := watcherProcess(cmd.Process.Pid); err == nil && isWatcherArgv(argv) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stand-in never showed its command line")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.RemoveAll(filepath.Dir(prog)); err != nil {
		t.Fatal(err)
	}
	if v, err := runVersionOf(cmd.Process.Pid); err != nil || v != "0.59.1" {
		t.Fatalf("version %q, err %v", v, err)
	}
}
