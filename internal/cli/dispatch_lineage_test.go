package cli

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/provision"
)

// TestLineageAttributeNamesArePinned pins the names and their order. Other
// tools read these attributes by name, so a rename here breaks every reader
// without a compile error anywhere; this is the one place that notices.
func TestLineageAttributeNamesArePinned(t *testing.T) {
	want := []string{
		"niwa.dispatch.id",
		"niwa.dispatch.slug",
		"niwa.parent.session.id",
		"niwa.requested.skill",
		"niwa.brief.id",
		"niwa.workspace",
		"niwa.authority.level",
		"niwa.authority.grant",
		"niwa.dispatch.purpose",
		"niwa.host.name",
	}
	if !slices.Equal(launchplan.AttributeNames, want) {
		t.Fatalf("lineage attribute names = %v, want exactly %v", launchplan.AttributeNames, want)
	}
}

func TestLineageEntriesOrderAndOmission(t *testing.T) {
	var warn bytes.Buffer
	got := launchplan.AttributeEntries(launchplan.AttributeInputs{
		Workspace:  "acme",
		DispatchID: "00000000-0000-4000-8000-000000000001",
		BriefID:    "sha256:abc",
	}, &warn)
	want := []string{
		"niwa.dispatch.id=00000000-0000-4000-8000-000000000001",
		"niwa.brief.id=sha256:abc",
		"niwa.workspace=acme",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("entries = %v, want %v", got, want)
	}
	if warn.Len() != 0 {
		t.Fatalf("empty values must be left out silently, got warning %q", warn.String())
	}
}

func TestLineageEntriesDropValuesOutsideTheAlphabet(t *testing.T) {
	long128 := strings.Repeat("a", 128)
	long129 := strings.Repeat("a", 129)
	cases := []struct {
		name, value string
		kept        bool
	}{
		{"128 characters", long128, true},
		{"129 characters", long129, false},
		{"comma", "a,b", false},
		{"equals", "a=b", false},
		{"percent", "a%20b", false},
		{"space", "a b", false},
		{"allowed punctuation", "a.b_c:d/e@f-g", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var warn bytes.Buffer
			got := launchplan.AttributeEntries(launchplan.AttributeInputs{Workspace: c.value}, &warn)
			if c.kept {
				if len(got) != 1 || warn.Len() != 0 {
					t.Fatalf("value should be kept: entries %v, warning %q", got, warn.String())
				}
				return
			}
			if len(got) != 0 {
				t.Fatalf("value should be dropped, got entries %v", got)
			}
			if !strings.Contains(warn.String(), "niwa.workspace") {
				t.Fatalf("warning should name the attribute, got %q", warn.String())
			}
			if strings.Contains(warn.String(), c.value) {
				t.Fatalf("warning must not quote the value, got %q", warn.String())
			}
		})
	}
}

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestNewDispatchIDIsAVersion4UUID(t *testing.T) {
	a, err := launchreg.NewDispatchID(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := launchreg.NewDispatchID(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a, b} {
		if !uuidV4.MatchString(id) {
			t.Fatalf("dispatch id %q is not a lowercase version-4 UUID", id)
		}
	}
	if a == b {
		t.Fatal("two dispatch ids are equal")
	}
}

func TestNewDispatchIDFailsOnAShortRead(t *testing.T) {
	if _, err := launchreg.NewDispatchID(bytes.NewReader([]byte{1, 2, 3})); err == nil {
		t.Fatal("a random source that runs dry must fail the dispatch id")
	}
}

func TestLineageSlugMapsUnderscores(t *testing.T) {
	slug := provision.Slug("auth layer")
	if got := launchplan.AttributeSlug(slug); got != "auth-layer" {
		t.Fatalf("launchplan.AttributeSlug(%q) = %q, want auth-layer", slug, got)
	}
	if got := launchplan.AttributeSlug(provision.Slug("!!!")); got != "" {
		t.Fatalf("a slug with nothing usable must stay empty, got %q", got)
	}
}

// TestParentSessionID: the calling session's id is the session variable's
// value when it is well formed and "" otherwise, read from the variable the
// launch spec names and from no other.
func TestParentSessionID(t *testing.T) {
	spec := agentplan.LaunchSpec{Lineage: agentplan.Lineage{ParentSessionEnv: "PARENT_ID"}}
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "PARENT_ID" {
				return v
			}
			// Every other variable holds a valid id, so a read of the
			// wrong one shows up as a non-empty result.
			return "6f1a2b3c-aaaa-bbbb-cccc-1234567890ab"
		}
	}
	id := func(spec agentplan.LaunchSpec, getenv func(string) string) string {
		s, _, _ := lineage.Resolve(lineage.Inputs{SessionVar: parentSessionVar(spec, getenv)})
		return s.ID
	}
	if got := id(spec, env("6f1a2b3c-aaaa-bbbb-cccc-1234567890ab")); got != "6f1a2b3c-aaaa-bbbb-cccc-1234567890ab" {
		t.Fatalf("valid id not returned, got %q", got)
	}
	for _, bad := range []string{"", "short", "has space in it", strings.Repeat("a", 129)} {
		if got := id(spec, env(bad)); got != "" {
			t.Fatalf("id %q should be ignored, got %q", bad, got)
		}
	}
	if got := id(agentplan.LaunchSpec{}, env("6f1a2b3c-aaaa-bbbb-cccc-1234567890ab")); got != "" {
		t.Fatalf("an agent that declares no variable has no parent, got %q", got)
	}
}

