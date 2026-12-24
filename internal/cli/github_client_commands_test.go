package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// apiStandIn is a server on this machine that answers every request 404 and
// counts the connections opened to it, a TLS handshake it can't answer among
// them.
type apiStandIn struct {
	addr  string
	conns atomic.Int32
}

func newAPIStandIn(t *testing.T) *apiStandIn {
	t.Helper()
	s := &apiStandIn{}
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			s.conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	s.addr = srv.Listener.Addr().String()
	return s
}

// badURLs are addresses of the stand-in that a release build refuses.
func (s *apiStandIn) badURLs() map[string]string {
	return map[string]string{
		"plain http":        "http://" + s.addr,
		"user and password": "https://someone:hunter2@" + s.addr + "/api/v3",
		"query":             "https://" + s.addr + "/api/v3?token=hunter2",
	}
}

// checkQuiet fails the test when out repeats any part of the address.
func (s *apiStandIn) checkQuiet(t *testing.T, out string) {
	t.Helper()
	for _, part := range []string{s.addr, "hunter2", "someone"} {
		if strings.Contains(out, part) {
			t.Errorf("the output repeats %q from the address:\n%s", part, out)
		}
	}
}

// treeOf returns every path under dirs with its mode and content.
func treeOf(t *testing.T, dirs []string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			entry := info.Mode().String()
			if info.Mode().IsRegular() {
				body, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				entry += "\n" + string(body)
			}
			tree[p] = entry
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return tree
}

func checkSameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, v := range after {
		if old, ok := before[p]; !ok {
			t.Errorf("the refused command made %s", p)
		} else if old != v {
			t.Errorf("the refused command changed %s", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("the refused command removed %s", p)
		}
	}
}

// apiURLRun is what one run of a command printed and returned.
type apiURLRun struct {
	stdout, stderr string
	err            error
}

func (r apiURLRun) all() string {
	return fmt.Sprintf("%s\n%s\n%v", r.stdout, r.stderr, r.err)
}

// apiURLCommand is a command set up to reach the point where it builds its
// GitHub client.
type apiURLCommand struct {
	// dirs is where the command could write.
	dirs []string
	run  func() apiURLRun
	// refused holds a command's own checks after a refusal.
	refused func(t *testing.T)
}

