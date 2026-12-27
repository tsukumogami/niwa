package watch

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mkdirAll and writeAt are small fixture helpers.
func mkdirAll(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeAt(t *testing.T, p, content string) {
	t.Helper()
	mkdirAll(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// zeroReader yields an endless stream of zero bytes.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// A payload over the input cap is read to the end, so Claude Code's write
// never fails into a closed pipe, and every guard denies it.
func TestGuardsDrainAndDenyOversizedInput(t *testing.T) {
	root := t.TempDir()
	size := int64(hookInputLimit + 1024)
	for name, guard := range map[string]func(stdin io.Reader, stdout io.Writer) int{
		"tools": func(in io.Reader, _ io.Writer) int { return GuardToolsDecision(in, io.Discard, false, true) },
		"bash":  func(in io.Reader, _ io.Writer) int { return GuardBashDecision(in, io.Discard) },
		"skill": func(in io.Reader, out io.Writer) int { return GuardSkillDecision(in, out, io.Discard, root, "flow") },
	} {
		cr := &countingReader{r: io.LimitReader(zeroReader{}, size)}
		var stdout strings.Builder
		if code := guard(cr, &stdout); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
		if cr.n != size {
			t.Errorf("%s: read %d of %d bytes; the payload must be drained", name, cr.n, size)
		}
		if stdout.Len() != 0 {
			t.Errorf("%s: printed a decision %q, want none", name, stdout.String())
		}
	}
}
