package niwa_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// trusted is the folders the person's Claude Code trusts.
func (w *launchFixture) trusted(t *testing.T) []string {
	t.Helper()
	var doc struct {
		Projects map[string]any `json:"projects"`
	}
	must(t, json.Unmarshal(contents(t, filepath.Join(w.home, ".claude.json")), &doc))
	return slices.Sorted(maps.Keys(doc.Projects))
}

// failing is a workspace whose instances Claude Code trusts, so that a failed
// create has an entry to take back too, with one instance that was made.
func failing(t *testing.T) (w *launchFixture, opts niwa.PrepareOptions, configuration string, made *niwa.PreparedInstance) {
	t.Helper()
	fileRemotes(t)
	w, opts = prepareHere(t)
	configuration = strings.Replace(w.workspace(), "[claude]\n", "[claude]\ntrust_instances = true\n", 1)
	w.write(t, "work/.niwa/workspace.toml", configuration, 0o644)
	w.write(t, "home/.claude.json", "{}\n", 0o600)
	made, err := niwa.PrepareInstance(t.Context(), opts)
	must(t, err)
	if !slices.Contains(w.trusted(t), made.Path) || len(w.links(t)) != 1 {
		t.Fatalf("an instance that was made isn't trusted or has no link: %q, %q", w.trusted(t), w.links(t))
	}
	return w, opts, configuration, made
}

// markerBlocked puts a folder where the pending marker goes.
func markerBlocked(instance string) error {
	path := filepath.Join(instance, removal.DispatchPendingMarker)
	return errors.Join(os.RemoveAll(path), os.MkdirAll(path, 0o700))
}

