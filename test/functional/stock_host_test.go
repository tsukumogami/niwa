package functional

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// stockHostEnv turns TestStockHostRemoval on. It needs docker and, the first
// time, the network to build its images, so a plain go test leaves it out.
const stockHostEnv = "NIWA_STOCK_HOST_TEST"

// stockHostDockerfile is a stock Ubuntu with an account alice whose own group
// has no other member. Installing libnss-systemd writes the default
// "files systemd" into nsswitch.conf.
const stockHostDockerfile = `FROM ubuntu:24.04
RUN export DEBIAN_FRONTEND=noninteractive; apt-get update -qq && \
  apt-get install -y -qq --no-install-recommends bash git jq python3 libnss-systemd systemd PACKAGES >/dev/null && \
  useradd -m -u 1500 alice && useradd -m -u 1600 bob && \
  grep -E '^group:.*systemd' /etc/nsswitch.conf && CHECK
`

// TestStockHostRemoval runs stockhost/removal.feature as alice in containers
// set up as Ubuntu sets a host up: once as installed, once with sssd's
// packages installed and no domain configured, and once with an entry in
// /etc/userdb. The niwa and the suite in the containers are this checkout's.
func TestStockHostRemoval(t *testing.T) {
	if os.Getenv(stockHostEnv) != "1" {
		t.Skip("stock host containers not run: " + stockHostEnv + " isn't 1")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("this test needs docker: ", err)
	}
	// NIWA_STOCK_HOST_NAME starts the containers' names, so that on a shared
	// host it shows whose they are.
	prefix := os.Getenv("NIWA_STOCK_HOST_NAME")
	if prefix == "" {
		prefix = "niwa-stock-host"
	}

	// The account in the container reads these, so they are open to others.
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	feature, err := os.ReadFile("stockhost/removal.feature")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "removal.feature"), feature, 0o644); err != nil {
		t.Fatal(err)
	}
	stockHostRun(t, "", "go", "build", "-tags", "niwa_functional", "-o", filepath.Join(dir, "niwa"), "../../cmd/niwa")
	stockHostRun(t, "", "go", "test", "-c", "-o", filepath.Join(dir, "functional.test"), ".")

	for _, c := range []struct {
		name, packages, check, setup, tag string
	}{
		{name: "as-installed", check: "true", setup: "true", tag: "@no-other-member"},
		{
			name: "sssd-without-a-domain", packages: "sssd libnss-sss",
			check: `grep -E '^group:.*sss' /etc/nsswitch.conf`, setup: "true", tag: "@no-other-member",
		},
		{
			name: "userdb-entry", check: "true",
			setup: "mkdir -p /etc/userdb && touch /etc/userdb/bob:alice.membership", tag: "@userdb-entry",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			image := "niwa-stock-host-test:" + c.name
			dockerfile := strings.NewReplacer("PACKAGES", c.packages, "CHECK", c.check).Replace(stockHostDockerfile)
			stockHostRun(t, dockerfile, "docker", "build", "-q", "-t", image, "-")
			out := stockHostRun(t, "", "docker", "run", "--rm", "--name", prefix+"-"+c.name+"-"+strconv.Itoa(os.Getpid()),
				"--network", "none", "--pids-limit", "300", "--memory", "2g",
				"-v", dir+":/t:ro", image, "bash", "-c", c.setup+` && exec runuser -u alice -- env -i \
				HOME=/home/alice USER=alice PATH=/usr/local/bin:/usr/bin:/bin LANG=C.UTF-8 \
				NIWA_TEST_BINARY=/t/niwa NIWA_TEST_PATHS=/t/removal.feature NIWA_TEST_TAGS=`+c.tag+` \
				/t/functional.test -test.v -test.run '^TestFeatures$'`)
			// Not godog's own summary, which it prints in colour.
			if strings.Count(out, "--- PASS: TestFeatures/") != 1 {
				t.Fatalf("the scenario didn't run and pass:\n%s", out)
			}
		})
	}
}

// stockHostRun runs one command with stdin and gives its output; a failure
// ends the test with it.
func stockHostRun(t *testing.T, stdin, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, args[0], err, out.String())
	}
	return out.String()
}
