package niwa_test

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa"
)

// settingsIn is the settings document Claude Code reads for a session that starts
// in dir, as niwa names it.
func settingsIn(dir string, root bool) string {
	if root {
		return filepath.Join(dir, ".claude", "settings.json")
	}
	return filepath.Join(dir, ".claude", "settings.local.json")
}

// hookCommands is every hook command in a settings file, and its NIWA_BIN.
func hookCommands(t *testing.T, path string) (commands []string, niwaBin string) {
	t.Helper()
	var doc struct {
		Env   map[string]string `json:"env"`
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	must(t, json.Unmarshal(contents(t, path), &doc))
	for _, entries := range doc.Hooks {
		for _, e := range entries {
			for _, h := range e.Hooks {
				commands = append(commands, h.Command)
			}
		}
	}
	return commands, doc.Env["NIWA_BIN"]
}

// checkHooks fails unless every niwa hook in the settings of a folder, and
// NIWA_BIN, name niwa, and the start hook is there when start says so.
func checkHooks(t *testing.T, path, niwa string, start bool) {
	t.Helper()
	commands, bin := hookCommands(t, path)
	starts, named := 0, 0
	for _, c := range commands {
		if !strings.Contains(c, "command -v niwa") {
			continue
		}
		named++
		if !strings.Contains(c, "'"+niwa+"' ") {
			t.Errorf("a hook in %s runs another niwa than %s:\n%s", path, niwa, c)
		}
		if strings.Contains(c, "'"+niwa+"' instance context") {
			starts++
		}
	}
	if named < 2 || bin != niwa {
		t.Errorf("%s has %d hooks of niwa's, and NIWA_BIN is %q", path, named, bin)
	}
	if (starts == 1) != start || starts > 1 {
		t.Errorf("%s has the start hook %d times, want it there: %v", path, starts, start)
	}
}

// worktrees is the folders of an instance's worktrees.
func worktrees(t *testing.T, instance string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(instance, ".niwa", "worktrees", "*", ".claude", "settings.local.json"))
	must(t, err)
	for i, path := range found {
		found[i] = filepath.Dir(filepath.Dir(path))
	}
	return found
}

// worktreeByHook has niwa make a worktree as Claude Code's worktree hook does.
func (w *launchFixture) worktreeByHook(t *testing.T, instance, name string) string {
	t.Helper()
	out, said, err := w.tryWorktreeByHook(t, instance, name)
	if err != nil {
		t.Fatalf("the worktree hook: %v: %s", err, said)
	}
	return strings.TrimSpace(out)
}

func (w *launchFixture) tryWorktreeByHook(t *testing.T, instance, name string) (stdout, stderr string, err error) {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"hook_event_name": "WorktreeCreate", "session_id": heldSession, "cwd": instance, "name": name})
	must(t, err)
	cmd := exec.Command(w.niwa, "worktree", "from-hook")
	cmd.Dir, cmd.Env, cmd.Stdin = instance, w.env, strings.NewReader(string(payload))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var out, said strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &said
	err = cmd.Run()
	return out.String(), said.String(), err
}

// addRepository gives the workspace a repository more.
func (w *launchFixture) addRepository(t *testing.T, name string) {
	t.Helper()
	w.repository(t, name, map[string]string{"README.md": name + "\n"})
	entry := "\n[repos." + name + "]\nurl = \"file://" + filepath.Join(w.base, name+".git") + "\"\ngroup = \"all\"\n"
	w.write(t, "work/.niwa/workspace.toml", w.workspace()+entry, 0o644)
}

