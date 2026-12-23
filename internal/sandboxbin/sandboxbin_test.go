//go:build !windows

package sandboxbin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// tsukuTree builds <tmp>/.tsuku/tools/bubblewrap-<v>/bin/bwrap for each
// version, every directory 0755 and every binary 0755, and returns the tools
// directory.
func tsukuTree(t *testing.T, versions ...string) string {
	t.Helper()
	tools := filepath.Join(t.TempDir(), ".tsuku", "tools")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range versions {
		bin := filepath.Join(tools, "bubblewrap-"+v, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		writeExe(t, filepath.Join(bin, "bwrap"))
	}
	chmodAll(t, tools)
	return tools
}

func writeExe(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

// chmodAll sets every directory under root to 0755, whatever the umask made.
func chmodAll(t *testing.T, root string) {
	t.Helper()
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return os.Chmod(p, 0o755)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAttachmentGlobsTsukuVersions(t *testing.T) {
	tools := tsukuTree(t, "0.13.1")
	resolved := filepath.Join(tools, "bubblewrap-0.13.1", "bin", "bwrap")
	got := Attachment(resolved, os.Lstat, Owner)
	want := filepath.Join(tools, "bubblewrap-*", "bin", "bwrap")
	if got != want {
		t.Fatalf("Attachment = %q, want %q", got, want)
	}
	// The upgrade case: a later version lands beside the first and becomes
	// the bwrap niwa resolves. The profile written for the first covers it.
	upgraded := filepath.Join(tools, "bubblewrap-0.14.0", "bin", "bwrap")
	if !Covers(got, upgraded) {
		t.Fatalf("the attachment %q doesn't cover the upgraded %q", got, upgraded)
	}
	if !Covers(got, resolved) {
		t.Fatalf("the attachment %q doesn't cover %q", got, resolved)
	}
}

func TestAttachmentKeepsExactPath(t *testing.T) {
	t.Run("not a tsuku layout", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "usr", "bin")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "bwrap")
		writeExe(t, p)
		if got := Attachment(p, os.Lstat, Owner); got != p {
			t.Fatalf("Attachment = %q, want the exact path", got)
		}
	})
	t.Run("tools directory writable by group", func(t *testing.T) {
		tools := tsukuTree(t, "0.13.1")
		if err := os.Chmod(tools, 0o775); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(tools, "bubblewrap-0.13.1", "bin", "bwrap")
		if got := Attachment(p, os.Lstat, Owner); got != p {
			t.Fatalf("Attachment = %q, want the exact path when others may add a version", got)
		}
	})
	t.Run("another version writable by others", func(t *testing.T) {
		tools := tsukuTree(t, "0.13.1", "0.12.0")
		if err := os.Chmod(filepath.Join(tools, "bubblewrap-0.12.0", "bin"), 0o777); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(tools, "bubblewrap-0.13.1", "bin", "bwrap")
		if got := Attachment(p, os.Lstat, Owner); got != p {
			t.Fatalf("Attachment = %q, want the exact path when another version's bin is world-writable", got)
		}
	})
	t.Run("a version entry that is a symlink", func(t *testing.T) {
		tools := tsukuTree(t, "0.13.1")
		if err := os.Symlink(t.TempDir(), filepath.Join(tools, "bubblewrap-evil")); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(tools, "bubblewrap-0.13.1", "bin", "bwrap")
		if got := Attachment(p, os.Lstat, Owner); got != p {
			t.Fatalf("Attachment = %q, want the exact path", got)
		}
	})
	t.Run("owner unknown", func(t *testing.T) {
		tools := tsukuTree(t, "0.13.1")
		p := filepath.Join(tools, "bubblewrap-0.13.1", "bin", "bwrap")
		unknown := func(os.FileInfo) (uint32, bool) { return 0, false }
		if got := Attachment(p, os.Lstat, unknown); got != p {
			t.Fatalf("Attachment = %q, want the exact path", got)
		}
	})
	t.Run("a character AppArmor reads specially", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "my home")
		tools := filepath.Join(base, ".tsuku", "tools")
		bin := filepath.Join(tools, "bubblewrap-0.13.1", "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(bin, "bwrap")
		writeExe(t, p)
		chmodAll(t, tools)
		if got := Attachment(p, os.Lstat, Owner); got != p {
			t.Fatalf("Attachment = %q, want the exact path", got)
		}
	})
}

