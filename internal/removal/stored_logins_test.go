package removal

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// madeUpLogin stands in every login these tests store. No output may hold it.
const madeUpLogin = "made-up-login"

func (f fixture) checkStoredLogins() error {
	return CheckStoredLogins(context.Background(), f.instance, "", f.home, os.Getenv("PATH"))
}

// refusedFor checks that err names every part and holds no login.
func refusedFor(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("the instance passes, want a refusal")
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("%q isn't in: %v", p, err)
		}
	}
	if strings.Contains(err.Error(), madeUpLogin) {
		t.Errorf("the refusal holds the login: %v", err)
	}
}

// Every setting that can hold a login is refused, by its repository and key.
func TestCheckStoredLogins_Keys(t *testing.T) {
	const web = "https://" + madeUpLogin + "@host.example/"
	const pair = "https://user:" + madeUpLogin + "@host.example/"
	for _, c := range []struct{ name, key, value, shown string }{
		{"a user name with a password", "remote.origin.url", pair, "remote.origin.url"},
		{"a token alone", "remote.origin.url", web, "remote.origin.url"},
		{"a password with an @ and a space", "remote.origin.url", "https://user:x@y " + madeUpLogin + "@host.example/", "remote.origin.url"},
		{"a scheme in capitals", "remote.origin.url", "HTTPS://" + madeUpLogin + "@host.example/", "remote.origin.url"},
		{"three slashes", "remote.origin.url", "https:///user:" + madeUpLogin + "@host.example/", "remote.origin.url"},
		{"three slashes and a token", "remote.origin.url", "https:///" + madeUpLogin + "@host.example/", "remote.origin.url"},
		{"three slashes in the key", "url.https:///user:" + madeUpLogin + "@host.example/.insteadOf", "https://host.example/", "url.https://host.example/.insteadof"},
		{"three slashes and a token in the key", "url.https:///" + madeUpLogin + "@host.example/.insteadOf", "https://host.example/", "url.https://host.example/.insteadof"},
		{"three slashes in another key", "credential.https:///user:" + madeUpLogin + "@host.example/.useHttpPath", "true", "credential.https://host.example/.usehttppath"},
		{"a password for ssh", "remote.origin.url", "ssh://user:" + madeUpLogin + "@host.example/a", "remote.origin.url"},
		{"a push address", "remote.origin.pushurl", pair, "remote.origin.pushurl"},
		{"a submodule's address", "submodule.lib.url", pair, "submodule.lib.url"},
		{"a proxy", "http.proxy", "http://user:" + madeUpLogin + "@proxy.example:80", "http.proxy"},
		{"a proxy without a scheme", "http.proxy", "user:" + madeUpLogin + "@proxy.example:80", "http.proxy"},
		{"one address's proxy", "http.https://host.example/.proxy", "http://" + madeUpLogin + "@proxy.example:80", "http.https://host.example/.proxy"},
		{"a remote's proxy", "remote.origin.proxy", "http://" + madeUpLogin + "@proxy.example:80", "remote.origin.proxy"},
		{"a replaced address", "url.https://host.example/.insteadOf", pair, "url.https://host.example/.insteadof"},
		{"a replaced push address", "url.https://host.example/.pushInsteadOf", pair, "url.https://host.example/.pushinsteadof"},
		{"a login in the key", "url." + pair + ".insteadOf", "https://host.example/", "url.https://host.example/.insteadof"},
		{"a token in the key", "url." + web + ".pushInsteadOf", "https://host.example/", "url.https://host.example/.pushinsteadof"},
		{"an extra header", "http.extraHeader", "X-Key: " + madeUpLogin, "http.extraheader"},
		{"one address's extra header", "http." + web + ".extraHeader", "X-Key: " + madeUpLogin, "http.https://host.example/.extraheader"},
		{"a password in another http key", "http." + pair + ".sslVerify", "true", "http.https://host.example/.sslverify"},
		{"a password in a credential key", "credential." + pair + ".useHttpPath", "true", "credential.https://host.example/.usehttppath"},
		{"a password in any other key", "lfs." + pair + ".access", "basic", "lfs.https://host.example/.access"},
		{"a token in a remote's key", "remote." + web + ".promisor", "true", "remote.https://host.example/.promisor"},
		{"a branch's remote", "branch.main.remote", web, "branch.main.remote"},
		{"the default push remote", "remote.pushDefault", web, "remote.pushdefault"},
		{"an address of git-lfs", "lfs.url", web, "lfs.url"},
		{"an address inside a command", "credential.helper", "!helper --from " + web + " --quiet", "credential.helper"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			gitRun(t, f.clone, "config", c.key, c.value)
			refusedFor(t, f.checkStoredLogins(), "tools/app", `"`+c.shown+`"`)
		})
	}
}

