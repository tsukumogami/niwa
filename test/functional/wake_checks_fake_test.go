package functional

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// wakeChecksForge is a fake GitHub for the wake pass's checks scenario. It
// serves one open pull request, acme/app#7, whose token can't read check
// runs, so niwa takes the Actions fallback: one workflow run at the head with
// one job named build, in progress until finish is called. Every request's
// path is recorded, and anything else is answered 404.
type wakeChecksForge struct {
	srv *httptest.Server

	mu       sync.Mutex
	paths    []string
	finished bool
}

// wakeChecksToken is the fake token the scenario hands niwa; the fake
// answers 401 to any other.
const wakeChecksToken = "gho_fake_functional_wake_checks"

const wakeChecksHead = "7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a"

func newWakeChecksForge() *wakeChecksForge {
	f := &wakeChecksForge{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

func (f *wakeChecksForge) finish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finished = true
}

// requestsUnder counts the recorded requests whose path starts with prefix.
func (f *wakeChecksForge) requestsUnder(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, p := range f.paths {
		if strings.HasPrefix(p, prefix) {
			n++
		}
	}
	return n
}

func (f *wakeChecksForge) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer "+wakeChecksToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	status := "in_progress"
	if f.finished {
		status = "completed"
	}
	base := "/repos/acme/app"
	switch r.URL.Path {
	case base + "/pulls/7":
		fmt.Fprintf(w, `{"state":"open","head":{"sha":%q}}`, wakeChecksHead)
	case base + "/commits/" + wakeChecksHead + "/check-runs":
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
	case base + "/actions/runs":
		if r.URL.Query().Get("head_sha") != wakeChecksHead {
			fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
			return
		}
		fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":1,"status":%q}]}`, status)
	case base + "/actions/runs/1/jobs":
		fmt.Fprintf(w, `{"total_count":1,"jobs":[{"name":"build","status":%q}]}`, status)
	case base + "/commits/" + wakeChecksHead + "/status":
		fmt.Fprint(w, `{"state":"pending","statuses":[]}`)
	default:
		http.NotFound(w, r)
	}
}
