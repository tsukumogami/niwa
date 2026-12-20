package livegate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTailShapeHoldsTypesAndSizesOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	body := `{"type":"system","x":"secret-a"}` + "\n" +
		`{"type":"user","message":{"content":"secret-b"}}` + "\n" +
		`{"type":"a type holding secret-c"}` + "\n" +
		`{"type":"assistant","mess` // the last line, half written
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got := TailShape(path, 3)
	want := "transcript of 142 bytes in 4 lines, the last 3 by type and bytes: user 49, other 35, unparsed 25"
	if got != want {
		t.Errorf("TailShape:\n got %s\nwant %s", got, want)
	}
	if strings.Contains(got, "secret") {
		t.Errorf("TailShape holds transcript content: %s", got)
	}
}

func TestTailShapeWithNoTranscript(t *testing.T) {
	if got := TailShape(filepath.Join(t.TempDir(), "none"), 3); !strings.HasPrefix(got, "transcript not read (") {
		t.Errorf("TailShape of a missing file = %q", got)
	}
}
