package sources

import (
	"os"
	"path/filepath"
	"testing"
)

const askSession = "aaaaaaaa-1111-4111-8111-111111111111"

// writeJobState writes jobs/<id>/state.json under a new jobs directory and
// returns the directory.
func writeJobState(t *testing.T, body string) string {
	t.Helper()
	jobs := t.TempDir()
	dir := filepath.Join(jobs, askSession[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestReadAsk(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want Ask
	}{
		"a question open":   {`{"sessionId":"` + askSession + `","state":"stopped","needsAsk":{"id":"q1","text":"which one?"}}`, AskAsked},
		"no question":       {`{"sessionId":"` + askSession + `","state":"working"}`, AskNone},
		"a null question":   {`{"sessionId":"` + askSession + `","needsAsk":null}`, AskNone},
		"not an object":     {`{"sessionId":"` + askSession + `","needsAsk":"yes"}`, AskUnreadable},
		"another session's": {`{"sessionId":"bbbbbbbb-2222-4222-8222-222222222222","needsAsk":{"id":"q1"}}`, AskUnreadable},
		"doesn't decode":    {`{"sessionId":`, AskUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ReadAsk(writeJobState(t, tc.body), askSession); got != tc.want {
				t.Fatalf("ReadAsk = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadAskWithNoEntry(t *testing.T) {
	if got := ReadAsk(t.TempDir(), askSession); got != AskNoEntry {
		t.Fatalf("an empty jobs directory: %q, want %q", got, AskNoEntry)
	}
	if got := ReadAsk("", askSession); got != AskUnreadable {
		t.Fatalf("no jobs directory: %q, want %q", got, AskUnreadable)
	}
}

func TestReadAskRefusesASymlinkedState(t *testing.T) {
	jobs := t.TempDir()
	dir := filepath.Join(jobs, askSession[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(real, []byte(`{"sessionId":"`+askSession+`","needsAsk":{"id":"q"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	if got := ReadAsk(jobs, askSession); got != AskUnreadable {
		t.Fatalf("a symlinked state.json: %q, want %q", got, AskUnreadable)
	}
}