// Whatever writes a prepared instance's settings later, its hooks keep the niwa
// the program named and each folder keeps the start hook. A dispatched instance
// beside it names the niwa that wrote it and has the hook at its root alone.
func TestAPreparedInstanceKeepsItsHooks(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	inst := w.prepare(t)
	w.quiet(t, "dispatch", "--detach", "--name", "beside", "a task")
	link := filepath.Join(w.root, ".niwa-launch", "hook-niwa", inst.Name, "niwa")
	var plain string
	for _, path := range w.instances(t) {
		if path != inst.Path {
			plain = path
		}
	}
	check := func(when string, folders ...string) {
		t.Helper()
		t.Log(when)
		checkHooks(t, settingsIn(inst.Path, true), link, true)
		checkHooks(t, settingsIn(plain, true), w.niwa, true)
		for _, f := range folders {
			checkHooks(t, settingsIn(filepath.Join(inst.Path, f), false), link, true)
			checkHooks(t, settingsIn(filepath.Join(plain, f), false), w.niwa, false)
		}
		for _, dir := range worktrees(t, inst.Path) {
			checkHooks(t, settingsIn(dir, false), link, true)
		}
		for _, dir := range worktrees(t, plain) {
			checkHooks(t, settingsIn(dir, false), w.niwa, false)
		}
	}
	apply := func() {
		t.Helper()
		for _, dir := range []string{inst.Path, plain} {
			w.dir = dir
			w.quiet(t, "apply")
		}
	}

	check("as they were made", "all/app", "all/market")
	apply()
	check("after an apply", "all/app", "all/market")
	w.addRepository(t, "extra")
	apply()
	check("after an apply that adds a repository", "all/app", "all/market", "all/extra")
	for _, dir := range []string{inst.Path, plain} {
		w.dir = dir
		w.quiet(t, "worktree", "create", "app", "by the command")
		made := w.worktreeByHook(t, dir, "extra/by-the-hook")
		if n := len(worktrees(t, dir)); n != 2 || !isThere(settingsIn(made, false)) {
			t.Fatalf("the instance has %d worktrees with settings, and the hook made %s", n, made)
		}
	}
	check("after two worktrees")
	apply()
	check("after an apply over the worktrees", "all/app", "all/market", "all/extra")
}

// throughALink has w reach its workspace through a link, and returns the
// workspace's folder as the link spells it.
func (w *launchFixture) throughALink(t *testing.T) string {
	t.Helper()
	through := filepath.Join(w.base, "through")
	must(t, os.Symlink(w.root, through))
	return through
}

// at has w's commands run in dir, with the PWD a shell there would give them.
func (w *launchFixture) at(dir string) {
	w.dir = dir
	w.env = append(w.env, "PWD="+dir)
}

// A person can come to the workspace through a link, and the hooks still name
// the instance's link as the start compares it, so the session starts again.
func TestAPreparedInstanceKeepsItsHooksThroughALink(t *testing.T) {
	for name, linkedFirst := range map[string]bool{
		"made at the folder itself, applied through the link": false,
		"made through the link, applied at the folder itself": true,
	} {
		t.Run(name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			root, through := w.root, w.throughALink(t)
			if linkedFirst {
				w.root = through
			}
			l := w.start(t)
			w.root = root
			dir := filepath.Join(root, filepath.Base(l.Dir))
			link := w.store("hook-niwa", filepath.Base(l.Dir), "niwa")
			linked := filepath.Join(through, filepath.Base(l.Dir))
			spellings := []string{linked, dir}
			if linkedFirst {
				spellings = []string{dir, linked}
			}
			w.at(spellings[0])
			w.quiet(t, "worktree", "create", "app", "by the command")
			made := worktrees(t, dir)
			if len(made) != 1 {
				t.Fatalf("the worktrees are %q, want the one", made)
			}
			for _, folder := range spellings {
				w.at(folder)
				w.quiet(t, "apply")
				t.Log("after an apply in " + folder)
				checkHooks(t, settingsIn(dir, true), link, true)
				for _, f := range []string{filepath.Join(dir, "all", "app"), made[0]} {
					checkHooks(t, settingsIn(f, false), link, true)
				}
			}
			o := w.again(l)
			o.NotStarted = true
			_, err := niwa.ComposeResume(t.Context(), o)
			must(t, err)
		})
	}
}

// niwa resume takes a held session from the workspace's real path alone.
func TestNiwaResumeRefusesAHeldSessionThroughALink(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	w.at(filepath.Join(w.throughALink(t), filepath.Base(l.Dir)))
	before := instanceFiles(t, w.root)
	r := w.run(t, "resume", heldSession)
	if r.exit != 1 || !strings.Contains(r.stderr, "cannot resume") || !strings.Contains(r.stderr, `key "hooks"`) {
		t.Errorf("niwa resume exits %d and says\n%s%s", r.exit, r.stdout, r.stderr)
	}
	if !maps.Equal(before, instanceFiles(t, w.root)) {
		t.Error("the refused resume changed a file of the workspace")
	}
}

// instanceFiles is the contents of every file in the instance at dir that isn't
// git's, by its path there.
func instanceFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	must(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			found[rel] = string(contents(t, path))
		}
		return nil
	}))
	return found
}

