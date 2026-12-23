package observe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestRedactText(t *testing.T) {
	run40 := strings.Repeat("a1B2", 10)
	in := "API_TOKEN=abc123 deploy --password hunter2 -H 'Authorization: Bearer xyz789' --data " + run40 + " --verbose"
	got := redactText(in)
	for _, secret := range []string{"abc123", "hunter2", "xyz789", run40} {
		if strings.Contains(got, secret) {
			t.Errorf("redactText kept %q: %q", secret, got)
		}
	}
	if n := strings.Count(got, redacted); n != 4 {
		t.Errorf("redactText made %d replacements, want 4: %q", n, got)
	}
	for _, kept := range []string{"API_TOKEN=", "deploy", "--password", "Authorization:", "--verbose"} {
		if !strings.Contains(got, kept) {
			t.Errorf("redactText lost %q: %q", kept, got)
		}
	}
}

func TestRedactTextNameForms(t *testing.T) {
	for _, in := range []string{
		"GITHUB_TOKEN=s3cr3tv4l",
		"client_secret=s3cr3tv4l",
		"--api-key s3cr3tv4l",
		"--api-key=s3cr3tv4l",
		"DB_PASSWD='s3cr3tv4l'",
		`PRIVATE_KEY="s3cr3tv4l"`,
		"authorization: Basic s3cr3tv4l",
	} {
		if got := redactText(in); strings.Contains(got, "s3cr3tv4l") {
			t.Errorf("redactText(%q) = %q", in, got)
		}
	}
	// Ordinary text stays as it is.
	for _, in := range []string{"go test ./...", "rm -rf build/", "git push origin main"} {
		if got := redactText(in); got != in {
			t.Errorf("redactText(%q) = %q", in, got)
		}
	}
}

func TestCleanTextRemovesEscapesAndControls(t *testing.T) {
	in := "ls\x1b[31m red\x1b[0m\x1b]0;title\x07 done\r\nnext\tline\x00\x7f end"
	got := cleanText(in)
	for _, r := range got {
		if unicode.IsControl(r) || r == ' ' {
			t.Errorf("cleanText left %U in %q", r, got)
		}
	}
	if strings.Contains(got, "31m") || strings.Contains(got, "title") {
		t.Errorf("cleanText left escape parameters: %q", got)
	}
	if got != "ls red done next line end" {
		t.Errorf("cleanText = %q", got)
	}
}

// cleanText removes what shows as nothing by the table the other cleaners
// use (scrub.Invisible), the Hangul fillers and variation selectors
// included, and keeps at most scrub.MaxMarks combining marks after a base;
// a removed character doesn't start a new count (#1603).
func TestCleanTextDropsInvisibleCharactersAndCapsMarks(t *testing.T) {
	m := func(n int) string { return strings.Repeat("\u0301", n) }
	for _, c := range []struct{ in, want string }{
		{"a\u3164b", "ab"},
		{"x\u115fy\uffa0z", "xyz"},
		{"e\ufe0f done", "e done"},
		{"a\u034fb\u17b4c", "abc"},
		{"caf\u00e9 \u0600", "caf\u00e9 \u0600"},
		{"e" + m(31), "e" + m(30)},
		{"e" + m(20) + "\u200d" + m(20), "e" + m(30)},
	} {
		if got := cleanText(c.in); got != c.want {
			t.Errorf("cleanText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSessionTextCutsAfterRedacting(t *testing.T) {
	long := strings.Repeat("x ", 150) // 300 characters
	got := sessionText(long, detailMax)
	if !strings.HasSuffix(got, cutMark) || utf8.RuneCountInString(strings.TrimSuffix(got, cutMark)) != detailMax {
		t.Errorf("a 300-character command came out as %d characters: %q", utf8.RuneCountInString(got), got)
	}
	// A secret straddling the cut is redacted whole before the cut, so none
	// of it shows.
	secret := strings.Repeat("Zq9", 20)
	straddle := strings.Repeat("y", detailMax-10) + " " + secret
	got = sessionText(straddle, detailMax)
	if strings.Contains(got, "Zq9") {
		t.Errorf("part of a secret survived the cut: %q", got)
	}
	label := strings.Repeat("proj ", 20)
	if got := sessionText(label, labelMax); utf8.RuneCountInString(strings.TrimSuffix(got, cutMark)) != labelMax {
		t.Errorf("a 100-character label came out as %q", got)
	}
}

func TestAlertTitleIsPrintableASCII(t *testing.T) {
	d := alertDue{session: sessU, kind: AlertFirst, class: ClassPermissionPrompt}
	a := alertText(d, passEntry{name: "projét \x1b[1m☃"}, "hôst", false)
	for i := 0; i < len(a.Title); i++ {
		if c := a.Title[i]; c < 0x20 || c > 0x7e {
			t.Fatalf("title byte %#x in %q", c, a.Title)
		}
	}
}

func TestQuestionOf(t *testing.T) {
	got := alertDetail(alertDue{class: ClassQuestionDialog}, passEntry{})
	if got != detailUnreadable {
		t.Errorf("no transcript: %q", got)
	}
}

// TestWithheldPromptNamesOnlyIdHostAndWait sends a withheld permission
// prompt: the short id, the host and "permission prompt", and nothing of
// the label, the tool or the command, however readable the transcript.
func TestWithheldPromptNamesOnlyIdHostAndWait(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "t.jsonl")
	if err := os.WriteFile(transcript, []byte(promptTranscript(t, promptCommand)), 0o600); err != nil {
		t.Fatal(err)
	}
	e := passEntry{m: Marker{SessionID: sessU}, cwd: "/home/dev/billing", name: "billing", transcript: transcript}
	for _, kind := range []AlertKind{AlertFirst, AlertRepeat} {
		a := alertText(alertDue{session: sessU, kind: kind, class: ClassPermissionPrompt}, e, "box1", true)
		text := a.Title + "\n" + a.Body
		for _, want := range []string{sessU[:8], "box1", "permission prompt"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q lacks %q", kind, text, want)
			}
		}
		for _, leak := range []string{"billing", "Bash", "deploy", "API_TOKEN"} {
			if strings.Contains(text, leak) {
				t.Errorf("%s: %q holds %q", kind, text, leak)
			}
		}
	}
	a := alertText(alertDue{session: sessU, kind: AlertFirst, class: ClassPermissionPrompt}, e, "box1", false)
	if !strings.Contains(a.Title+a.Body, "billing") || !strings.Contains(a.Body, "deploy") {
		t.Errorf("with text included the alert is %+v", a)
	}
}