// homeDirs are the test's home and configuration directories, which TestMain
// or the fixture made.
func homeDirs() []string {
	return []string{os.Getenv("HOME"), os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_STATE_HOME")}
}

// runCobra runs a command function with its output captured.
func runCobra(run func(*cobra.Command, []string) error, args ...string) apiURLRun {
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetContext(context.Background())
	cmd.Flags().Bool("json", false, "")
	err := run(cmd, args)
	return apiURLRun{out.String(), errOut.String(), err}
}

// giveInitAContext gives initCmd the context cobra gives it in a real run.
func giveInitAContext(t *testing.T) {
	t.Helper()
	prev := initCmd.Context()
	initCmd.SetContext(context.Background())
	t.Cleanup(func() { initCmd.SetContext(prev) })
}

func initCommand(args ...string) func(t *testing.T) apiURLCommand {
	return func(t *testing.T) apiURLCommand {
		isolateProvisioning(t)
		giveInitAContext(t)
		dir := chdirAndXDG(t)
		return apiURLCommand{dirs: append(homeDirs(), dir), run: func() apiURLRun {
			var out bytes.Buffer
			initCmd.SetOut(&out)
			defer initCmd.SetOut(os.Stdout)
			stderr, err := captureStderr(t, func() error { return executeInit(t, args...) })
			return apiURLRun{out.String(), stderr, err}
		}}
	}
}

// TestCommandsCheckTheGitHubAPIURL covers #1688: a command that is about to
// build a GitHub client refuses a NIWA_GITHUB_API_URL that niwa watch would
// refuse, before it opens a connection or writes anything, and doesn't repeat
// the address. A good address and an unset one work as they did.
func TestCommandsCheckTheGitHubAPIURL(t *testing.T) {
	needGit(t)
	for _, c := range []struct {
		name  string
		setup func(t *testing.T) apiURLCommand
		// reason is the word of the refusal document the command prints;
		// "" for a command that prints none, whose standard output is empty.
		reason string
		// asks is set when the command asks GitHub for the source it was given.
		asks bool
		// works reports whether err is what the command returns once it is
		// past the check; nil means no error.
		works func(err error) bool
	}{
		{name: "apply", setup: func(t *testing.T) apiURLCommand {
			isolateProvisioning(t)
			root, _ := setupRootScopeFixture(t)
			return apiURLCommand{dirs: append(homeDirs(), root), run: func() apiURLRun {
				stderr, err := runApplyIn(t, root, nil, withCascade)
				return apiURLRun{stderr: stderr, err: err}
			}}
		}},
		{name: "create", setup: func(t *testing.T) apiURLCommand {
			isolateProvisioning(t)
			root := setupHookWorkspace(t, false)
			chdir(t, root)
			return apiURLCommand{dirs: append(homeDirs(), root), run: func() apiURLRun { return runCobra(runCreate) }}
		}},
		{name: "session start hook", setup: func(t *testing.T) apiURLCommand {
			isolateProvisioning(t)
			root, jobs := setupHookWorkspace(t, true), t.TempDir()
			writeJobState(t, jobs, testSessionID[:8], testSessionID, "bg")
			// The hook takes the session's own lock and the session store's
			// before it provisions. Their files outlive every start that took
			// them, so they're here already.
			for _, take := range []func() (func(), error){
				func() (func(), error) { return takeSessionStartLock(root, testSessionID) },
				func() (func(), error) { return workspace.LockSessionStore(root) },
			} {
				release, err := take()
				if err != nil {
					t.Fatal(err)
				}
				release()
			}
			return apiURLCommand{dirs: append(homeDirs(), root, jobs), run: func() apiURLRun {
				out, stderr, err := runStart(t, instanceHookPayload{
					HookEventName: hookEventSessionStart, SessionID: testSessionID, Cwd: root,
				}, jobs)
				return apiURLRun{out, stderr, err}
			}}
		}},
		{name: "dispatch", reason: clidoc.ReasonGitHubAPIURLInvalid, setup: func(t *testing.T) apiURLCommand {
			root, f := newDispatchGoldenFixture(t, false)
			return apiURLCommand{dirs: append(homeDirs(), root), run: func() apiURLRun {
				out, stderr, _, err := runDispatchCommandLine(t, []string{"--json", "--detach", "do a thing"})
				return apiURLRun{out, stderr, err}
			}, refused: func(t *testing.T) {
				if f.provisionCalled != 0 || f.launchCalled != 0 {
					t.Errorf("the refused dispatch provisioned %d instances and launched %d workers", f.provisionCalled, f.launchCalled)
				}
			}}
		}},
		{name: "resume that restores", reason: clidoc.ReasonGitHubAPIURLInvalid, setup: func(t *testing.T) apiURLCommand {
			f := newResumeFixture(t, "")
			f.writeRecord(t, f.record())
			f.writeTranscript(t, resumeTestSessionID)
			// Resume holds the instance's lock while it finds out whether the
			// instance is gone, and only a restore builds a client. The lock
			// file outlives every command that took it, so it's here already.
			release, err := instancelock.Take(f.instancePath(), "resume")
			if err != nil {
				t.Fatal(err)
			}
			release()
			return apiURLCommand{dirs: append(homeDirs(), f.root), run: func() apiURLRun {
				out, stderr, _, err := runResumeCommandLine(t, []string{"--json", resumeTestInstance})
				return apiURLRun{out, stderr, err}
			}, refused: func(t *testing.T) {
				if calls := f.calls(t); len(calls) != 0 {
					t.Errorf("the refused resume started claude: %v", calls)
				}
			}}
		}},
		{name: "reset", works: func(err error) bool { return errors.Is(err, errResetSeam) }, setup: func(t *testing.T) apiURLCommand {
			isolateProvisioning(t)
			root, _, _ := resetCheckInstance(t, nil)
			return apiURLCommand{dirs: append(homeDirs(), root), run: func() apiURLRun {
				err, stderr := runResetCheck(t)
				return apiURLRun{stderr: stderr, err: err}
			}}
		}},
		{name: "workspace make", reason: clidoc.ReasonGitHubAPIURLInvalid, setup: func(t *testing.T) apiURLCommand {
			makeEnv(t)
			fixture, parent := authFixtureRepo(t), canonicalTempDir(t)
			return apiURLCommand{dirs: append(homeDirs(), parent), run: func() apiURLRun {
				out, stderr, err := runMakeCapturing(t, "--json", "--repo", "file://"+fixture, "acme", filepath.Join(parent, "ws"))
				return apiURLRun{out, stderr, err}
			}}
		}},
		{name: "workspace retry", reason: clidoc.ReasonGitHubAPIURLInvalid,
			works: func(err error) bool { return wsExitCode(err) == clidoc.ExitIncomplete },
			setup: func(t *testing.T) apiURLCommand {
				folder, _, _ := madeForRetry(t, "missing")
				return apiURLCommand{dirs: append(homeDirs(), folder), run: func() apiURLRun {
					out, stderr, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
					return apiURLRun{out, stderr, err}
				}}
			}},
		{name: "init", asks: true, setup: initCommand("my-ws", "--from", "tools/app")},
		{name: "init with an overlay", asks: true, setup: initCommand("my-ws", "--overlay", "tools/overlay")},
		{name: "init with bootstrap", asks: true, setup: initCommand("my-ws", "--from", "tools/app", "--bootstrap")},
		{name: "config set global", asks: true, setup: func(t *testing.T) apiURLCommand {
			isolateProvisioning(t)
			dir, err := config.GlobalConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(dir, "niwa.toml"), "# the configuration registered before\n")
			return apiURLCommand{dirs: homeDirs(), run: func() apiURLRun { return runCobra(runConfigSetGlobal, "tools/app") }}
		}},
		{name: "source inspect", asks: true, setup: func(t *testing.T) apiURLCommand {
			isolateProvisioning(t)
			return apiURLCommand{dirs: homeDirs(), run: func() apiURLRun { return runCobra(runSourceInspect, "tools/app") }}
		}},
	} {
		// past fails the test unless r got through the check and did what the
		// command does then.
		past := func(t *testing.T, r apiURLRun) {
			t.Helper()
			if strings.Contains(r.all(), "NIWA_GITHUB_API_URL") {
				t.Fatalf("the address was refused:\n%s", r.all())
			}
			switch {
			case c.asks: // the answer is a 404, which each command reports its own way
			case c.works != nil:
				if !c.works(r.err) {
					t.Fatalf("the command didn't work as before:\n%s", r.all())
				}
			case r.err != nil:
				t.Fatalf("the command didn't work as before:\n%s", r.all())
			}
		}
		t.Run(c.name, func(t *testing.T) {
			t.Run("refused, then a good address", func(t *testing.T) {
				cmd := c.setup(t)
				t.Setenv("GITHUB_TOKEN", "made-up-token")
				server := newAPIStandIn(t)
				useReleaseBuildAPIURLRule(t)
				before := treeOf(t, cmd.dirs)
				for name, url := range server.badURLs() {
					t.Setenv("NIWA_GITHUB_API_URL", url)
					r := cmd.run()
					if r.err == nil || !strings.Contains(r.all(), "NIWA_GITHUB_API_URL") {
						t.Fatalf("%s: not refused naming the variable:\n%s", name, r.all())
					}
					server.checkQuiet(t, r.all())
					if c.reason == "" && r.stdout != "" {
						t.Errorf("%s: standard output = %q, want it empty", name, r.stdout)
					}
					if c.reason != "" {
						if doc := decodeRefusal(t, []byte(r.stdout)); doc.Reason != c.reason {
							t.Errorf("%s: refusal = %+v, want reason %s", name, doc, c.reason)
						}
					}
					if n := server.conns.Load(); n != 0 {
						t.Fatalf("%s: %d connections opened to the address", name, n)
					}
					checkSameTree(t, before, treeOf(t, cmd.dirs))
					if cmd.refused != nil {
						cmd.refused(t)
					}
				}

				githubclient.LoopbackHTTP = func() bool { return true }
				t.Setenv("NIWA_GITHUB_API_URL", "http://"+server.addr)
				past(t, cmd.run())
				if n := server.conns.Load(); c.asks && n == 0 {
					t.Error("a good address was never asked")
				}
			})
			t.Run("unset", func(t *testing.T) {
				cmd := c.setup(t)
				t.Setenv("GITHUB_TOKEN", "made-up-token")
				t.Setenv("NIWA_GITHUB_API_URL", "")
				useReleaseBuildAPIURLRule(t)
				sent := &sentRequests{}
				real := http.DefaultTransport
				http.DefaultTransport = sent
				t.Cleanup(func() { http.DefaultTransport = real })
				past(t, cmd.run())
				if c.asks && len(sent.with) == 0 {
					t.Error("GitHub was never asked")
				}
				for _, to := range sent.with {
					if to != "https://api.github.com" {
						t.Errorf("the token went to %s, want GitHub's own API", to)
					}
				}
			})
		})
	}
}