// A failure at any step of the create, or after it, leaves no folder, no link
// and no trust entry niwa can find, or the error names what stayed and why. first and last
// run where the create writes its pending marker, before anything else of the
// instance and once the instance is ready.
func TestPrepareInstanceTakesBackAFailure(t *testing.T) {
	w, opts, configuration, made := failing(t)
	before := w.trusted(t)
	const git = "/usr/bin/git -c user.name=a -c user.email=a@example.com "
	const uncommitted = "echo mine > new.go\n"
	const commits = uncommitted + git + "add new.go\n" + git + "commit --quiet -m work\n"
	const breaksState = "rm \"$i/.niwa/instance.json\" && mkdir \"$i/.niwa/instance.json\"\n"
	// Leaving the person's configuration alone excludes trust, and has the
	// plugins looked for once the instance is there.
	leaves := strings.Replace(strings.Replace(configuration, "trust_instances", "leave_user_config", 1), `"demo@market"`, `"demo@market", "missing@market"`, 1)
	closeTo := func(folder func(string) string) func(string) error {
		return func(instance string) error {
			t.Cleanup(func() { _ = os.Chmod(folder(instance), 0o700) })
			return os.Chmod(folder(instance), 0o500)
		}
	}
	inside := func(name string) func(string) string {
		return func(instance string) string { return filepath.Join(instance, name) }
	}
	hookLinks := func(instance string) string {
		return filepath.Dir(workspace.HookNiwaLink(w.root, filepath.Base(instance)))
	}
	for _, c := range []struct {
		name          string
		configuration string            // "" is the fixture's
		files         map[string]string // the repository's, nil for the fixture's
		script        string            // its setup script
		first, last   func(instance string) error
		cancelled     bool   // the call is given up when the last marker is written
		says          string // in the error
		left          string // "folder" or "link", what couldn't be removed, or "both", what the rule keeps
		why           string // in the error, for what is left
	}{
		{name: "the first marker", first: markerBlocked, says: "is a directory"},
		{name: "cloning", files: map[string]string{}, says: "git"},
		{name: "writing settings", files: map[string]string{".claude": "a file where niwa's folder goes\n"}, says: ".claude"},
		{name: "saving the state", script: breaksState, says: "instance.json"},
		{name: "delivering niwa's plugin", configuration: configuration + "\n[instance.files]\n\"taken.txt\" = \".codex/skills\"\n", says: "skills"},
		{name: "the last marker", last: markerBlocked, says: "is a directory"},
		{name: "reading the state", last: func(instance string) error {
			return os.WriteFile(filepath.Join(instance, ".niwa", "instance.json"), []byte("{"), 0o600)
		}, says: "state", left: "both", why: "outside check keeps it"}, // the state says which files are niwa's
		{name: "a plugin nobody has", configuration: leaves, says: "missing"},
		{name: "a call that was given up", cancelled: true, says: context.Canceled.Error()},

		{name: "a file of someone's", configuration: leaves, script: "echo mine > notes.txt\n", says: "missing", left: "both", why: "repository check keeps it"},
		{name: "a commit only the clone has", configuration: leaves, script: commits, says: "missing", left: "both", why: "repository check keeps it"},
		// The script leaves files of its own outside the repositories too, which
		// count as the create's.
		{name: "saving the state after a script that builds a tool", script: "echo built > \"$i/tool\"\n" + breaksState, says: "instance.json"},
		{name: "saving the state over a folder that holds a file", script: breaksState + "echo mine > \"$i/.niwa/instance.json/mine\"\n", says: "instance.json", left: "both", why: "keeps it"},
		{name: "saving the state after a commit", script: commits + breaksState, says: "instance.json", left: "both", why: "repository check keeps it"},
		{name: "saving the state after a new file", script: uncommitted + breaksState, says: "instance.json", left: "both", why: "repository check keeps it"},
		{name: "the last marker after a commit", script: commits, last: markerBlocked, says: "is a directory", left: "both", why: "repository check keeps it"},
		{name: "the last marker after a new file", script: uncommitted, last: markerBlocked, says: "is a directory", left: "both", why: "repository check keeps it"},
		{name: "a file of niwa's a script removed", script: "rm \"$i/.claude/settings.json\"\n", says: "settings.json"},
		{name: "a file of niwa's a script removed after a commit", script: commits + "rm \"$i/.claude/settings.json\"\n", says: "settings.json", left: "both", why: "repository check keeps it"},
		{name: "a folder that's gone during the create", script: "/bin/rm -rf \"$i\"\n", says: "no such file"},
		{name: "a folder that's gone after it", last: os.RemoveAll, cancelled: true, says: context.Canceled.Error()},
		{name: "a folder that can't be emptied during the create", script: "mkdir -p \"$i/closed/in\"; /bin/chmod 500 \"$i/closed\"\n" + breaksState,
			says: "instance.json", left: "folder", why: "permission denied"},
		{name: "a folder that can't be emptied after it", last: closeTo(inside(".claude")), cancelled: true, says: context.Canceled.Error(), left: "folder", why: "can't move into staging"},
		{name: "a link that can't be removed", last: closeTo(hookLinks), cancelled: true, says: context.Canceled.Error(), left: "link", why: "permission denied"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if (c.left == "folder" || c.left == "link") && os.Geteuid() == 0 {
				c.left, c.why = "", "" // no folder is closed to root
			}
			w.write(t, "work/.niwa/taken.txt", "a file where the skills folder goes\n", 0o644)
			w.write(t, "work/.niwa/workspace.toml", cmp.Or(c.configuration, configuration), 0o644)
			switch {
			case c.files != nil && len(c.files) == 0:
				must(t, os.RemoveAll(filepath.Join(w.base, "app.git")))
			case c.files != nil:
				w.app(t, c.files)
			default:
				w.setup(t, cmp.Or(c.script, "echo ready\n"))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var instance string
			marked := 0
			onMarker(t, func() time.Time {
				do := c.first
				if marked++; marked == 2 {
					do = c.last
				}
				instance = newInstance(t, w, made.Path)
				if do != nil {
					must(t, do(instance))
				}
				if marked == 2 && c.cancelled {
					cancel()
				}
				return time.Now()
			})
			var inst *niwa.PreparedInstance
			var err error
			silent(t, func() { inst, err = niwa.PrepareInstance(ctx, opts) })
			t.Logf("the error: %v", err)
			if inst != nil || reasonOf(t, err) != "failed" || !strings.Contains(err.Error(), c.says) || errors.Is(err, context.Canceled) != c.cancelled {
				t.Errorf("the call gave %v and %v, want an error that says %q", inst, err, c.says)
			}

			wantFolders, wantLinks := []string{made.Path}, []string{hookLinks(made.Path)}
			link := workspace.HookNiwaLink(w.root, filepath.Base(instance))
			for what, path := range map[string]string{"folder": instance, "link": link} {
				stays := c.left == what || c.left == "both"
				if named := strings.Contains(err.Error(), "the "+what+" "+path); instance != "" && named != stays {
					t.Errorf("the error names the %s %s: %v, want %v: %v", what, path, named, stays, err)
				}
				switch {
				case stays && what == "folder":
					wantFolders = append(wantFolders, path)
				case stays:
					wantLinks = append(wantLinks, filepath.Dir(path))
				}
			}
			if !strings.Contains(err.Error(), c.why) {
				t.Errorf("the error doesn't say %q: %v", c.why, err)
			}
			slices.Sort(wantFolders)
			slices.Sort(wantLinks)
			if got := w.instances(t); !slices.Equal(got, wantFolders) {
				t.Errorf("the workspace has the instances %q, want %q", got, wantFolders)
			}
			if got := w.links(t); !slices.Equal(got, wantLinks) {
				t.Errorf("the workspace has the links %q, want %q", got, wantLinks)
			}
			// The state that says which entries are the instance's goes with a folder
			// somebody else removed.
			if c.left == "" && c.name != "a folder that's gone after it" || c.left == "link" {
				if after := w.trusted(t); !slices.Equal(before, after) {
					t.Errorf("Claude Code's trust entries went from %q to %q", before, after)
				}
			}
			if work, _ := filepath.Glob(filepath.Join(instance, "*", "app", "new.go")); strings.HasPrefix(c.script, uncommitted) && len(work) != 1 {
				t.Errorf("the script's file is gone: %q", work)
			}

			if c.left == "both" && c.why == "repository check keeps it" {
				w.takenOnceSafe(t, instance, strings.HasPrefix(c.script, commits))
				if left := append(w.instances(t), w.links(t)...); !slices.Equal(left, []string{made.Path, hookLinks(made.Path)}) || !slices.Equal(before, w.trusted(t)) {
					t.Errorf("after the pass %q is there, and Claude Code trusts %q", left, w.trusted(t))
				}
				return
			}

			for _, path := range []string{filepath.Dir(link), filepath.Join(instance, ".claude"), filepath.Join(instance, "closed")} {
				if isThere(path) {
					must(t, os.Chmod(path, 0o755))
				}
			}
			if c.name == "cloning" {
				var step *niwa.StepError
				if !errors.As(err, &step) || step.Program != "git" || step.ExitStatus <= 0 || !strings.Contains(step.Output(), "does not appear to be") {
					t.Fatalf("the failed step is %+v", step)
				}
				leavesOut(t, err, "does not appear to be")
			}
			if instance != "" {
				must(t, os.RemoveAll(instance))
				must(t, os.RemoveAll(filepath.Dir(link)))
			}
			before = w.trusted(t)
		})
	}
}

