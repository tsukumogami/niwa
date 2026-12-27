package niwa_test

import (
	"bytes"
	"context"
	"encoding"
	"encoding/gob"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
)

// children is the programs the call starts on a fixture, each a script that
// writes down its start, prints planted text, and fails when it's told to.
type children struct {
	w *launchFixture

	mu sync.Mutex
	// apart is every command made since it was last cleared, by childKey, and
	// whether each was told to keep its output apart.
	apart map[string]bool
}

const (
	plantedOut   = "planted-on-output"
	plantedError = "planted-on-error"
)

// childKey names a command by its program and the arguments that are no path,
// setting or random name, so two runs give one command one name.
func childKey(argv []string) string {
	key := filepath.Base(argv[0])
	for _, a := range argv[1:] {
		if a != "-c" && !strings.ContainsAny(a, "/=+:\n") {
			key += " " + a
		}
	}
	return key
}

// childScript is the start of each stand-in: it finds its key as childKey does.
func (w *launchFixture) childScript(name string) string {
	return `#!/bin/sh
key=` + name + `
for a; do case "$a" in -c|*/*|*=*|*+*|*:*|*'
'*) ;; *) key="$key $a" ;; esac; done
printf '%s %s\n' "$PPID" "$key" >> ` + w.base + `/started
# The removal rule keeps what git had a remark on.
case "$key" in "git --no-pager"*) ;; *) echo ` + plantedError + ` >&2 ;; esac
fail=
[ -e ` + w.base + `/fail ] && read -r fail < ` + w.base + `/fail
if [ "$fail" = "$key" ]; then : > ` + w.base + `/failed; echo ` + plantedOut + `; echo ` + plantedError + ` >&2; exit 7; fi
`
}

// watchChildren puts the stand-ins in place and watches what the calls of this
// process start until the test ends.
func watchChildren(t *testing.T, w *launchFixture) *children {
	t.Helper()
	c := &children{w: w, apart: map[string]bool{}}
	must(t, os.MkdirAll(filepath.Join(w.base, "real"), 0o755))
	for _, name := range []string{"claude", "gh", "lsof"} {
		must(t, os.Rename(filepath.Join(w.bin, name), filepath.Join(w.base, "real", name)))
		w.write(t, "bin/"+name, w.childScript(name)+"exec "+w.base+"/real/"+name+` "$@"`+"\n", 0o755)
	}
	// git asks no other machine. The one answer it gives for one is the tags of
	// a marketplace.
	w.write(t, "bin/git", w.childScript("git")+`case "$*" in
*ls-remote*https://*) printf '1111111111111111111111111111111111111111\trefs/tags/v1.2.3\n'; exit 0 ;;
*https://*) exit 9 ;;
esac
exec /usr/bin/git "$@"
`, 0o755)
	w.write(t, "bin/infisical", w.childScript("infisical")+`printf '[{"key":"STORED","value":"planted-secret"}]\n'`+"\n", 0o755)
	t.Cleanup(childproc.Watch(func(ctx context.Context, argv []string) {
		key := childKey(argv)
		c.mu.Lock()
		defer c.mu.Unlock()
		apart, seen := c.apart[key]
		c.apart[key] = childoutput.IsApart(ctx) && (apart || !seen)
	}))
	return c
}

