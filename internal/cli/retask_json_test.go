package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// The --json tests run the golden cases again with the flag: the document on
// standard output is new, and standard error and the exit code must be the
// flagless run's.

// retaskJSONDoc decodes a niwa.retask/v1 document.
type retaskJSONDoc struct {
	Schema       string         `json:"schema"`
	Session      clidoc.Session `json:"session"`
	StoppedFirst bool           `json:"stopped_first"`
	OpenAsk      bool           `json:"open_ask"`
}

// wantRetaskReason is the reason a case's refusal document carries: its
// state word, not-in-workspace for a working directory outside any workspace
// and usage for the prompt and argument-count errors.
func wantRetaskReason(c retaskGoldenCase) string {
	switch {
	case c.word != "":
		return c.word
	case c.outside:
		return clidoc.ReasonNotInWorkspace
	}
	return clidoc.ReasonUsage
}

func TestRetaskJSONDelivered(t *testing.T) {
	for _, c := range []struct {
		name    string
		mod     func(*retaskFixture, *retaskSetup)
		job     map[string]any
		stopped bool
		openAsk bool
	}{
		{"live idle worker", nil, nil, true, false},
		{"stopped worker", func(_ *retaskFixture, s *retaskSetup) { s.Session.Alive = false }, nil, false, false},
		{"worker niwa stop left", stoppedWorker, nil, false, false},
		// A question put in prose stays answerable by the follow-up, and the
		// document says one was open without carrying its text.
		{"stopped worker with needsAsk", stoppedWorker, withNeedsAsk, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, c.mod)
			if c.job != nil {
				rf.setJobFields(t, c.job)
			}
			stdout, stderr, code, err := runRetaskCommandLine(t, []string{"--" + retaskJSONFlag, resumeTestInstance, retaskTestPrompt})
			if err != nil || code != 0 {
				t.Fatalf("retask --json: exit %d, %v\nstderr:\n%s", code, err, stderr)
			}
			if stderr != "" {
				t.Errorf("standard error = %q, want nothing", stderr)
			}
			if !strings.HasPrefix(stdout, `{"schema":"`+clidoc.KindRetask+`",`) {
				t.Errorf("document doesn't start with its schema: %q", stdout)
			}
			if !strings.HasSuffix(stdout, "}\n") || strings.Count(stdout, "\n") != 1 {
				t.Errorf("want one document on one line ending in a newline, got %q", stdout)
			}
			for _, human := range []string{"Retasked session", "instance:", "claude attach"} {
				if strings.Contains(stdout, human) {
					t.Errorf("--json printed the human line %q: %q", human, stdout)
				}
			}

			var raw map[string]json.RawMessage
			if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
				t.Fatalf("decode: %v\n%s", err, stdout)
			}
			if keys := slices.Sorted(maps.Keys(raw)); !slices.Equal(keys, []string{"open_ask", "schema", "session", "stopped_first"}) {
				t.Errorf("document members %q, want open_ask, schema, session and stopped_first", keys)
			}
			if strings.Contains(stdout, askText) || strings.Contains(stderr, askText) {
				t.Errorf("the output carries the question's text:\n%s%s", stdout, stderr)
			}
			var doc retaskJSONDoc
			if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
				t.Fatalf("decode: %v\n%s", err, stdout)
			}
			want := clidoc.Session{
				DispatchID:    resumeTestDispatchID,
				SessionID:     resumeTestSessionID,
				ShortID:       retaskTestShort,
				SessionName:   resumeTestName,
				InstanceName:  resumeTestInstance,
				InstancePath:  rf.instancePath(),
				WorkspaceRoot: rf.root,
				Agent:         string(agent.AgentClaude),
			}
			if doc.Session != want {
				t.Errorf("session = %+v, want %+v", doc.Session, want)
			}
			if doc.StoppedFirst != c.stopped {
				t.Errorf("stopped_first = %v, want %v", doc.StoppedFirst, c.stopped)
			}
			if doc.OpenAsk != c.openAsk {
				t.Errorf("open_ask = %v, want %v", doc.OpenAsk, c.openAsk)
			}
		})
	}
}