// A command that asks GitHub nothing works whatever the variable holds.
func TestCommandsThatAskGitHubNothingIgnoreTheAPIURL(t *testing.T) {
	needGit(t)
	bad := func(t *testing.T) {
		useReleaseBuildAPIURLRule(t)
		t.Setenv("NIWA_GITHUB_API_URL", "http://ghe.example/api/v3")
	}

	t.Run("resume into an instance that is there", func(t *testing.T) {
		f := newResumeFixture(t, "")
		f.writeRecord(t, f.record())
		f.writeTranscript(t, resumeTestSessionID)
		f.presentInstance(t)
		bad(t)
		out, stderr, err := runResumeCmd(t, resumeTestInstance)
		if err != nil || len(f.calls(t)) == 0 {
			t.Fatalf("resume = %v, %d calls to claude\n%s\n%s", err, len(f.calls(t)), out, stderr)
		}
	})
	t.Run("init with no source", func(t *testing.T) {
		dir := chdirAndXDG(t)
		bad(t)
		if err := executeInit(t, "my-ws"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "my-ws", ".niwa", "workspace.toml")); err != nil {
			t.Error(err)
		}
	})
	t.Run("apply to one worktree", func(t *testing.T) {
		_, inst, _ := setupTwoInstanceRoot(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		wt := filepath.Join(inst, workspace.StateDir, "worktrees", "myrepo-aabbccdd")
		sessions := filepath.Join(inst, workspace.StateDir, "sessions")
		for _, dir := range []string{filepath.Join(inst, "public", "myrepo"), wt, sessions} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		// Apply looks the worktree up by its resolved path.
		wt, err := filepath.EvalSymlinks(wt)
		if err != nil {
			t.Fatal(err)
		}
		st := worktree.NewSessionLifecycleState("aabbccdd", "myrepo", "api url", "", wt, "")
		if err := worktree.WriteSessionLifecycleState(sessions, st); err != nil {
			t.Fatal(err)
		}
		bad(t)
		if _, err := runApplyIn(t, wt, nil, withNoScopeFlag); err != nil {
			t.Fatal(err)
		}
		if len(worktreeFiles(t, wt)) == 0 {
			t.Error("the apply wrote nothing in the worktree")
		}
	})
	t.Run("config set global from a file source", func(t *testing.T) {
		isolateProvisioning(t)
		src := filepath.Join(canonicalTempDir(t), "conf")
		passGit(t, filepath.Dir(src), "init", "-q", "-b", "main", src)
		writeTestFile(t, filepath.Join(src, "niwa.toml"), "# from the file source\n")
		passGit(t, src, "add", ".")
		passGit(t, src, "commit", "-q", "-m", "init")
		bad(t)
		if r := runCobra(runConfigSetGlobal, "file://"+src); r.err != nil {
			t.Fatal(r.all())
		}
		dir, err := config.GlobalConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "niwa.toml")); err != nil {
			t.Error(err)
		}
	})
	t.Run("init from a file source", func(t *testing.T) {
		isolateProvisioning(t)
		src := filepath.Join(canonicalTempDir(t), "conf")
		passGit(t, filepath.Dir(src), "init", "-q", "-b", "main", src)
		writeTestFile(t, filepath.Join(src, ".niwa", "workspace.toml"), "[workspace]\nname = \"conf\"\n")
		passGit(t, src, "add", ".")
		passGit(t, src, "commit", "-q", "-m", "init")
		giveInitAContext(t)
		dir := chdirAndXDG(t)
		bad(t)
		if err := executeInit(t, "my-ws", "--from", "file://"+src); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "my-ws", ".niwa", "workspace.toml")); err != nil {
			t.Error(err)
		}
	})
}