func TestValidateRequestedSkill(t *testing.T) {
	for _, ok := range []string{"", "shirabe:scope", "a1:b-2"} {
		if err := validateRequestedSkill(ok); err != nil {
			t.Fatalf("%q should be accepted: %v", ok, err)
		}
	}
	for _, bad := range []string{"scope", "Shirabe:scope", ":scope", "shirabe:", "a:b:c", "a b:c"} {
		if err := validateRequestedSkill(bad); err == nil {
			t.Fatalf("%q should be refused", bad)
		}
	}
}

func TestBriefDigest(t *testing.T) {
	// sha256("hello\n")
	const want = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	if got := launchplan.BriefDigest([]byte("hello\n")); got != want {
		t.Fatalf("launchplan.BriefDigest = %s, want %s", got, want)
	}
}

func TestReadBriefFile(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "briefs", "b.md")
	if err := os.MkdirAll(filepath.Dir(inside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("the brief"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := readBriefFile(inside, root); err != nil || string(got) != "the brief" {
		t.Fatalf("a brief inside the workspace must be read: %q, %v", got, err)
	}

	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBriefFile(outside, root); err == nil {
		t.Fatal("a file outside the workspace must be refused")
	}
	link := filepath.Join(root, "link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readBriefFile(link, root); err == nil {
		t.Fatal("a symlink pointing outside the workspace must be refused")
	}
	if _, err := readBriefFile(filepath.Join(root, "briefs"), root); err == nil {
		t.Fatal("a directory must be refused")
	}
	big := filepath.Join(root, "big.md")
	if err := os.WriteFile(big, make([]byte, launchplan.MaxLineageFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readBriefFile(big, root); err == nil {
		t.Fatal("a file over the size cap must be refused")
	}
	if _, err := readBriefFile(filepath.Join(root, "missing.md"), root); err == nil {
		t.Fatal("a missing file must be refused")
	}
	// Last, because a platform without FIFOs skips from here.
	fifo := filepath.Join(root, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if _, err := readBriefFile(fifo, root); err == nil {
		t.Fatal("a FIFO must be refused")
	}
}

// settingsSpec is Claude's declaration shape with a fixed variable name, so
// the tests can point it at a temporary directory.
var settingsSpec = agentplan.LaunchSpec{Lineage: agentplan.Lineage{
	SettingsHomeEnv:  "TEST_CONFIG_DIR",
	SettingsHomePath: []string{".agent"},
	SettingsFile:     "settings.json",
}}

func writeSettings(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUserSettingsAttributesLocatesTheFile(t *testing.T) {
	home := t.TempDir()
	override := t.TempDir()
	writeSettings(t, filepath.Join(home, ".agent"), `{"env":{"OTEL_RESOURCE_ATTRIBUTES":"from=home"}}`)
	writeSettings(t, override, `{"env":{"OTEL_RESOURCE_ATTRIBUTES":"from=override"}}`)

	noEnv := func(string) string { return "" }
	if v, err := launchplan.UserSettingsAttributes(settingsSpec, home, noEnv); err != nil || v != "from=home" {
		t.Fatalf("home default: %q %v", v, err)
	}
	withEnv := func(k string) string {
		if k == "TEST_CONFIG_DIR" {
			return override
		}
		return ""
	}
	if v, err := launchplan.UserSettingsAttributes(settingsSpec, home, withEnv); err != nil || v != "from=override" {
		t.Fatalf("the override directory must be read instead of home: %q %v", v, err)
	}
}

// TestUserSettingsAttributesReadsARelativeOverrideAsUnset (niwa#983): Claude
// Code's CLAUDE_CONFIG_DIR set to a value that isn't an absolute path is read
// as unset, the shared helper's rule, so the home file is read. A settings
// file sitting at that relative path under niwa's own working directory is
// never read.
func TestUserSettingsAttributesReadsARelativeOverrideAsUnset(t *testing.T) {
	spec := claudeLaunchSpec()
	if spec.Lineage.SettingsHomeEnv != "CLAUDE_CONFIG_DIR" {
		t.Fatalf("claude's settings home variable = %q, want CLAUDE_CONFIG_DIR", spec.Lineage.SettingsHomeEnv)
	}
	home := t.TempDir()
	writeSettings(t, filepath.Join(append([]string{home}, spec.Lineage.SettingsHomePath...)...), `{"env":{"OTEL_RESOURCE_ATTRIBUTES":"from=home"}}`)
	cwd := t.TempDir()
	t.Chdir(cwd)
	writeSettings(t, filepath.Join(cwd, "rel-config"), `{"env":{"OTEL_RESOURCE_ATTRIBUTES":"from=cwd"}}`)
	absolute := t.TempDir()
	writeSettings(t, absolute, `{"env":{"OTEL_RESOURCE_ATTRIBUTES":"from=override"}}`)

	for _, tc := range []struct {
		name  string
		value string
		want  string
	}{
		{"unset", "", "from=home"},
		{"blank", "   ", "from=home"},
		{"absolute", absolute, "from=override"},
		{"absolute with a trailing slash", absolute + "/", "from=override"},
		{"relative", "rel-config", "from=home"},
		{"dot relative", "./rel-config", "from=home"},
		{"leading tilde", "~/rel-config", "from=home"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string {
				if k == "CLAUDE_CONFIG_DIR" {
					return tc.value
				}
				return ""
			}
			if v, err := launchplan.UserSettingsAttributes(spec, home, getenv); err != nil || v != tc.want {
				t.Fatalf("CLAUDE_CONFIG_DIR=%q: got %q %v, want %q", tc.value, v, err, tc.want)
			}
		})
	}
}

func TestUserSettingsAttributesAbsentCases(t *testing.T) {
	noEnv := func(string) string { return "" }
	home := t.TempDir()
	if v, err := launchplan.UserSettingsAttributes(settingsSpec, home, noEnv); v != "" || err != nil {
		t.Fatalf("a missing file contributes nothing: %q %v", v, err)
	}
	writeSettings(t, filepath.Join(home, ".agent"), `{"env":{"OTHER":"x"}}`)
	if v, err := launchplan.UserSettingsAttributes(settingsSpec, home, noEnv); v != "" || err != nil {
		t.Fatalf("a file without the key contributes nothing: %q %v", v, err)
	}
	if v, err := launchplan.UserSettingsAttributes(agentplan.LaunchSpec{}, home, noEnv); v != "" || err != nil {
		t.Fatalf("an agent with no settings file contributes nothing: %q %v", v, err)
	}
}

// TestInheritedAttributesWarningNamesItsCause: the warning says which of the
// ways an inherited value can't be carried it hit, so a stray comma in the
// settings file isn't reported as a bad attribute list, and it points to the
// guide's section on what to do. It still quotes nothing.
func TestInheritedAttributesWarningNamesItsCause(t *testing.T) {
	noEnv := func(string) string { return "" }
	secret := "tok3n-value"
	settingsCases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		cause string
	}{
		{"invalid JSON", func(t *testing.T, dir string) {
			writeSettings(t, dir, `{"env":{"OTEL_RESOURCE_ATTRIBUTES":"a=`+secret+`",}}`)
		}, "isn't valid JSON"},
		{"env not an object", func(t *testing.T, dir string) {
			writeSettings(t, dir, `{"env":["OTEL_RESOURCE_ATTRIBUTES=a=`+secret+`"]}`)
		}, "its env isn't an object"},
		{"non-string value", func(t *testing.T, dir string) {
			writeSettings(t, dir, `{"env":{"OTEL_RESOURCE_ATTRIBUTES":42}}`)
		}, "isn't a string"},
		{"not a regular file", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "settings.json"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "isn't a regular file"},
		{"over the size cap", func(t *testing.T, dir string) {
			writeSettings(t, dir, `{"env":{}}`+strings.Repeat(" ", launchplan.MaxLineageFileBytes))
		}, "larger than 1 MiB"},
	}
	for _, c := range settingsCases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			c.setup(t, filepath.Join(home, ".agent"))
			_, err := launchplan.UserSettingsAttributes(settingsSpec, home, noEnv)
			checkInheritedWarning(t, err, "the user settings file", c.cause, secret)
		})
	}
	for _, where := range []string{"the user settings file", "the dispatching environment"} {
		t.Run("rejected entry in "+where, func(t *testing.T) {
			settings, env := "a="+secret+";", ""
			if where == "the dispatching environment" {
				settings, env = "", settings
			}
			_, err := launchplan.ComposeResourceAttributes(settings, env, nil)
			checkInheritedWarning(t, err, where, "an entry the attribute parser rejects", secret)
		})
	}
}

func checkInheritedWarning(t *testing.T, err error, source, cause, secret string) {
	t.Helper()
	var target launchplan.InheritedAttributesError
	if !errors.As(err, &target) {
		t.Fatalf("want InheritedAttributesError, got %v", err)
	}
	msg := err.Error()
	for _, want := range []string{source, cause, "docs/guides/dispatch-lineage.md"} {
		if !strings.Contains(msg, want) {
			t.Errorf("warning %q doesn't say %q", msg, want)
		}
	}
	if strings.Contains(msg, secret) {
		t.Errorf("warning quotes the inherited value: %q", msg)
	}
}

// TestDispatchFlagHelpNamesLimits: the help for --brief and --skill states
// what a value must be, so a refusal isn't the first place a user learns it.
func TestDispatchFlagHelpNamesLimits(t *testing.T) {
	brief := dispatchCmd.Flags().Lookup("brief").Usage
	for _, want := range []string{"regular file", "1 MiB", "inside the workspace"} {
		if !strings.Contains(brief, want) {
			t.Errorf("--brief help %q doesn't say %q", brief, want)
		}
	}
	skill := dispatchCmd.Flags().Lookup("skill").Usage
	if !strings.Contains(skill, "lowercase") {
		t.Errorf("--skill help %q doesn't say the value is lowercase", skill)
	}
}

func TestComposeResourceAttributes(t *testing.T) {
	own := []string{"niwa.dispatch.id=d1", "niwa.workspace=acme"}
	cases := []struct {
		name, settings, env, want string
	}{
		{
			name:     "settings entries first, byte for byte, then niwa's",
			settings: "team.id=platform,host.name=h%2F1",
			want:     "team.id=platform,host.name=h%2F1,niwa.dispatch.id=d1,niwa.workspace=acme",
		},
		{
			name: "environment only",
			env:  "team.id=shell",
			want: "team.id=shell,niwa.dispatch.id=d1,niwa.workspace=acme",
		},
		{
			name:     "settings win a conflicting key",
			settings: "team.id=platform",
			env:      "team.id=other,extra=1",
			want:     "team.id=platform,extra=1,niwa.dispatch.id=d1,niwa.workspace=acme",
		},
		{
			name:     "inherited niwa entries are replaced or removed",
			settings: "niwa.workspace=old,team.id=platform",
			env:      "niwa.brief.id=stale",
			want:     "team.id=platform,niwa.dispatch.id=d1,niwa.workspace=acme",
		},
		{
			name:     "blank entries are skipped",
			settings: "team.id=platform,,",
			want:     "team.id=platform,niwa.dispatch.id=d1,niwa.workspace=acme",
		},
		{
			name: "nothing inherited",
			want: "niwa.dispatch.id=d1,niwa.workspace=acme",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := launchplan.ComposeResourceAttributes(c.settings, c.env, own)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("composed %q, want %q", got, c.want)
			}
		})
	}
	if got, err := launchplan.ComposeResourceAttributes("", "", nil); err != nil || got != "" {
		t.Fatalf("nothing to send must compose to empty: %q %v", got, err)
	}
}

