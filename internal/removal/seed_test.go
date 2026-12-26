package removal

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// bigFile is how many random bytes the seed fixture's first commit carries:
// any fetch that brings main's whole history sends them.
const bigFile = 1 << 20

// seedFixture is a held fixture whose remote is served over https by a server
// that counts what it sends for fetches and can stop answering, and whose
// workspace has a mirror of it.
type seedFixture struct {
	heldFixture
	url    string
	ca     string
	mirror string
	// fetches and sent count the fetch requests answered and their bytes.
	fetches, sent atomic.Int64
	// noFetch refuses every fetch and keeps listing refs; down refuses all.
	noFetch, down atomic.Bool
	// stall lists refs and never answers a fetch, until the caller hangs up.
	stall atomic.Bool
}

type countingWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (w countingWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.n.Add(int64(n))
	return n, err
}

// newSeedFixture makes the fixture with no mirror yet: a test adds the
// remote's early history, calls makeMirror, and goes on.
func newSeedFixture(t *testing.T) *seedFixture {
	t.Helper()
	f := &seedFixture{heldFixture: newHeldFixture(t)}
	gitRun(t, f.remote, "config", "uploadpack.allowFilter", "true")
	gitRun(t, f.remote, "config", "uploadpack.allowAnySHA1InWant", "true")
	body := make([]byte, bigFile*3/4)
	if _, err := rand.Read(body); err != nil {
		t.Fatal(err)
	}
	commitFile(t, f.other, "big.bin", base64.StdEncoding.EncodeToString(body), "a big file")
	gitRun(t, f.other, "push", "-q", "origin", "main")
	gitRun(t, f.clone, "pull", "-q", "origin", "main")

	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{
		Path: git, Args: []string{"http-backend"}, Dir: filepath.Dir(f.remote),
		Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(f.remote), "GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME=" + f.home},
		InheritEnv: []string{"PATH"},
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || f.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		// A fetch's body may arrive compressed, a listing's is too short to.
		if r.Method == http.MethodPost && !bytes.Contains(body, []byte("command=ls-refs")) {
			if f.noFetch.Load() {
				http.Error(w, "no fetch", http.StatusServiceUnavailable)
				return
			}
			if f.stall.Load() {
				<-r.Context().Done()
				return
			}
			f.fetches.Add(1)
			w = countingWriter{w, &f.sent}
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL + "/" + filepath.Base(f.remote)
	f.ca = filepath.Join(filepath.Dir(f.home), "ca.pem")
	writeFile(t, f.ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	return f
}

// makeMirror gives the workspace a mirror of the remote as it is now, laid
// out as niwa does.
func (f *seedFixture) makeMirror(t *testing.T) {
	t.Helper()
	link := mirror.StablePath(f.home, f.root, "app")
	target := filepath.Join(".store", "app-20260101T000000Z-0123abcd")
	f.mirror = filepath.Join(filepath.Dir(link), target)
	if err := os.MkdirAll(filepath.Dir(f.mirror), 0o700); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.home, "clone", "-q", "--mirror", "file://"+f.remote, f.mirror)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if got, err := mirror.LinkedStore(f.home, f.root, "app"); err != nil || got != target {
		t.Fatalf("the workspace's mirror is %q, %v; want %q", got, err, target)
	}
}

// seedPolicy is a pass's policy whose clone URL is the https remote, which
// the clone's origin then names too.
func (f *seedFixture) seedPolicy(t *testing.T) Policy {
	t.Helper()
	gitRun(t, f.clone, "config", "remote.origin.url", f.url)
	p := f.policy(t)
	p.Env.caFile = f.ca
	p.CloneURL = func(name string) (string, bool) { return f.url, name == "app" }
	return p
}

// evaluate judges the unit in a pass of its own, with the server's counts
// started again.
func (f *seedFixture) evaluate(t *testing.T) Verdict {
	t.Helper()
	p := f.seedPolicy(t)
	f.fetches.Store(0)
	f.sent.Store(0)
	return Evaluate(context.Background(), f.unit(), p)
}

// feature puts one commit on a new branch of the clone and returns its id.
func (f *seedFixture) feature(t *testing.T) string {
	t.Helper()
	gitRun(t, f.clone, "checkout", "-q", "-b", "feature")
	return commitFile(t, f.clone, "feature.txt", "f\n", "feature work")
}

// squash lands the feature branch's change on the remote's main as another
// commit.
func (f *seedFixture) squash(t *testing.T) {
	t.Helper()
	commitFile(t, f.other, "feature.txt", "f\n", "squash of feature")
	gitRun(t, f.other, "push", "-q", "origin", "main")
}

// A unit whose work landed as another commit needs every listed ref's commits
// and main's whole history. The mirror holds all of it, so no pass has to
// fetch any.
func TestAPassFetchesNothingAnUpToDateMirrorHolds(t *testing.T) {
	f := newSeedFixture(t)
	f.feature(t)
	f.squash(t)
	f.makeMirror(t)
	for _, pass := range []string{"first", "next"} {
		if v := f.evaluate(t); v.Kind != Reap {
			t.Fatalf("the %s pass: verdict %s %+v; want the landed work held", pass, v.Kind, v.Checks)
		}
		if n := f.fetches.Load(); n != 0 {
			t.Errorf("the %s pass fetches the same commits again: %d fetches, %d bytes, with all of them in the mirror", pass, n, f.sent.Load())
		}
	}
}