// started is the children this process itself started, by childKey.
func (c *children) started(t *testing.T) []string {
	t.Helper()
	var keys []string
	for line := range strings.Lines(string(contents(t, filepath.Join(c.w.base, "started")))) {
		parent, key, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if parent == strconv.Itoa(os.Getpid()) && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// forgetMirrors removes the copies of repositories niwa keeps, so that the next
// create fetches them as the first one did.
func forgetMirrors(t *testing.T, w *launchFixture) {
	t.Helper()
	must(t, filepath.WalkDir(w.home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == "mirrors" {
			must(t, os.RemoveAll(path))
			return fs.SkipDir
		}
		return err
	}))
}

// Every child the call starts, in the create and in the undo, is told to keep
// what it prints apart. Each fails in turn, having printed planted text, and
// then the call leaves nothing behind or names what it left, and shows neither
// that text, the task nor a variable's value anywhere but in StepError.Output.
func TestPrepareInstanceKeepsItsChildrensOutputApart(t *testing.T) {
	buildNiwa(t) // before a PATH without go
	fileRemotes(t)
	var logged bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(logger) })

	tried, inOutput := map[string]bool{}, 0
	for _, c := range []struct {
		name string
		kind recordedKind
		made bool
	}{
		{"an instance that is made", recordedKind{name: "skips"}, true},
		// The person's own configuration is left alone, so the plugins are
		// looked for in the instance, and one isn't there.
		{"an instance that is taken back", recordedKind{name: "asks", asks: true}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, opts := prepareKind(t, c.kind)
			opts.Request.Task = "planted-task"
			must(t, os.Setenv("THEIRS", "planted-variable"))
			opts.Env = os.Environ()
			kids := watchChildren(t, w)
			w.app(t, map[string]string{
				// niwa writes a file of this name, and asks git whether the
				// repository tracks one.
				"README.md": "app\n", "AGENTS.override.md": "the repository's own\n",
				"scripts/setup/01-ready.sh": w.childScript("01-ready.sh"),
			})
			text := strings.Replace(w.workspace(), "[claude.settings]", "[[claude.marketplaces]]\nsource = \"example/away\"\n\n[claude.settings]", 1) +
				"\n[vault.provider]\nkind = \"infisical\"\nproject = \"a-project\"\n\n[env.secrets]\nSTORED = \"vault://STORED\"\n"
			if !c.made {
				text = strings.Replace(text, `"demo@market"`, `"demo@market", "missing@market"`, 1)
			}
			if c.made {
				w.write(t, "work/.niwa/workspace.toml", text, 0o644)
				w.cloned(t)
			} else {
				w.refreshed(t, text)
			}
			// A create replaces the configuration.
			layout := filepath.Join(w.base, "layout")
			must(t, os.CopyFS(layout, os.DirFS(filepath.Join(w.root, ".niwa"))))

			call := func(t *testing.T, fail string) {
				forgetMirrors(t, w)
				must(t, os.RemoveAll(filepath.Join(w.root, ".niwa")))
				must(t, os.CopyFS(filepath.Join(w.root, ".niwa"), os.DirFS(layout)))
				for _, name := range []string{"started", "failed"} {
					must(t, os.RemoveAll(filepath.Join(w.base, name)))
				}
				w.write(t, "fail", fail+"\n", 0o600)
				logged.Reset()
				kids.mu.Lock()
				clear(kids.apart)
				kids.mu.Unlock()
				var inst *niwa.PreparedInstance
				var err error
				silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
				if inst != nil {
					leavesOut(t, inst, "planted")
				}
				if err != nil {
					reasonOf(t, err)
					eachError(err, func(e error) { leavesOut(t, e, "planted") })
					for _, path := range append(w.instances(t), w.links(t)...) {
						if !strings.Contains(err.Error(), filepath.Base(path)) {
							t.Errorf("the call left %s, and its error doesn't name it: %v", path, err)
						}
					}
				}
				var step *niwa.StepError
				if errors.As(err, &step) && strings.Contains(step.Output(), plantedOut) {
					inOutput++
				}
				if inst != nil {
					for _, f := range inst.StepFailures {
						if strings.Contains(f.Output(), plantedOut) {
							inOutput++
						}
					}
				}
				if strings.Contains(logged.String(), "planted") {
					t.Errorf("the log shows planted text:\n%s", logged.String())
				}
				for path, f := range w.files(t) {
					if strings.HasPrefix(path, "work/") && (bytes.Contains(f.data, []byte("planted-task")) || bytes.Contains(f.data, []byte("planted-variable"))) {
						t.Errorf("%s holds the task or a variable's value", path)
					}
				}
				if fail == "" && ((err == nil) != c.made || !c.made && !strings.Contains(err.Error(), `"missing"`) || len(w.instances(t)) > 0 != c.made) {
					t.Errorf("with no child failing, the call gave %v and left %q", err, w.instances(t))
				}
				w.clear(t)
			}
			call(t, "")
			started := kids.started(t)
			for _, key := range started {
				if apart, made := kids.apart[key]; !made || !apart {
					t.Errorf("%s was started through childproc: %v, and told to keep its output apart: %v", key, made, apart)
				}
			}
			for key := range kids.apart {
				if !slices.Contains(started, key) {
					t.Errorf("%s was made, and none of the stand-ins says it was started", key)
				}
			}
			for _, key := range started {
				if tried[key] {
					continue
				}
				tried[key] = true
				t.Run(key, func(t *testing.T) {
					call(t, key)
					if !isThere(filepath.Join(w.base, "failed")) {
						t.Error("the child that was to fail didn't")
					}
				})
			}
		})
	}
	wants := []string{"gh auth", "git clone", "git ls-remote", "git -C remote get-url", "git -C ls-files", "claude --version", "claude plugin", "01-ready.sh", "git --no-pager status", "infisical export"}
	if runtime.GOOS == "darwin" {
		// Elsewhere niwa reads /proc.
		wants = append(wants, "lsof")
	}
	for _, some := range wants {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(tried)), func(k string) bool { return strings.HasPrefix(k, some) }) {
			t.Errorf("no child was %s among %q", some, slices.Sorted(maps.Keys(tried)))
		}
	}
	if inOutput == 0 {
		t.Error("no StepError's output held what its child printed, so its absence elsewhere proves nothing")
	}
}

// Where git can't say which file holds a repository's ignore patterns, and
// nothing niwa writes there can hold a value, the instance is made with a
// warning that has none of git's words.
func TestPrepareInstanceWarnsOfAnIgnoreEntryWithoutGitsWords(t *testing.T) {
	w, opts := prepareHere(t)
	// The servers and variables that follow can hold a value, and with one of
	// them the call fails instead.
	plain, _, _ := strings.Cut(w.workspace(), "[mcp.servers.first]")
	w.write(t, "work/.niwa/workspace.toml", plain, 0o644)
	w.write(t, "bin/git", `#!/bin/sh
case "$*" in *--git-common-dir*) echo planted-output; echo planted-output >&2; exit 7 ;; esac
exec /usr/bin/git "$@"
`, 0o755)
	var inst *niwa.PreparedInstance
	var err error
	silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
	must(t, err)
	if !slices.ContainsFunc(inst.Warnings, func(w string) bool { return strings.Contains(w, "git can't be told to ignore niwa's files") }) {
		t.Errorf("no warning says that git shows niwa's files: %q", inst.Warnings)
	}
	leavesOut(t, inst, "planted")
}