func TestCovers(t *testing.T) {
	glob := "/home/u/.tsuku/tools/bubblewrap-*/bin/bwrap"
	cases := []struct {
		attachment, resolved string
		want                 bool
	}{
		{glob, "/home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap", true},
		{glob, "/home/u/.tsuku/tools/bubblewrap-0.14.0/bin/bwrap", true},
		{glob, "/usr/bin/bwrap", false},
		// AppArmor's * stays within one path component.
		{glob, "/home/u/.tsuku/tools/bubblewrap-1/x/bin/bwrap", false},
		{glob, "/home/v/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap", false},
		{"/home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap", "/home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap", true},
		{"/home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap", "/home/u/.tsuku/tools/bubblewrap-0.14.0/bin/bwrap", false},
		{"", "/usr/bin/bwrap", false},
	}
	for _, c := range cases {
		if got := Covers(c.attachment, c.resolved); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.attachment, c.resolved, got, c.want)
		}
	}
}

func TestParseAttachment(t *testing.T) {
	content := "# comment\nabi <abi/4.0>,\ninclude <tunables/global>\n\nprofile niwa-bwrap /home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap flags=(unconfined) {\n  userns,\n}\n"
	got, ok := ParseAttachment(content)
	if !ok || got != "/home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap" {
		t.Fatalf("ParseAttachment = %q, %v", got, ok)
	}
	if _, ok := ParseAttachment("profile other /usr/bin/x {\n}\n"); ok {
		t.Fatal("ParseAttachment read another profile's attachment")
	}
}

func TestCheckCovered(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "niwa-bwrap")
	if err := CheckCovered(profile, "/usr/bin/bwrap"); err != nil {
		t.Fatalf("no profile installed: got %v, want nil", err)
	}
	old := "/home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap"
	content := "profile niwa-bwrap " + old + " flags=(unconfined) {\n  userns,\n}\n"
	if err := os.WriteFile(profile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckCovered(profile, old); err != nil {
		t.Fatalf("covered: got %v, want nil", err)
	}
	upgraded := "/home/u/.tsuku/tools/bubblewrap-0.14.0/bin/bwrap"
	err := CheckCovered(profile, upgraded)
	if err == nil {
		t.Fatal("an uncovered bwrap got no error")
	}
	// The refusal names the profile, the binary it covers, the binary niwa
	// resolved and the command that fixes it.
	for _, want := range []string{profile, old, upgraded, "niwa setup-sandbox"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q doesn't name %q", err, want)
		}
	}
}

// TestCheckCoveredAnotherInstall: a bwrap from another tsuku home (or any
// install other than the one the profile was written for) gets a refusal that
// says the profile covers only the bwrap it was installed for, names both
// paths, and doesn't tell the person to rerun setup-sandbox to fix it, since
// the profile holds one attachment and a rerun moves it off the path it
// covers now. An upgrade inside the same install keeps the rerun advice.
func TestCheckCoveredAnotherInstall(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "niwa-bwrap")
	glob := "/home/u/.tsuku/tools/bubblewrap-*/bin/bwrap"
	content := "profile niwa-bwrap " + glob + " flags=(unconfined) {\n  userns,\n}\n"
	if err := os.WriteFile(profile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	other := "/srv/other-home/tools/bubblewrap-0.13.1/bin/bwrap"
	err := CheckCovered(profile, other)
	if err == nil {
		t.Fatal("a bwrap from another tsuku home got no error")
	}
	if strings.Contains(err.Error(), "to update the profile for this binary") {
		t.Errorf("the refusal sends the person to setup-sandbox as the fix: %v", err)
	}
	for _, want := range []string{profile, "covers only the bwrap it was installed for", glob, other, "would move the profile"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't say %q: %v", want, err)
		}
	}

	// A distro bwrap earlier on PATH is another install too.
	if err := CheckCovered(profile, "/usr/bin/bwrap"); err == nil || !strings.Contains(err.Error(), "covers only") {
		t.Errorf("a /usr/bin/bwrap under a tsuku glob profile: got %v", err)
	}

	// An exact-path profile and a newer bubblewrap in the same tools
	// directory: a rerun keeps the old version covered, so it stays the fix.
	exact := "/home/u/.tsuku/tools/bubblewrap-0.12.0/bin/bwrap"
	if err := os.WriteFile(profile, []byte("profile niwa-bwrap "+exact+" flags=(unconfined) {\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = CheckCovered(profile, "/home/u/.tsuku/tools/bubblewrap-0.13.1/bin/bwrap")
	if err == nil || !strings.Contains(err.Error(), "to update the profile for this binary") {
		t.Errorf("an upgrade in the same install: got %v", err)
	}
}

// TestChoicesLeaveOffToTheNote: the choices for another install are the safe
// ones only; turning the sandbox off lives in OffNote, whose lines keep the
// refusal's indent and say it's the person's decision, not a session's.
func TestChoicesLeaveOffToTheNote(t *testing.T) {
	u := Uncovered{
		Profile:    "/etc/apparmor.d/niwa-bwrap",
		Attachment: "/home/u/.tsuku/tools/bubblewrap-*/bin/bwrap",
		Resolved:   "/srv/other/tools/bubblewrap-0.13.1/bin/bwrap",
	}
	choices := u.Choices()
	if len(choices) != 2 {
		t.Errorf("Choices() = %q, want the two safe choices", choices)
	}
	for _, c := range choices {
		if strings.Contains(c, "watch_sandbox") {
			t.Errorf("a choice offers turning the sandbox off: %q", c)
		}
	}
	for _, line := range strings.Split(OffNote, "\n") {
		if !strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "   ") {
			t.Errorf("OffNote line %q doesn't carry the refusal's two-space indent", line)
		}
	}
	for _, want := range []string{"not a fix", "watch_sandbox=off", "removes the no-egress protection", "the person's decision", "a session must not set it", "asks a person"} {
		if !strings.Contains(OffNote, want) {
			t.Errorf("OffNote doesn't say %q:\n%s", want, OffNote)
		}
	}
}

