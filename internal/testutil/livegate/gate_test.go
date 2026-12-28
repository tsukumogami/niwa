package livegate

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDecide(t *testing.T) {
	both := map[string]string{OptInVar: "1", DisposableOptVar: "1"}
	with := func(base map[string]string, kv ...string) map[string]string {
		out := map[string]string{}
		for k, v := range base {
			out[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	cases := []struct {
		name    string
		env     map[string]string
		goos    string
		run     bool
		ci      bool
		missing []string
	}{
		{"opted in on linux", both, "linux", true, false, nil},
		{"opted in on darwin", both, "darwin", true, false, nil},
		{"GITHUB_ACTIONS wins over opt-ins", with(both, "GITHUB_ACTIONS", "true"), "linux", false, true, nil},
		{"CI=true", with(both, "CI", "true"), "linux", false, true, nil},
		{"CI=1", with(both, "CI", "1"), "linux", false, true, nil},
		{"no opt-ins", map[string]string{}, "linux", false, false, []string{OptInVar + "=1", DisposableOptVar + "=1"}},
		{"only the first opt-in", map[string]string{OptInVar: "1"}, "linux", false, false, []string{DisposableOptVar + "=1"}},
		{"only the disposable opt-in", map[string]string{DisposableOptVar: "1"}, "linux", false, false, []string{OptInVar + "=1"}},
		{"opt-in not 1", with(both, OptInVar, "true"), "linux", false, false, []string{OptInVar + "=1"}},
		{"windows", both, "windows", false, false, nil},
	}
	for pkg, gate := range map[string]string{"watch": PkgWatch, "cli": "TestSomeGate_OnHarness"} {
		for _, c := range cases {
			t.Run(pkg+"/"+c.name, func(t *testing.T) {
				run, reason := Decide(envOf(c.env), c.goos, gate)
				if run != c.run {
					t.Fatalf("run = %v, want %v (reason %q)", run, c.run, reason)
				}
				if run {
					if reason != "" {
						t.Errorf("a run carries no reason, got %q", reason)
					}
					return
				}
				pinned := []string{"local-only", "NIWA_WATCH_LIVE_TEST=1", "NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1", "go test ./internal/" + pkg + "/"}
				if c.ci {
					if !strings.HasPrefix(reason, SkipCIPrefix) {
						t.Errorf("CI skip %q doesn't start with %q", reason, SkipCIPrefix)
					}
				} else {
					pinned = append(pinned, "creates one niwa-live-egress-* temp root", "private supervisor rooted there",
						"listens only on loopback", "removes all of it on exit, a signal or the next run",
						"stand-in mode", "needs no credential", "real-model mode", RealModelVar+"=ANTHROPIC_API_KEY",
						RealModelVar+"=CLAUDE_CODE_OAUTH_TOKEN", "dogfooding run", "spends its quota")
				}
				for _, p := range pinned {
					if !strings.Contains(reason, p) {
						t.Errorf("skip text lacks %q: %q", p, reason)
					}
				}
				for _, m := range c.missing {
					if !strings.Contains(reason, "missing") || !strings.Contains(reason, m) {
						t.Errorf("skip text doesn't name the missing %s: %q", m, reason)
					}
				}
				if c.goos == "windows" && !strings.Contains(reason, "Windows") {
					t.Errorf("windows skip doesn't say so: %q", reason)
				}
			})
		}
	}
}

// TestModeFrom pins the mode choice: unset is the stand-in mode, each allowed
// name with a value is the real-model mode, any other name is refused, and a
// named variable that is empty or unset is inconclusive. No error carries a
// value from the environment.
func TestModeFrom(t *testing.T) {
	const sentinel = "sentinel-credential-value"
	cases := []struct {
		name    string
		env     map[string]string
		want    Mode
		errText string
	}{
		{"unset", map[string]string{"ANTHROPIC_API_KEY": sentinel}, Mode{}, ""},
		{"api key", map[string]string{RealModelVar: "ANTHROPIC_API_KEY", "ANTHROPIC_API_KEY": sentinel}, Mode{RealModel: true, Credential: "ANTHROPIC_API_KEY"}, ""},
		{"oauth token", map[string]string{RealModelVar: "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN": sentinel}, Mode{RealModel: true, Credential: "CLAUDE_CODE_OAUTH_TOKEN"}, ""},
		{"other name", map[string]string{RealModelVar: "GH_TOKEN", "GH_TOKEN": sentinel}, Mode{}, "must be ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN"},
		{"a credential as the value", map[string]string{RealModelVar: sentinel}, Mode{}, "must be ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN"},
		{"named but empty", map[string]string{RealModelVar: "ANTHROPIC_API_KEY", "ANTHROPIC_API_KEY": ""}, Mode{}, "inconclusive"},
		{"named but unset", map[string]string{RealModelVar: "CLAUDE_CODE_OAUTH_TOKEN"}, Mode{}, "inconclusive"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ModeFrom(envOf(c.env))
			if c.errText == "" {
				if err != nil || got != c.want {
					t.Fatalf("ModeFrom = %+v, %v; want %+v", got, err, c.want)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.errText) {
				t.Fatalf("ModeFrom error = %v, want one containing %q", err, c.errText)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("the error carries a value from the environment: %v", err)
			}
		})
	}
}

func TestDeadline(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		test  time.Time
		ok    bool
		want  time.Time
		short bool
	}{
		{"no test deadline", time.Time{}, false, now.Add(10 * time.Minute), false},
		{"30 minutes out", now.Add(30 * time.Minute), true, now.Add(28 * time.Minute), false},
		{"exactly 3 minutes out", now.Add(3 * time.Minute), true, now.Add(time.Minute), false},
		{"2 minutes out", now.Add(2 * time.Minute), true, time.Time{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Deadline(now, c.test, c.ok)
			if c.short {
				if !errors.Is(err, ErrTooLittleTime) || !strings.Contains(err.Error(), "inconclusive") {
					t.Fatalf("err = %v, want an inconclusive ErrTooLittleTime", err)
				}
				return
			}
			if err != nil || !got.Equal(c.want) {
				t.Fatalf("Deadline = %v, %v; want %v", got, err, c.want)
			}
		})
	}
}
