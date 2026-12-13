package observe

import (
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
