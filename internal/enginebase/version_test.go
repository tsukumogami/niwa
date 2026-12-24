package enginebase

import (
	"runtime/debug"
	"testing"

	"github.com/tsukumogami/niwa/internal/buildinfo"
)

func TestVersion_NamesNiwasOwnVersion(t *testing.T) {
	host := func(dep *debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{
			Main: debug.Module{Path: "example.com/host", Version: "v9.9.9"},
			Deps: []*debug.Module{{Path: "example.com/other", Version: "v8.8.8"}, dep},
		}
	}
	own := func() string { return "own" }
	for name, tc := range map[string]struct {
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		"niwa's binary":      {&debug.BuildInfo{Main: debug.Module{Path: modulePath, Version: "v1.2.3"}}, true, "own"},
		"no build info":      {nil, false, "own"},
		"a release":          {host(&debug.Module{Path: modulePath, Version: "v1.2.3"}), true, "1.2.3"},
		"a replaced version": {host(&debug.Module{Path: modulePath, Version: "v1.2.3", Replace: &debug.Module{Path: modulePath, Version: "v1.3.0"}}), true, "1.3.0"},
		"a replacing folder": {host(&debug.Module{Path: modulePath, Version: "v1.2.3", Replace: &debug.Module{Path: "../niwa"}}), true, "dev"},
		"a Go workspace":     {host(&debug.Module{Path: modulePath, Version: "(devel)"}), true, "dev"},
		"no niwa module":     {host(&debug.Module{Path: "example.com/third", Version: "v1.0.0"}), true, "unknown"},
	} {
		if got := version(tc.info, tc.ok, own); got != tc.want {
			t.Errorf("%s: version = %q, want %q", name, got, tc.want)
		}
	}
	// A test of this module has niwa as its main module, as its binary does.
	if got, want := Version(), buildinfo.Version(); got != want {
		t.Errorf("Version = %q in niwa's own build, want %q", got, want)
	}
}