// takenOnceSafe checks that a pass past the wait leaves the kept instance while
// it holds a script's work, and takes it once the commit is on the remote or the
// new file is gone.
func (w *launchFixture) takenOnceSafe(t *testing.T, instance string, committed bool) {
	t.Helper()
	// A later pass judges the folder by its marker.
	if !isThere(filepath.Join(instance, removal.DispatchPendingMarker)) {
		t.Error("the folder has lost its pending marker")
	}
	late := time.Now().Add(removalpass.DispatchBackstopTTL + time.Minute)
	if said := w.pass(t, late); !isThere(instance) {
		t.Fatalf("a pass took the folder with the work in it:\n%s", said)
	}
	clone := filepath.Join(instance, "all", "app")
	if committed {
		if r := run(t, clone, w.env, "/usr/bin/git", "push", "--quiet", "origin", "HEAD:refs/heads/kept-"+filepath.Base(instance)); r.exit != 0 {
			t.Fatalf("pushing the commit: %s", r.stderr)
		}
	} else {
		for _, name := range []string{"new.go", "notes.txt"} {
			must(t, os.RemoveAll(filepath.Join(clone, name)))
		}
	}
	if said := w.pass(t, late); isThere(instance) {
		t.Errorf("a pass left the folder once its work was safe:\n%s", said)
		must(t, os.RemoveAll(instance))
	}
}

// newInstance is the one instance in the workspace beside known.
func newInstance(t *testing.T, w *launchFixture, known string) string {
	t.Helper()
	found := slices.DeleteFunc(w.instances(t), func(p string) bool { return p == known })
	if len(found) != 1 {
		t.Fatalf("the workspace has the new instances %q, want one", found)
	}
	return found[0]
}

