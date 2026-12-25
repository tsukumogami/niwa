.PHONY: build test build-test test-tagged test-functional test-deciding-time test-functional-critical test-functional-claude-integration test-functional-mirror-repair test-functional-plugin-release-hold test-authority test-install test-live clean

# Build the niwa binary.
build:
	go build -o niwa ./cmd/niwa

test:
	go test ./...

# Build a test binary for functional tests. The separate target lets the
# functional workflow build once and reuse the artifact across scenarios.
# The niwa_functional tag adds only what the suite's doubles need on macOS
# (internal/vault/infisical/functional_roots_darwin.go); a Linux build is
# unchanged by it.
build-test:
	go build -tags niwa_functional -o niwa-test ./cmd/niwa

# Only one functional suite at a time per checkout. The suite drives real git
# against sandboxes it allocates itself, and two interleaved runs are how the
# harness once committed a working tree onto main. FLOCK is empty where
# util-linux's flock isn't installed (macOS), and the suite then runs unguarded
# — the sandbox is still per-process, so that degrades safely.
FUNCTIONAL_LOCK := $(CURDIR)/.functional-test.lock
FLOCK := $(shell command -v flock >/dev/null 2>&1 && echo flock --nonblock --conflict-exit-code 99 $(FUNCTIONAL_LOCK))
LOCK_HELD = || { st=$$?; if [ $$st -eq 99 ]; then echo "another functional test run holds $(FUNCTIONAL_LOCK); wait for it to finish before starting this one" >&2; exit 1; fi; exit $$st; }

# The full functional suite outruns go test's default 10-minute timeout: a
# full run took about 23 minutes on a developer laptop. Every target that runs
# ./test/functional/... gets this explicit bound instead, with room to spare.
# Override it on the command line, e.g. make test-functional FUNCTIONAL_TIMEOUT=90m.
FUNCTIONAL_TIMEOUT ?= 60m

# Check, without the race detector, how long the session watcher takes to
# decide about 50 sessions. It prints the mean, and fails unless the test
# really ran and passed: go test exits 0 when it is skipped or renamed.
DECIDING_TIME = { out=$$(go test -count=1 -v -run '^TestDecidingIsQuick$$' ./internal/observe/ 2>&1); st=$$?; printf '%s\n' "$$out"; \
	[ $$st -eq 0 ] && printf '%s\n' "$$out" | grep '^--- PASS: TestDecidingIsQuick ' >/dev/null || \
	{ echo "test-deciding-time: TestDecidingIsQuick didn't run and pass" >&2; false; }; }

test-deciding-time:
	@$(DECIDING_TIME)

# Run the unit tests that are built only with the niwa_functional tag, which
# go test ./... leaves out. Their names start with TestFunctional_, which no
# untagged test should use, and their packages are listed here;
# internal/testhook's guard fails for a tagged test that misses either.
# go test exits 0 when nothing matches and when a test skips, so the check also
# fails unless each tagged test passed, by name, and none skipped, a subtest
# included. The tagged files are those go list names only with the tag: the
# listing without it goes in twice, and uniq -u keeps the lines that are there
# once.
TAGGED_TEST_PACKAGES := ./internal/buildinfo ./internal/cli ./internal/testhook ./internal/workspace
TAGGED_TEST_PATTERN := ^TestFunctional_
LIST_TEST_FILES = -f '{{$$d := .Dir}}{{range .TestGoFiles}}{{$$d}}/{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{$$d}}/{{.}}{{"\n"}}{{end}}' ./...
TAGGED_TESTS = { plain=$$(go list $(LIST_TEST_FILES)); all=$$(go list -tags niwa_functional $(LIST_TEST_FILES)); \
	want=$$(printf '%s\n' "$$plain" "$$plain" "$$all" | grep . | sort | uniq -u | tr '\n' '\0' | \
		xargs -0 sed -nE 's/^func ((Test|Example|Fuzz)[A-Za-z0-9_]*).*/\1/p' /dev/null | grep -vx TestMain); \
	out=$$(go test -count=1 -v -tags niwa_functional -run '$(TAGGED_TEST_PATTERN)' $(TAGGED_TEST_PACKAGES) 2>&1); st=$$?; printf '%s\n' "$$out"; \
	passed=$$(printf '%s\n' "$$out" | sed -n 's/^--- PASS: \([^ ]*\) .*/\1/p'); \
	for name in $$want; do printf '%s\n' "$$passed" | grep -qxF "$$name" || \
		{ echo "test-tagged: $$name didn't run and pass" >&2; st=1; }; done; \
	if printf '%s\n' "$$out" | grep '^ *--- SKIP: ' >/dev/null; then echo "test-tagged: a test skipped, and nothing else in CI runs it" >&2; st=1; fi; \
	wanted=$$(printf '%s\n' "$$want" | grep -c .); ran=$$(printf '%s\n' "$$passed" | grep -c .); \
	echo "test-tagged: $$ran tests passed; the tagged files hold $$wanted"; \
	[ $$st -eq 0 ] && [ $$wanted -gt 0 ] && [ $$ran -ge $$wanted ] || { echo "test-tagged: failed" >&2; false; }; }