// The check reads every file git reads for a repository in the instance.
func TestCheckStoredLogins_Files(t *testing.T) {
	const pair = "https://user:" + madeUpLogin + "@host.example/"
	for name, c := range map[string]struct {
		store func(t *testing.T, f fixture)
		repo  string
	}{
		"an included file": {func(t *testing.T, f fixture) {
			gitRun(t, f.clone, "config", "--file", filepath.Join(f.clone, ".git", "more"), "remote.origin.url", pair)
			gitRun(t, f.clone, "config", "include.path", "more")
		}, "tools/app"},
		"the worktree configuration": {func(t *testing.T, f fixture) {
			gitRun(t, f.clone, "config", "extensions.worktreeConfig", "true")
			gitRun(t, f.clone, "config", "--worktree", "http.extraHeader", "X-Key: "+madeUpLogin)
		}, "tools/app"},
		"a linked worktree's configuration": {func(t *testing.T, f fixture) {
			tree := filepath.Join(f.instance, "tree")
			gitRun(t, f.clone, "worktree", "add", "-q", tree)
			gitRun(t, f.clone, "config", "extensions.worktreeConfig", "true")
			gitRun(t, tree, "config", "--worktree", "http.extraHeader", "X-Key: "+madeUpLogin)
		}, "tree"},
		"a submodule": {func(t *testing.T, f fixture) {
			module := filepath.Join(f.clone, ".git", "modules", "lib")
			gitRun(t, f.instance, "init", "-q", "--bare", module)
			gitRun(t, module, "config", "remote.origin.url", pair)
		}, "tools/app/.git/modules/lib"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			c.store(t, f)
			refusedFor(t, f.checkStoredLogins(), c.repo+" ")
		})
	}
}

// Each refusal says what to do next, and the one that recommends a git command
// says what that command shows.
func TestCheckStoredLogins_SaysWhatToDo(t *testing.T) {
	f := newFixture(t)
	gitRun(t, f.clone, "config", "url.https://user:"+madeUpLogin+"@host.example/.insteadOf", "https://host.example/")
	refusedFor(t, f.checkStoredLogins(), "tools/app ", "names the file. That command prints keys whole, a login in one included, so don't paste what it prints anywhere. Run no other git command there")

	config := filepath.Join(f.clone, ".git", "config")
	if err := os.WriteFile(config, []byte("[remote "+madeUpLogin), 0o600); err != nil {
		t.Fatal(err)
	}
	err := f.checkStoredLogins()
	refusedFor(t, err, "tools/app ", "`git --no-pager config --list --name-only`, run in it, says why",
		"Run no other git command there, and don't paste what it prints anywhere: it can show a login")
	if strings.Contains(err.Error(), "git status") {
		t.Errorf("the refusal names git status: %v", err)
	}

	if err := os.Rename(filepath.Join(f.clone, ".git"), filepath.Join(f.root, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.root, "elsewhere"), filepath.Join(f.clone, ".git")); err != nil {
		t.Fatal(err)
	}
	refusedFor(t, f.checkStoredLogins(), "tools/app/.git", "The configuration itself may be fine", "Put right or remove what is named")
}

