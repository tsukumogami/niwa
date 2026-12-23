package worktreeguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cloneScope builds an instance with a niwa clone (two remotes, one in each
// spelling) and a niwa worktree, and returns the scope the guard sees.
func cloneScope(t *testing.T) (Scope, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	instance := filepath.Join(root, "alpha")
	niwaDir := filepath.Join(instance, "public", "niwa")
	worktrees := filepath.Join(instance, ".niwa", "worktrees")
	for _, d := range []string{filepath.Join(niwaDir, "internal"), filepath.Join(worktrees, "niwa-abc"), filepath.Join(root, "elsewhere")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(niwaDir, filepath.Join(root, "elsewhere", "niwa-link")); err != nil {
		t.Fatal(err)
	}
	return Scope{
		InstanceRoot: instance,
		WorktreesDir: worktrees,
		Repos:        []string{"koto", "niwa"},
		Guarded: []GuardedRepo{{
			Name:    "niwa",
			Dir:     niwaDir,
			Remotes: []string{"https://github.com/tsukumogami/niwa.git", "git@github.com:tsukumogami/niwa-fork.git"},
		}},
	}, instance
}

func TestDecide_CloneOfGuardedRepo(t *testing.T) {
	scope, instance := cloneScope(t)
	// The home directory holds the instance, so ~/alpha/... reaches it.
	t.Setenv("HOME", filepath.Dir(instance))
	refused := map[string]string{
		"path, from ~":                  "git clone ~/alpha/public/niwa /tmp/x",
		"path, from $HOME":              "git clone $HOME/alpha/public/niwa /tmp/x",
		"path, from ${HOME}":            "git clone ${HOME}/alpha/public/niwa /tmp/x",
		"path, after cd ~":              "cd ~/alpha/public && git clone niwa /tmp/x",
		"path, after --revision":        "git clone --revision abc123 public/niwa /tmp/x",
		"path, relative":                "git clone public/niwa /tmp/x",
		"path, absolute":                "git clone " + filepath.Join(instance, "public", "niwa") + " /tmp/x",
		"path, subdirectory":            "git clone public/niwa/internal /tmp/x",
		"path, after cd":                "cd public/niwa && git clone . /tmp/x",
		"path, after git -C":            "git -C public clone niwa /tmp/x",
		"path, through a symlink":       "git clone ../elsewhere/niwa-link /tmp/x",
		"path, file URL":                "git clone file://" + filepath.Join(instance, "public", "niwa") + " /tmp/x",
		"path, niwa worktree":           "git clone .niwa/worktrees/niwa-abc /tmp/x",
		"path, with options":            "git clone --depth 1 -b main --no-checkout public/niwa /tmp/x",
		"path, after --":                "git clone -- public/niwa /tmp/x",
		"remote, https":                 "git clone https://github.com/tsukumogami/niwa /tmp/x",
		"remote, https .git":            "git clone https://github.com/tsukumogami/niwa.git",
		"remote, https case and slash":  "git clone https://GitHub.com/Tsukumogami/Niwa/ /tmp/x",
		"remote, scp-like":              "git clone git@github.com:tsukumogami/niwa.git /tmp/x",
		"remote, ssh URL":               "git clone ssh://git@github.com/tsukumogami/niwa /tmp/x",
		"remote, second remote":         "git clone https://github.com/tsukumogami/niwa-fork /tmp/x",
		"remote, env prefix":            "GIT_TERMINAL_PROMPT=0 git clone https://github.com/tsukumogami/niwa /tmp/x",
		"remote, in a compound command": "mkdir -p /tmp/x && git clone --quiet https://github.com/tsukumogami/niwa /tmp/x/n",
		"gh, owner/repo":                "gh repo clone tsukumogami/niwa /tmp/x",
		"gh, bare repo":                 "gh repo clone niwa",
		"gh, URL":                       "gh repo clone https://github.com/tsukumogami/niwa /tmp/x",
		"gh, with git flags":            "gh repo clone tsukumogami/niwa /tmp/x -- --depth 1",
		"gh, upstream remote name":      "gh repo clone -u up tsukumogami/niwa /tmp/x",
		"gh, long upstream remote name": "gh repo clone --upstream-remote-name up tsukumogami/niwa",
	}
	for name, cmd := range refused {
		t.Run(name, func(t *testing.T) {
			p := bashPayload(t, cmd)
			p.Cwd = instance
			d := Decide(p, scope, filepath.EvalSymlinks)
			if d.Allow {
				t.Fatalf("%q should be refused", cmd)
			}
			for _, want := range []string{"clone of", "use EnterWorktree with name koto/<slug>", "report this refusal to whoever dispatched you", "don't look for another way"} {
				if !strings.Contains(d.Reason, want) {
					t.Errorf("reason %q lacks %q", d.Reason, want)
				}
			}
		})
	}

	allowed := map[string]string{
		"another repo's remote":        "git clone https://github.com/tsukumogami/koto-extra /tmp/x",
		"a remote with niwa as tail":   "git clone https://github.com/someone/not-niwa /tmp/x",
		"a local path outside":         "git clone /tmp/some-repo /tmp/x",
		"a path that doesn't exist":    "git clone public/nope /tmp/x",
		"gh, another repo":             "gh repo clone tsukumogami/koto-extra",
		"text only mentions a clone":   `grep -rn "git clone public/niwa" docs`,
		"commit message":               `git commit -m "git clone https://github.com/tsukumogami/niwa"`,
		"git clone help":               "git clone --help",
		"git submodule, not a clone":   "git submodule update --init",
		"gh repo view":                 "gh repo view tsukumogami/niwa",
		"bash -c is the guard's limit": `bash -c "git clone public/niwa /tmp/x"`,
	}
	for name, cmd := range allowed {
		t.Run(name, func(t *testing.T) {
			p := bashPayload(t, cmd)
			p.Cwd = instance
			if d := Decide(p, scope, filepath.EvalSymlinks); !d.Allow {
				t.Fatalf("%q should pass, got %q", cmd, d.Reason)
			}
		})
	}
}

func TestNormalizeRemote(t *testing.T) {
	want := "github.com/tsukumogami/niwa"
	for _, u := range []string{
		"https://github.com/tsukumogami/niwa",
		"https://github.com/tsukumogami/niwa.git",
		"https://user:tok@github.com/tsukumogami/niwa/",
		"ssh://git@github.com:22/tsukumogami/niwa.git",
		"git@github.com:tsukumogami/niwa.git",
		"git://GITHUB.COM/tsukumogami/niwa",
	} {
		if got := normalizeRemote(u); got != want {
			t.Errorf("normalizeRemote(%q) = %q, want %q", u, got, want)
		}
	}
}

func TestParseRemoteURLs(t *testing.T) {
	cfg := "[core]\n\turl = not-a-remote\n[remote \"origin\"]\n\turl = https://github.com/tsukumogami/niwa.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n[remote \"fork\"]\n\turl = \"git@github.com:me/niwa.git\"\n[branch \"main\"]\n\tremote = origin\n"
	got := ParseRemoteURLs(cfg)
	if len(got) != 2 || got[0] != "https://github.com/tsukumogami/niwa.git" || got[1] != "git@github.com:me/niwa.git" {
		t.Errorf("ParseRemoteURLs = %q", got)
	}
}
