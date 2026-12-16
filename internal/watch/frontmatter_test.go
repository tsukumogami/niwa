package watch

import (
	"errors"
	"strings"
	"testing"
)

func TestScanStatus(t *testing.T) {
	tests := []struct {
		name    string
		doc     string
		want    string
		wantErr error
	}{
		{"plain", "---\nschema: brief/v1\nstatus: Accepted\n---\n# Body\n", "Accepted", nil},
		{"draft", "---\nstatus: Draft\n---\n", "Draft", nil},
		{"double quoted", "---\nstatus: \"Accepted\"\n---\n", "Accepted", nil},
		{"single quoted", "---\nstatus: 'Accepted'\n---\n", "Accepted", nil},
		{"trailing comment", "---\nstatus: Accepted # by review\n---\n", "Accepted", nil},
		{"crlf", "---\r\nstatus: Accepted\r\n---\r\n", "Accepted", nil},
		{"first status wins", "---\nstatus: Draft\nstatus: Accepted\n---\n", "Draft", nil},
		{"nested status ignored", "---\nmeta:\n  status: Accepted\nstatus: Draft\n---\n", "Draft", nil},
		{"only nested status", "---\nmeta:\n  status: Accepted\n---\n", "", ErrNoStatus},
		{"status in body ignored", "---\ntitle: x\n---\nstatus: Accepted\n", "", ErrNoStatus},
		{"no frontmatter", "# Title\nstatus: Accepted\n", "", ErrNoFrontmatter},
		{"empty", "", "", ErrNoFrontmatter},
		{"leading blank line", "\n---\nstatus: Accepted\n---\n", "", ErrNoFrontmatter},
		{"never closes", "---\nstatus: Accepted\n# Body\n", "", ErrUnclosedFrontmatter},
		{"empty value", "---\nstatus:\n---\n", "", ErrNoStatus},
		{"similar key", "---\nstatuses: Accepted\n---\n", "", ErrNoStatus},
		{"too large", "---\nstatus: Accepted\n---\n" + strings.Repeat("x", MaxDocumentBytes), "", ErrDocumentTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ScanStatus([]byte(tt.doc))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ScanStatus error = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("ScanStatus = %q, want %q", got, tt.want)
			}
		})
	}
}
