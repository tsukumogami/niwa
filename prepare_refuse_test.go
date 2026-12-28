package niwa_test

import (
	"errors"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
)

// Every reason but failed is given before anything is written, and the message
// holds no variable's value and nothing of the task. The one exception has a
// test of its own: TestPrepareInstanceRefreshedModeIsTakenBack.
func TestPrepareInstanceGivesEachReason(t *testing.T) {
	w, good := prepareHere(t)
	const machine, configured = "home/.config/niwa/config.toml", "work/.niwa/workspace.toml"
	configPath := filepath.Join(w.base, configured)
	workspaceText, machineText := contents(t, configPath), contents(t, filepath.Join(w.base, machine))
	above := callerplace.AncestryNone
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: above, Detail: "process 7 of the test"}
	}))
	setenv := func(o *niwa.PrepareOptions, name, value string) {
		t.Helper()
		must(t, os.Setenv(name, value))
		o.Env = os.Environ()
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer listener.Close()
	asked := make(chan struct{}, 1)
	go func() {
		if c, err := listener.Accept(); err == nil {
			_ = c.Close()
			asked <- struct{}{}
		}
	}()

	type change = func(o *niwa.PrepareOptions)
	ask := func(f func(r *niwa.LaunchRequest)) change { return func(o *niwa.PrepareOptions) { f(&o.Request) } }
	put := func(name, text string) change {
		return func(*niwa.PrepareOptions) { w.write(t, name, text, 0o644) }
	}
	set := func(settings string) change {
		return func(*niwa.PrepareOptions) { w.writeMachine(t, settings) }
	}
	niwaAt := func(name string, file, folder fs.FileMode) change {
		return func(o *niwa.PrepareOptions) {
			w.write(t, name, "#!/bin/sh\n", file)
			o.NiwaPath = filepath.Join(w.base, name)
			must(t, os.Chmod(o.NiwaPath, file))
			must(t, os.Chmod(filepath.Dir(o.NiwaPath), folder))
		}
	}
	// linkedNiwa has the path reach a niwa nobody else can change through links,
	// each a name in the fixture and what it holds.
	linkedNiwa := func(open, path string, links ...[2]string) change {
		return func(o *niwa.PrepareOptions) {
			w.write(t, "kept/bin/niwa", "#!/bin/sh\n", 0o755)
			for _, link := range links {
				at := filepath.Join(w.base, link[0])
				must(t, os.MkdirAll(filepath.Dir(at), 0o755))
				must(t, os.Symlink(link[1], at))
			}
			if open != "" {
				must(t, os.Chmod(filepath.Join(w.base, open), 0o777))
			}
			o.NiwaPath = w.base + "/" + path
		}
	}
	// anothers has a niwa reached through a link, where another user owns one
	// thing on the way.
	anothers := func(folder, owned string) change {
		return func(o *niwa.PrepareOptions) {
			linkedNiwa("", folder+"/niwa", [2]string{folder + "/niwa", "../kept/bin/niwa"})(o)
			t.Cleanup(niwa.StubOwner(os.Getuid()+1, filepath.Join(w.base, owned)))
		}
	}
	through := func(name string) string { return "goes through " + strconv.Quote(filepath.Join(w.base, name)) }
	rootAt := func(name string) change {
		return func(o *niwa.PrepareOptions) {
			w.write(t, name+"/.niwa/workspace.toml", w.workspace(), 0o644)
			o.WorkspaceRoot = filepath.Join(w.base, name)
		}
	}
	server := func(address string) change {
		return func(o *niwa.PrepareOptions) {
			w.write(t, configured, string(workspaceText)+"\n[[sources]]\norg = \"example\"\n", 0o644)
			setenv(o, "NIWA_GITHUB_API_URL", strings.ReplaceAll(address, "HOST", listener.Addr().String()))
		}
	}
	env := func(kv ...string) change {
		return func(o *niwa.PrepareOptions) { o.Env = append(slices.Clone(o.Env), kv...) }
	}
	cases := []struct {
		name, reason string
		change       change
		says         string
	}{
		{"no niwa path", "niwa-path-missing", func(o *niwa.PrepareOptions) { o.NiwaPath = "" }, "NiwaPath"},
		{"a relative niwa path", "niwa-path-invalid", func(o *niwa.PrepareOptions) { o.NiwaPath = "niwa" }, "absolute"},
		{"a niwa that isn't there", "niwa-path-invalid", func(o *niwa.PrepareOptions) { o.NiwaPath = filepath.Join(w.base, "nothing") }, "NiwaPath (below " + strconv.Quote(w.base) + ") isn't there"},
		{"a niwa that can't run", "niwa-path-invalid", niwaAt("other/niwa", 0o644, 0o755), "can be run"},
		{"a niwa path with a quote", "niwa-path-invalid", niwaAt("it's/niwa", 0o755, 0o755), "quote"},
		{"a niwa anyone can replace", "niwa-path-invalid", niwaAt("open/niwa", 0o755, 0o777), "everyone"},
		{"a niwa file anyone can write", "niwa-path-invalid", niwaAt("written/niwa", 0o777, 0o755), "file everyone can write to"},
		{"a link to a link anyone can replace", "niwa-path-invalid", linkedNiwa("open1", "first1/niwa",
			[2]string{"first1/niwa", "../open1/niwa"}, [2]string{"open1/niwa", w.base + "/kept/bin/niwa"}), through("open1")},
		{"a folder that is a link anyone can replace", "niwa-path-invalid", linkedNiwa("open2", "first2/niwa",
			[2]string{"first2/niwa", "../open2/bin/niwa"}, [2]string{"open2/bin", w.base + "/kept/bin"}), through("open2")},
		{"a folder anyone can replace that the path leaves again", "niwa-path-invalid", linkedNiwa("open3", "open3/in/../../kept/bin/niwa",
			[2]string{"open3/in/other", "nothing"}), through("open3")},
		{"another user's niwa", "niwa-path-invalid", anothers("own1", "kept/bin/niwa"), "is a file"},
		{"a niwa in another user's folder", "niwa-path-invalid", anothers("own2", "kept/bin"), through("kept/bin")},
		{"a niwa below another user's folder", "niwa-path-invalid", anothers("own3", "kept"), through("kept")},
		{"another user's link", "niwa-path-invalid", anothers("own4", "own4/niwa"), through("own4/niwa")},
		{"a link in another user's folder", "niwa-path-invalid", anothers("own5", "own5"), through("own5")},
		{"links without end", "niwa-path-invalid", linkedNiwa("", "loop/niwa",
			[2]string{"loop/niwa", "other"}, [2]string{"loop/other", "niwa"}), "can't be read"},
		{"a root with a quote", "request-invalid", rootAt("root's"), "quote"},
		{"a root with a control character", "request-invalid", rootAt("a\tb"), "control character"},
		{"a relative shell", "request-invalid", func(o *niwa.PrepareOptions) { o.Shell = "bin/sh" }, "Shell"},
		{"a shell with a control character", "request-invalid", func(o *niwa.PrepareOptions) { o.Shell = "/bin/s\nh" }, "Shell"},
		{"a relative root", "request-invalid", func(o *niwa.PrepareOptions) { o.WorkspaceRoot = "work" }, "absolute"},
		{"a root that isn't there", "folder-missing", func(o *niwa.PrepareOptions) { o.WorkspaceRoot = filepath.Join(w.base, "nothing") }, "WorkspaceRoot (below " + strconv.Quote(w.base) + ") doesn't exist"},
		{"a folder with no configuration", "not-workspace-root", func(o *niwa.PrepareOptions) { o.WorkspaceRoot = w.home }, "home"},
		{"a refresh that stopped halfway", "mid-refresh", func(*niwa.PrepareOptions) {
			must(t, os.Rename(filepath.Join(w.root, ".niwa"), filepath.Join(w.root, ".niwa"+config.PrevSuffix)))
		}, "refresh"},
		{"a configuration that can't be read", "config-unreadable", func(*niwa.PrepareOptions) {
			must(t, os.Remove(configPath))
			must(t, os.Symlink("workspace.toml", configPath))
		}, "read"},
		{"a configuration that doesn't parse", "config-syntax", put(configured, "[workspace\n"), "TOML"},
		{"a configuration niwa refuses", "config-invalid", put(configured, "[workspace]\nname = \"../up\"\n"), "checks"},
		// Neither parses, so the reason shows that niwa checks its limits first.
		{"a configuration nested too deeply", "config-invalid", put(configured, "a = "+strings.Repeat("[", 64)), "checks"},
		{"a configuration that is too large", "config-invalid", put(configured, "[workspace\n#"+strings.Repeat("x", 16<<20)), "checks"},
		{"a machine's configuration that can't be read", "global-config-unreadable", func(*niwa.PrepareOptions) {
			must(t, os.Remove(filepath.Join(w.base, machine)))
			must(t, os.Mkdir(filepath.Join(w.base, machine), 0o700))
		}, "global config"},
		{"a machine's configuration that doesn't parse", "global-config-invalid", put(machine, "[global\n"), "global config"},
		{"a machine's configuration nested too deeply", "global-config-invalid", put(machine, "a = "+strings.Repeat("[", 64)+strings.Repeat("]", 64)+"\n"), "global config"},
		{"a machine's model of two words", "global-config-invalid", set("dispatch_model = \"opus latest\"\n"), "dispatch_model"},
		{"a full disk", "disk-floor", put(machine, "[global.admission]\ndisk_floor_gib = 1000000000\n"), "GiB"},
		{"no Claude Code on the PATH", "claude-not-found", func(*niwa.PrepareOptions) {
			must(t, os.Rename(filepath.Join(w.bin, "claude"), filepath.Join(w.bin, "away")))
		}, "claude"},
		{"a level", "authority-unsupported", ask(func(r *niwa.LaunchRequest) { r.Authority.Level = "strict" }), "Authority"},
		{"a grant", "authority-unsupported", ask(func(r *niwa.LaunchRequest) { r.Authority.Grants = []string{"close-issue"} }), "Authority"},
		{"the mode auto", "permission-mode-unsupported", ask(func(r *niwa.LaunchRequest) { r.PermissionMode = "auto" }), "auto"},
		{"no mode where the machine says auto", "permission-mode-unsupported", set("dispatch_permission_mode = \"auto\"\n"), "auto"},
		{"any mode where the machine says dontAsk", "permission-mode-unsupported", func(o *niwa.PrepareOptions) {
			w.writeMachine(t, "dispatch_permission_mode = \"dontAsk\"\n")
			o.Request.PermissionMode = "plan"
		}, "dontAsk"},
		{"a mode looser than the machine's", "permission-mode-too-loose", func(o *niwa.PrepareOptions) {
			w.writeMachine(t, "dispatch_permission_mode = \"acceptEdits\"\n")
			o.Request.PermissionMode = "bypassPermissions"
		}, "acceptEdits"},
		{"a mode nobody knows", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.PermissionMode = "yolo" }), "yolo"},
		{"a variable with another value", "environment-mismatch", env("NOT_MENTIONED=planted-other"), "NOT_MENTIONED"},
		{"a variable only the session has", "environment-mismatch", env("ONLY_HERE=planted-other"), "entry"},
		{"a folder variable only the session has", "environment-mismatch", env("CLAUDE_CONFIG_DIR=/planted-other"), "CLAUDE_CONFIG_DIR"},
		{"a folder variable only the program has", "environment-mismatch", func(*niwa.PrepareOptions) {
			must(t, os.Setenv("XDG_STATE_HOME", "/planted-other"))
		}, "XDG_STATE_HOME"},
		{"a relative HOME", "request-invalid", func(o *niwa.PrepareOptions) { setenv(o, "HOME", "planted-other/home") }, "HOME"},
		{"a relative folder for settings", "request-invalid", func(o *niwa.PrepareOptions) { setenv(o, "XDG_CONFIG_HOME", "~/planted-other") }, "XDG_CONFIG_HOME"},
		{"an entry with no name", "request-invalid", env("planted-other"), "an equals sign"},
		{"a model that is a flag", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = "--model" }), "Model"},
		{"a model that is a flag after a space", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = " -x" }), "Model"},
		{"a model of two words", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = "opus latest" }), "Model"},
		{"a model too long to resume", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = strings.Repeat("m", 129) }), "Model"},
		{"an agent's variable", "inside-agent-session", func(o *niwa.PrepareOptions) { setenv(o, "CLAUDECODE", "planted-other") }, "CLAUDECODE"},
		{"a caller key", "inside-agent-session", func(o *niwa.PrepareOptions) { setenv(o, config.CallerKeyEnv, "planted-other") }, config.CallerKeyEnv},
		{"an agent above", "inside-agent-session", func(*niwa.PrepareOptions) { above = callerplace.AncestryAgent }, "process 7"},
		{"a process above that can't be read", "caller-unplaced", func(*niwa.PrepareOptions) { above = callerplace.AncestryUnknown }, "process 7"},
		// The person's GitHub token goes to this address, and the workspace has
		// an organization to ask it about.
		{"a password in GitHub's address", "github-api-url-invalid", server("https://planted-user:planted-other@HOST/planted-path"), "NIWA_GITHUB_API_URL"},
		{"a query in GitHub's address", "github-api-url-invalid", server("https://HOST/planted-path?planted-other"), "NIWA_GITHUB_API_URL"},
		{"plain http to GitHub's address", "github-api-url-invalid", server("http://planted-host.example/planted-path"), "NIWA_GITHUB_API_URL"},
		{"no address for GitHub", "github-api-url-invalid", server("planted-other"), "NIWA_GITHUB_API_URL"},
		// niwa sends its requests where the process's own variable says.
		{"a GitHub address Env leaves out", "github-api-url-invalid", func(o *niwa.PrepareOptions) {
			server("https://planted-user:planted-other@HOST")(o)
			o.Env = good.Env
		}, "NIWA_GITHUB_API_URL"},
	}

	given := []string{"failed"} // TestPrepareInstanceTakesBackAFailure
	for _, c := range cases {
		given = append(given, c.reason)
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				above = callerplace.AncestryNone
				for _, name := range []string{"NIWA_GITHUB_API_URL", "CLAUDECODE", config.CallerKeyEnv, "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
					must(t, os.Unsetenv(name))
				}
				must(t, os.Setenv("HOME", w.home))
				for path, text := range map[string][]byte{configured: workspaceText, machine: machineText} {
					_ = os.Rename(filepath.Join(w.root, ".niwa"+config.PrevSuffix), filepath.Join(w.root, ".niwa"))
					must(t, os.RemoveAll(filepath.Join(w.base, path)))
					w.write(t, path, string(text), 0o600)
				}
				_ = os.Rename(filepath.Join(w.bin, "away"), filepath.Join(w.bin, "claude"))
			}()
			o := good
			c.change(&o)
			before := w.files(t)
			var inst *niwa.PreparedInstance
			var err error
			silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), o) })
			if inst != nil || err == nil {
				t.Fatalf("the call accepted it: %v", inst)
			}
			if reason := reasonOf(t, err); reason != c.reason || !strings.Contains(err.Error(), c.says) {
				t.Errorf("the reason is %s, want %s and %q in: %v", reason, c.reason, c.says, err)
			}
			if after := w.files(t); !maps.EqualFunc(before, after, sameFile) {
				t.Errorf("the refusal wrote something: %v before, %v after", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
			}
			if left := append(w.instances(t), w.links(t)...); len(left) > 0 {
				t.Errorf("the refusal left %q", left)
			}
			leavesOut(t, err, "planted", "first line")
			switch c.reason {
			case "disk-floor":
				var low *niwa.LowDiskError
				if !errors.As(err, &low) || low.AvailableBytes == 0 || low.NeededBytes != 1000000000<<30 || low.Path == "" {
					t.Errorf("the amounts are %+v", low)
				}
			case "environment-mismatch":
				var v *niwa.VariableError
				if !errors.As(err, &v) || (v.Entry < 0) != (c.says == "XDG_STATE_HOME") || (v.Name == "") != (c.says == "entry") {
					t.Errorf("the variable is %+v", v)
				}
			case "permission-mode-unsupported", "permission-mode-too-loose":
				want := map[string][]string{
					"the mode auto":                           {"plan", "default", "acceptEdits", "bypassPermissions"},
					"a mode looser than the machine's":        {"plan", "default", "acceptEdits"},
					"no mode where the machine says auto":     {"plan", "default"},
					"any mode where the machine says dontAsk": nil,
				}
				var m *niwa.PermissionModeError
				if !errors.As(err, &m) || !slices.Equal(m.Allowed, want[c.name]) {
					t.Errorf("the modes a request may name are %+v, want %q", m, want[c.name])
				}
			}
		})
	}
	slices.Sort(given)
	if given, documented := slices.Compact(given), documentedReasons(t); !slices.Equal(given, documented) {
		t.Errorf("the cases give the reasons %q, and the documentation lists %q", given, documented)
	}
	select {
	case <-asked:
		t.Error("a refused call connected to the server")
	default:
	}

	// An address the commands accept is asked, so the refusals above came first.
	o := good
	server("https://HOST/planted-path")(&o)
	defer os.Unsetenv("NIWA_GITHUB_API_URL")
	setenv(&o, "GITHUB_TOKEN", "planted-token")
	defer os.Unsetenv("GITHUB_TOKEN")
	_, err = niwa.PrepareInstance(t.Context(), o)
	if reasonOf(t, err) != "failed" {
		t.Errorf("a server that hangs up gave %v", err)
	}
	leavesOut(t, err, "planted", "127.0.0.1", "first line")
	select {
	case <-asked:
	default:
		t.Error("nobody asked the server, so the refusals of its address prove nothing")
	}
}

