package launchplan

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
)

// TestUserSettingsAttributesReadsTheFile: what each kind of settings file
// gives, a value, nothing, or a refusal with the reason that fits. The printed
// warning, and that it quotes no value, is TestInheritedAttributesWarningNamesItsCause
// in internal/cli.
func TestUserSettingsAttributesReadsTheFile(t *testing.T) {
	const key = "OTEL_RESOURCE_ATTRIBUTES"
	write := func(body string) func(t *testing.T, path string) {
		return func(t *testing.T, path string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// sized is a sound file of exactly size bytes.
	sized := func(size int) string {
		body := `{"env":{"` + key + `":"a=b"}}`
		return body + strings.Repeat(" ", size-len(body))
	}
	for _, tc := range []struct {
		name   string
		put    func(t *testing.T, path string)
		want   string
		reason string
	}{
		{name: "missing", put: func(*testing.T, string) {}},
		{name: "a value", put: write(`{"env":{"` + key + `":"a=b"}}`), want: "a=b"},
		{name: "a link to a file", put: func(t *testing.T, path string) {
			write(`{"env":{"`+key+`":"a=b"}}`)(t, path+".real")
			if err := os.Symlink(path+".real", path); err != nil {
				t.Fatal(err)
			}
		}, want: "a=b"},
		{name: "no env", put: write(`{"model":"x"}`)},
		{name: "a null env", put: write(`{"env":null}`)},
		{name: "at the limit", put: write(sized(MaxLineageFileBytes)), want: "a=b"},
		{name: "over the limit", put: write(sized(MaxLineageFileBytes + 1)), reason: InheritedTooLarge},
		{name: "a folder", put: func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}, reason: InheritedNotRegular},
		{name: "a FIFO", put: func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Skipf("mkfifo unavailable: %v", err)
			}
		}, reason: InheritedNotRegular},
		{name: "a socket", put: func(t *testing.T, path string) {
			l, err := net.Listen("unix", path)
			if err != nil {
				t.Skipf("no socket here: %v", err)
			}
			t.Cleanup(func() { l.Close() })
		}, reason: InheritedNotRegular},
		{name: "a device", put: func(t *testing.T, path string) {
			if err := os.Symlink(os.DevNull, path); err != nil {
				t.Fatal(err)
			}
		}, reason: InheritedNotRegular},
		{name: "no permission", put: func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads any file")
			}
			write(`{}`)(t, path)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		}, reason: InheritedUnreadable},
		{name: "invalid JSON", put: write(`{"env":{"` + key + `":"a=b",}}`), reason: InheritedInvalidJSON},
		{name: "a list at the top", put: write(`[]`), reason: InheritedInvalidJSON},
		{name: "env is a list", put: write(`{"env":["` + key + `=a=b"]}`), reason: InheritedEnvNotObject},
		{name: "env is text", put: write(`{"env":"` + key + `=a=b"}`), reason: InheritedEnvNotObject},
		{name: "the value is a number", put: write(`{"env":{"` + key + `":42}}`), reason: InheritedNotString},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A socket's path has to be short, so not t.TempDir.
			home, err := os.MkdirTemp("", "s")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(home) })
			tc.put(t, filepath.Join(home, "settings.json"))
			spec := agentplan.LaunchSpec{Lineage: agentplan.Lineage{
				SettingsHomeEnv: "AGENT_HOME", SettingsFile: "settings.json",
			}}
			got, err := UserSettingsAttributes(spec, "", func(string) string { return home })
			if tc.reason == "" {
				if got != tc.want || err != nil {
					t.Fatalf("got %q, %v; want %q", got, err, tc.want)
				}
				return
			}
			var refused InheritedAttributesError
			if !errors.As(err, &refused) || refused.Reason != tc.reason || got != "" {
				t.Fatalf("got %q, %v; want the reason %q", got, err, tc.reason)
			}
		})
	}
}

// TestReadRegularFileTellsItsRefusalsApart: by type, with the texts the
// callers that only print the error have.
func TestReadRegularFileTellsItsRefusalsApart(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadRegularFile(file, 5); err != nil || string(data) != "12345" {
		t.Errorf("at the limit: %q, %v", data, err)
	}
	_, err := ReadRegularFile(file, 4)
	if !errors.As(err, new(tooLargeError)) || err.Error() != file+" is larger than 4 bytes" {
		t.Errorf("over the limit: %v", err)
	}
	_, err = ReadRegularFile(dir, 5)
	if !errors.As(err, new(notRegularError)) || err.Error() != dir+" is not a regular file" {
		t.Errorf("a folder: %v", err)
	}
	if _, err = ReadRegularFile(filepath.Join(dir, "none"), 5); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// TestProgramAttributes: the caller's value is in no file, and the settings
// file's value wins over it as a whole.
func TestProgramAttributes(t *testing.T) {
	own := []string{"niwa.dispatch.id=d", "niwa.host.name=p"}
	const niwas = "niwa.dispatch.id=d,niwa.host.name=p"
	for _, tc := range []struct {
		name, settings, env string
		inEnv, inFiles      string
		dropped             bool
		refused             string // the source of the value that can't be carried
	}{
		{name: "neither has any", inEnv: niwas, inFiles: niwas},
		{name: "the caller has", env: "team=a", inEnv: "team=a," + niwas},
		{name: "the caller has only niwa's", env: "niwa.dispatch.id=old", inEnv: niwas, inFiles: niwas},
		{name: "the person has", settings: "team=a", inEnv: "team=a," + niwas, inFiles: "team=a," + niwas},
		{name: "both have the same", settings: "team=a", env: "team=a", inEnv: "team=a," + niwas, inFiles: "team=a," + niwas},
		{name: "both have", settings: "team=a", env: "team=b,host=h", inEnv: "team=a," + niwas, inFiles: "team=a," + niwas, dropped: true},
		{name: "the caller's can't be carried beside the person's", settings: "team=a", env: "no pair", inEnv: "team=a," + niwas, inFiles: "team=a," + niwas, dropped: true},
		{name: "the caller's can't be carried", env: "no pair", refused: "the dispatching environment"},
		{name: "the person's can't be carried", settings: "no pair", env: "team=b", refused: "the user settings file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inEnv, inFiles, dropped, err := ProgramAttributes(tc.settings, tc.env, own)
			var why InheritedAttributesError
			if errors.As(err, &why); why.Source != tc.refused || (err != nil) != (tc.refused != "") {
				t.Fatalf("the error is %v, want one about %q", err, tc.refused)
			}
			if inEnv != tc.inEnv || inFiles != tc.inFiles || dropped != tc.dropped {
				t.Errorf("got %q in the variables, %q in the files, dropped %v; want %q, %q, %v", inEnv, inFiles, dropped, tc.inEnv, tc.inFiles, tc.dropped)
			}
		})
	}
}

// The id of one session's start doesn't reach a session that one launches.
func TestShapeEnv_LeavesTheStartIDOut(t *testing.T) {
	env, _ := ShapeEnv([]string{"KEPT=1", config.StartIDEnv + "=another-start"}, EnvShape{})
	if !slices.Equal(env, []string{"KEPT=1"}) {
		t.Errorf("the environment is %q", env)
	}
}
