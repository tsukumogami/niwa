package activity

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// BenchmarkScanSystemLines reads a full tail where every fifth line is one the
// scan searches for the signs of a command, and doesn't decode again since it
// holds none: a system entry, or a user entry with no label. BenchmarkScan's
// transcript has none of them.
func BenchmarkScanSystemLines(b *testing.B) {
	const common = `"uuid":"00000000-0000-0000-0000-000000000000","timestamp":"2026-12-07T10:00:09.000Z","cwd":"/work/inst","version":"2.1.332"}`
	extra := []string{
		`{"isSidechain":false,"type":"system","subtype":"turn_duration","durationMs":1200,` + common,
		`{"isSidechain":false,"type":"system","subtype":"local_command","content":"<local-command-stdout>ok</local-command-stdout>",` + common,
		`{"isSidechain":false,"type":"user","message":{"role":"user","content":"<local-command-stdout>ok</local-command-stdout>"},` + common,
	}
	var data bytes.Buffer
	for i, l := range bytes.SplitAfter(benchTranscript(int(MaxRead)), []byte("\n")) {
		data.Write(l)
		if i%4 == 3 {
			data.WriteString(extra[i/4%len(extra)] + "\n")
		}
	}
	p := filepath.Join(b.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, data.Bytes(), 0o600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(MaxRead)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Scan(p, MaxRead); err != nil {
			b.Fatal(err)
		}
	}
}
