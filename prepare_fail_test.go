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
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/removal"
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
// and no trust entry, or the error names what stayed and why. first and last
// run where the create writes its pending marker, before anything else of the
// instance and once the instance is ready.
func TestPrepareInstanceTakesBackAFailure(t *testing.T) {
	w, opts, configuration, made := failing(t)
	before := w.trusted(t)
	const git = "/usr/bin/git -c user.name=a -c user.email=a@example.com "
	const breaksState = "rm \"$i/.niwa/instance.json\" && mkdir -p \"$i/.niwa/instance.json/full\"\n"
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
		left          string // "folder" or "link", and why it stayed
		why           string
	}{
		{name: "the first marker", first: markerBlocked, says: "is a directory"},
		{name: "cloning", files: map[string]string{}, says: "git"},
		{name: "writing settings", files: map[string]string{".claude": "a file where niwa's folder goes\n"}, says: ".claude"},
		{name: "saving the state", script: breaksState, says: "instance.json"},
		{name: "delivering niwa's plugin", configuration: configuration + "\n[instance.files]\n\"taken.txt\" = \".codex/skills\"\n", says: "skills"},
		{name: "the last marker", last: markerBlocked, says: "is a directory"},
		{name: "reading the state", last: func(instance string) error {
			return os.WriteFile(filepath.Join(instance, ".niwa", "instance.json"), []byte("{"), 0o600)
		}, says: "state", left: "folder", why: "outside check keeps it"}, // the state says which files are niwa's
		{name: "a plugin nobody has", configuration: leaves, says: "missing"},
		{name: "a call that was given up", cancelled: true, says: context.Canceled.Error()},

		{name: "a file of someone's", configuration: leaves, script: "echo mine > notes.txt\n", says: "missing", left: "folder", why: "repository check keeps it"},
		{name: "a commit only the clone has", configuration: leaves, script: "echo mine > new.go\n" + git + "add new.go\n" + git + "commit --quiet -m work\n",
			says: "missing", left: "folder", why: "repository check keeps it"},
		{name: "a folder that can't be emptied during the create", script: "mkdir -p \"$i/closed/in\"; /bin/chmod 500 \"$i/closed\"\n" + breaksState,
			says: "instance.json", left: "folder", why: "permission denied"},
		{name: "a folder that can't be emptied after it", last: closeTo(inside(".claude")), cancelled: true, says: context.Canceled.Error(), left: "folder", why: "can't move into staging"},
		{name: "a link that can't be removed", last: closeTo(hookLinks), cancelled: true, says: context.Canceled.Error(), left: "link", why: "permission denied"},
	} {
		t.Run(c.name, func(t *testing.T) {
			closed := c.left != "" && !strings.Contains(c.why, "check")
			if closed && os.Geteuid() == 0 {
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
			switch c.left {
			case "folder":
				wantFolders, wantLinks = append(wantFolders, instance), append(wantLinks, filepath.Dir(link))
			case "link":
				wantLinks = append(wantLinks, filepath.Dir(link))
			}
			slices.Sort(wantFolders)
			slices.Sort(wantLinks)
			if got := w.instances(t); !slices.Equal(got, wantFolders) {
				t.Errorf("the workspace has the instances %q, want %q", got, wantFolders)
			}
			// A folder that is half removed has lost its link first.
			if got := w.links(t); !closed && !slices.Equal(got, wantLinks) || c.left == "link" && !slices.Contains(got, filepath.Dir(link)) {
				t.Errorf("the workspace has the links %q, want %q", got, wantLinks)
			}
			if c.left != "folder" {
				if after := w.trusted(t); !slices.Equal(before, after) {
					t.Errorf("Claude Code's trust entries went from %q to %q", before, after)
				}
			}
			if stayed := map[string]string{"folder": instance, "link": link}[c.left]; c.left != "" &&
				(!strings.Contains(err.Error(), "the "+c.left+" "+stayed) || !strings.Contains(err.Error(), c.why)) {
				t.Errorf("the error doesn't name the %s %s and %q: %v", c.left, stayed, c.why, err)
			}
			if c.left == "" && strings.Contains(err.Error(), instance+" it had made") {
				t.Errorf("the error names a folder that is gone: %v", err)
			}

			for _, path := range []string{filepath.Dir(link), filepath.Join(instance, ".claude"), filepath.Join(instance, "closed")} {
				if isThere(path) {
					must(t, os.Chmod(path, 0o755))
				}
			}
			switch c.name {
			case "cloning":
				var step *niwa.StepError
				if !errors.As(err, &step) || step.Program != "git" || step.ExitStatus <= 0 || !strings.Contains(step.Output(), "does not appear to be") {
					t.Fatalf("the failed step is %+v", step)
				}
				leavesOut(t, err, "does not appear to be")
			case "a file of someone's":
				// A later pass judges the folder by its marker.
				if !isThere(filepath.Join(instance, removal.DispatchPendingMarker)) {
					t.Error("the folder has lost its pending marker")
				}
			}
			if instance != "" {
				must(t, os.RemoveAll(instance))
				must(t, os.RemoveAll(filepath.Dir(link)))
			}
			before = w.trusted(t)
		})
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
			reached := false
			stop := childproc.Watch(func(_ context.Context, argv []string) {
				if strings.HasPrefix(childKey(argv), point) {
					reached = true
					cancel()
				}
			})
			defer stop()
			var inst *niwa.PreparedInstance
			var err error
			silent(t, func() { inst, err = niwa.PrepareInstance(ctx, opts) })
			var e *niwa.Error
			if !reached || inst != nil || !errors.As(err, &e) || e.Err != context.Canceled || e.Reason != "failed" {
				t.Errorf("the call got there: %v, and gave %v and %v", reached, inst, err)
			}
			if left := append(w.instances(t), w.links(t)...); len(left) > 0 {
				t.Errorf("the call left %q", left)
				w.clear(t)
			}
		})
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
	var undone int
	var faults bytes.Buffer
	defer childproc.Watch(func(child context.Context, argv []string) {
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