// TestCheckPrivate covers a glob profile whose tree stops being private after
// setup: a later bubblewrap version that another user's group can write.
func TestCheckPrivate(t *testing.T) {
	tools := tsukuTree(t, "0.13.1")
	resolved := filepath.Join(tools, "bubblewrap-0.13.1", "bin", "bwrap")
	glob := Attachment(resolved, os.Lstat, Owner)
	profile := filepath.Join(t.TempDir(), "niwa-bwrap")
	if err := CheckPrivate(profile, resolved, os.Lstat, Owner); err != nil {
		t.Fatalf("no profile installed: got %v, want nil", err)
	}
	if err := os.WriteFile(profile, []byte("profile niwa-bwrap "+glob+" flags=(unconfined) {\n  userns,\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivate(profile, resolved, os.Lstat, Owner); err != nil {
		t.Fatalf("private tree: got %v, want nil", err)
	}

	// An upgrade lands with a group-writable bin directory.
	bin := filepath.Join(tools, "bubblewrap-0.14.0", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	upgraded := filepath.Join(bin, "bwrap")
	writeExe(t, upgraded)
	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	err := CheckPrivate(profile, upgraded, os.Lstat, Owner)
	if err == nil {
		t.Fatal("a loosened tree under a glob profile got no error")
	}
	for _, want := range []string{profile, glob, upgraded, "niwa setup-sandbox"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q doesn't name %q", err, want)
		}
	}
	// The older version is covered by the same glob, so it is refused too:
	// the exposure is the profile's, whichever version niwa runs.
	if err := CheckPrivate(profile, resolved, os.Lstat, Owner); err == nil {
		t.Error("the older version under a loosened glob got no error")
	}

	// An exact-path profile widens nothing, so it is never refused here.
	if err := os.WriteFile(profile, []byte("profile niwa-bwrap "+upgraded+" flags=(unconfined) {\n  userns,\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivate(profile, upgraded, os.Lstat, Owner); err != nil {
		t.Errorf("exact-path profile: got %v, want nil", err)
	}
}

// TestResolvePrefersPathOrderAndFollowsLinks is the host with both a distro
// bwrap and tsuku's: whichever PATH finds first is the one resolved, followed
// through tsuku's current/ link to the versioned file a profile covers.
func TestResolvePrefersPathOrderAndFollowsLinks(t *testing.T) {
	tools := tsukuTree(t, "0.13.1")
	current := filepath.Join(tools, "current")
	if err := os.MkdirAll(current, 0o755); err != nil {
		t.Fatal(err)
	}
	versioned := filepath.Join(tools, "bubblewrap-0.13.1", "bin", "bwrap")
	if err := os.Symlink(versioned, filepath.Join(current, "bwrap")); err != nil {
		t.Fatal(err)
	}
	distro := filepath.Join(t.TempDir(), "usr", "bin")
	if err := os.MkdirAll(distro, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExe(t, filepath.Join(distro, "bwrap"))

	t.Setenv("PATH", current+string(os.PathListSeparator)+distro)
	got, err := Resolve("bwrap", exec.LookPath)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(versioned); got != want {
		t.Fatalf("Resolve = %q, want the tsuku binary %q", got, want)
	}

	t.Setenv("PATH", distro+string(os.PathListSeparator)+current)
	got, err = Resolve("bwrap", exec.LookPath)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(filepath.Join(distro, "bwrap")); got != want {
		t.Fatalf("Resolve = %q, want the distro binary %q", got, want)
	}
}
