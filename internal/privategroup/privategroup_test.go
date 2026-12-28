package privategroup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// fixture is a made-up host: the person me (uid 1500) with a group of their
// own, another account, and no source but the local files.
type fixture struct {
	h                       host
	passwd, group, nsswitch string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	return &fixture{
		h: host{
			passwd:        filepath.Join(dir, "passwd"),
			group:         filepath.Join(dir, "group"),
			nsswitch:      filepath.Join(dir, "nsswitch.conf"),
			userdbDirs:    []string{filepath.Join(dir, "etc-userdb"), filepath.Join(dir, "run-userdb")},
			userdbSockets: filepath.Join(dir, "sockets"),
			sssPipe:       filepath.Join(dir, "sss", "nss"),
			goos:          "linux",
		},
		passwd: "root:x:0:0:root:/root:/bin/sh\n" +
			"me:x:1500:1500:me:/home/me:/bin/sh\n" +
			"other:x:1600:1600:other:/home/other:/bin/sh\n",
		group:    "root:x:0:\nme:x:1500:\nother:x:1600:\nstaff:x:50:me,other\n",
		nsswitch: "# a comment\npasswd: files\ngroup: files\nhosts: files dns\n",
	}
}

func (f *fixture) write(t *testing.T) {
	t.Helper()
	for p, content := range map[string]string{f.h.passwd: f.passwd, f.h.group: f.group, f.h.nsswitch: f.nsswitch} {
		put(t, p, content)
	}
}

// put writes a file, making its folder.
func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// stock is the nsswitch.conf of an Ubuntu host with sssd's packages.
const stock = "passwd:         files systemd sss\ngroup:          files systemd sss\nshadow:         files systemd sss\n"

