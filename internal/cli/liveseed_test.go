package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// liveProbeMarker is the file the live probes' VM base image carries, and
// liveProbeMarkerText what it holds. Only root can put a file there, so a
// machine nobody built for the probes doesn't have it.
const (
	liveProbeMarker     = "/etc/niwa-probe-vm"
	liveProbeMarkerText = "niwa-probe-base\n"
)

// liveSeedGuard decides whether the dialog-clear probe may write its own wake
// switch and armed marker. On any other host only a person turns those on,
// with niwa wake on and niwa observe arm, and nothing here changes either
// command. The guard is built without the live tag so hosted CI runs its
// tests; what writes the markers is in live-tagged code only.
type liveSeedGuard struct {
	disposable string                 // NIWA_LIVE_DISPOSABLE
	marker     string                 // the base image's marker file
	virt       func() (string, error) // what systemd-detect-virt --vm prints
	personHome string                 // the HOME the test binary started with
}

// newLiveSeedGuard reads the facts of this machine. It is called before
// livegate replaces the process environment.
func newLiveSeedGuard() liveSeedGuard {
	return liveSeedGuard{
		disposable: os.Getenv("NIWA_LIVE_DISPOSABLE"),
		marker:     liveProbeMarker,
		virt:       detectVM,
		personHome: preStubGetenv("HOME"),
	}
}

// detectVM asks the system's own systemd-detect-virt, never one from PATH.
func detectVM() (string, error) {
	bin := lookPathIn("systemd-detect-virt", "/usr/bin:/bin")
	if bin == "" {
		return "", errors.New("systemd-detect-virt isn't installed")
	}
	// It exits non-zero when it prints none, so the output decides.
	out, _ := exec.Command(bin, "--vm").Output()
	return strings.TrimSpace(string(out)), nil
}

// machine reports why this machine isn't the probes' throwaway VM, or nil.
// The variable alone is never enough: the marker file and the VM must be
// there too.
func (g liveSeedGuard) machine() error {
	if g.disposable != "1" {
		return errors.New("NIWA_LIVE_DISPOSABLE=1 isn't set")
	}
	fi, err := os.Lstat(g.marker)
	switch {
	case err != nil:
		return fmt.Errorf("this machine doesn't carry the probe base image's marker file %s: %v", g.marker, err)
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("%s isn't a regular file that only its owner can write", g.marker)
	}
	text, err := os.ReadFile(g.marker)
	if err != nil || string(text) != liveProbeMarkerText {
		return fmt.Errorf("%s doesn't hold the probe base image's text (%v)", g.marker, err)
	}
	v, err := g.virt()
	if err != nil {
		return fmt.Errorf("this machine can't be told to be a VM: %v", err)
	}
	if v == "" || v == "none" {
		return fmt.Errorf("systemd-detect-virt --vm reads %q, not a VM", v)
	}
	return nil
}

// check reports why the markers may not be written under root's home, or nil.
// Besides the machine, the home must be a livegate root's own, be the one
// this process runs with, not be the person's, and hold no .niwa yet.
func (g liveSeedGuard) check(root livegate.Root) error {
	if err := g.machine(); err != nil {
		return err
	}
	home := root.Home()
	if !filepath.IsAbs(home) || !strings.HasPrefix(filepath.Base(root.Path), livegate.RootPrefix) {
		return fmt.Errorf("%s isn't a probe's own temp root", root.Path)
	}
	fi, err := os.Lstat(home)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("the probe's home %s isn't a directory (%v)", home, err)
	}
	if os.Getenv("HOME") != home {
		return errors.New("this process doesn't run with the probe's own home")
	}
	if g.personHome == "" {
		return errors.New("the HOME the test binary started with is empty, so the person's home can't be told apart")
	}
	if person, err := os.Stat(g.personHome); err == nil && os.SameFile(person, fi) {
		return errors.New("the probe's home is the person's own")
	}
	if _, err := os.Lstat(filepath.Join(home, ".niwa")); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s already holds a .niwa", home)
	}
	return nil
}

