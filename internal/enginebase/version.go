package enginebase

import (
	"runtime/debug"
	"strings"

	"github.com/tsukumogami/niwa/internal/buildinfo"
)

// modulePath is niwa's module path, as the build information names it.
const modulePath = "github.com/tsukumogami/niwa"

// Version is the version an engine stamps on what it writes. In niwa's own
// binary it's the build's version. In a program that uses niwa as a library
// it's the version of the niwa module the program was built with, written as
// that release's binary writes its own.
func Version() string {
	info, ok := debug.ReadBuildInfo()
	return version(info, ok, buildinfo.Version)
}

// version is Version for one build's information; own is the version of a
// build whose main module is niwa.
func version(info *debug.BuildInfo, ok bool, own func() string) string {
	if !ok || info.Main.Path == modulePath {
		return own()
	}
	for _, dep := range info.Deps {
		if dep.Path != modulePath {
			continue
		}
		if dep.Replace != nil {
			// The code built is the replacement's, not the version required.
			dep = dep.Replace
		}
		if dep.Version != "" && dep.Version != "(devel)" {
			// The release build stamps its tag without the leading v.
			return strings.TrimPrefix(dep.Version, "v")
		}
		return "dev"
	}
	// The build information names no niwa module: its main module's version
	// is another program's, so nothing here is niwa's.
	return "unknown"
}