// The commands the refusals name only read the configuration.
func TestCheckStoredLogins_NamedCommandsOnlyRead(t *testing.T) {
	f := newFixture(t)
	marker := filepath.Join(t.TempDir(), "marker")
	program := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho ran >>"+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"core.fsmonitor", "core.pager", "pager.config", "core.editor", "core.sshCommand", "core.hooksPath", "credential.helper", "diff.external", "alias.config"} {
		value := program
		switch key {
		case "alias.config":
			value = "!" + program
		case "core.hooksPath":
			value = filepath.Dir(program)
		}
		gitRun(t, f.clone, "config", key, value)
	}
	for _, args := range [][]string{
		{"--no-pager", "config", "--list", "--name-only"},
		{"--no-pager", "config", "--list", "--show-origin", "--name-only"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = f.clone
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "core.fsmonitor") {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("git %v started a program", args)
		}
	}
}

// Addresses without a login pass, and so does what only the person's own
// configuration holds.
func TestCheckStoredLogins_OrdinaryClonePasses(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.home, ".gitconfig"), []byte("[http]\n\textraHeader = X-Key: "+madeUpLogin+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{
		{"remote.web.url", "https://host.example/owner/repo"},
		{"remote.at.url", "https://host.example/owner/repo@v1"},
		{"remote.file.url", "file:///repo@v1"},
		{"remote.short.url", "git@host.example:owner/repo"},
		{"remote.ssh.url", "ssh://git@host.example/owner/repo"},
		{"url.ssh://git@host.example/.insteadOf", "https://host.example/"},
		{"credential.https://name@host.example.useHttpPath", "true"},
		{"http.https://name@host.example/.sslVerify", "true"},
		{"http.proxy", "proxy.example:80"},
		{"http.extraHeader", ""},
		{"credential.helper", "!helper --from https://host.example/ --quiet"},
		{"branch.main.remote", "origin"},
	} {
		gitRun(t, f.clone, "config", kv[0], kv[1])
	}
	if err := f.checkStoredLogins(); err != nil {
		t.Errorf("an ordinary clone is refused: %v", err)
	}
}

