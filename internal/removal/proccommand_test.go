package removal

import (
	"errors"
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
		{"a credential", "/usr/bin/tool", []string{"tool", token}, "tool [redacted]"},
		{"a URL's credential", "/usr/bin/curl", []string{"curl", "https://me:hunter2@example.com/x"}, "curl https://example.com/x"},
		{"a long argument", "/usr/bin/tool", []string{"tool", long}, "tool " + strings.Repeat("a", maxCommandWord-3) + "..."},
		{"a long program name", "/usr/bin/" + long, []string{"x"}, strings.Repeat("a", maxCommandWord-3) + "..."},
		{"control characters", "/usr/bin/tool", []string{"tool", "a\x1b[31mb\nc"}, "tool ab c"},
		{"an empty first argument", "/usr/bin/tool", []string{"tool", ""}, "tool"},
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
	buf := procArgs2("/opt/bin/tool", []string{"tool", "run", "--secret", "hunter2"}, []string{"TOKEN=hunter3"}, 5)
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
		{"", nil},
	} {
		if got := parseCmdline([]byte(tc.in)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parseCmdline(%q) = %q, want %q", tc.in, got, tc.want)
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