func TestRetaskJSONRefusals(t *testing.T) {
	for _, c := range retaskGoldenCases() {
		if c.delivered() {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			// Each run gets its own fixture; the flagless one is torn down
			// before the --json one starts.
			var flagless string
			t.Run("flagless", func(t *testing.T) {
				_, flagless = runRetaskGoldenCase(t, c)
			})
			t.Run("json", func(t *testing.T) {
				rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
					if c.mod != nil {
						c.mod(t, rf, s)
					}
				})
				if c.before != nil {
					c.before(t, rf)
				}
				if c.outside {
					chdir(t, canonicalTempDir(t))
				}
				args := c.commandLine()
				stdout, stderr, code, err := runRetaskCommandLine(t, append([]string{"--" + retaskJSONFlag}, args...))
				if err == nil || code != 1 {
					t.Fatalf("retask --json: exit %d, %v; want a refusal exiting 1", code, err)
				}
				// Standard error and the exit code are the flagless run's.
				if got := rf.normalizeGolden(retaskGoldenText(code, "", stderr)); got != flagless {
					t.Errorf("--json printed and exited:\n%s\nwithout the flag:\n%s", got, flagless)
				}

				doc := decodeRefusal(t, []byte(stdout))
				if doc.Command != verbRetask {
					t.Errorf("command = %q, want %q", doc.Command, verbRetask)
				}
				if want := map[string]string{"target": args[0]}; !maps.Equal(doc.Request, want) {
					t.Errorf("request = %q, want %q", doc.Request, want)
				}
				if want := wantRetaskReason(c); doc.Reason != want {
					t.Errorf("reason = %q, want %q", doc.Reason, want)
				}
				if doc.Detail == "" {
					t.Error("the refusal document carries no detail")
				}
			})
		})
	}
}

// TestRetaskJSONRefusalsCoverEveryWord checks the refusal table reaches each
// state word as its reason, so a word reported as failed can't pass unseen.
func TestRetaskJSONRefusalsCoverEveryWord(t *testing.T) {
	reasons := map[string]bool{}
	for _, c := range retaskGoldenCases() {
		if !c.delivered() {
			reasons[wantRetaskReason(c)] = true
		}
	}
	for _, w := range retaskStateWords {
		if !reasons[w] {
			t.Errorf("no --json refusal case expects reason %s", w)
		}
		if clidoc.ReasonWord(w) != w {
			t.Errorf("state word %s isn't in the closed set of reasons", w)
		}
	}
	for _, w := range []string{clidoc.ReasonUsage, clidoc.ReasonNotInWorkspace} {
		if !reasons[w] {
			t.Errorf("no --json refusal case expects reason %s", w)
		}
	}
}

// TestRetaskJSONReturnsTheSameError checks --json changes nothing about the
// error retask returns, which is what cli.Execute prints and exits on.
func TestRetaskJSONReturnsTheSameError(t *testing.T) {
	t.Run("emitter", func(t *testing.T) {
		in := workerRefuse(verbRetask, "t", retaskBusy, "the worker is mid-turn")
		var inRefusal *workerRefusal
		if !errors.As(in, &inRefusal) {
			t.Fatalf("workerRefuse returned %T, want a *workerRefusal", in)
		}
		var out bytes.Buffer
		got := emitRefusalIfJSON(true, &out, verbRetask, map[string]string{"target": "t"}, in)
		var gotRefusal *workerRefusal
		if got != in || !errors.As(got, &gotRefusal) || gotRefusal != inRefusal {
			t.Fatalf("returned %v, want the same *workerRefusal", got)
		}
		if doc := decodeRefusal(t, out.Bytes()); doc.Reason != retaskBusy {
			t.Errorf("reason = %q, want %q", doc.Reason, retaskBusy)
		}
	})

	run := func(t *testing.T, jsonOut bool, prompt string) error {
		t.Helper()
		cmd := &cobra.Command{}
		cmd.Flags().Bool(retaskJSONFlag, jsonOut, "")
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetContext(context.Background())
		return runRetask(cmd, []string{resumeTestInstance, prompt})
	}
	t.Run("state word", func(t *testing.T) {
		newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
			s.Session.Status, s.Session.State, s.Session.Tempo = "busy", "working", "active"
		})
		err := run(t, true, retaskTestPrompt)
		var wr *workerRefusal
		if !errors.As(err, &wr) || wr.State != retaskBusy {
			t.Fatalf("retask --json returned %v, want the busy *workerRefusal", err)
		}
	})
	t.Run("prompt", func(t *testing.T) {
		newRetaskFixture(t, nil)
		plain, withJSON := run(t, false, "   "), run(t, true, "   ")
		if plain == nil || withJSON == nil || plain.Error() != withJSON.Error() {
			t.Fatalf("prompt refusal %v with --json, %v without", withJSON, plain)
		}
		var ue *commandLineError
		if errors.As(withJSON, &ue) {
			t.Error("--json returned the usage wrapper; it must return the prompt refusal itself")
		}
		if _, code := executeOutcome(withJSON); code != 1 {
			t.Errorf("prompt refusal exits %d under --json, want 1", code)
		}
	})
}

