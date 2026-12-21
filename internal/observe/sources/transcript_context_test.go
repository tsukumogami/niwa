package sources

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// contextBlock is text shaped like an authority block: several lines, quotes
// and characters JSON may escape.
const contextBlock = "niwa authority (read again with: niwa authority check)\nPrincipal: \"owner\"\nLevel: <autonomous> & more\n1. A statement.\n"

// promptLine is a main-chain user line whose prompt is text.
func promptLine(t *testing.T, text string, sidechain bool) string {
	t.Helper()
	return claudeJSON(t, map[string]any{
		"type":        "user",
		"isSidechain": sidechain,
		"message":     map[string]any{"role": "user", "content": text},
	})
}

// claudeJSON is v as one transcript line the way Claude Code writes it:
// <, > and & left as they are.
func claudeJSON(t *testing.T, v any) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// hookContextLine is the attachment line Claude Code writes for a hook's
// added context.
func hookContextLine(t *testing.T, text string) string {
	t.Helper()
	return claudeJSON(t, map[string]any{
		"isSidechain": false,
		"type":        "attachment",
		"attachment":  map[string]any{"type": "hook_additional_context", "content": []string{text}},
	})
}

const (
	compactLine          = `{"isSidechain":false,"type":"system","subtype":"compact_boundary","content":"Conversation compacted","compactMetadata":{"trigger":"auto"}}`
	sidechainCompactLine = `{"isSidechain":true,"type":"system","subtype":"compact_boundary","content":"Conversation compacted"}`
)

func TestReadContextHolds(t *testing.T) {
	changed := "niwa authority (read again with: niwa authority check)\nPrincipal: \"owner\"\nLevel: supervised\n1. A statement.\n"
	for name, tc := range map[string]struct {
		lines []string
		want  bool
	}{
		"block in a prompt":            {[]string{promptLine(t, contextBlock+"\nfirst task", false), cleanLine}, true},
		"block in a hook's context":    {[]string{hookContextLine(t, "layout\n\n"+contextBlock), cleanLine}, true},
		"no block":                     {[]string{promptLine(t, "first task", false), cleanLine}, false},
		"a different block":            {[]string{promptLine(t, changed+"\nfirst task", false)}, false},
		"block before a compaction":    {[]string{promptLine(t, contextBlock+"\nfirst task", false), cleanLine, compactLine, userLine}, false},
		"block again after compaction": {[]string{promptLine(t, contextBlock, false), compactLine, hookContextLine(t, contextBlock), userLine}, true},
		"block only in a subagent":     {[]string{promptLine(t, contextBlock, true), cleanLine}, false},
		"a subagent's compaction":      {[]string{promptLine(t, contextBlock, false), sidechainCompactLine, cleanLine}, true},
		"a cut last line":              {[]string{userLine, promptLine(t, contextBlock, false)[:40]}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadContextHolds(writeTranscript(t, tc.lines...), contextBlock)
			if err != nil || got != tc.want {
				t.Errorf("ReadContextHolds = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
}

func TestReadContextHoldsRefusesWhatItWontRead(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadContextHolds(filepath.Join(dir, "missing.jsonl"), contextBlock); err == nil {
		t.Error("ReadContextHolds read a transcript that isn't there")
	}
	real := writeTranscript(t, promptLine(t, contextBlock, false))
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if held, err := ReadContextHolds(link, contextBlock); err == nil || held {
		t.Errorf("ReadContextHolds through a symlink = %v, %v; want an error", held, err)
	}
	if held, err := ReadContextHolds(real, ""); err != nil || held {
		t.Errorf("ReadContextHolds of empty text = %v, %v; want false, nil", held, err)
	}
}

// TestReadContextHoldsIsBounded: a block further from the end than
// ContextScanBytes reads as not held.
func TestReadContextHoldsIsBounded(t *testing.T) {
	path := writeTranscript(t, promptLine(t, contextBlock, false), bigLine("attachment", ContextScanBytes+10))
	if held, err := ReadContextHolds(path, contextBlock); err != nil || held {
		t.Errorf("ReadContextHolds past the bound = %v, %v; want false, nil", held, err)
	}
}