// guideReasons is the reasons in the guide's table for PrepareInstance, sorted.
func guideReasons(page string) []string { return listedReasons(page, "PrepareInstance") }

// listedReasons is the reasons in the guide's table for call, sorted.
func listedReasons(page, call string) []string {
	_, section, _ := strings.Cut(page, "\n### Why "+call+" refuses\n")
	section, _, _ = strings.Cut(section, "\n## ")
	section, _, _ = strings.Cut(section, "\n### ")
	var listed []string
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\| [^|]+ \\|$").FindAllStringSubmatch(section, -1) {
		listed = append(listed, m[1])
	}
	slices.Sort(listed)
	return listed
}

// The guide lists the reasons the call gives and no other, which are the ones
// its documentation lists (TestPrepareInstanceGivesEachReason).
func TestTheGuideListsEveryReason(t *testing.T) {
	page, want := string(contents(t, libraryPage)), documentedReasons(t)
	if got := guideReasons(page); !slices.Equal(got, want) {
		t.Fatalf("the guide lists the reasons %q, and the call gives %q", got, want)
	}
	for _, r := range want {
		if clidoc.LibraryReasonWord(r) != r {
			t.Errorf("%s isn't the word the library gives", r)
		}
	}
	const row = "| `mid-refresh` |"
	if got := guideReasons(planted(t, page, row, "| mid-refresh |")); slices.Equal(got, want) {
		t.Error("the test takes a guide that lacks a reason")
	}
	if got := guideReasons(planted(t, page, row, "| `made-up` | it |\n"+row)); slices.Equal(got, want) {
		t.Error("the test takes a guide with a reason the call doesn't give")
	}
}
