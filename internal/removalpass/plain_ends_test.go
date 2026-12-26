package removalpass

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A request its time limit ended reads as the context's own error, whether
// the answer never began or broke off, and without the words of the limit:
// the scan adds those, and a stored answer goes to units with other limits.
func TestRemovalGitHubClient_AnEndedRequestIsTheContextsError(t *testing.T) {
	const limit = "the first unit's limit ended"
	for _, tc := range []struct {
		name   string
		answer func(w http.ResponseWriter)
	}{
		{"no answer", func(http.ResponseWriter) {}},
		{"half an answer", func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"fork": `))
			w.(http.Flusher).Flush()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				tc.answer(w)
				<-r.Context().Done()
			})
			ctx, cancel := context.WithTimeoutCause(context.Background(), 300*time.Millisecond, errors.New(limit))
			defer cancel()
			l := newPullLookups(VerdictRequestLimit)
			_, first := l.forge("ws-a", testToken).HeadPR(ctx, "acme", "widget", "feat-x")
			_, second := l.forge("ws-b", testToken).HeadPR(context.Background(), "acme", "widget", "feat-x")
			if got := gh.asked(); len(got) != 1 {
				t.Fatalf("sent %q, want the one question both units share", got)
			}
			for unit, err := range map[string]error{"the unit that asked": first, "the unit that shares its answer": second} {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("%s got %v, want context.DeadlineExceeded", unit, err)
				} else if strings.Contains(err.Error(), limit) {
					t.Errorf("%s got %q, which has the first unit's limit in it", unit, err)
				}
			}
		})
	}
}