// In a review's clone a directory that only looks like a git directory is left
// out, and everything named .git is judged. Outside it both are.
func TestCheckStoredLogins_ReviewClone(t *testing.T) {
	const (
		pair   = "https://user:" + madeUpLogin + "@host.example/"
		broken = "[remote " + madeUpLogin
	)
	login := "[remote \"origin\"]\n\turl = " + pair + "\n"
	// fixtureAt writes the files of a bare repository to dir.
	fixtureAt := func(t *testing.T, dir, config string) {
		t.Helper()
		for name, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "config": config, "objects/keep": "", "refs/keep": ""} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		store func(t *testing.T, f fixture, clone string)
		repo  string // what the refusal names, "" for none
	}{
		"a fixture with a login": {func(t *testing.T, f fixture, clone string) {
			fixtureAt(t, filepath.Join(clone, "testdata", "bare"), login)
		}, ""},
		"a fixture git can't read": {func(t *testing.T, f fixture, clone string) {
			fixtureAt(t, filepath.Join(clone, "testdata", "bare"), broken)
		}, ""},
		"a fixture at the top": {func(t *testing.T, f fixture, clone string) {
			fixtureAt(t, clone, login)
		}, ""},
		"the clone's own .git beside a fixture at the top": {func(t *testing.T, f fixture, clone string) {
			fixtureAt(t, clone, "")
			gitRun(t, clone, "config", "remote.origin.url", pair)
		}, "pr-clone "},
		"a submodule's store": {func(t *testing.T, f fixture, clone string) {
			module := filepath.Join(clone, ".git", "modules", "lib")
			gitRun(t, f.instance, "init", "-q", "--bare", module)
			gitRun(t, module, "config", "remote.origin.url", pair)
		}, "pr-clone/.git/modules/lib "},
		"a linked worktree": {func(t *testing.T, f fixture, clone string) {
			tree := filepath.Join(f.instance, "tree")
			gitRun(t, clone, "commit", "-q", "--allow-empty", "-m", "one")
			gitRun(t, clone, "worktree", "add", "-q", tree)
			gitRun(t, clone, "config", "extensions.worktreeConfig", "true")
			gitRun(t, tree, "config", "--worktree", "http.extraHeader", "X-Key: "+madeUpLogin)
		}, "tree "},
		"a second clone, its .git a folder": {func(t *testing.T, f fixture, clone string) {
			second := filepath.Join(clone, "a", "b", "second")
			gitRun(t, f.instance, "init", "-q", second)
			gitRun(t, second, "config", "remote.origin.url", pair)
		}, "pr-clone/a/b/second "},
		"a second clone, its .git a file": {func(t *testing.T, f fixture, clone string) {
			second := filepath.Join(clone, "a", "b", "second")
			gitRun(t, f.instance, "init", "-q", "--separate-git-dir", filepath.Join(clone, "store"), second)
			gitRun(t, second, "config", "remote.origin.url", pair)
		}, "pr-clone/a/b/second "},
		"a submodule in a folder a .git file names": {func(t *testing.T, f fixture, clone string) {
			store := filepath.Join(clone, "store")
			gitRun(t, f.instance, "init", "-q", "--separate-git-dir", store, filepath.Join(clone, "second"))
			module := filepath.Join(store, "modules", "lib")
			gitRun(t, f.instance, "init", "-q", "--bare", module)
			gitRun(t, module, "config", "remote.origin.url", pair)
		}, "pr-clone/store/modules/lib "},
		"a linked worktree of a bare repository": {func(t *testing.T, f fixture, clone string) {
			bare, tree := filepath.Join(clone, "bare"), filepath.Join(clone, "tree")
			gitRun(t, clone, "commit", "-q", "--allow-empty", "-m", "one")
			gitRun(t, f.instance, "init", "-q", "--bare", bare)
			gitRun(t, clone, "push", "-q", bare, "HEAD:refs/heads/main")
			gitRun(t, bare, "worktree", "add", "-q", tree, "main")
			if err := CheckStoredLogins(context.Background(), f.instance, "pr-clone", f.home, os.Getenv("PATH")); err != nil {
				t.Errorf("refused before it holds a login: %v", err)
			}
			gitRun(t, bare, "config", "extensions.worktreeConfig", "true")
			gitRun(t, tree, "config", "--worktree", "http.extraHeader", "X-Key: "+madeUpLogin)
		}, "pr-clone/tree "},
		"a second clone inside a fixture": {func(t *testing.T, f fixture, clone string) {
			bare := filepath.Join(clone, "testdata", "bare")
			fixtureAt(t, bare, "")
			second := filepath.Join(bare, "second")
			gitRun(t, f.instance, "init", "-q", second)
			gitRun(t, second, "config", "remote.origin.url", pair)
		}, "pr-clone/testdata/bare/second "},
		"a fixture in another repository": {func(t *testing.T, f fixture, clone string) {
			fixtureAt(t, filepath.Join(f.clone, "testdata", "bare"), login)
		}, "tools/app/testdata/bare "},
		"a fixture beside the clone": {func(t *testing.T, f fixture, clone string) {
			fixtureAt(t, clone+"-2", login)
		}, "pr-clone-2 "},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			clone := filepath.Join(f.instance, "pr-clone")
			gitRun(t, f.instance, "init", "-q", clone)
			c.store(t, f, clone)
			err := CheckStoredLogins(context.Background(), f.instance, "pr-clone", f.home, os.Getenv("PATH"))
			if c.repo != "" {
				refusedFor(t, err, c.repo)
				return
			}
			if err != nil {
				t.Errorf("refused: %v", err)
			}
			// The same files are judged where the instance holds no review.
			refusedFor(t, f.checkStoredLogins(), "pr-clone")
		})
	}
}

