// Package enginebase holds what niwa's commands and its exported library both
// need before they read a workspace: the home directory, the registry, how an
// agent is launched, the checks on a session id and an instance name, the
// error that carries a reason, and the cleaning of text for a caller.
//
// It stays small and near the bottom: imports_test.go lists the niwa packages
// it may import, and internal/workspace isn't one of them.
package enginebase