// cloned makes the fixture's configuration a clone of a repository on this disk
// that holds it, as an older niwa kept it.
func (w *launchFixture) cloned(t *testing.T) {
	t.Helper()
	folder := filepath.Join(w.root, ".niwa")
	w.repository(t, "config", map[string]string{"workspace.toml": string(contents(t, filepath.Join(folder, "workspace.toml")))})
	must(t, os.RemoveAll(folder))
	if r := run(t, w.root, w.env, "/usr/bin/git", "clone", "--quiet", "file://"+filepath.Join(w.base, "config.git"), folder); r.exit != 0 {
		t.Fatalf("cloning the configuration: %s", r.stderr)
	}
}

// refreshed makes the fixture's configuration a copy niwa keeps of a repository
// that holds text by now, so a create replaces the configuration with it.
func (w *launchFixture) refreshed(t *testing.T, text string) {
	t.Helper()
	w.cloned(t)
	folder, from := filepath.Join(w.root, ".niwa"), "file://"+filepath.Join(w.base, "config.git")
	must(t, os.RemoveAll(filepath.Join(folder, ".git")))
	must(t, workspace.WriteProvenance(folder, workspace.Provenance{
		SourceURL: from, Host: from, Owner: filepath.Base(w.base), Repo: "config",
		ResolvedCommit: strings.Repeat("1", 40), FetchedAt: time.Now(), FetchMechanism: "git-clone-fallback",
	}))
	must(t, os.RemoveAll(filepath.Join(w.base, "config.git")))
	w.repository(t, "config", map[string]string{"workspace.toml": text})
}

// The plugins are looked for by the configuration the instance was made with, not
// by the one the create replaced.
func TestPrepareInstanceRefreshedLeaveUserConfigIsFollowed(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	w.refreshed(t, w.workspace())
	must(t, os.WriteFile(filepath.Join(w.root, ".niwa", "workspace.toml"), []byte(strings.Replace(w.workspace(), "[claude]\n", "[claude]\nleave_user_config = true\n", 1)), 0o644))
	var inst *niwa.PreparedInstance
	var err error
	silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if state, err := workspace.LoadState(inst.Path); err != nil || state.LeaveUserConfig {
		t.Errorf("the refreshed configuration wasn't used: %v", err)
	}
}

// A create that brings a configuration under which the request may not have its
// mode is the one refusal that comes after an instance was made. It takes the
// instance back.
func TestPrepareInstanceRefreshedModeIsTakenBack(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	w.refreshed(t, strings.Replace(w.workspace(), `permissions = "bypass"`, `permissions = "ask"`, 1))
	opts.Request.PermissionMode = "bypassPermissions"
	made := 0
	onMarker(t, func() time.Time { made++; return time.Now() })
	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(t.Context(), opts) })
	var mode *niwa.PermissionModeError
	if reasonOf(t, err) != "permission-mode-too-loose" || !errors.As(err, &mode) || slices.Contains(mode.Allowed, "bypassPermissions") || made != 2 {
		t.Errorf("the call gave %v, having marked an instance %d times", err, made)
	}
	if left := append(w.instances(t), w.links(t)...); len(left) > 0 {
		t.Errorf("the call left %q", left)
	}
}

// The undo doesn't ask whether a session was started in an instance nobody was
// told of, so a session store niwa can't read keeps none.
func TestPrepareInstanceTakesBackBesideAnUnreadableSessionStore(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	marked := 0
	onMarker(t, func() time.Time {
		if marked++; marked == 2 {
			store := workspace.SessionsDir(w.root)
			must(t, os.RemoveAll(store))
			must(t, os.WriteFile(store, []byte("a file where the store goes"), 0o600))
			cancel()
		}
		return time.Now()
	})
	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(ctx, opts) })
	if !errors.Is(err, context.Canceled) || marked != 2 {
		t.Errorf("the call gave %v, having marked the instance %d times", err, marked)
	}
	if left := append(w.instances(t), w.links(t)...); len(left) > 0 {
		t.Errorf("the call left %q: %v", left, err)
	}
}

