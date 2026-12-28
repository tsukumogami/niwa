package removal

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Every fixture here keeps git's configuration under t.TempDir(): the Env's
// home is a fresh directory, and each test names its own UserGitEnv, so no
// test reads the developer's own or the system configuration.

// userIgnoreFixture is a repository with two untracked files and an Env
// whose home is a fresh directory.
func userIgnoreFixture(t *testing.T) (e *Env, repo, home string) {
	t.Helper()
	root := t.TempDir()
	repo = filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "init", "-q")
	writeFile(t, filepath.Join(repo, "notes.local"), "x\n")
	writeFile(t, filepath.Join(repo, "seen.txt"), "y\n")
	home = t.TempDir()
	e = NewEnv(root, home, os.Getenv("PATH"))
	t.Cleanup(e.Close)
	return e, repo, home
}

var userIgnoreFiles = []string{"notes.local", "seen.txt"}

// noSystem is a person whose git reads no system configuration.
var noSystem = UserGitEnv{ConfigNoSystem: "1"}

func TestHiddenByUserIgnore_DefaultIgnoreFile(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "notes.local\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want notes.local", got, err)
	}
}

func TestHiddenByUserIgnore_XDGConfigHome(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "seen.txt\n")
	xdg := t.TempDir()
	writeFile(t, filepath.Join(xdg, "git", "ignore"), "notes.local\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, UserGitEnv{XDGConfigHome: xdg, ConfigNoSystem: "1"})
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want only the XDG file's notes.local", got, err)
	}
}

// The configuration under XDG_CONFIG_HOME names the excludes file too.
func TestHiddenByUserIgnore_XDGConfigNamesTheFile(t *testing.T) {
	e, repo, _ := userIgnoreFixture(t)
	xdg := t.TempDir()
	mine := filepath.Join(xdg, "my-ignores")
	writeFile(t, mine, "notes.local\n")
	writeFile(t, filepath.Join(xdg, "git", "config"), "[core]\n\texcludesFile = "+mine+"\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, UserGitEnv{XDGConfigHome: xdg, ConfigNoSystem: "1"})
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want notes.local from the file the XDG config names", got, err)
	}
}

func TestHiddenByUserIgnore_GitconfigNamesTheFile(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "seen.txt\n")
	mine := filepath.Join(home, "my-ignores")
	writeFile(t, mine, "notes.local\n")
	writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = "+mine+"\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want notes.local from the named file", got, err)
	}
}

// An excludes file named in a file ~/.gitconfig includes is the one the
// person's git reads, whether the include is plain or conditional on the
// repository's place.
func TestHiddenByUserIgnore_IncludesAreFollowed(t *testing.T) {
	for _, section := range []string{"[include]", `[includeIf "gitdir:/"]`} {
		t.Run(section, func(t *testing.T) {
			e, repo, home := userIgnoreFixture(t)
			mine := filepath.Join(home, "my-ignores")
			writeFile(t, mine, "notes.local\n")
			extra := filepath.Join(home, "extra.gitconfig")
			writeFile(t, extra, "[core]\n\texcludesFile = "+mine+"\n")
			writeFile(t, filepath.Join(home, ".gitconfig"), section+"\n\tpath = "+extra+"\n")
			got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
			if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
				t.Fatalf("hidden = %q, %v; want notes.local from the included file", got, err)
			}
		})
	}
}

// The system configuration names the excludes file when the global one
// doesn't, and the global one wins when both do.
func TestHiddenByUserIgnore_SystemConfig(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	sysIgnore := filepath.Join(home, "system-ignores")
	writeFile(t, sysIgnore, "notes.local\n")
	system := filepath.Join(t.TempDir(), "gitconfig")
	writeFile(t, system, "[core]\n\texcludesFile = "+sysIgnore+"\n")
	user := UserGitEnv{ConfigSystem: system}

	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, user)
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want notes.local from the file the system config names", got, err)
	}

	globalIgnore := filepath.Join(home, "global-ignores")
	writeFile(t, globalIgnore, "seen.txt\n")
	writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = "+globalIgnore+"\n")
	got, err = e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, user)
	if err != nil || !reflect.DeepEqual(got, []string{"seen.txt"}) {
		t.Fatalf("hidden = %q, %v; want only the global file's seen.txt", got, err)
	}

	// GIT_CONFIG_NOSYSTEM keeps the system file out, as it does for git.
	writeFile(t, filepath.Join(home, ".gitconfig"), "")
	got, err = e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, UserGitEnv{ConfigSystem: system, ConfigNoSystem: "1"})
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none with the system file set aside", got, err)
	}
}

