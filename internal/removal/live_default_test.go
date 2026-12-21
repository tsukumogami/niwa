package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The live default is read from the URL alone: every repository and remote
// here is under t.TempDir(), and the remote is a local bare repository
// reached by file URL.

func liveEnv(t *testing.T, f fixture) *Env {
	t.Helper()
	e := NewEnv(f.root, f.home, os.Getenv("PATH"), WithFileRemotes())
	t.Cleanup(e.Close)
	return e
}

func TestLiveDefault_ReadsTheRecordedBranchAndItsTip(t *testing.T) {
	f := newFixture(t)
	remote := strings.TrimPrefix(f.remoteURL, "file://")
	gitRun(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	want := gitRun(t, remote, "rev-parse", "refs/heads/main")
	name, tip, err := liveEnv(t, f).LiveDefault(context.Background(), f.remoteURL, "main")
	if err != nil || name != "main" || tip != want {
		t.Fatalf("LiveDefault = %q, %q, %v; want main, %s", name, tip, err, want)
	}
}

func TestLiveDefault_WithNoneRecordedFollowsTheRemotesHead(t *testing.T) {
	f := newFixture(t)
	remote := strings.TrimPrefix(f.remoteURL, "file://")
	// trunk is a commit main doesn't have, so the answer can't be main's.
	gitRun(t, f.clone, "checkout", "-q", "main")
	commitFile(t, f.clone, "trunk.txt", "t\n", "on trunk")
	gitRun(t, f.clone, "push", "-q", "origin", "HEAD:refs/heads/trunk")
	gitRun(t, remote, "symbolic-ref", "HEAD", "refs/heads/trunk")
	want := gitRun(t, remote, "rev-parse", "refs/heads/trunk")
	name, tip, err := liveEnv(t, f).LiveDefault(context.Background(), f.remoteURL, "")
	if err != nil || name != "trunk" || tip != want {
		t.Fatalf("LiveDefault = %q, %q, %v; want trunk, %s", name, tip, err, want)
	}
}

// The clone's own remote, rewritten to point elsewhere, isn't read: the call
// runs in no repository.
func TestLiveDefault_TheClonesRemoteIsNotRead(t *testing.T) {
	f := newFixture(t)
	remote := strings.TrimPrefix(f.remoteURL, "file://")
	gitRun(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	want := gitRun(t, remote, "rev-parse", "refs/heads/main")
	gitRun(t, f.clone, "config", "url.file:///nowhere/.insteadOf", f.remoteURL)
	name, tip, err := liveEnv(t, f).LiveDefault(context.Background(), f.remoteURL, "main")
	if err != nil || name != "main" || tip != want {
		t.Fatalf("LiveDefault = %q, %q, %v; want main, %s", name, tip, err, want)
	}
}

func TestLiveDefault_Refusals(t *testing.T) {
	f := newFixture(t)
	gone := "file://" + filepath.Join(filepath.Dir(f.root), "gone", "app.git")
	for _, tc := range []struct {
		name, url, recorded, want string
	}{
		{"no URL", "", "main", "names no URL"},
		{"an option for a URL", "-uhack", "main", "starts with -"},
		{"an option for a branch", f.remoteURL, "-main", "can't be a branch name"},
		{"a branch with a space", f.remoteURL, "ma in", "can't be a branch name"},
		{"a branch the remote lacks", f.remoteURL, "develop", "has no branch develop"},
		{"a remote that isn't there", gone, "main", "fatal:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, tip, err := liveEnv(t, f).LiveDefault(context.Background(), tc.url, tc.recorded)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LiveDefault = %q, %q, %v; want an error naming %q", name, tip, err, tc.want)
			}
			if name != "" || tip != "" {
				t.Errorf("LiveDefault answered %q, %q beside its error", name, tip)
			}
		})
	}
}

func TestParseLsRemoteSymref(t *testing.T) {
	const oid = "0123456789abcdef0123456789abcdef01234567"
	head, tips, err := parseLsRemoteSymref([]byte("ref: refs/heads/main\tHEAD\n" + oid + "\tHEAD\n" + oid + "\trefs/heads/main\n"))
	if err != nil || head != "refs/heads/main" || tips["refs/heads/main"] != oid || tips["HEAD"] != oid {
		t.Fatalf("parse = %q, %v, %v", head, tips, err)
	}
	for _, bad := range []string{
		"no tab here\n",
		oid + "\t\n",
		"ref: \tHEAD\n",
		"nothex\trefs/heads/main\n",
		oid + "\trefs/heads/a\tb\n",
	} {
		if _, _, err := parseLsRemoteSymref([]byte(bad)); err == nil {
			t.Errorf("parse(%q) succeeded; want an error", bad)
		}
	}
}