// In an instance no program prepared, an apply that came through a link removes
// the files the last one recorded by their real paths, the ones it has just
// written among them. That's niwa#1936, which is open, and nothing made for
// prepared instances changes it. This test is meant to change with its fix.
func TestAnApplyThroughALinkInAnOrdinaryInstance(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	w.quiet(t, "dispatch", "--detach", "--name", "beside", "a task")
	dir := w.instances(t)[0]
	w.at(dir)
	w.quiet(t, "apply")
	before := instanceFiles(t, dir)
	w.at(filepath.Join(w.throughALink(t), filepath.Base(dir)))
	w.quiet(t, "apply")
	after := instanceFiles(t, dir)

	want := maps.Clone(before)
	for _, name := range []string{
		".claude/rules/workspace-imports.md", ".claude/settings.json", ".mcp.json", "AGENTS.md", "workspace-context.md",
		"all/app/.claude/settings.local.json", "all/app/.codex/config.toml",
		"all/market/.claude/settings.local.json", "all/market/.codex/config.toml",
	} {
		if _, ok := want[name]; !ok {
			t.Errorf("an apply at the folder itself left no %s", name)
		}
		delete(want, name)
	}
	// The state has the time of the apply and the paths as the link spells them.
	state := filepath.Join(".niwa", "instance.json")
	if after[state] == before[state] {
		t.Error("the apply through the link recorded nothing")
	}
	want[state] = after[state]
	if !maps.Equal(want, after) {
		t.Errorf("after an apply through the link the files are\n%q\nwant\n%q",
			slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(want)))
	}
}

