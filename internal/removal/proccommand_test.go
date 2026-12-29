package removal

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The label is the program's name and its first argument, cut short: never a
// later argument, never an argument's value, and nothing a terminal would
// act on.
func TestCommandLabelShowsTheProgramAndItsFirstArgumentOnly(t *testing.T) {
	long := strings.Repeat("a", 200)
	token := "ghp_" + strings.Repeat("A1b2", 9)
	cases := []struct {
		name string
		exe  string
		argv []string
		want string
	}{
		{"a program and an argument", "/opt/node/bin/node", []string{"node", "server.js"}, "node server.js"},
		{"a later argument is left out", "/usr/bin/tail", []string{"tail", "-f", "notes.txt"}, "tail -f"},
		{"a program on its own", "/bin/sleep", []string{"sleep"}, "sleep"},
		{"the program file's name wins over the word it was started as", "/usr/bin/python3.12", []string{"worker", "run.py"}, "python3.12 run.py"},
		{"the first word when the program file can't be read", "", []string{"/usr/local/bin/serve", "site"}, "serve site"},
		{"a login shell's dash", "", []string{"-zsh"}, "zsh"},
		{"a value after =", "/usr/bin/tool", []string{"tool", "--password=hunter2"}, "tool --password=..."},
		{"a value joined to a short flag", "/usr/bin/tool", []string{"tool", "-phunter2"}, "tool -p..."},
		{"a value after a space", "/usr/bin/tool", []string{"tool", "--token hunter2"}, "tool --token ..."},
		{"a value after a colon", "/usr/bin/tool", []string{"tool", "--password:hunter2"}, "tool --password:..."},
		{"a value after a slash flag's colon", "/usr/bin/tool", []string{"tool", "/p:hunter2"}, "tool /p:..."},
		{"a name and a value after a colon", "/usr/bin/tool", []string{"tool", "me:hunter2"}, "tool me:..."},
		{"a short flag behind a zero-width character", "/usr/bin/tool", []string{"tool", "\u200b-phunter2"}, "tool -p..."},
		{"a short flag with a zero-width character in it", "/usr/bin/tool", []string{"tool", "-\u2060phunter2"}, "tool -p..."},
		{"a short flag behind a byte that isn't text", "/usr/bin/tool", []string{"tool", "\xff-phunter2"}, "tool -p..."},
		{"a short flag behind a filler that shows as blank", "/usr/bin/tool", []string{"tool", "\u3164-phunter2"}, "tool -p..."},
		{"an empty program word", "/usr/bin/tool", []string{"", "hunter2"}, "tool"},
		{"a bare argument is shown", "/usr/bin/tool", []string{"tool", "hunter2"}, "tool hunter2"},
		{"a credential", "/usr/bin/tool", []string{"tool", token}, "tool [redacted]"},
		{"a URL's credential", "/usr/bin/curl", []string{"curl", "https://me:hunter2@example.com/x"}, "curl https:..."},
		{"a long argument", "/usr/bin/tool", []string{"tool", long}, "tool " + strings.Repeat("a", maxCommandWord-3) + "..."},
		{"a long program name", "/usr/bin/" + long, []string{"x"}, strings.Repeat("a", maxCommandWord-3) + "..."},
		{"control characters", "/usr/bin/tool", []string{"tool", "a\x1b[31mb\nc"}, "tool ab ..."},
		{"an empty first argument", "/usr/bin/tool", []string{"tool", ""}, "tool"},
		{"a short flag with a non-breaking hyphen", "/usr/bin/tool", []string{"tool", "\u2011phunter2"}, "tool \u2011p..."},
		{"a short flag with an en dash", "/usr/bin/tool", []string{"tool", "\u2013phunter2"}, "tool \u2013p..."},
		{"a short flag with a minus sign", "/usr/bin/tool", []string{"tool", "\u2212phunter2"}, "tool \u2212p..."},
		{"a short flag with a full-width hyphen", "/usr/bin/tool", []string{"tool", "\uff0dphunter2"}, "tool \uff0dp..."},
		{"a long flag with Unicode dashes", "/usr/bin/tool", []string{"tool", "\u2011\u2011password=hunter2"}, "tool \u2011\u2011password=..."},
		{"a value after a comma", "/usr/bin/tool", []string{"tool", "--password,hunter2"}, "tool --password,..."},
		{"a short flag behind a braille blank", "/usr/bin/tool", []string{"tool", "\u2800-phunter2"}, "tool -p..."},
		{"a first word with a space when the program file can't be read", "", []string{"/usr/bin/tool --token /x/hunter2", "x"}, "tool ... x"},
		{"a process title when the program file can't be read", "", []string{"postgres: me secret [local] idle", "x"}, "postgres:... x"},
		{"a first word with a value after = when the program file can't be read", "", []string{"tool=hunter2"}, "tool=..."},
		{"a first word with a comma when the program file can't be read", "", []string{"tool,hunter2"}, "tool,..."},
		{"a first word behind a braille blank when the program file can't be read", "", []string{"\u2800-zsh"}, "zsh"},
		// A private-use character has no form outside the font that assigns
		// it one, and the null notehead is drawn as nothing in most fonts;
		// before a dash either reads as if the label opened with the dash.
		{"a short flag behind a private-use character", "/usr/bin/tool", []string{"tool", "\ue000-phunter2"}, "tool -p..."},
		{"a short flag behind a supplementary private-use character", "/usr/bin/tool", []string{"tool", "\U000f0000-phunter2"}, "tool -p..."},
		{"a private-use character inside an argument", "/usr/bin/tool", []string{"tool", "notes\ue000.txt"}, "tool notes.txt"},
		{"a short flag behind a null notehead", "/usr/bin/tool", []string{"tool", "\U0001d159-phunter2"}, "tool -p..."},
		{"a first word behind a private-use character when the program file can't be read", "", []string{"\ue000-zsh"}, "zsh"},
		{"a first word with a combining mark after its dash when the program file can't be read", "", []string{"-\u0301zsh"}, "zsh"},
		{"a short flag behind a combining acute accent", "/usr/bin/tool", []string{"tool", "\u0301-phunter2"}, "tool -p..."},
		{"a short flag behind a combining keycap", "/usr/bin/tool", []string{"tool", "\u20e3-phunter2"}, "tool -p..."},
		{"a short flag behind two combining marks", "/usr/bin/tool", []string{"tool", "\u0301\u20e3-phunter2"}, "tool -p..."},
		{"a combining mark inside an argument stays", "/usr/bin/tool", []string{"tool", "cafe\u0301.txt"}, "tool cafe\u0301.txt"},
		{"a value after a full-width colon", "/usr/bin/tool", []string{"tool", "--password\uff1ahunter2"}, "tool --password\uff1a..."},
		{"a value after a full-width equals sign", "/usr/bin/tool", []string{"tool", "--password\uff1dhunter2"}, "tool --password\uff1d..."},
		{"a value after a full-width comma", "/usr/bin/tool", []string{"tool", "--password\uff0chunter2"}, "tool --password\uff0c..."},
		{"a value after a semicolon", "/usr/bin/tool", []string{"tool", "--password;hunter2"}, "tool --password;..."},
		{"a first word with a full-width colon when the program file can't be read", "", []string{"tool\uff1ahunter2"}, "tool\uff1a..."},
		{"a first word with a semicolon when the program file can't be read", "", []string{"tool;hunter2"}, "tool;..."},
		// The scrub trims a leading space, control character or escape, which
		// can leave a combining mark at the start again.
		{"a short flag behind a space and a combining mark", "/usr/bin/tool", []string{"tool", " \u0301-phunter2"}, "tool -p..."},
		{"a short flag behind a control character and a combining mark", "/usr/bin/tool", []string{"tool", "\x01\u0301-phunter2"}, "tool -p..."},
		{"a short flag behind an escape sequence and a combining mark", "/usr/bin/tool", []string{"tool", "\x1b[0m\u0301-phunter2"}, "tool -p..."},
		{"a short flag behind a tab and a combining keycap", "/usr/bin/tool", []string{"tool", "\t\u20e3-phunter2"}, "tool -p..."},
		{"a short flag behind an ideographic space and a combining mark", "/usr/bin/tool", []string{"tool", "\u3000\u0301-phunter2"}, "tool -p..."},
		{"a short flag behind marks and spaces in turn", "/usr/bin/tool", []string{"tool", "\u0301 \u0301\t\u20e3-phunter2"}, "tool -p..."},
		{"a first word behind a control character and a combining mark when the program file can't be read", "", []string{"\x01\u0301-zsh"}, "zsh"},
		{"a short flag behind an unassigned code point", "/usr/bin/tool", []string{"tool", "\u0378-phunter2"}, "tool -p..."},
		{"a value after a full-width semicolon", "/usr/bin/tool", []string{"tool", "--password\uff1bhunter2"}, "tool --password\uff1b..."},
		{"a value after a small colon", "/usr/bin/tool", []string{"tool", "--password\ufe55hunter2"}, "tool --password\ufe55..."},
		{"a value after a small equals sign", "/usr/bin/tool", []string{"tool", "--password\ufe66hunter2"}, "tool --password\ufe66..."},
		{"a value after a small comma", "/usr/bin/tool", []string{"tool", "--password\ufe50hunter2"}, "tool --password\ufe50..."},
		{"a value after a small semicolon", "/usr/bin/tool", []string{"tool", "--password\ufe54hunter2"}, "tool --password\ufe54..."},
		{"a program file whose name holds a space", "/opt/My App/bin/My Helper", []string{"x"}, "My Helper"},
		{"nothing read", "", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := commandLabel(tc.exe, tc.argv); got != tc.want {
				t.Errorf("commandLabel(%q, %q) = %q, want %q", tc.exe, tc.argv, got, tc.want)
			}
		})
	}
}

