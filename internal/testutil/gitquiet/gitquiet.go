// Package gitquiet turns off git's background housekeeping for the git a test
// starts.
//
// A commit, a fetch or a received push may start `git maintenance run --auto`
// or `git gc --auto` in the background. That run takes
// objects/maintenance.lock and rewrites the object store after the command
// that started it has returned, so a test that reads the repository right
// afterwards can see a file appear or go that nothing under test touched.
package gitquiet

// Env returns the variables that turn it off, for a git process's environment.
// They name a GIT_CONFIG_COUNT of their own, so put them after os.Environ(),
// and nothing that names one after them.
//
// Git reads them over every configuration file, but drops them when it goes on
// in another repository, as the receiving side of a push to a local one does.
// That side still starts a run of its own, unless the repository's own
// configuration has receive.autogc=false. So set that in a repository a test
// pushes to and then walks, copies or clones by its path.
func Env() []string {
	return []string{
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false",
		"GIT_CONFIG_KEY_1=gc.auto", "GIT_CONFIG_VALUE_1=0",
	}
}
