package removal

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// keptFor is keepWith for a check that couldn't be made, with neither of the
// texts that say how a process or a context ended.
func keptFor(t *testing.T, v Verdict, want ...string) {
	t.Helper()
	if v.Kind != Keep {
		t.Errorf("verdict %v; want the instance kept", v.Kind)
	}
	if c := keepWith(t, v, want...); c.Class != KeepCouldNotCheck {
		t.Errorf("%q is class %v; want could-not-check", c.Evidence, c.Class)
	}
	noKeepWith(t, v, "signal: killed")
	noKeepWith(t, v, "context deadline exceeded")
}

// A remote that takes the connection and never lists its refs ends the
// listing's own limit. Nothing about the remote is known then, so the
// instance stays.
func TestAListingThatNeverReturnsKeepsAndSaysHowLongItHad(t *testing.T) {
	saved := networkTimeout
	t.Cleanup(func() { networkTimeout = saved })
	f := newSeedFixture(t)
	f.feature(t)
	f.squash(t)
	silent := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(silent.Close)
	f.url = silent.URL + "/app.git"
	f.ca = filepath.Join(filepath.Dir(f.home), "silent.pem")
	writeFile(t, f.ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: silent.Certificate().Raw})))

	p := f.seedPolicy(t)
	networkTimeout = 700 * time.Millisecond
	keptFor(t, Evaluate(context.Background(), f.unit(), p), "clone URL unreachable: listing its refs timed out after 700ms")
}

// The same instance, stopped by the time its checks share. The remote was
// reached, so it isn't called unreachable.
func TestAFetchTheInstancesTimeEndsNamesThatTime(t *testing.T) {
	f := newSeedFixture(t)
	f.feature(t)
	f.squash(t)
	f.stall.Store(true)
	p := f.seedPolicy(t)
	ctx, cancel := WithLimit(context.Background(), 3*time.Second, LimitInstance)
	defer cancel()
	v := Evaluate(ctx, f.unit(), p)
	keptFor(t, v, "clone URL not checked: fetching its history timed out: the checks of this instance have 3s together")
	noKeepWith(t, v, "unreachable")
}

// A fetch that failed says when the workspace's mirror should have spared it
// and why it didn't. With no mirror, or one that did its part, there is
// nothing to say.
func TestAFailedFetchSaysWhyTheMirrorWasNoHelp(t *testing.T) {
	const about = "the workspace's mirror of it couldn't be used"
	saved := seedLocalLimit
	t.Cleanup(func() { seedLocalLimit = saved })
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, f *seedFixture)
		want  string
	}{
		{"no mirror", func(*testing.T, *seedFixture) {}, ""},
		{"a mirror missing a commit", func(t *testing.T, f *seedFixture) {
			f.makeMirror(t)
			dropObject(t, f.mirror, "main~2", "")
		}, about + ": "},
		{"a mirror too slow to copy", func(t *testing.T, f *seedFixture) {
			f.makeMirror(t)
			seedLocalLimit = time.Millisecond
		}, about + ": copying from it timed out after 1ms"},
	} {
		t.Run(c.name, func(t *testing.T) {
			seedLocalLimit = saved
			f := newSeedFixture(t)
			f.history(t)
			f.feature(t)
			f.squash(t)
			c.setup(t, f)
			f.noFetch.Store(true)
			v := f.evaluate(t)
			if c.want == "" {
				keepWith(t, v, "fetching its history")
				noKeepWith(t, v, about)
				return
			}
			keptFor(t, v, "fetching its history", c.want)
		})
	}
}

// The words niwa list looks for in a stored reason are the ones a limit says,
// and no others.
func TestLimitWordsMatchEveryLimitAndNothingElse(t *testing.T) {
	for _, s := range []LimitScope{LimitStep, LimitInstance, LimitPass} {
		for _, d := range []time.Duration{time.Nanosecond, 1500 * time.Millisecond, 15 * time.Second, 90 * time.Second} {
			text := "reading the index " + (&TimeLimit{D: d, Scope: s}).Error()
			if !limitWords.MatchString(text) || !limitWords.MatchString(text+"; more") {
				t.Errorf("%q isn't read as a time limit", text)
			}
		}
	}
	for _, text := range []string{
		"fatal: unable to access: Connection timed out after 10001 milliseconds",
		"fatal: unable to connect: Connection timed out",
		"the check timed out",
		"reading the index: signal: killed",
		"",
	} {
		if limitWords.MatchString(text) {
			t.Errorf("%q is read as a time limit", text)
		}
	}
}
