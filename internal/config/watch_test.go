package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWatchDocumentsKey pins the [watch] documents switch: off when the table
// or key is absent, on when set, and parsed without an unknown-field warning.
func TestWatchDocumentsKey(t *testing.T) {
	if parseWorkspaceTOML(t, "[workspace]\nname = \"ws\"\n").Watch.Documents {
		t.Error("absent [watch] decoded as documents = true, want off by default")
	}
	if parseWorkspaceTOML(t, "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = false\n").Watch.Documents {
		t.Error("documents = false decoded as true")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "workspace.toml")
	if err := os.WriteFile(path, []byte("[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !res.Config.Watch.Documents {
		t.Error("documents = true decoded as false")
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "watch") {
			t.Errorf("unexpected warning for [watch] documents: %s", w)
		}
	}
}

// TestWatchReviewsKey pins the [watch] reviews switch: on when the table or
// key is absent, so a config written before the key existed keeps its review
// source; off only with reviews = false; parsed without an unknown-field
// warning beside documents.
func TestWatchReviewsKey(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"no [watch] table", "[workspace]\nname = \"ws\"\n", true},
		{"documents only set", "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n", true},
		{"reviews = true", "[workspace]\nname = \"ws\"\n\n[watch]\nreviews = true\n", true},
		{"reviews = false", "[workspace]\nname = \"ws\"\n\n[watch]\nreviews = false\n", false},
		{"documents on, reviews off", "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\nreviews = false\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseWorkspaceTOML(t, c.body).Watch.ReviewsEnabled(); got != c.want {
				t.Errorf("ReviewsEnabled() = %v, want %v", got, c.want)
			}
		})
	}

	path := filepath.Join(t.TempDir(), "workspace.toml")
	if err := os.WriteFile(path, []byte("[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\nreviews = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !res.Config.Watch.Documents || res.Config.Watch.ReviewsEnabled() {
		t.Errorf("documents = true, reviews = false loaded as documents=%v reviews=%v", res.Config.Watch.Documents, res.Config.Watch.ReviewsEnabled())
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "watch") {
			t.Errorf("unexpected warning for [watch] reviews: %s", w)
		}
	}
}
