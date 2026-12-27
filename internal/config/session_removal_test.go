package config

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const removalTestHeader = "[workspace]\nname = \"x\"\n"

func TestSessionRemovalParse(t *testing.T) {
	tests := []struct {
		name             string
		body             string
		wantIgnored      bool
		wantScratch      bool
		wantDisposable   int
		wantErrSubstring string
	}{
		{
			name: "defaults",
			body: "",
		},
		{
			name: "ignored files disposable",
			body: "[session.removal]\nignored_files = \"disposable\"\n",
		},
		{
			name:        "ignored files unique",
			body:        "[session.removal]\nignored_files = \"unique\"\n",
			wantIgnored: true,
		},
		{
			name: "job scratch disposable",
			body: "[session.removal]\njob_scratch = \"disposable\"\n",
		},
		{
			name:        "job scratch unique",
			body:        "[session.removal]\njob_scratch = \"unique\"\n",
			wantScratch: true,
		},
		{
			name:             "ignored files bad value",
			body:             "[session.removal]\nignored_files = \"keep\"\n",
			wantErrSubstring: "session.removal.ignored_files",
		},
		{
			name:             "job scratch bad value",
			body:             "[session.removal]\njob_scratch = \"Unique\"\n",
			wantErrSubstring: "session.removal.job_scratch",
		},
		{
			name:           "disposable entry accepted",
			body:           "[[session.removal.disposable]]\npattern = \"tmp/*.log\"\nreview = \"storage review\"\n",
			wantDisposable: 1,
		},
		{
			name:           "double star pattern accepted",
			body:           "[[session.removal.disposable]]\npattern = \"**/cache/\"\nreview = \"storage review\"\n",
			wantDisposable: 1,
		},
		{
			name:             "disposable entry missing review",
			body:             "[[session.removal.disposable]]\npattern = \"a\"\nreview = \"r\"\n[[session.removal.disposable]]\npattern = \"b\"\nreview = \"r\"\n[[session.removal.disposable]]\npattern = \"c\"\n",
			wantErrSubstring: "session.removal.disposable[2]: review is required",
		},
		{
			name:             "disposable entry empty review",
			body:             "[[session.removal.disposable]]\npattern = \"a\"\nreview = \"   \"\n",
			wantErrSubstring: "session.removal.disposable[0]: review is required",
		},
		{
			name:             "disposable entry missing pattern",
			body:             "[[session.removal.disposable]]\nreview = \"r\"\n",
			wantErrSubstring: "session.removal.disposable[0]: pattern is required",
		},
		{
			name:             "bad glob segment",
			body:             "[[session.removal.disposable]]\npattern = \"build/[a\"\nreview = \"r\"\n",
			wantErrSubstring: "session.removal.disposable[0]: pattern",
		},
		{
			name:             "pattern with dot dot segment",
			body:             "[[session.removal.disposable]]\npattern = \"../x\"\nreview = \"r\"\n",
			wantErrSubstring: "session.removal.disposable[0]: pattern",
		},
		{
			name:             "pattern with empty segment",
			body:             "[[session.removal.disposable]]\npattern = \"a//b\"\nreview = \"r\"\n",
			wantErrSubstring: "session.removal.disposable[0]: pattern",
		},
		{
			name:             "pattern with leading slash",
			body:             "[[session.removal.disposable]]\npattern = \"/abs\"\nreview = \"r\"\n",
			wantErrSubstring: "session.removal.disposable[0]: pattern",
		},
		{
			name:             "pattern with backslash",
			body:             "[[session.removal.disposable]]\npattern = 'a\\b'\nreview = \"r\"\n",
			wantErrSubstring: "session.removal.disposable[0]: pattern",
		},
		{
			name:             "catch-all star",
			body:             "[[session.removal.disposable]]\npattern = \"*\"\nreview = \"r\"\n",
			wantErrSubstring: `session.removal.disposable[0]: pattern "*": matches every path`,
		},
		{
			name:             "catch-all double star",
			body:             "[[session.removal.disposable]]\npattern = \"**\"\nreview = \"r\"\n",
			wantErrSubstring: `session.removal.disposable[0]: pattern "**": matches every path`,
		},
		{
			name:             "catch-all star then double star",
			body:             "[[session.removal.disposable]]\npattern = \"*/**\"\nreview = \"r\"\n",
			wantErrSubstring: `session.removal.disposable[0]: pattern "*/**": matches every path`,
		},
		{
			name:             "catch-all double star directory",
			body:             "[[session.removal.disposable]]\npattern = \"**/\"\nreview = \"r\"\n",
			wantErrSubstring: `session.removal.disposable[0]: pattern "**/": matches every path`,
		},
		{
			name:             "catch-all question marks",
			body:             "[[session.removal.disposable]]\npattern = \"a\"\nreview = \"r\"\n[[session.removal.disposable]]\npattern = \"?*/\"\nreview = \"r\"\n",
			wantErrSubstring: `session.removal.disposable[1]: pattern "?*/": matches every path`,
		},
		{
			name:           "star with a name accepted",
			body:           "[[session.removal.disposable]]\npattern = \"**/*.log\"\nreview = \"r\"\n",
			wantDisposable: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Parse([]byte(removalTestHeader + tc.body))
			if tc.wantErrSubstring != "" {
				if err == nil {
					t.Fatalf("Parse succeeded, want error containing %q", tc.wantErrSubstring)
				}
				if !strings.Contains(err.Error(), tc.wantErrSubstring) {
					t.Fatalf("Parse error = %q, want it to contain %q", err, tc.wantErrSubstring)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			r := result.Config.Session.Removal
			if got := r.IgnoredUnique(); got != tc.wantIgnored {
				t.Errorf("IgnoredUnique() = %v, want %v", got, tc.wantIgnored)
			}
			if got := r.JobScratchUnique(); got != tc.wantScratch {
				t.Errorf("JobScratchUnique() = %v, want %v", got, tc.wantScratch)
			}
			if got := len(r.Disposable); got != tc.wantDisposable {
				t.Errorf("len(Disposable) = %d, want %d", got, tc.wantDisposable)
			}
		})
	}
}

func TestRepoBuildTreesParse(t *testing.T) {
	valid := removalTestHeader + "[repos.app]\nbuild_trees = [\"target/\", \"web/dist/\"]\n"
	result, err := Parse([]byte(valid))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := result.Config.Repos["app"].BuildTrees
	if len(got) != 2 || got[0] != "target/" || got[1] != "web/dist/" {
		t.Fatalf("BuildTrees = %q, want [target/ web/dist/]", got)
	}

	refused := []struct {
		name  string
		entry string
	}{
		{"empty", `""`},
		{"absolute", `"/abs/"`},
		{"no trailing slash", `"target"`},
		{"just slash", `"/"`},
		{"star", `"out/*/"`},
		{"question mark", `"out?/"`},
		{"bracket", `"out[1]/"`},
		{"brace", `"out{a,b}/"`},
		{"backslash", `'out\x/'`},
		{"empty segment", `"a//b/"`},
		{"dot segment", `"./target/"`},
		{"dot dot segment", `"a/../b/"`},
		{"control character", `"a\tb/"`},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			input := removalTestHeader + "[repos.app]\nbuild_trees = [\"ok/\", " + tc.entry + "]\n"
			_, err := Parse([]byte(input))
			if err == nil {
				t.Fatalf("Parse succeeded for build_trees entry %s, want refusal", tc.entry)
			}
			if !strings.Contains(err.Error(), "repos.app.build_trees[1]: ") {
				t.Fatalf("Parse error = %q, want it to name repos.app.build_trees[1]", err)
			}
		})
	}
}