func TestComposeRefusesAnInheritedValueTheParserWouldReject(t *testing.T) {
	secret := "tok3n-value"
	for name, value := range map[string]string{
		"no equals":        "team.id",
		"two equals":       "a=b=" + secret,
		"empty key":        "=" + secret,
		"space":            "a=" + secret + " x",
		"semicolon":        "a=" + secret + ";",
		"backslash":        `a=` + secret + `\`,
		"quote":            `a="` + secret,
		"value over limit": "a=" + strings.Repeat("v", 256),
		"non-ASCII":        "a=é",
	} {
		t.Run(name, func(t *testing.T) {
			for _, where := range []string{"settings", "env"} {
				settings, env := value, ""
				if where == "env" {
					settings, env = "", value
				}
				_, err := launchplan.ComposeResourceAttributes(settings, env, []string{"niwa.workspace=acme"})
				var target launchplan.InheritedAttributesError
				if !errors.As(err, &target) {
					t.Fatalf("%s: want InheritedAttributesError, got %v", where, err)
				}
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("%s: the error must not quote the inherited value: %q", where, err)
				}
			}
		})
	}
}

func TestLineageWorkspace(t *testing.T) {
	var warn bytes.Buffer
	cfg := &config.WorkspaceConfig{Workspace: config.WorkspaceMeta{Name: "acme"}}
	if got := launchplan.AttributeWorkspace(cfg, &warn); got != "acme" || warn.Len() != 0 {
		t.Fatalf("configured name: %q, warning %q", got, warn.String())
	}
	if got := launchplan.AttributeWorkspace(nil, &warn); got != "" {
		t.Fatalf("an unreadable configuration must leave the attribute out, got %q", got)
	}
	if !strings.Contains(warn.String(), "niwa.workspace") {
		t.Fatalf("the notice must name the attribute, got %q", warn.String())
	}
}