// eachError calls f with err and every error it wraps.
func eachError(err error, f func(error)) {
	if err == nil {
		return
	}
	f(err)
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		eachError(u.Unwrap(), f)
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			eachError(e, f)
		}
	}
}

// leavesOut fails when v shows a planted text in a form a program might print,
// encode or log it in: on its own, by pointer, in another struct, a slice or a
// map. A form that refuses v shows nothing.
func leavesOut(t *testing.T, v any, planted ...string) {
	t.Helper()
	held := map[string]any{"itself": v, "in a slice": []any{v}, "in a map": map[string]any{"k": v}, "in a struct": struct{ V any }{v}, "in a pointed struct": &struct{ V any }{v}}
	if r := reflect.ValueOf(v); r.Kind() == reflect.Pointer && !r.IsNil() {
		held["what it points to"] = r.Elem().Interface()
	} else if r.IsValid() && r.Kind() != reflect.Pointer {
		p := reflect.New(r.Type())
		p.Elem().Set(r)
		held["by pointer"] = p.Interface()
	}
	for how, h := range held {
		shown := map[string]string{"an error": fmt.Errorf("%v", h).Error()}
		for _, format := range []string{"%v", "%+v", "%#v", "%s", "%+s", "%q", "%+q", "%#q", "%x", "% x", "%X", "%d", "%20v", "%.300v", "%T"} {
			shown[format] = fmt.Sprintf(format, h)
		}
		if data, err := json.Marshal(h); err != nil {
			t.Errorf("%T %s can't be encoded as JSON: %v", v, how, err)
		} else {
			shown["JSON"] = string(data)
		}
		var asXML, asGob, logged bytes.Buffer
		_ = xml.NewEncoder(&asXML).Encode(h)
		_ = gob.NewEncoder(&asGob).Encode(h)
		shown["XML"], shown["gob"] = asXML.String(), asGob.String()
		if m, ok := h.(encoding.TextMarshaler); ok {
			text, err := m.MarshalText()
			must(t, err)
			shown["text"] = string(text)
		}
		for _, handler := range []slog.Handler{slog.NewTextHandler(&logged, nil), slog.NewJSONHandler(&logged, nil)} {
			slog.New(handler).With("with", h).Info("it", "value", h, slog.Group("group", "value", h))
		}
		shown["a log"] = logged.String()
		for form, text := range shown {
			for _, p := range planted {
				// Some verbs write a text's bytes another way.
				for _, as := range []string{p, fmt.Sprintf("%x", p), fmt.Sprintf("% x", p), fmt.Sprintf("%X", p), strings.Trim(fmt.Sprint([]byte(p)), "[]")} {
					if strings.Contains(text, as) {
						t.Errorf("%T %s shows %q as %s:\n%s", v, how, p, form, text)
					}
				}
			}
		}
	}
}

// Nothing the call takes or gives shows the task, a variable's value or what a
// child printed, in any form.
func TestPrepareInstanceTypesShowNothingPlanted(t *testing.T) {
	w, opts := prepareHere(t)
	w.setup(t, "echo planted-output; echo planted-output >&2; exit 7\n")
	must(t, os.Setenv("THEIRS", "planted-variable"))
	opts.Env, opts.Request.Task = os.Environ(), "planted-task\nmore"
	var inst *niwa.PreparedInstance
	var err error
	silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
	must(t, err)
	if len(inst.StepFailures) != 1 {
		t.Fatalf("the call had the failures %v, want the setup script's", inst.StepFailures)
	}
	f := inst.StepFailures[0]
	if f.ExitStatus != 7 || !strings.Contains(f.Step+f.Program, "01-ready.sh") || strings.Count(f.Output(), "planted-output") != 2 {
		t.Errorf("the failure is %+v with the output %q", f, f.Output())
	}
	if !slices.ContainsFunc(inst.Warnings, func(w string) bool { return strings.Contains(w, "01-ready.sh") }) {
		t.Errorf("no warning names the script: %q", inst.Warnings)
	}
	refusal := &niwa.Error{Reason: "failed", Err: f}
	for _, v := range []any{opts, opts.Request, opts.Request.Authority, inst, f, refusal, &niwa.VariableError{Name: "THEIRS"}, &niwa.PermissionModeError{}, &niwa.LowDiskError{}} {
		leavesOut(t, v, "planted")
		if text := fmt.Sprint(v); text == "" && reflect.TypeOf(v) != reflect.TypeFor[*niwa.PermissionModeError]() {
			t.Errorf("%T shows nothing at all", v)
		}
	}
}