// niwa init checks the address when its source or its overlay is on GitHub,
// the overlay it derives from the source included.
func TestInitFetchesFromGitHub(t *testing.T) {
	overlay, noOverlay := initOverlay, initNoOverlay
	t.Cleanup(func() { initOverlay, initNoOverlay = overlay, noOverlay })
	for _, c := range []struct {
		name, source, overlay string
		mode                  initMode
		noOverlay, want       bool
	}{
		{name: "GitHub source", mode: modeClone, source: "acme/conf", noOverlay: true, want: true},
		{name: "source on another host", mode: modeClone, source: "https://git.example/acme/conf", want: true},
		{name: "source on another host, no overlay", mode: modeClone, source: "https://git.example/acme/conf", noOverlay: true},
		{name: "no source", mode: modeNamed},
		{name: "no source, GitHub overlay", mode: modeNamed, overlay: "acme/overlay", want: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			initOverlay, initNoOverlay = c.overlay, c.noOverlay
			if got := initFetchesFromGitHub(c.mode, c.source); got != c.want {
				t.Errorf("initFetchesFromGitHub = %v, want %v", got, c.want)
			}
		})
	}
}

// With the variable unset, a wake pass reads a checks item from GitHub's own
// API.
func TestWakePassAsksGitHubWithNoAPIURL(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	t.Setenv("NIWA_GITHUB_API_URL", "")
	useReleaseBuildAPIURLRule(t)
	sent := &sentRequests{}
	real := http.DefaultTransport
	http.DefaultTransport = sent
	t.Cleanup(func() { http.DefaultTransport = real })

	if out := f.run(t); strings.Contains(out, clidoc.WakeUnknownAPIURLInvalid) {
		t.Errorf("an unset address was refused: %q", out)
	}
	if len(sent.with) == 0 {
		t.Error("GitHub was never asked")
	}
	for _, to := range sent.with {
		if to != "https://api.github.com" {
			t.Errorf("the token went to %s, want GitHub's own API", to)
		}
	}
}