// A call given up at any point takes back what it made and gives the context's
// error. The points are children it starts: before the instance, in it, and in
// its setup.
func TestPrepareInstanceGivenUpTakesBackWhatItMade(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	for _, point := range []string{"gh auth token", "git clone --mirror", "claude --version", "01-ready.sh", "claude plugin install"} {
		t.Run(point, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			forgetMirrors(t, w)
			var reached atomic.Bool
			stop := childproc.Watch(func(_ context.Context, argv []string) {
				if strings.HasPrefix(childKey(argv), point) {
					reached.Store(true)
					cancel()
				}
			})
			defer stop()
			var inst *niwa.PreparedInstance
			var err error
			silent(t, func() { inst, err = niwa.PrepareInstance(ctx, opts) })
			var e *niwa.Error
			if !reached.Load() || inst != nil || !errors.As(err, &e) || e.Err != context.Canceled || e.Reason != "failed" {
				t.Errorf("the call got there: %v, and gave %v and %v", reached.Load(), inst, err)
			}
			if left := append(w.instances(t), w.links(t)...); len(left) > 0 {
				t.Errorf("the call left %q", left)
				w.clear(t)
			}
		})
	}
}

// A call given up while niwa's ignore entries fail is taken back too, though the
// clone's git would show niwa's own files as nobody's.
func TestPrepareInstanceGivenUpAtAnIgnoreEntry(t *testing.T) {
	w, opts := prepareHere(t)
	// With servers and variables the entries come earlier, and the call fails.
	plain, _, _ := strings.Cut(w.workspace(), "[mcp.servers.first]")
	w.write(t, "work/.niwa/workspace.toml", plain, 0o644)
	w.write(t, "bin/git", `#!/bin/sh
case "$*" in *--git-common-dir*) exit 7 ;; esac
exec /usr/bin/git "$@"
`, 0o755)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer childproc.Watch(func(_ context.Context, argv []string) {
		if slices.Contains(argv, "--git-common-dir") {
			cancel()
		}
	})()
	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(ctx, opts) })
	if ctx.Err() == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("the call given up: %v, gave %v", ctx.Err() != nil, err)
	}
	if left := append(w.instances(t), w.links(t)...); len(left) > 0 {
		t.Errorf("the call left %q", left)
	}
}

// The setup script that runs when the call is given up is let finish, no other
// one starts, and what it committed is kept.
func TestPrepareInstanceGivenUpStartsNoFurtherScript(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	const git = "/usr/bin/git -c user.name=a -c user.email=a@example.com "
	w.app(t, map[string]string{
		"scripts/setup/01-first.sh":  "#!/bin/sh\nsleep 0.2\necho mine > new.go\n" + git + "add new.go\n" + git + "commit --quiet -m work\n",
		"scripts/setup/02-second.sh": "#!/bin/sh\n: > " + w.base + "/second\n",
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer childproc.Watch(func(_ context.Context, argv []string) {
		if filepath.Base(argv[0]) == "01-first.sh" {
			cancel()
		}
	})()
	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(ctx, opts) })
	left := w.instances(t)
	if !errors.Is(err, context.Canceled) || len(left) != 1 || !strings.Contains(err.Error(), "repository check keeps it") || !isThere(filepath.Join(left[0], "all", "app", "new.go")) {
		t.Errorf("the call gave %v and left %q", err, left)
	}
	if isThere(filepath.Join(w.base, "second")) {
		t.Error("the second script ran")
	}
}

// Every child of the undo keeps its output apart, and none is ended by the
// context that ended the call.
func TestPrepareInstanceUndoOutlivesTheCall(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	marked := 0
	onMarker(t, func() time.Time {
		if marked++; marked == 2 {
			cancel()
		}
		return time.Now()
	})
	// The removal rule reads repositories side by side.
	var mu sync.Mutex
	var undone int
	var faults bytes.Buffer
	defer childproc.Watch(func(child context.Context, argv []string) {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil {
			undone++
			if !childoutput.IsApart(child) || child.Err() != nil {
				fmt.Fprintf(&faults, "%s: apart %v, ended by %v\n", childKey(argv), childoutput.IsApart(child), child.Err())
			}
		}
	})()
	_, err := niwa.PrepareInstance(ctx, opts)
	if !errors.Is(err, context.Canceled) || undone == 0 || faults.Len() > 0 || len(w.instances(t)) > 0 {
		t.Errorf("the call gave %v and its undo started %d children, with the faults\n%s", err, undone, faults.String())
	}
}