// TestRetaskAndResumeFlagErrors checks a flag cobra can't parse leaves
// retask's and resume's error, standard error and exit code 1 as they are
// without --json. A --json parsed before the failing flag also prints a usage
// refusal document; one after it was never read, so nothing reaches standard
// output.
func TestRetaskAndResumeFlagErrors(t *testing.T) {
	for _, c := range []struct {
		verb     string
		jsonFlag string
		fe       func(*cobra.Command, error) error
		run      func(*testing.T, []string) (string, string, int, error)
		operands []string
	}{
		{verbRetask, retaskJSONFlag, retaskCmd.FlagErrorFunc(), runRetaskCommandLine, []string{resumeTestInstance, retaskTestPrompt}},
		{verbResume, resumeJSONFlag, resumeCmd.FlagErrorFunc(), runResumeCommandLine, []string{resumeTestInstance}},
	} {
		t.Run(c.verb, func(t *testing.T) {
			t.Run("same error", func(t *testing.T) {
				for _, jsonOut := range []bool{false, true} {
					cmd := &cobra.Command{}
					cmd.Flags().Bool(c.jsonFlag, jsonOut, "")
					var out bytes.Buffer
					cmd.SetOut(&out)
					in := errors.New("unknown flag: --bogus")
					if got := c.fe(cmd, in); got != in {
						t.Errorf("--json %v: the flag error func returned %v (%T), want cobra's error itself", jsonOut, got, got)
					}
					if !jsonOut {
						if out.Len() != 0 {
							t.Errorf("without --json the flag error func printed %q", out.String())
						}
						continue
					}
					if doc := decodeRefusal(t, out.Bytes()); doc.Command != c.verb || doc.Reason != clidoc.ReasonUsage {
						t.Errorf("refusal document = %+v, want command %s and reason usage", doc, c.verb)
					}
				}
			})

			t.Run("command line", func(t *testing.T) {
				plain := append([]string{"--bogus"}, c.operands...)
				plainOut, plainErr, plainCode, plainRunErr := c.run(t, plain)
				if plainRunErr == nil || plainCode != 1 || plainOut != "" {
					t.Fatalf("without --json: exit %d, %v, stdout %q; want exit 1 and nothing on standard output", plainCode, plainRunErr, plainOut)
				}
				for _, tc := range []struct {
					name    string
					args    []string
					wantDoc bool
				}{
					{"--json before the unknown flag", append([]string{"--" + c.jsonFlag, "--bogus"}, c.operands...), true},
					{"--json after the unknown flag", append([]string{"--bogus", "--" + c.jsonFlag}, c.operands...), false},
				} {
					t.Run(tc.name, func(t *testing.T) {
						stdout, stderr, code, err := c.run(t, tc.args)
						if err == nil || err.Error() != plainRunErr.Error() {
							t.Errorf("error %v, want the flagless %v", err, plainRunErr)
						}
						if code != plainCode || stderr != plainErr {
							t.Errorf("exit %d, stderr %q; without --json exit %d, stderr %q", code, stderr, plainCode, plainErr)
						}
						if !tc.wantDoc {
							if stdout != "" {
								t.Errorf("standard output = %q, want nothing", stdout)
							}
							return
						}
						if doc := decodeRefusal(t, []byte(stdout)); doc.Command != c.verb || doc.Reason != clidoc.ReasonUsage {
							t.Errorf("refusal document = %+v, want command %s and reason usage", doc, c.verb)
						}
					})
				}
			})
		})
	}
}

func TestCommandLineErrorReason(t *testing.T) {
	inner := resumeRefusal(verbRetask, "t", "the prompt must not be empty")
	err := &commandLineError{err: inner}
	if err.Error() != inner.Error() {
		t.Errorf("text %q, want the held error's %q", err.Error(), inner.Error())
	}
	if errors.Unwrap(err) != nil {
		t.Error("commandLineError unwraps; the document would read the held refusal's empty state")
	}
	var out bytes.Buffer
	_ = emitRefusalIfJSON(true, &out, verbRetask, map[string]string{"target": "t"}, err)
	if doc := decodeRefusal(t, out.Bytes()); doc.Reason != clidoc.ReasonUsage {
		t.Errorf("reason = %q, want %q", doc.Reason, clidoc.ReasonUsage)
	}
}

func TestRetaskJSONFlagRegistered(t *testing.T) {
	f := retaskCmd.Flags().Lookup(retaskJSONFlag)
	if f == nil {
		t.Fatalf("retask has no --%s flag", retaskJSONFlag)
	}
	if f.Value.Type() != "bool" || f.DefValue != "false" {
		t.Errorf("--%s is a %s defaulting to %q, want a boolean that defaults to off", retaskJSONFlag, f.Value.Type(), f.DefValue)
	}
	if f.Hidden {
		t.Errorf("--%s is hidden; retask --help must list it", retaskJSONFlag)
	}
	if !strings.Contains(retaskCmd.Flags().FlagUsages(), "--"+retaskJSONFlag) {
		t.Errorf("retask's flag usage doesn't list --%s", retaskJSONFlag)
	}
}
