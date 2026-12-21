package authority

// CheckGlobWritePattern returns why a glob_writes entry is refused, or ""
// when it may be used.
func CheckGlobWritePattern(pattern string) string { return "" }

// MatchGlobWrite reports whether the glob_writes entry pattern names the
// directory rel, given as its components relative to the instance root, or
// one above it.
func MatchGlobWrite(pattern string, rel []string) bool { return false }

// RoleGlobWritesFor returns the glob_writes entries of the named roles as p
// declares them now.
func RoleGlobWritesFor(p Policy, roles []string, source string) []RoleWrite { return nil }

// DeclaredRoleGlobWrites returns every declared role's glob_writes entries.
func DeclaredRoleGlobWrites(p Policy) []RoleWrite { return nil }