// The pull request's clone is found the same way when the instance is named
// through a link.
func TestCheckStoredLogins_ReviewCloneThroughALink(t *testing.T) {
	const pair = "https://user:" + madeUpLogin + "@host.example/"
	f := newFixture(t)
	clone := filepath.Join(f.instance, "pr-clone")
	gitRun(t, f.instance, "init", "-q", clone)
	bare := filepath.Join(clone, "testdata", "bare")
	gitRun(t, f.instance, "init", "-q", "--bare", bare)
	gitRun(t, bare, "config", "remote.origin.url", pair)
	link := filepath.Join(t.TempDir(), "linked-root")
	if err := os.Symlink(f.root, link); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(f.root, f.instance)
	if err != nil {
		t.Fatal(err)
	}
	check := func(reviewClone string) error {
		return CheckStoredLogins(context.Background(), filepath.Join(link, rel), reviewClone, f.home, os.Getenv("PATH"))
	}
	if err := check("pr-clone"); err != nil {
		t.Errorf("refused: %v", err)
	}
	refusedFor(t, check(""), "pr-clone/testdata/bare ")
	store := filepath.Join(clone, "store")
	gitRun(t, f.instance, "init", "-q", "--separate-git-dir", store, filepath.Join(clone, "second"))
	module := filepath.Join(store, "modules", "lib")
	gitRun(t, f.instance, "init", "-q", "--bare", module)
	gitRun(t, module, "config", "remote.origin.url", pair)
	refusedFor(t, check("pr-clone"), "pr-clone/store/modules/lib ")
	gitRun(t, clone, "config", "remote.origin.url", pair)
	refusedFor(t, check("pr-clone"), "the git configuration of pr-clone holds a login")
}

