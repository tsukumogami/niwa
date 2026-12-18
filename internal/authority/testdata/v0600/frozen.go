package authority

// This directory is the authority package frozen at niwa v0.60.0, the latest
// release before the pass-on right (tag v0.60.0, commit
// 940fbbed0adb6e94ec7e04580253d6e14fdfcd1d). Every other .go file here is a
// verbatim copy of that commit's internal/authority non-test file of the same
// name; only this file was added. The compatibility tests in
// internal/authority (compat_test.go) read records this build writes
// through its ParseRecord, CurrentGrant, RecordedHeld and MarshalJSON, so the
// guarantee that a host still running v0.60.0 reads a pass-on carrier, its
// workers and its grandchildren as holding nothing more is checked against
// the code that release shipped, not against a description of it.
//
// Don't edit these copies, and don't update them to a later release: they
// stand for what is already installed on hosts. It lives under testdata so
// that go build ./..., go vet ./... and the writer guard leave it alone; only
// the test that imports it compiles it.
