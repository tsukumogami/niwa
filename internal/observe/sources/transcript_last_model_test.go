package sources

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadLastModel(t *testing.T) {
	synthetic := cl(map[string]any{"type": "assistant", "message": map[string]any{"model": "<synthetic>"}})
	padding := func(n int) string {
		return cl(map[string]any{"type": "attachment", "content": strings.Repeat("x", n)})
	}
	// The reply just inside the bound is placed by the documented 4 MiB, not by
	// the constant, so a smaller bound fails here.
	cases := []struct {
		name  string
		lines []string
		want  string
	}{
		{"the last reply wins", []string{cEnd("claude-sonnet-5-5"), cPrompt("go"), cEnd("claude-opus-5-5"), cPrompt("next")}, "claude-opus-5-5"},
		{"a subagent's and Claude Code's own lines are passed over", []string{cEnd("claude-opus-5-5"), cCalls("claude-haiku-5-5", true, [2]string{"s", "Read"}), synthetic}, "claude-opus-5-5"},
		{"a reply behind a line larger than the first read", []string{cEnd("claude-opus-5-5"), padding(TailBytes + 1)}, "claude-opus-5-5"},
		{"a reply just inside the bound", []string{cEnd("claude-opus-5-5"), padding(4<<20 - 4096)}, "claude-opus-5-5"},
		{"a reply past the bound", []string{cEnd("claude-opus-5-5"), padding(LastModelMaxBytes + 1)}, ""},
		{"no reply", []string{cPrompt("go")}, ""},
		{"lines that don't decode", []string{`{"type":"assistant","message":{"model":"claude-opus-5-5"`, "not json"}, ""},
		{"a torn last line", []string{cEnd("claude-opus-5-5"), `{"type":"assistant","message":{"model":"claude-haiku-5-5"`}, "claude-opus-5-5"},
		{"a prompt that mentions a reply", []string{cPrompt(`{"type":"assistant","message":{"model":"claude-opus-5-5"}}`)}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ReadLastModel(writeLines(t, c.lines...))
			if got != c.want {
				t.Errorf("last model = %q, want %q", got, c.want)
			}
			if c.want == "" && !errors.Is(err, ErrNoModel) {
				t.Errorf("err = %v, want ErrNoModel", err)
			}
			if c.want != "" && err != nil {
				t.Errorf("err = %v, want none", err)
			}
		})
	}
	if _, err := ReadLastModel(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("read a missing transcript")
	}
	if _, err := ReadLastModel("relative.jsonl"); err == nil {
		t.Error("read a relative path")
	}
}