// Only what can't be read among the files of the pull request's clone is an
// ErrReviewFiles. The clone's own .git, the other repositories and a login
// that is found aren't.
func TestCheckStoredLogins_ReviewFiles(t *testing.T) {
	breakConfig := func(t *testing.T, gitDir string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[remote "+madeUpLogin), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(dir, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	second := func(t *testing.T, f fixture, clone, name string) string {
		t.Helper()
		dir := filepath.Join(clone, name)
		gitRun(t, f.instance, "init", "-q", dir)
		return dir
	}
	for name, c := range map[string]struct {
		store func(t *testing.T, f fixture, clone string)
		files bool
		text  string
	}{
		"a second clone": {func(t *testing.T, f fixture, clone string) {
			breakConfig(t, filepath.Join(second(t, f, clone, "second"), ".git"))
		}, true, "the git configuration of pr-clone/second can't be read"},
		"a second clone of an unknown format": {func(t *testing.T, f fixture, clone string) {
			dir := second(t, f, clone, "second")
			gitRun(t, dir, "config", "http.extraHeader", "X-Key: "+madeUpLogin)
			gitRun(t, dir, "config", "core.repositoryFormatVersion", "99")
		}, true, "the git configuration of pr-clone/second can't be read: git took no setting from it"},
		"a .git that is a link": {func(t *testing.T, f fixture, clone string) {
			link(t, filepath.Join(clone, "second"))
		}, true, "pr-clone/second/.git is a symlink"},
		"a login beside what can't be read": {func(t *testing.T, f fixture, clone string) {
			link(t, filepath.Join(clone, "a"))
			breakConfig(t, filepath.Join(second(t, f, clone, "b"), ".git"))
			gitRun(t, second(t, f, clone, "c"), "config", "remote.origin.url", "https://user:"+madeUpLogin+"@host.example/")
		}, false, "pr-clone/c holds a login"},
		"the clone's own .git": {func(t *testing.T, f fixture, clone string) {
			breakConfig(t, filepath.Join(clone, ".git"))
			link(t, filepath.Join(clone, "second"))
		}, false, "the git configuration of pr-clone can't be read"},
		"another repository": {func(t *testing.T, f fixture, clone string) {
			breakConfig(t, filepath.Join(f.clone, ".git"))
			link(t, filepath.Join(clone, "second"))
		}, false, "the git configuration of tools/app can't be read"},
		"a worktree of another repository": {func(t *testing.T, f fixture, clone string) {
			gitRun(t, f.clone, "worktree", "add", "-q", filepath.Join(clone, "tree"))
			gitRun(t, f.clone, "config", "extensions.worktreeConfig", "true")
			if err := os.WriteFile(filepath.Join(f.clone, ".git", "worktrees", "tree", "config.worktree"), []byte("[remote "+madeUpLogin), 0o600); err != nil {
				t.Fatal(err)
			}
		}, false, "can't be read"},
		"a worktree of another repository that lost its .git file": {func(t *testing.T, f fixture, clone string) {
			tree := filepath.Join(clone, "tree")
			gitRun(t, f.clone, "worktree", "add", "-q", tree)
			if err := os.Remove(filepath.Join(tree, ".git")); err != nil {
				t.Fatal(err)
			}
		}, false, "worktree outside the instance"},
		"no time left for a second clone": {func(t *testing.T, f fixture, clone string) {
			shorten(t, &StoredLoginsTimeout, 5*time.Second)
			includeFIFO(t, second(t, f, clone, "second"))
		}, true, "the check didn't finish within 5s, and the files of the pull request's clone weren't all searched"},
		"no time left for another repository": {func(t *testing.T, f fixture, clone string) {
			shorten(t, &StoredLoginsTimeout, 5*time.Second)
			includeFIFO(t, f.clone)
			link(t, filepath.Join(clone, "second"))
		}, false, "the check didn't finish within 5s, so not every git configuration"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			clone := filepath.Join(f.instance, "pr-clone")
			gitRun(t, f.instance, "init", "-q", clone)
			c.store(t, f, clone)
			err := CheckStoredLogins(context.Background(), f.instance, "pr-clone", f.home, os.Getenv("PATH"))
			refusedFor(t, err, c.text)
			if !errors.Is(err, ErrStoredLogin) || errors.Is(err, ErrReviewFiles) != c.files {
				t.Errorf("ErrReviewFiles is %v, want %v: %v", !c.files, c.files, err)
			}
		})
	}
	t.Run("stopped by the caller", func(t *testing.T) {
		f := newFixture(t)
		gitRun(t, f.instance, "init", "-q", filepath.Join(f.instance, "pr-clone"))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := CheckStoredLogins(ctx, f.instance, "pr-clone", f.home, os.Getenv("PATH")); !errors.Is(err, ErrStoredLogin) || errors.Is(err, ErrReviewFiles) {
			t.Errorf("want a refusal that isn't an ErrReviewFiles: %v", err)
		}
	})
}

// shorten sets one of the check's limits for a test.
func shorten(t *testing.T, limit *time.Duration, to time.Duration) {
	t.Helper()
	prev := *limit
	*limit = to
	t.Cleanup(func() { *limit = prev })
}

// includeFIFO makes a read of the repository's configuration wait until it is
// stopped.
func includeFIFO(t *testing.T, repo string) {
	t.Helper()
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	gitRun(t, repo, "config", "include.path", fifo)
}

// A check that runs out of time says so, not that a configuration is broken.
func TestCheckStoredLogins_SaysItRanOutOfTime(t *testing.T) {
	t.Run("one configuration", func(t *testing.T) {
		f := newFixture(t)
		shorten(t, &configReadTimeout, 500*time.Millisecond)
		includeFIFO(t, f.clone)
		refusedFor(t, f.checkStoredLogins(), "reading the git configuration of tools/app took longer than 500ms")
	})
	t.Run("the whole instance", func(t *testing.T) {
		f := newFixture(t)
		shorten(t, &StoredLoginsTimeout, 500*time.Millisecond)
		includeFIFO(t, f.clone)
		refusedFor(t, f.checkStoredLogins(), "the check didn't finish within 500ms")
	})
	t.Run("stopped by the caller", func(t *testing.T) {
		f := newFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		refusedFor(t, CheckStoredLogins(ctx, f.instance, "", f.home, os.Getenv("PATH")), "the check was stopped before")
	})
}