// An apply that can't tell which instance the folder of the hooks' niwa is for
// changes nothing and says what to do. What it says works.
func TestApplyStopsOnAFolderItCantTell(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, folder string){
		"no record": func(t *testing.T, folder string) {
			must(t, os.Remove(filepath.Join(folder, "prepared.json")))
		},
		"a broken record": func(t *testing.T, folder string) {
			must(t, os.WriteFile(filepath.Join(folder, "prepared.json"), []byte("{"), 0o600))
		},
		"a link": func(t *testing.T, folder string) {
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			must(t, os.Rename(folder, elsewhere))
			must(t, os.Symlink(elsewhere, folder))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			folder := w.store("hook-niwa", filepath.Base(l.Dir))
			clone := settingsIn(filepath.Join(l.Dir, "all", "app"), false)
			spoil(t, folder)
			before, inClone := w.files(t), string(contents(t, clone))
			w.dir = l.Dir
			for _, args := range [][]string{{"apply"}, {"worktree", "create", "app", "one more"}} {
				r := w.run(t, args...)
				said := r.stdout + r.stderr
				if r.exit == 0 {
					t.Errorf("niwa %s exits 0", args[0])
				}
				if !strings.Contains(said, folder) || !strings.Contains(said, "move the folder aside") || !strings.Contains(said, "No hook was written") {
					t.Errorf("niwa %s says\n%s", args[0], said)
				}
				const lacks, next = " has none of niwa's hooks, its gate included, so nothing of niwa's guards a session started there. Start none until", "Then run niwa apply in "
				if inWorktree := args[0] == "worktree"; strings.Contains(said, lacks) != inWorktree || strings.Contains(said, next+l.Dir) != inWorktree {
					t.Errorf("niwa %s says of the worktree\n%s", args[0], said)
				}
				if args[0] == "apply" {
					// niwa registers the workspace before it applies.
					paths := slices.DeleteFunc(changed(before, w.files(t)), func(path string) bool {
						return strings.HasPrefix(path, "home/.config/niwa/config.toml")
					})
					if len(paths) > 0 || string(contents(t, clone)) != inClone {
						t.Errorf("the apply changed %q", paths)
					}
				}
			}
			if made := worktrees(t, l.Dir); len(made) != 0 {
				t.Errorf("the worktrees %q have settings", made)
			}
			made, err := filepath.Glob(filepath.Join(l.Dir, ".niwa", "worktrees", "*"))
			must(t, err)
			if len(made) != 1 {
				t.Fatalf("the worktrees are %q, want the one", made)
			}

			// The holder record names the instance, so the program starts the
			// session again with its niwa.
			if !strings.Contains(string(contents(t, w.store("holders", heldSession+".json"))), l.Dir) {
				t.Fatal("no holder record names the instance")
			}
			o := w.again(l)
			o.NotStarted, o.NiwaPath = true, w.niwa
			const putRight = "put right what's wrong with the folder first (remove it when it's a link)"
			if said := w.run(t, "apply"); strings.Contains(said.stdout+said.stderr, putRight) != (name == "a link") {
				t.Errorf("the apply says\n%s", said.stdout+said.stderr)
			}
			if name == "a link" {
				if _, err := niwa.ComposeResume(t.Context(), o); err == nil {
					t.Error("the program's start uses a folder that's a link")
				}
				must(t, os.Remove(folder))
			}
			_, err = niwa.ComposeResume(t.Context(), o)
			must(t, err)
			w.quiet(t, "apply")
			checkHooks(t, clone, filepath.Join(folder, "niwa"), true)
			settings := settingsIn(made[0], false)
			checkHooks(t, settings, filepath.Join(folder, "niwa"), true)

			// A worktree that has its hooks keeps them, and says that.
			spoil(t, folder)
			had := string(contents(t, settings))
			r := w.run(t, "worktree", "apply", strings.TrimPrefix(filepath.Base(made[0]), "app-"))
			if said := r.stdout + r.stderr; r.exit == 0 || !strings.Contains(said, made[0]+" keeps the hooks it had") || strings.Contains(said, "none of niwa's hooks") {
				t.Errorf("a refresh of the worktree exits %d and says\n%s", r.exit, said)
			}
			if string(contents(t, settings)) != had {
				t.Error("the refresh changed the worktree's hooks")
			}
		})
	}

	// The worktree hook takes back the worktree it couldn't finish, so what it
	// says is about none that's there.
	t.Run("by the worktree hook", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		l := w.start(t)
		folder := w.store("hook-niwa", filepath.Base(l.Dir))
		must(t, os.Remove(filepath.Join(folder, "prepared.json")))
		out, said, err := w.tryWorktreeByHook(t, l.Dir, "app/one-more")
		if err == nil || out != "" {
			t.Fatalf("the hook gives %v and prints %q", err, out)
		}
		left, err := filepath.Glob(filepath.Join(l.Dir, ".niwa", "worktrees", "*"))
		must(t, err)
		if len(left) != 0 {
			t.Fatalf("the worktrees %q are left", left)
		}
		for _, want := range []string{folder, "No hook was written", "Then make the worktree again", "rolled back"} {
			if !strings.Contains(said, want) {
				t.Errorf("the hook doesn't say %q:\n%s", want, said)
			}
		}
		for _, not := range []string{"none of niwa's hooks", "keeps the hooks", "gives the worktree its hooks"} {
			if strings.Contains(said, not) {
				t.Errorf("the hook says %q of a worktree that's gone:\n%s", not, said)
			}
		}
	})

	// Settings the repository commits aren't niwa's hooks.
	t.Run("settings of the repository's own", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		w.repository(t, "settled", map[string]string{".claude/settings.local.json": `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"niwa instance context"}]}]}}` + "\n"})
		entry := "\n[repos.settled]\nurl = \"file://" + filepath.Join(w.base, "settled.git") + "\"\ngroup = \"all\"\n"
		w.write(t, "work/.niwa/workspace.toml", w.workspace()+entry, 0o644)
		l := w.start(t)
		must(t, os.Remove(filepath.Join(w.store("hook-niwa", filepath.Base(l.Dir)), "prepared.json")))
		w.dir = l.Dir
		r := w.run(t, "worktree", "create", "settled", "one more")
		if said := r.stdout + r.stderr; r.exit == 0 || !strings.Contains(said, "has none of niwa's hooks") || strings.Contains(said, "keeps the hooks") {
			t.Errorf("the command exits %d and says\n%s", r.exit, said)
		}
	})

	// With nobody holding the instance, moving the folder aside is enough.
	t.Run("moved aside", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		inst := w.prepare(t)
		folder := w.store("hook-niwa", inst.Name)
		must(t, os.Remove(filepath.Join(folder, "prepared.json")))
		w.dir = inst.Path
		if r := w.run(t, "apply"); r.exit == 0 {
			t.Fatal("the apply goes on")
		}
		must(t, os.Rename(folder, filepath.Join(w.base, "aside")))
		w.quiet(t, "apply")
		checkHooks(t, settingsIn(filepath.Join(inst.Path, "all", "app"), false), w.niwa, false)
	})

	// A folder left by an earlier instance of the same name isn't this one's.
	t.Run("an earlier instance's", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		inst := w.prepare(t)
		record := w.store("hook-niwa", inst.Name, "prepared.json")
		must(t, os.WriteFile(record, []byte(`{"instance_created":"2020-01-02T03:04:05Z"}`), 0o600))
		w.dir = inst.Path
		w.quiet(t, "apply")
		checkHooks(t, settingsIn(inst.Path, true), w.niwa, true)
		checkHooks(t, settingsIn(filepath.Join(inst.Path, "all", "app"), false), w.niwa, false)
	})
}