// TestReadBriefFileRefusesAFileSwappedAfterTheCheck: a brief replaced between
// readBriefFile's checks and its open, by a symlink out of the workspace or by
// another file, is refused, and the outside file's content is never read.
func TestReadBriefFileRefusesAFileSwappedAfterTheCheck(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	swaps := map[string]func(resolved string) error{
		"symlink out of the workspace": func(resolved string) error {
			if err := os.Remove(resolved); err != nil {
				return err
			}
			return os.Symlink(outside, resolved)
		},
		"another file": func(resolved string) error {
			other := resolved + ".new"
			if err := os.WriteFile(other, []byte("outside"), 0o644); err != nil {
				return err
			}
			return os.Rename(other, resolved)
		},
	}
	for name, swap := range swaps {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			brief := filepath.Join(root, "b.md")
			if err := os.WriteFile(brief, []byte("the brief"), 0o644); err != nil {
				t.Fatal(err)
			}
			prev := briefBeforeOpen
			t.Cleanup(func() { briefBeforeOpen = prev })
			briefBeforeOpen = func(resolved string) {
				if err := swap(resolved); err != nil {
					t.Fatal(err)
				}
			}
			got, err := readBriefFile(brief, root)
			if err == nil {
				t.Fatalf("a brief swapped after the check must be refused; read %q", got)
			}
		})
	}
}

