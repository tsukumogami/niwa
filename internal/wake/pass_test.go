package wake

import (
	"os"
	"testing"
	"time"
)

func TestForgeStampRoundTrip(t *testing.T) {
	home := t.TempDir()
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	reset := start.Add(time.Hour)
	in := ForgeStamp{ReadStartedAt: &start, RateRemaining: 4100, RateLimit: 5000, RateReset: &reset}
	if err := WriteForgeStamp(home, in); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(ForgeStampPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("stamp mode = %04o, want 0600", perm)
	}
	got, err := ReadForgeStamp(home)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != ForgeStampSchema || got.ReadStartedAt == nil || !got.ReadStartedAt.Equal(start) ||
		got.RateRemaining != 4100 || got.RateLimit != 5000 || got.RateReset == nil || !got.RateReset.Equal(reset) {
		t.Fatalf("stamp = %+v", got)
	}
}

func TestForgeStampMissingIsZero(t *testing.T) {
	got, err := ReadForgeStamp(t.TempDir())
	if err != nil || got.ReadStartedAt != nil || got.RateLimit != 0 {
		t.Fatalf("stamp = %+v, %v; want a zero stamp and no error", got, err)
	}
}

// A stamp that doesn't parse, or carries another schema, reads as a zero
// stamp with an error, so it never stops the pass reading for good.
func TestForgeStampMalformedIsZero(t *testing.T) {
	for name, body := range map[string]string{
		"not json":     "{",
		"other schema": `{"schema":"niwa.other/v1","rate_limit":5000,"rate_remaining":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			if err := EnsureTree(home); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ForgeStampPath(home), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadForgeStamp(home)
			if err == nil {
				t.Error("a malformed stamp read with no error")
			}
			if got.ReadStartedAt != nil || got.RateLimit != 0 || got.RateRemaining != 0 {
				t.Errorf("stamp = %+v, want zero", got)
			}
		})
	}
}

func TestPassFilesLiveInTheWakeTree(t *testing.T) {
	home := "/h"
	if got := PassLockPath(home); got != "/h/.niwa/wake/pass.lock" {
		t.Errorf("pass lock = %s", got)
	}
	if got := ForgeStampPath(home); got != "/h/.niwa/wake/forge.json" {
		t.Errorf("forge stamp = %s", got)
	}
}