// TestLiveSeedGuard_VariableAloneRefuses runs the guard on this machine's own
// facts with only the variable set: a real host is never armed by it.
func TestLiveSeedGuard_VariableAloneRefuses(t *testing.T) {
	t.Setenv("NIWA_LIVE_DISPOSABLE", "1")
	g := newLiveSeedGuard()
	if g.marker != "/etc/niwa-probe-vm" {
		t.Fatalf("the guard reads %s, not the base image's marker file", g.marker)
	}
	if _, err := os.Lstat(g.marker); err == nil {
		t.Skip("this machine carries the probe base image's marker file")
	}
	root := liveSeedRoot(t)
	for name, err := range map[string]error{"machine": g.machine(), "check": g.check(root)} {
		if err == nil || !strings.Contains(err.Error(), "marker file") {
			t.Errorf("%s with only NIWA_LIVE_DISPOSABLE=1 gives %v, want a refusal naming the marker file", name, err)
		}
	}
}

// liveSeedRoot is a root laid out as livegate lays one out, with the process
// running on its home.
func liveSeedRoot(t *testing.T) livegate.Root {
	t.Helper()
	root := livegate.Root{Path: filepath.Join(t.TempDir(), livegate.RootPrefix+"test")}
	if err := os.MkdirAll(root.Home(), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root.Home())
	return root
}

// liveSeedFacts is a guard whose every fact reads as the probes' VM.
func liveSeedFacts(t *testing.T) liveSeedGuard {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "niwa-probe-vm")
	if err := os.WriteFile(marker, []byte(liveProbeMarkerText), 0o444); err != nil {
		t.Fatal(err)
	}
	return liveSeedGuard{
		disposable: "1",
		marker:     marker,
		virt:       func() (string, error) { return "kvm", nil },
		personHome: t.TempDir(),
	}
}

func TestLiveSeedGuard_NeedsEveryFact(t *testing.T) {
	if err := liveSeedFacts(t).check(liveSeedRoot(t)); err != nil {
		t.Fatalf("every fact holds, but the guard refuses: %v", err)
	}
	tests := map[string]struct {
		change func(t *testing.T, g *liveSeedGuard, root *livegate.Root)
		want   string
	}{
		"no variable":    {func(_ *testing.T, g *liveSeedGuard, _ *livegate.Root) { g.disposable = "" }, "NIWA_LIVE_DISPOSABLE"},
		"another value":  {func(_ *testing.T, g *liveSeedGuard, _ *livegate.Root) { g.disposable = "true" }, "NIWA_LIVE_DISPOSABLE"},
		"no marker file": {func(_ *testing.T, g *liveSeedGuard, _ *livegate.Root) { g.marker += ".gone" }, "marker file"},
		"another marker text": {func(t *testing.T, g *liveSeedGuard, _ *livegate.Root) {
			g.marker = filepath.Join(t.TempDir(), "m")
			if err := os.WriteFile(g.marker, []byte("something else\n"), 0o444); err != nil {
				t.Fatal(err)
			}
		}, "text"},
		"a marker link": {func(t *testing.T, g *liveSeedGuard, _ *livegate.Root) {
			link := filepath.Join(t.TempDir(), "m")
			if err := os.Symlink(g.marker, link); err != nil {
				t.Fatal(err)
			}
			g.marker = link
		}, "regular file"},
		"not a VM": {func(_ *testing.T, g *liveSeedGuard, _ *livegate.Root) {
			g.virt = func() (string, error) { return "none", nil }
		}, "not a VM"},
		"no detector": {func(_ *testing.T, g *liveSeedGuard, _ *livegate.Root) {
			g.virt = func() (string, error) { return "", errors.New("not installed") }
		}, "can't be told"},
		"not a probe root": {func(_ *testing.T, _ *liveSeedGuard, root *livegate.Root) {
			root.Path = filepath.Dir(root.Path)
		}, "temp root"},
		"another HOME":      {func(t *testing.T, g *liveSeedGuard, _ *livegate.Root) { t.Setenv("HOME", g.personHome) }, "own home"},
		"the person's home": {func(_ *testing.T, g *liveSeedGuard, root *livegate.Root) { g.personHome = root.Home() }, "person's own"},
		"no person's home":  {func(_ *testing.T, g *liveSeedGuard, _ *livegate.Root) { g.personHome = "" }, "can't be told apart"},
		"a .niwa already": {func(t *testing.T, _ *liveSeedGuard, root *livegate.Root) {
			if err := os.Mkdir(filepath.Join(root.Home(), ".niwa"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "already holds"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			g, root := liveSeedFacts(t), liveSeedRoot(t)
			tc.change(t, &g, &root)
			if err := g.check(root); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the guard gives %v, want a refusal holding %q", err, tc.want)
			}
		})
	}
}