// GIT_CONFIG_GLOBAL names the global file in place of ~/.gitconfig.
func TestHiddenByUserIgnore_GitConfigGlobal(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = "+filepath.Join(home, "unused")+"\n")
	mine := filepath.Join(home, "my-ignores")
	writeFile(t, mine, "notes.local\n")
	global := filepath.Join(t.TempDir(), "global.gitconfig")
	writeFile(t, global, "[core]\n\texcludesFile = "+mine+"\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, UserGitEnv{ConfigGlobal: global, ConfigNoSystem: "1"})
	if err != nil || !reflect.DeepEqual(got, []string{"notes.local"}) {
		t.Fatalf("hidden = %q, %v; want notes.local from the file GIT_CONFIG_GLOBAL names", got, err)
	}
}

// The repository's own configuration never names the person's excludes
// file: only the system and global levels are read.
func TestHiddenByUserIgnore_RepositoryConfigNamesNoUserFile(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	mine := filepath.Join(home, "my-ignores")
	writeFile(t, mine, "notes.local\n")
	gitRun(t, repo, "config", "include.path", filepath.Join(home, "extra.gitconfig"))
	writeFile(t, filepath.Join(home, "extra.gitconfig"), "[core]\n\texcludesFile = "+mine+"\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none, since only the repository's config names the file", got, err)
	}
}

// An empty core.excludesFile names no file, so nothing is hidden, the
// default ignore file included.
func TestHiddenByUserIgnore_EmptyValueHidesNothing(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "notes.local\n")
	writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile =\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none", got, err)
	}
}

// When the answer can't be read, the error says why.
func TestHiddenByUserIgnore_FailuresSayWhy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, home string) UserGitEnv
		want  string
	}{
		{"relative excludes file", func(t *testing.T, home string) UserGitEnv {
			writeFile(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = my-ignores\n")
			return noSystem
		}, `core.excludesFile "my-ignores" isn't an absolute path`},
		{"unparsable gitconfig", func(t *testing.T, home string) UserGitEnv {
			writeFile(t, filepath.Join(home, ".gitconfig"), "[core\n")
			return noSystem
		}, "reading core.excludesFile from your git configuration: fatal: bad config line 1"},
		{"GIT_CONFIG_NOSYSTEM git can't read", func(t *testing.T, home string) UserGitEnv {
			return UserGitEnv{ConfigNoSystem: "maybe"}
		}, "your GIT_CONFIG_NOSYSTEM isn't a boolean value git reads"},
		{"relative GIT_CONFIG_GLOBAL", func(t *testing.T, home string) UserGitEnv {
			return UserGitEnv{ConfigGlobal: "global.gitconfig", ConfigNoSystem: "1"}
		}, `GIT_CONFIG_GLOBAL is set to a path that isn't absolute`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, repo, home := userIgnoreFixture(t)
			user := tc.setup(t, home)
			got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, user)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("hidden = %q, %v; want an error saying %q", got, err, tc.want)
			}
		})
	}
}

func TestHiddenByUserIgnore_NoIgnoreFileHidesNothing(t *testing.T) {
	e, repo, _ := userIgnoreFixture(t)
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none", got, err)
	}
}

func TestHiddenByUserIgnore_NoneMatchedHidesNothing(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "other\n")
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none", got, err)
	}
}

// A repository that names its own excludes file has its status read with
// it, so what it counts is nothing the person's status hides.
func TestHiddenByUserIgnore_RepositoryExcludesFileAsksNothing(t *testing.T) {
	e, repo, home := userIgnoreFixture(t)
	writeFile(t, filepath.Join(home, ".config", "git", "ignore"), "notes.local\n")
	gitRun(t, repo, "config", "core.excludesFile", filepath.Join(repo, "no-such-file"))
	got, err := e.HiddenByUserIgnore(context.Background(), repo, userIgnoreFiles, noSystem)
	if err != nil || len(got) != 0 {
		t.Fatalf("hidden = %q, %v; want none", got, err)
	}
}

func TestHiddenByUserIgnore_RelativeTreeIsRefused(t *testing.T) {
	e, _, _ := userIgnoreFixture(t)
	if _, err := e.HiddenByUserIgnore(context.Background(), "repo", userIgnoreFiles, noSystem); err == nil {
		t.Fatal("a relative tree was accepted")
	}
}