// endedCtx has ended, with end, once the stand-in for git has run reads times.
type endedCtx struct {
	context.Context
	end   error
	reads func() int
	after int
}

func (c endedCtx) Err() error {
	if c.reads() >= c.after {
		return c.end
	}
	return nil
}

// A check that ends between two reads, or right after the last one, refuses as
// unfinished: that every read so far found nothing never counts as a pass. In
// a review it is an ErrReviewFiles only when the time runs out among the pull
// request's files. Any other stops the pass, as in
// TestRunWatchOnce_StopsBeforeTheRestIsJudged in internal/cli.
func TestCheckStoredLogins_EndsBetweenReads(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	const slow, stopped = "so not every git configuration in the instance was read", "the check was stopped before it had read"
	for _, c := range []struct {
		name   string
		review bool
		after  int // reads until the end: of two, or in a review of three and then two among the files
		login  bool
		caller bool // the caller's context ends, not the check's own
		files  bool // the refusal is an ErrReviewFiles
		text   string
	}{
		{"out of time after the first", false, 1, true, false, false, slow},
		{"out of time after the last", false, 2, false, false, false, slow},
		{"stopped after the first", false, 1, true, true, false, stopped},
		{"out of time after the first, in a review", true, 1, true, false, false, slow},
		{"out of time after the last, in a review", true, 3, false, false, false, slow},
		{"stopped after the first, in a review", true, 1, true, true, false, stopped},
		{"out of time among the files, in a review", true, 4, false, false, true, "weren't all searched"},
		{"stopped among the files, in a review", true, 4, false, true, false, stopped},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			last, clone := filepath.Join(f.instance, "tools", "last"), ""
			gitRun(t, f.instance, "init", "-q", last)
			if c.login {
				gitRun(t, last, "config", "http.extraHeader", "X-Key: "+madeUpLogin)
			}
			if c.review {
				clone = "pr-clone"
				gitRun(t, f.instance, "init", "-q", filepath.Join(f.instance, clone))
				a, b := filepath.Join(f.instance, clone, "a"), filepath.Join(f.instance, clone, "b")
				gitRun(t, f.instance, "init", "-q", a)
				gitRun(t, f.instance, "init", "-q", b)
				gitRun(t, b, "config", "http.extraHeader", "X-Key: "+madeUpLogin)
			}

			bin, log := t.TempDir(), filepath.Join(t.TempDir(), "reads")
			script := "#!/bin/sh\n'" + git + "' \"$@\"\ncode=$?\necho read >>'" + log + "'\nexit $code\n"
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			reads := func() int {
				b, _ := os.ReadFile(log)
				return strings.Count(string(b), "\n")
			}
			caller := context.Background()
			ctx := endedCtx{caller, context.DeadlineExceeded, reads, c.after}
			if c.caller {
				ctx.end = context.Canceled
				caller = ctx
			}

			err := checkStoredLogins(caller, ctx, f.instance, clone, f.home, bin)
			refusedFor(t, err, c.text)
			if !errors.Is(err, ErrStoredLogin) || errors.Is(err, ErrReviewFiles) != c.files {
				t.Errorf("ErrReviewFiles is %v, want %v: %v", !c.files, c.files, err)
			}
			if got := reads(); got != c.after {
				t.Errorf("%d reads, want %d", got, c.after)
			}
		})
	}
}