func TestSessionRemovalTrimSettings(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantTrim  bool
		wantAfter time.Duration
		wantErr   string
	}{
		{name: "defaults", body: "", wantTrim: true, wantAfter: 24 * time.Hour},
		{name: "trim off", body: "[session.removal]\ntrim = false\n", wantTrim: false, wantAfter: 24 * time.Hour},
		{name: "trim on", body: "[session.removal]\ntrim = true\n", wantTrim: true, wantAfter: 24 * time.Hour},
		{name: "trim after", body: "[session.removal]\ntrim_after = \"36h\"\n", wantTrim: true, wantAfter: 36 * time.Hour},
		{name: "trim after not a duration", body: "[session.removal]\ntrim_after = \"a day\"\n", wantErr: "session.removal.trim_after"},
		{name: "trim after zero", body: "[session.removal]\ntrim_after = \"0s\"\n", wantErr: "session.removal.trim_after"},
		{name: "trim after negative", body: "[session.removal]\ntrim_after = \"-1h\"\n", wantErr: "session.removal.trim_after"},
		{name: "trim after blank", body: "[session.removal]\ntrim_after = \"  \"\n", wantErr: "session.removal.trim_after"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Parse([]byte(removalTestHeader + tc.body))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Parse error = %v, want one naming %q", err, tc.wantErr)
				}
				var settingsErr *RemovalSettingsError
				if !errors.As(err, &settingsErr) {
					t.Fatalf("Parse error = %T, want a RemovalSettingsError so the pass removes nothing", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			r := result.Config.Session.Removal
			if got := r.TrimEnabled(); got != tc.wantTrim {
				t.Errorf("TrimEnabled() = %v, want %v", got, tc.wantTrim)
			}
			if got := r.TrimAfterDuration(); got != tc.wantAfter {
				t.Errorf("TrimAfterDuration() = %v, want %v", got, tc.wantAfter)
			}
		})
	}
}

