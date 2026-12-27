// Package gitquiet turns off git's background housekeeping for the git a test
// starts.
//
// A commit, a fetch or a received push may start `git maintenance run --auto`
// or `git gc --auto` in the background. That run takes
// objects/maintenance.lock and rewrites the object store after the command
// that started it has returned, so a test that reads the repository right
// afterwards can see a file appear or go that nothing under test touched.
package gitquiet

import (
	"os"
	"path/filepath"
	"runtime"
)

// Env returns the variables that turn it off, for a git process's environment.
// They name a GIT_CONFIG_COUNT of their own, so put them after os.Environ(),
// and nothing that names one after them.
//
// GIT_CONFIG_COUNT gives the settings to the git itself, over every
// configuration file. Git drops it when it goes on in another repository, as
// the receiving side of a push to a local one does, so GIT_TEMPLATE_DIR also
// writes them into the configuration of each repository the git creates.
func Env() []string {
	return []string{
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false",
		"GIT_CONFIG_KEY_1=gc.auto", "GIT_CONFIG_VALUE_1=0",
		"GIT_TEMPLATE_DIR=" + template(),
	}
}

// template is the directory beside this file. Git only warns about a template
// it can't find, so this panics.
func template() string {
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(file), "template")
	if _, err := os.Stat(filepath.Join(dir, "config")); err != nil {
		panic("gitquiet: no git template beside the source: " + err.Error())
	}
	return dir
}