func TestCheck(t *testing.T) {
	const (
		private = "private"
		open    = "not private"
	)
	for _, c := range []struct {
		name     string
		set      func(t *testing.T, f *fixture)
		uid, gid uint32
		// want is private, open or the text the *UnknownError holds.
		want string
	}{
		// The local files.
		{name: "a group of one's own", want: private},
		{name: "the account named as its own group's member", want: private, set: func(t *testing.T, f *fixture) {
			f.group = strings.Replace(f.group, "me:x:1500:", "me:x:1500:me", 1)
		}},
		{name: "a second member", want: open, set: func(t *testing.T, f *fixture) {
			f.group = strings.Replace(f.group, "me:x:1500:", "me:x:1500:me,other", 1)
		}},
		{name: "another account's primary group", want: open, set: func(t *testing.T, f *fixture) {
			f.passwd = strings.Replace(f.passwd, "other:x:1600:1600", "other:x:1600:1500", 1)
		}},
		{name: "a second member, and a source that can't be seen into", want: open, set: func(t *testing.T, f *fixture) {
			f.group = strings.Replace(f.group, "me:x:1500:", "me:x:1500:other", 1)
			f.nsswitch = "passwd: files ldap\ngroup: files ldap\n"
		}},
		{name: "not the account's primary group", gid: 1600, want: open},
		{name: "a group nobody has as primary, with the account as its only member", gid: 1700, want: open, set: func(t *testing.T, f *fixture) {
			f.group += "mine:x:1700:me\n"
		}},
		{name: "a system group", gid: 50, want: open, set: func(t *testing.T, f *fixture) {
			f.passwd = strings.Replace(f.passwd, "me:x:1500:1500", "me:x:1500:50", 1)
			f.group = strings.Replace(f.group, "me,other", "", 1)
		}},
		{name: "the last system group id", gid: 999, want: open, set: func(t *testing.T, f *fixture) {
			f.passwd = strings.Replace(f.passwd, "me:x:1500:1500", "me:x:1500:999", 1)
			f.group += "low:x:999:\n"
		}},
		{name: "darwin, whatever the files say", want: open, set: func(t *testing.T, f *fixture) { f.h.goos = "darwin" }},
		{name: "no line for the group", want: "group has no line for it", set: func(t *testing.T, f *fixture) {
			f.group = strings.Replace(f.group, "me:x:1500:\n", "", 1)
		}},
		{name: "two lines for the group", want: "more than one line for it", set: func(t *testing.T, f *fixture) { f.group += "dup:x:1500:\n" }},
		{name: "a member on a second line for the group", want: open, set: func(t *testing.T, f *fixture) { f.group += "dup:x:1500:other\n" }},
		{name: "two accounts with the id", want: "two accounts", set: func(t *testing.T, f *fixture) { f.passwd += "twin:x:1500:1700::/:/bin/sh\n" }},
		{name: "no account with the id", uid: 1501, want: "this account isn't in", set: nil},
		{name: "a malformed group line", want: "malformed line", set: func(t *testing.T, f *fixture) { f.group += "broken\n" }},
		{name: "a malformed passwd line", want: "malformed line", set: func(t *testing.T, f *fixture) { f.passwd += "broken:x\n" }},
		{name: "no final newline", want: "middle of a line", set: func(t *testing.T, f *fixture) { f.group = strings.TrimSuffix(f.group, "\n") }},
		{name: "a file past the bound", want: "larger than niwa reads", set: func(t *testing.T, f *fixture) { f.group += strings.Repeat("x", maxFile) + "\n" }},

		// nsswitch.conf.
		{name: "no line for group", want: "doesn't name files for group", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: files\n" }},
		{name: "files not named for passwd", want: "doesn't name files for passwd", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: systemd\ngroup: files\n" }},
		{name: "a line given twice", want: "names group twice", set: func(t *testing.T, f *fixture) { f.nsswitch += "group: files ldap\n" }},
		{name: "ldap for passwd", want: "nsswitch.conf also names ldap", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: ldap files\ngroup: files\n" }},
		{name: "winbind for group", want: "nsswitch.conf also names winbind", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: files\ngroup: files winbind\n" }},
		{name: "ldap for initgroups alone", want: "nsswitch.conf also names ldap", set: func(t *testing.T, f *fixture) { f.nsswitch += "initgroups: files ldap\n" }},
		{name: "initgroups with files", want: private, set: func(t *testing.T, f *fixture) { f.nsswitch += "initgroups: files\n" }},
		{name: "compat", want: "doesn't name files for passwd", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: compat\ngroup: compat\n" }},
		{name: "ldap in a comment", want: private, set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: files # ldap\ngroup: files\n#group: ldap\n" }},
		{name: "ldap for another database", want: private, set: func(t *testing.T, f *fixture) { f.nsswitch += "netgroup: ldap\n" }},
		{name: "actions", want: private, set: func(t *testing.T, f *fixture) {
			f.nsswitch = "passwd: files [!NOTFOUND=return UNAVAIL=continue] systemd\ngroup: files[SUCCESS=merge]systemd\n"
		}},
		{name: "a source after an action", want: "nsswitch.conf also names nis", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: files\ngroup: files [SUCCESS=merge]nis\n" }},
		{name: "an action left open", want: "malformed group line", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: files\ngroup: files [SUCCESS=merge ldap\n" }},
		{name: "an action never opened", want: "malformed group line", set: func(t *testing.T, f *fixture) { f.nsswitch = "passwd: files\ngroup: files SUCCESS=merge] ldap\n" }},
		// glibc ends a database's name at white space too, and asks the sources
		// after it, colon or not.
		{name: "initgroups without its colon", want: "malformed initgroups line", set: func(t *testing.T, f *fixture) { f.nsswitch += "initgroups files ldap\n" }},
		{name: "a second group line without its colon", want: "names group twice", set: func(t *testing.T, f *fixture) { f.nsswitch += "group files ldap\n" }},
		{name: "a second passwd line without its colon", want: "names passwd twice", set: func(t *testing.T, f *fixture) { f.nsswitch += "\tpasswd\tldap\n" }},
		{name: "a word before the colon", want: "malformed initgroups line", set: func(t *testing.T, f *fixture) { f.nsswitch += "initgroups ldap: files\n" }},
		{name: "ldap after a space and a colon", want: "nsswitch.conf also names ldap", set: func(t *testing.T, f *fixture) { f.nsswitch += "initgroups : files ldap\n" }},
		{name: "another database without its colon", want: private, set: func(t *testing.T, f *fixture) { f.nsswitch += "netgroup ldap\n" }},
		{name: "a missing nsswitch.conf", want: "can't be read: no such file", set: func(t *testing.T, f *fixture) { f.h.nsswitch += ".missing" }},

		// systemd and sss, as Ubuntu names them.
		{name: "a stock host", want: private, set: func(t *testing.T, f *fixture) { f.nsswitch = stock }},
		{name: "empty userdb folders and systemd's own services", want: private, set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			for _, d := range f.h.userdbDirs {
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for s := range harmlessServices {
				put(t, filepath.Join(f.h.userdbSockets, s), "")
			}
		}},
		{name: "an entry in the first userdb folder", want: "etc-userdb has entries that can add members", set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			put(t, filepath.Join(f.h.userdbDirs[0], "other:me.membership"), "")
		}},
		{name: "an entry in the last userdb folder", want: "run-userdb has entries that can add members", set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			put(t, filepath.Join(f.h.userdbDirs[1], "x.user"), "{}")
		}},
		{name: "a userdb entry on a host that doesn't read them", want: private, set: func(t *testing.T, f *fixture) {
			put(t, filepath.Join(f.h.userdbDirs[0], "other:me.membership"), "")
		}},
		{name: "a userdb folder that is a file", want: "etc-userdb can't be read", set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			put(t, f.h.userdbDirs[0], "")
		}},
		{name: "systemd-homed", want: "the user service io.systemd.Home can add members", set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			put(t, filepath.Join(f.h.userdbSockets, "io.systemd.DynamicUser"), "")
			put(t, filepath.Join(f.h.userdbSockets, "io.systemd.Home"), "")
		}},
		{name: "another service", want: "the user service com.example.Users can add members", set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			put(t, filepath.Join(f.h.userdbSockets, "com.example.Users"), "")
		}},
		{name: "sssd, running or stopped", want: "sssd is set up here and can add members", set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			put(t, f.h.sssPipe, "")
		}},
		{name: "sssd on a host that doesn't ask it", want: private, set: func(t *testing.T, f *fixture) { put(t, f.h.sssPipe, "") }},
		{name: "sssd's folder isn't one", want: "nss can't be read, so sssd may be set up here", set: func(t *testing.T, f *fixture) {
			f.nsswitch = stock
			put(t, filepath.Dir(f.h.sssPipe), "")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.set != nil {
				c.set(t, f)
			}
			f.write(t)
			if strings.HasSuffix(f.h.nsswitch, ".missing") {
				if err := os.Remove(f.h.nsswitch); err != nil {
					t.Fatal(err)
				}
			}
			uid, gid := uint32(1500), uint32(1500)
			if c.uid != 0 {
				uid = c.uid
			}
			if c.gid != 0 {
				gid = c.gid
			}
			ok, err := f.h.check(uid, gid)
			switch c.want {
			case private, open:
				if err != nil || ok != (c.want == private) {
					t.Fatalf("= %v, %v; want %s", ok, err, c.want)
				}
			default:
				var unknown *UnknownError
				if ok || !errors.As(err, &unknown) {
					t.Fatalf("= %v, %v; want an *UnknownError", ok, err)
				}
				if !strings.Contains(err.Error(), c.want) {
					t.Errorf("the error is %q, want %q in it", err, c.want)
				}
				if strings.Contains(strings.ReplaceAll(err.Error(), filepath.Dir(f.h.passwd), ""), "other") {
					t.Errorf("the error names another account: %q", err)
				}
				if unknown.Transient {
					t.Errorf("%q is called transient, though asking again changes nothing", err)
				}
			}
		})
	}
}

// Links, pipes and folders no one may read are never read as an answer, and
// none of them keeps the check waiting.
func TestCheckRefusesWhatIsNoPlainFile(t *testing.T) {
	link := func(t *testing.T, p string) {
		t.Helper()
		if err := os.Rename(p, p+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p+".real", p); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, want string
		set        func(t *testing.T, h host)
	}{
		{"nsswitch.conf is a link", "nsswitch.conf is a symbolic link", func(t *testing.T, h host) { link(t, h.nsswitch) }},
		{"the group file is a link", "group is a symbolic link", func(t *testing.T, h host) { link(t, h.group) }},
		{"the passwd file is a pipe", "passwd isn't a regular file", func(t *testing.T, h host) {
			if err := os.Remove(h.passwd); err != nil {
				t.Fatal(err)
			}
			if err := unix.Mkfifo(h.passwd, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a userdb folder is a pipe", "etc-userdb can't be read", func(t *testing.T, h host) {
			if err := unix.Mkfifo(h.userdbDirs[0], 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a userdb folder can't be listed", "run-userdb can't be read: permission denied", func(t *testing.T, h host) {
			if os.Geteuid() == 0 {
				t.Skip("root can list any folder")
			}
			if err := os.Mkdir(h.userdbDirs[1], 0o000); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.nsswitch = stock
			f.write(t)
			c.set(t, f.h)
			if ok, err := f.h.check(1500, 1500); ok || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("= %v, %v; want an error with %q", ok, err, c.want)
			}
		})
	}
}

// A file whose content isn't the size it had is one that changed while it was
// read, and the one cause asking again can clear. A file under /proc always
// reads that way.
func TestCheckCallsAChangedFileTransient(t *testing.T) {
	const changing = "/proc/self/status"
	if _, err := os.Stat(changing); err != nil {
		t.Skip("no " + changing + " here")
	}
	f := newFixture(t)
	f.write(t)
	f.h.nsswitch = changing
	ok, err := f.h.check(1500, 1500)
	var unknown *UnknownError
	if ok || !errors.As(err, &unknown) || !unknown.Transient {
		t.Fatalf("= %v, %v; want a transient *UnknownError", ok, err)
	}
	if want := changing + " changed while it was read"; err.Error() != want {
		t.Errorf("the error is %q, want %q", err, want)
	}
}

// Root's own group is a system group like any other, and is never private.
func TestCheckRootGroup(t *testing.T) {
	f := newFixture(t)
	f.write(t)
	if ok, err := f.h.check(0, 0); err != nil || ok {
		t.Fatalf("= %v, %v; want false", ok, err)
	}
}

func TestUnknownErrorNamesTheGroup(t *testing.T) {
	f := newFixture(t)
	f.nsswitch = "passwd: files ldap\ngroup: files\n"
	f.write(t)
	_, err := f.h.check(1500, 1500)
	var unknown *UnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("got %v, want an *UnknownError", err)
	}
	if unknown.GroupName() != "me" || unknown.GroupLabel() != "me (1500)" {
		t.Errorf("named %q and %q, want me and me (1500)", unknown.GroupName(), unknown.GroupLabel())
	}
	nameless := &UnknownError{GID: 1500}
	if nameless.GroupName() != "1500" || nameless.GroupLabel() != "1500" {
		t.Errorf("without a name: %q and %q, want the id", nameless.GroupName(), nameless.GroupLabel())
	}
}

// The paths are the host's own: a wrong one would read as a source with
// nothing to add.
func TestSystemPaths(t *testing.T) {
	want := "/etc/passwd /etc/group /etc/nsswitch.conf /run/systemd/userdb /var/lib/sss/pipes/nss " +
		"/etc/userdb /run/userdb /run/host/userdb /usr/local/lib/userdb /usr/lib/userdb"
	got := strings.Join(append([]string{system.passwd, system.group, system.nsswitch, system.userdbSockets, system.sssPipe}, system.userdbDirs...), " ")
	if got != want {
		t.Errorf("the paths are\n%s, want\n%s", got, want)
	}
}