// Only the program and the first two words come out of the buffer: the rest
// of the command line and the environment never do.
func TestParseProcArgs2CommandStopsBeforeTheRest(t *testing.T) {
	// The kernel pads the path's 14 bytes to 16.
	buf := procArgs2("/opt/bin/tool", []string{"tool", "run", "--secret", "hunter2"}, []string{"TOKEN=hunter3"}, 2)
	exe, argv, err := parseProcArgs2Command(buf)
	if err != nil {
		t.Fatal(err)
	}
	if exe != "/opt/bin/tool" || !reflect.DeepEqual(argv, []string{"tool", "run"}) {
		t.Errorf("exe %q, argv %q; want /opt/bin/tool and [tool run]", exe, argv)
	}

	exe, argv, err = parseProcArgs2Command(procArgs2("/opt/bin/tool", []string{"tool"}, []string{"TOKEN=hunter3"}, 1))
	if err != nil {
		t.Fatal(err)
	}
	if exe != "/opt/bin/tool" || !reflect.DeepEqual(argv, []string{"tool"}) {
		t.Errorf("one word: exe %q, argv %q; want the environment left out", exe, argv)
	}

	// An empty program word: what follows it is an argument or a variable,
	// and neither may be read as the program word or shown.
	for _, args := range [][]string{{""}, {"", "hunter2"}, {"", "hunter2", "run"}, {"", "", "hunter2"}} {
		exe, argv, err = parseProcArgs2Command(procArgs2("/opt/bin/tool", args, []string{"TOKEN=hunter3"}, 2))
		if err != nil {
			t.Fatal(err)
		}
		if got := commandLabel(exe, argv); got != "tool" {
			t.Errorf("arguments %q: label = %q, want the program alone", args, got)
		}
	}

	for name, bad := range map[string][]byte{"empty": nil, "short": {1, 0}, "no program path": {1, 0, 0, 0, 'a'}} {
		if _, _, err := parseProcArgs2Command(bad); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseCmdlineKeepsTheFirstTwoWords(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"tool\x00run\x00--secret\x00hunter2\x00", []string{"tool", "run"}},
		{"tool\x00", []string{"tool"}},
		{"tool", []string{"tool"}},
		{"\x00hunter2\x00", []string{"", "hunter2"}},
		{"", nil},
	} {
		if got := parseCmdline([]byte(tc.in)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parseCmdline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The label of real processes, as this operating system lays their arguments
// out: the first argument is shown, and left out when the program word is
// empty. The program's path has every length modulo 8, since macOS pads the
// path before the words.
func TestProcessCommandReadsARealProcess(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for i := 1; i <= 8; i++ {
		path := filepath.Join(dir, strings.Repeat("p", i))
		if err := os.Symlink(self, path); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			args  []string
			shown bool
		}{
			{[]string{"tool", "shown"}, true},
			{[]string{"", "shown"}, false},
		} {
			cmd := &exec.Cmd{Path: path, Args: tc.args, Env: []string{sleeperVar + "=1"}}
			startSleeper(t, cmd)
			got := ProcessCommand(cmd.Process.Pid)
			cmd.Process.Kill()
			cmd.Wait()
			if got == "" || strings.Contains(got, sleeperVar) || strings.HasSuffix(got, " shown") != tc.shown {
				t.Errorf("path of %d characters, words %q: label = %q, want the argument shown: %v", len(path), tc.args, got, tc.shown)
			}
		}
	}
}

// A process that can't be read gets no label rather than a partial one.
func TestProcessCommandIsEmptyWhenTheProcessCantBeRead(t *testing.T) {
	saved := readProcCommand
	t.Cleanup(func() { readProcCommand = saved })
	readProcCommand = func(int) (string, []string, error) {
		return "/opt/bin/tool", []string{"tool"}, errors.New("not permitted")
	}
	if got := ProcessCommand(4242); got != "" {
		t.Errorf("label = %q, want none", got)
	}
	readProcCommand = func(int) (string, []string, error) { return "/opt/bin/tool", []string{"tool", "run"}, nil }
	if got := ProcessCommand(4242); got != "tool run" {
		t.Errorf("label = %q, want %q", got, "tool run")
	}
}

// A terminal attached to a job is `claude attach <short>` and nothing else.
func TestAttachedToWantsTheThreeWords(t *testing.T) {
	const short = "a1b2c3d4"
	for name, tc := range map[string]struct {
		exe  string
		argv []string
		err  error
		want bool
	}{
		"attached":                      {"/opt/claude/versions/2.1.0", []string{"claude", "attach", short}, nil, true},
		"by its full path":              {"", []string{"/home/me/.local/bin/claude", "attach", short}, nil, true},
		"started under another name":    {"/usr/bin/claude", []string{"cc", "attach", short}, nil, true},
		"another job":                   {"/usr/bin/claude", []string{"claude", "attach", "ffffffff"}, nil, false},
		"a longer id":                   {"/usr/bin/claude", []string{"claude", "attach", short + "0"}, nil, false},
		"a flag before the id":          {"/usr/bin/claude", []string{"claude", "attach", "--x"}, nil, false},
		"the words as somebody's input": {"/usr/bin/claude", []string{"claude", "claude attach " + short}, nil, false},
		"another program":               {"/usr/bin/tail", []string{"tail", "attach", short}, nil, false},
		"cut short":                     {"/usr/bin/claude", []string{"claude", "attach"}, nil, false},
		"can't be read":                 {"/usr/bin/claude", []string{"claude", "attach", short}, errors.New("no"), false},
	} {
		t.Run(name, func(t *testing.T) {
			real := readProcWords
			t.Cleanup(func() { readProcWords = real })
			readProcWords = func(pid, n int) (string, []string, error) {
				if pid != 42 || n != 3 {
					t.Errorf("read %d words of process %d", n, pid)
				}
				return tc.exe, tc.argv, tc.err
			}
			if got := AttachedTo(42, short); got != tc.want {
				t.Errorf("AttachedTo = %v, want %v", got, tc.want)
			}
			if AttachedTo(42, "") {
				t.Error("attached to no job")
			}
		})
	}
}

func TestTheThirdWordOfACommandLine(t *testing.T) {
	want := []string{"claude", "attach", "a1b2c3d4"}
	if got := parseCmdlineWords([]byte("claude\x00attach\x00a1b2c3d4\x00more\x00"), 3); !reflect.DeepEqual(got, want) {
		t.Errorf("from /proc: %q", got)
	}
	buf := procArgs2("/usr/bin/claude", append([]string{}, append(want, "more")...), []string{"HOME=/x"}, 0)
	exe, got, err := parseProcArgs2Words(buf, 3)
	if err != nil || exe != "/usr/bin/claude" || !reflect.DeepEqual(got, want) {
		t.Errorf("from the sysctl: %q, %q, %v", exe, got, err)
	}
}