// A repository passes only when git listed a setting of its own: git also
// reports success over one it takes no setting from.
func TestCheckStoredLogins_NeedsASettingOfItsOwn(t *testing.T) {
	const unread = "can't be read: git took no setting from it"
	configOf := func(f fixture) string { return filepath.Join(f.clone, ".git", "config") }
	write := func(text string) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) {
			t.Helper()
			if err := os.WriteFile(configOf(f), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	set := func(version, key string) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) {
			t.Helper()
			gitRun(t, f.clone, "config", "--file", configOf(f), "http.extraHeader", "X-Key: "+madeUpLogin)
			if key != "" {
				gitRun(t, f.clone, "config", "--file", configOf(f), key, "true")
			}
			gitRun(t, f.clone, "config", "--file", configOf(f), "core.repositoryFormatVersion", version)
		}
	}
	remove := func(name string) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) {
			t.Helper()
			set("0", "")(t, f)
			if err := os.Remove(filepath.Join(f.clone, ".git", name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name string
		put  func(*testing.T, fixture)
		text string
	}{
		{"an unknown extension", set("1", "extensions.madeUp"), unread},
		// A git that knows it finds the login.
		{"relative worktrees", set("1", "extensions.relativeWorktrees"), "the git configuration of tools/app "},
		{"an unknown format version", set("99", ""), unread},
		{"no HEAD", remove("HEAD"), unread},
		{"no configuration file", remove("config"), unread},
		{"an empty configuration file", write(""), unread},
		{"only a comment", write("# nothing\n"), unread},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.put(t, f)
			refusedFor(t, f.checkStoredLogins(), "tools/app ", c.text)
		})
	}

	t.Run("a worktree", func(t *testing.T) {
		f := newFixture(t)
		gitRun(t, f.clone, "worktree", "add", "-q", filepath.Join(f.instance, "tree"))
		if err := f.checkStoredLogins(); err != nil {
			t.Fatalf("an ordinary worktree is refused: %v", err)
		}
		set("99", "")(t, f)
		e := &Env{Root: f.instance, Home: f.home, PATH: os.Getenv("PATH")}
		var err error
		if e.Git, err = exec.LookPath("git"); err != nil {
			t.Fatal(err)
		}
		repos := walkUnit(context.Background(), Unit{InstancePath: f.instance}, Policy{}).repos
		if len(repos) != 2 {
			t.Fatalf("%d repositories, want the clone and its worktree", len(repos))
		}
		for _, r := range repos {
			refusedFor(t, e.judgeLogin(context.Background(), context.Background(), r), r.Rel+" ", unread)
		}
	})

	t.Run("a folder of another user", func(t *testing.T) {
		f := newFixture(t)
		gitRun(t, f.clone, "config", "http.extraHeader", "X-Key: "+madeUpLogin)
		git, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		script := "#!/bin/sh\nGIT_TEST_ASSUME_DIFFERENT_OWNER=1 exec '" + git + "' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(filepath.Join(bin, "git"), "status")
		cmd.Dir = f.clone
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "dubious ownership") {
			t.Skipf("this git doesn't take the folder for another user's: %v\n%s", err, out)
		}
		refusedFor(t, CheckStoredLogins(context.Background(), f.instance, "", f.home, bin), "the git configuration of tools/app ")
	})
}

// What can't be read is refused, without the text of the file.
func TestCheckStoredLogins_Unreadable(t *testing.T) {
	t.Run("a configuration git can't read", func(t *testing.T) {
		f := newFixture(t)
		if err := os.WriteFile(filepath.Join(f.clone, ".git", "config"), []byte("[remote "+madeUpLogin), 0o600); err != nil {
			t.Fatal(err)
		}
		refusedFor(t, f.checkStoredLogins(), "tools/app", "can't be read")
	})
	t.Run("a git directory outside the instance", func(t *testing.T) {
		f := newFixture(t)
		if err := os.Rename(filepath.Join(f.clone, ".git"), filepath.Join(f.root, "elsewhere")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(f.root, "elsewhere"), filepath.Join(f.clone, ".git")); err != nil {
			t.Fatal(err)
		}
		refusedFor(t, f.checkStoredLogins(), "tools/app/.git", "can't be read")
	})
	t.Run("no git", func(t *testing.T) {
		f := newFixture(t)
		refusedFor(t, CheckStoredLogins(context.Background(), f.instance, "", f.home, t.TempDir()), "can't be read")
	})
}
