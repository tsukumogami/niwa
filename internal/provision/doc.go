// Package provision creates the instance a session runs in: it finds and
// reconciles the workspace's configuration, sets up the applier, and creates
// the instance under its lock, with the name a dispatch gives one. The
// commands that provision and the library share it.
package provision