// kept_set_max_gib: absent or 0 is the 5 GiB default, a value up to
// MaxKeptSetGiB is taken, and a negative one or one above it fails the load.
func TestSessionRemovalKeptSetMax(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    int64
		wantErr string
	}{
		{name: "absent", body: "", want: 5 << 30},
		{name: "zero", body: "[session.removal]\nkept_set_max_gib = 0\n", want: 5 << 30},
		{name: "set", body: "[session.removal]\nkept_set_max_gib = 12\n", want: 12 << 30},
		{name: "at the bound", body: "[session.removal]\nkept_set_max_gib = 100\n", want: 100 << 30},
		{name: "above the bound", body: "[session.removal]\nkept_set_max_gib = 101\n", wantErr: "101 is larger than 100"},
		{name: "negative", body: "[session.removal]\nkept_set_max_gib = -1\n", wantErr: "is negative"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Parse([]byte(removalTestHeader + tc.body))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), "session.removal.kept_set_max_gib") || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Parse error = %v, want one naming kept_set_max_gib and %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := result.Config.Session.Removal.KeptSetMaxBytes(); got != tc.want {
				t.Errorf("KeptSetMaxBytes() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestSessionRemovalUniqueParse(t *testing.T) {
	ok, err := Parse([]byte(removalTestHeader + "[[session.removal.unique]]\npattern = \"notes/**\"\nreview = \"keep notes\"\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := ok.Config.Session.Removal.Unique
	if len(got) != 1 || got[0].Pattern != "notes/**" || got[0].Review != "keep notes" {
		t.Fatalf("Unique = %+v", got)
	}

	refused := []struct{ name, body, want string }{
		{"missing review", "[[session.removal.unique]]\npattern = \"a\"\n", "session.removal.unique[0]: review is required"},
		{"blank review", "[[session.removal.unique]]\npattern = \"a\"\nreview = \" \"\n", "session.removal.unique[0]: review is required"},
		{"missing pattern", "[[session.removal.unique]]\nreview = \"r\"\n", "session.removal.unique[0]: pattern is required"},
		{"bad glob", "[[session.removal.unique]]\npattern = \"build/[a\"\nreview = \"r\"\n", "session.removal.unique[0]: pattern"},
		{"parent segment", "[[session.removal.unique]]\npattern = \"../x\"\nreview = \"r\"\n", "session.removal.unique[0]: pattern"},
		{"matches everything", "[[session.removal.unique]]\npattern = \"**\"\nreview = \"r\"\n", `session.removal.unique[0]: pattern "**": matches every path`},
		{"second entry", "[[session.removal.unique]]\npattern = \"a\"\nreview = \"r\"\n[[session.removal.unique]]\npattern = \"b\"\n", "session.removal.unique[1]: review is required"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(removalTestHeader + tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestSessionRemovalWaitKeep(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    time.Duration
		wantErr string
	}{
		{name: "default", body: "", want: 336 * time.Hour},
		{name: "set", body: "[session.removal]\nwait_keep = \"72h\"\n", want: 72 * time.Hour},
		{name: "not a duration", body: "[session.removal]\nwait_keep = \"two weeks\"\n", wantErr: "session.removal.wait_keep"},
		{name: "zero", body: "[session.removal]\nwait_keep = \"0s\"\n", wantErr: "session.removal.wait_keep"},
		{name: "negative", body: "[session.removal]\nwait_keep = \"-1h\"\n", wantErr: "session.removal.wait_keep"},
		{name: "blank", body: "[session.removal]\nwait_keep = \"  \"\n", wantErr: "session.removal.wait_keep"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Parse([]byte(removalTestHeader + tc.body))
			if tc.wantErr != "" {
				var settingsErr *RemovalSettingsError
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !errors.As(err, &settingsErr) {
					t.Fatalf("Parse error = %v, want a RemovalSettingsError naming %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := result.Config.Session.Removal.WaitKeepDuration(); got != tc.want {
				t.Errorf("WaitKeepDuration() = %v, want %v", got, tc.want)
			}
		})
	}
}

// confirm_session takes one word. Any other value is refused, the empty one
// included, so a mistyped one never reads as off.
func TestSessionRemovalConfirmSession(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
		refused    bool
	}{
		{name: "absent", body: ""},
		{name: "absent beside another key", body: "[session.removal]\njob_scratch = \"unique\"\n"},
		{name: "koto", body: "[session.removal]\nconfirm_session = \"koto\"\n", want: true},
		{name: "empty", body: "[session.removal]\nconfirm_session = \"\"\n", refused: true},
		{name: "unknown word", body: "[session.removal]\nconfirm_session = \"kotto\"\n", refused: true},
		{name: "other case", body: "[session.removal]\nconfirm_session = \"Koto\"\n", refused: true},
		{name: "space around it", body: "[session.removal]\nconfirm_session = \" koto\"\n", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Parse([]byte(removalTestHeader + tc.body))
			if tc.refused {
				var settings *RemovalSettingsError
				if err == nil || !errors.As(err, &settings) || !strings.Contains(err.Error(), "session.removal.confirm_session") {
					t.Fatalf("Parse error = %v, want a refusal that names session.removal.confirm_session", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := res.Config.Session.Removal.ConfirmsSession(); got != tc.want {
				t.Errorf("ConfirmsSession() = %v, want %v", got, tc.want)
			}
			if len(res.Warnings) != 0 {
				t.Errorf("warnings = %v, want none", res.Warnings)
			}
		})
	}
}
