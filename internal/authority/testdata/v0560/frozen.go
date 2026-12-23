package authority

// This directory is the authority package frozen at niwa v0.56.0, the release
// before niwa authority change (tag v0.56.0, commit
// 87b546e19c2d1a0faf367450e6cf2e83543470e9). Every other .go file here is a
// verbatim copy of that commit's internal/authority non-test file of the same
// name; only this file was added. The compatibility tests in
// internal/authority (compat_test.go) read records this build writes through
// its ParseRecord, CurrentGrant and MarshalJSON, so the guarantee that an
// older niwa reads a changed record as no wider is checked against the code
// that release shipped, not against a description of it.
//
// Don't edit these copies, and don't update them to a later release: they
// stand for what is already installed on hosts. It lives under testdata so
// that go build ./..., go vet ./... and the writer guard leave it alone; only
// the test that imports it compiles it.