test-tagged:
	@$(TAGGED_TESTS)

# Run the full functional suite. NIWA_TEST_BINARY points at the prebuilt
# binary; the suite allocates its own sandbox under the system temp dir and
# removes it on exit (set NIWA_TEST_KEEP_SANDBOX to keep it).
#
# It runs the tagged unit tests first, on every platform: CI has no other
# place for them, and build-test has just built niwa with their tag.
# On Linux it then checks the deciding time: CI's unit tests all run under
# the race detector, so this is where CI checks that limit. No failure of the
# three stops the others, and the target then fails and names what failed.
# The checks aren't run through $$(MAKE): make -n would then run this whole line,
# the suite included. They run before the suite's lock is tried, so a second run
# in this checkout makes them first and is refused after that.
test-functional: build-test
	@failed=; \
	$(TAGGED_TESTS) || failed="test-tagged"; \
	if [ "$$(uname -s)" = Linux ]; then $(DECIDING_TIME) || failed="$${failed:+$$failed and }test-deciding-time"; fi; \
	( $(FLOCK) env NIWA_TEST_BINARY=$(CURDIR)/niwa-test \
	go test -v -timeout $(FUNCTIONAL_TIMEOUT) ./test/functional/... $(LOCK_HELD) ) || failed="$${failed:+$$failed and }the functional suite"; \
	[ -z "$$failed" ] || { echo "test-functional: failed: $$failed" >&2; exit 1; }

# Run only scenarios tagged @critical — fast feedback for core flows.
test-functional-critical: build-test
	$(FLOCK) env NIWA_TEST_BINARY=$(CURDIR)/niwa-test \
	NIWA_TEST_TAGS=@critical \
	go test -v -timeout $(FUNCTIONAL_TIMEOUT) ./test/functional/... $(LOCK_HELD)

# Run only the @claude-integration scenario. This is a hand-run check: no CI job
# runs it. It starts real, billed claude sessions, so it needs the claude CLI on
# PATH and either that CLI's own login or ANTHROPIC_API_KEY.
# NIWA_TEST_REQUIRE_CLAUDE makes a scenario that didn't run fail the target.
test-functional-claude-integration: build-test
	$(FLOCK) env NIWA_TEST_BINARY=$(CURDIR)/niwa-test NIWA_TEST_TAGS=@claude-integration NIWA_TEST_REQUIRE_CLAUDE=1 go test -v -count=1 -timeout $(FUNCTIONAL_TIMEOUT) ./test/functional/... $(LOCK_HELD)

# Run the mirror-repair features: a deleted host mirror restored by an
# ordinary command, with borrowers niwa create makes in the test build,
# a mirror whose repo URL changes spelling or remote, the old stores a
# restore keeps until no clone on disk names them, and the mirror's network
# calls keeping the user's remote-access variables (a remote reached only
# through GIT_SSH_COMMAND among them). The full suite runs them too; this is
# the reviewer's one-line check.
test-functional-mirror-repair: build-test
	$(FLOCK) env NIWA_TEST_BINARY=$(CURDIR)/niwa-test NIWA_TEST_PATHS=features/mirror-repair.feature:features/mirror-remote-identity.feature:features/mirror-retention.feature:features/mirror-network-env.feature \
	go test -v -count=1 -timeout $(FUNCTIONAL_TIMEOUT) -run TestFeatures ./test/functional/... $(LOCK_HELD)