func TestReadBriefFileRejectsASiblingWithTheRootAsPrefix(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "ws")
	sibling := filepath.Join(parent, "ws2")
	for _, d := range []string{root, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	brief := filepath.Join(sibling, "b.md")
	if err := os.WriteFile(brief, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readBriefFile(brief, root); err == nil {
		t.Fatal("a directory whose name only starts with the root's must be refused")
	}
}

func TestComposeRefusesAKeyOverTheLimit(t *testing.T) {
	if _, err := launchplan.ComposeResourceAttributes(strings.Repeat("k", 256)+"=v", "", nil); err == nil {
		t.Fatal("a key over 255 characters must be refused")
	}
}

// TestLineageGuideQuotesTheWarnings: the warning points to a guide section,
// and that section quotes every reason the warning can give, so a search from
// stderr lands on what to do.
func TestLineageGuideQuotesTheWarnings(t *testing.T) {
	guidePath, anchor, _ := strings.Cut(launchplan.LineageGuideWarnings, "#")
	data, err := os.ReadFile(filepath.Join(packageDir, "..", "..", guidePath))
	if err != nil {
		t.Fatal(err)
	}
	guide := string(data)
	if !strings.Contains(guide, "\n## "+strings.ReplaceAll(strings.ToUpper(anchor[:1])+anchor[1:], "-", " ")+"\n") {
		t.Errorf("%s has no heading for #%s", guidePath, anchor)
	}
	for _, reason := range []string{launchplan.InheritedUnreadable, launchplan.InheritedNotRegular, launchplan.InheritedTooLarge, launchplan.InheritedInvalidJSON, launchplan.InheritedEnvNotObject, launchplan.InheritedNotString, launchplan.InheritedRejectedEntry} {
		if !strings.Contains(guide, "`"+reason+"`") {
			t.Errorf("%s doesn't quote the reason %q", guidePath, reason)
		}
	}
	quoted := launchplan.InheritedAttributesError{Source: "the user settings file", Reason: launchplan.InheritedInvalidJSON}.Error()
	if !strings.Contains(guide, "niwa dispatch: "+quoted) {
		t.Errorf("%s doesn't quote the warning as niwa prints it:\n%s", guidePath, quoted)
	}
	alphabet := fmt.Sprintf("niwa dispatch: %s left out: its value doesn't fit the attribute alphabet", launchplan.AttrWorkspace)
	var warn bytes.Buffer
	launchplan.AttributeEntries(launchplan.AttributeInputs{Workspace: "has space"}, &warn)
	if strings.TrimSpace(warn.String()) != alphabet || !strings.Contains(guide, alphabet) {
		t.Errorf("%s doesn't quote the alphabet warning as niwa prints it: %q", guidePath, warn.String())
	}
}