// A wake pass with a bad address refuses only the waits that need GitHub: a
// session waiting on something else is woken in the same pass, the refused
// wait makes no request, counts no attempt and writes no spacing stamp, and
// the next pass reads it once the address is right.
func TestWakePassRefusesOnlyTheWaitsThatNeedGitHub(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	writeFillInMapping(t, f.root, passSecondSession, f.inst, workspace.MappingOriginDispatch)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.items(t, passSecondSession, `{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}`)
	f.forge.runs[7] = "completed"
	good := os.Getenv("NIWA_GITHUB_API_URL")
	useReleaseBuildAPIURLRule(t)
	server := newAPIStandIn(t)

	for name, url := range server.badURLs() {
		t.Setenv("NIWA_GITHUB_API_URL", url)
		var out string
		stderr := captureOSStderr(t, func() { out = f.run(t) })
		if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownAPIURLInvalid)) {
			t.Errorf("%s: output = %q", name, out)
		}
		if n := strings.Count(stderr, "NIWA_GITHUB_API_URL"); n != 1 {
			t.Errorf("%s: standard error names the variable %d times, want once:\n%s", name, n, stderr)
		}
		server.checkQuiet(t, out+stderr)
	}
	if n := server.conns.Load(); n != 0 || f.forge.total() != 0 {
		t.Errorf("%d connections to the bad address and %d requests to the forge, want none", n, f.forge.total())
	}
	if f.sent != 1 || len(f.cores) != 1 || f.cores[0] != passSecondSession {
		t.Errorf("sent %d, cores %v; want the time item's session woken once", f.sent, f.cores)
	}
	if _, err := os.Stat(wake.ForgeStampPath(f.home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a pass that read nothing left a spacing stamp: %v", err)
	}
	if _, err := wake.ReadRecord(f.home, answerTestSession); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused wait has a wake record: %v", err)
	}

	githubclient.LoopbackHTTP = func() bool { return true }
	t.Setenv("NIWA_GITHUB_API_URL", good)
	f.run(t)
	if f.sent != 2 || f.cores[len(f.cores)-1] != answerTestSession {
		t.Errorf("sent %d, cores %v; want the refused wait's session woken once the address is right", f.sent, f.cores)
	}
}