# Run the plugin-release-hold feature: each github marketplace release held
# once per workspace on the host, instances linking to it. The full suite runs
# it too; this is the reviewer's one-line check.
test-functional-plugin-release-hold: build-test
	$(FLOCK) env NIWA_TEST_BINARY=$(CURDIR)/niwa-test NIWA_TEST_PATHS=features/plugin-release-hold.feature \
	go test -v -count=1 -timeout $(FUNCTIONAL_TIMEOUT) -run TestFeatures ./test/functional/... $(LOCK_HELD)

# Run the authority tests: the internal/authority package in full, the
# authority tests of the packages that call it (and the static checks on
# docs/guides/authority-grants.md), then the authority features, the
# gate-contract scenarios that run the guide's reference checks among them.
# A local shortcut: CI runs all of these through the Test job's go test and
# make test-functional, where TestCI_AuthorityRunsWithoutKoto fails if koto
# resolves on PATH. Run it with koto off PATH to check the same thing here.
# The unit tests are picked by name, so
# a new authority test whose name matches none of these patterns is left out
# of this target (go test -race ./... still runs it); name it to match or
# extend the pattern.
AUTHORITY_UNIT_TESTS := Authority|FindInstance|SelectDispatch|^TestShow|^TestDecide|^TestCheck|CapturePending|CaptureWindow|DispatcherCap|CapByDispatcher
AUTHORITY_FEATURES := features/authority-policy.feature:features/dispatch-authority.feature:features/authority-read.feature:features/authority-gate-contract.feature:features/authority-check.feature:features/authority-check-capture.feature:features/authority-never-wider.feature:features/authority-pass-on.feature
# The two tests that run the niwa binary. Without NIWA_TEST_BINARY they fail
# under CI and skip elsewhere, so the unit step leaves them out by name; the
# TestFeatures step after it runs the authority scenarios with the binary.
FUNCTIONAL_BINARY_TESTS := ^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$$

test-authority: build-test
	go test -race -count=1 ./internal/authority/...
	@echo "functional suite not run: covered by the TestFeatures line below"
	go test -race -count=1 -run '$(AUTHORITY_UNIT_TESTS)' -skip '$(FUNCTIONAL_BINARY_TESTS)' ./internal/cli/ ./internal/config/ ./internal/workspace/ ./test/functional/
	$(FLOCK) env NIWA_TEST_BINARY=$(CURDIR)/niwa-test NIWA_TEST_PATHS=$(AUTHORITY_FEATURES) \
	go test -v -count=1 -timeout $(FUNCTIONAL_TIMEOUT) -run TestFeatures ./test/functional/... $(LOCK_HELD)

# Run only install-path integration scenarios. Proves that `niwa shell-init`
# output contains the wrapper + cobra completion function (the bake target
# for the tsuku recipe) and that sourcing install.sh's env file in a fresh
# bash makes `niwa __complete` dispatch correctly.
test-install: build-test
	$(FLOCK) env NIWA_TEST_BINARY=$(CURDIR)/niwa-test NIWA_TEST_PATHS=features/install-integration.feature go test -v -timeout $(FUNCTIONAL_TIMEOUT) ./test/functional/... $(LOCK_HELD)

# Run the gated live dispatch lifecycle test. It is behind the `live` build tag
# and runs the REAL claude lifecycle (init -> dispatch -> assert instance +
# session -> stop -> reap -> assert destroyed), so it executes only on a machine
# with a usable `claude` and a local subscription. The test skips itself when no
# `claude` is on PATH, and -count=1 defeats Go's test cache so a live run is
# never served from a cached result.
test-live:
	go test -tags live -count=1 -v ./test/live/...

clean:
	rm -f niwa niwa-test
