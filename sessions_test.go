package niwa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// documentOnly lists the members of the sessions document that no exported
// field has, each with the reason. A member a program needs to act on the
// answer correctly gets a field instead.
var documentOnly = map[string]string{
	"schema": "names the document's format, which only a reader of the JSON needs",

	"sessions.session.held_for_person.attribution.kind":     "who set the hold; the hold stands whoever set it",
	"sessions.session.held_for_person.attribution.session":  "who set the hold; the hold stands whoever set it",
	"sessions.session.held_for_person.attribution.evidence": "how niwa placed whoever set the hold",

	"sessions.mode.via":                  "how a change of mode arrived; the mode is in force either way",
	"sessions.mode.set_at":               "when the mode was set; the listing gives the current one",
	"sessions.mode.attribution.kind":     "repeats what ModeSetBy and ModeUnverified say",
	"sessions.mode.attribution.session":  "which session set the mode",
	"sessions.mode.attribution.evidence": "how niwa placed whoever set the mode",
	"sessions.mode.reason":               "says the mode wasn't recorded at dispatch, as ModeSetBy does",
	"sessions.mode.answered.answer":      "what the workspace's own command last said; the mode in force is Mode",
	"sessions.mode.answered.basis":       "describes the workspace command's answer",
	"sessions.mode.answered.holder":      "describes the workspace command's answer",
	"sessions.mode.answered.source":      "describes the workspace command's answer",
	"sessions.mode.answered.at":          "describes the workspace command's answer",
	"sessions.mode.answered.cant_tell":   "describes the workspace command's answer",
	"sessions.mode.answered.detail":      "describes the workspace command's answer",

	"sessions.activity.last_unattributed_at": "a turn niwa can't give to a person, so it never says one was active",
	"sessions.activity.unattributed_reason":  "why last_unattributed_at is missing",

	"sessions.wake.wait_id": "names a record of the wait's owner",
	"sessions.wake.since":   "when the wake entered its state",

	"sessions.review.title":            "text for a person; ReviewRequest and ReviewURL name the review",
	"sessions.review.drafted_commit":   "describes the draft, which is read with niwa watch draft",
	"sessions.review.head_commit":      "describes the draft, which is read with niwa watch draft",
	"sessions.review.has_draft":        "describes the draft, which is read with niwa watch draft",
	"sessions.review.draft_unreadable": "describes the draft, which is read with niwa watch draft",
	"sessions.review.need_reason":      "why ReviewNeed is unavailable",
	"sessions.review.note":             "advice for a person at a terminal",
}

// Every member of the document the command prints has an exported field, or
// is on the documentOnly list. The test changes one member at a time and
// looks whether any exported field changed with it.
func TestEveryDocumentMemberIsProjectedOrListed(t *testing.T) {
	n := 0
	var doc sessionlist.Document
	fill(reflect.ValueOf(&doc).Elem(), &n)
	before := exported(doc)

	seen := map[string]bool{}
	leaves(reflect.ValueOf(&doc).Elem(), "", func(name string, v reflect.Value) {
		seen[name] = true
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		if v.Kind() == reflect.Bool {
			v.SetBool(!v.Bool())
		} else {
			fill(v, &n)
		}
		projected := exported(doc) != before
		v.Set(old)

		reason, listed := documentOnly[name]
		switch {
		case !projected && !listed:
			t.Errorf("the document's member %s has no exported field and isn't on the documentOnly list", name)
		case projected && listed:
			t.Errorf("the document's member %s has an exported field and is on the documentOnly list", name)
		case listed && reason == "":
			t.Errorf("the documentOnly list gives no reason for %s", name)
		}
	})
	for name := range documentOnly {
		if !seen[name] {
			t.Errorf("the documentOnly list names %s, which the document doesn't have", name)
		}
	}
}

// exported is every exported field of doc's projection, as text.
func exported(doc sessionlist.Document) string {
	l := project(doc)
	return fmt.Sprintf("%+v %+v", l.Workspaces, l.Sessions)
}

// fill sets v to a value no other call gives it, and gives every pointer and
// slice one element. Each string is a time, so a member that holds one reads.
func fill(v reflect.Value, n *int) {
	switch v.Kind() {
	case reflect.String:
		*n++
		v.SetString(time.Unix(int64(*n)*3600, 0).UTC().Format(time.RFC3339))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), n)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), n)
	case reflect.Struct:
		for i := range v.NumField() {
			fill(v.Field(i), n)
		}
	default:
		panic("the document has a member of kind " + v.Kind().String() + ", which this test doesn't fill")
	}
}

// leaves calls fn for each member of the document that holds no other.
func leaves(v reflect.Value, name string, fn func(string, reflect.Value)) {
	switch v.Kind() {
	case reflect.Pointer:
		leaves(v.Elem(), name, fn)
	case reflect.Slice:
		leaves(v.Index(0), name, fn)
	case reflect.Struct:
		for i := range v.NumField() {
			tag, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			if tag == "-" {
				continue
			}
			leaves(v.Field(i), strings.TrimPrefix(name+"."+tag, "."), fn)
		}
	default:
		fn(name, v)
	}
}

const (
	token  = "ghp_0123456789abcdefghijklmnopqrstuvwxyz"
	escape = "\x1b[31m"
)

// Text from a file comes back with credentials and terminal escapes removed
// and cut to a length, in a field, a warning and an error alike.
func TestTextIsCleaned(t *testing.T) {
	planted := escape + "a " + token + strings.Repeat(" b", 5000)
	keep := sessionlist.List
	defer func() { sessionlist.List = keep }()
	sessionlist.List = func(_ context.Context, o sessionlist.Options) (sessionlist.Document, error) {
		fmt.Fprintf(o.Warnings, "niwa: warning: %s\nniwa: warning: second\n", planted)
		return sessionlist.Document{
			Workspaces: []sessionlist.Workspace{{Root: "/w", Names: []string{planted}, State: "ok"}},
			Sessions:   []sessionlist.Row{{Session: clidoc.Session{SessionName: planted}}},
		}, nil
	}
	l, err := ListSessions(t.Context(), SessionsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Warnings) != 2 {
		t.Fatalf("got the warnings %q, want one for each line", l.Warnings)
	}
	sessionlist.List = func(context.Context, sessionlist.Options) (sessionlist.Document, error) {
		return sessionlist.Document{}, errors.New(planted)
	}
	_, err = ListSessions(t.Context(), SessionsOptions{})
	if err == nil {
		t.Fatal("got no error")
	}
	for what, got := range map[string]string{
		"warning": l.Warnings[0], "workspace name": l.Workspaces[0].Names[0], "session name": l.Sessions[0].Name, "error": err.Error(),
	} {
		if strings.Contains(got, token) || strings.Contains(got, "\x1b") || len(got) > 3000 || !strings.Contains(got, "a [redacted]") {
			t.Errorf("the %s came back as %.200q (%d bytes)", what, got, len(got))
		}
	}
}

// An engine's reason comes back in the error, failed stands for an error
// with none, and an ended context can be told from a failure.
func TestErrorCarriesTheReason(t *testing.T) {
	for _, c := range []struct {
		err          error
		reason, text string
		is           error
	}{
		{enginebase.Refuse(clidoc.ReasonWorkspaceUnknown, "no workspace %s", "/x"), "workspace-unknown", "niwa: no workspace /x", nil},
		{errors.New("broken"), "failed", "niwa: broken", nil},
		{fmt.Errorf("reading: %w", context.Canceled), "failed", "niwa: context canceled", context.Canceled},
		{context.DeadlineExceeded, "failed", "niwa: context deadline exceeded", context.DeadlineExceeded},
	} {
		err := newError(c.err)
		var e *Error
		if !errors.As(err, &e) || e.Reason != c.reason || err.Error() != c.text || (c.is != nil && !errors.Is(err, c.is)) {
			t.Errorf("newError(%v) = %#v (%v), want the reason %s and %q", c.err, err, err, c.reason, c.text)
		}
	}
}

func TestAnEndedContextIsAnError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if l, err := ListSessions(ctx, SessionsOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("ListSessions returned %v and %v after its context ended", l, err)
	}
}

// Calls made at the same time each give what a call alone gives.
func TestCallsAtTheSameTime(t *testing.T) {
	for _, kv := range fixturews.New(t).Env() {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
	for _, name := range []string{"XDG_CONFIG_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(name, "")
	}
	list := func() string {
		l, err := ListSessions(context.Background(), SessionsOptions{})
		if err != nil {
			t.Error(err)
			return ""
		}
		var doc strings.Builder
		if err := l.WriteJSON(&doc); err != nil {
			t.Error(err)
		}
		return doc.String()
	}
	want := list()
	if !strings.Contains(want, `"sessions":[{`) {
		t.Fatalf("a call alone listed no session:\n%s", want)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if got := list(); got != want {
				t.Errorf("a call among others gave\n%s\nand one alone gave\n%s", got, want)
			}
		})
	}
	wg.Wait()
}

// Changing an exported field doesn't change the document.
func TestWriteJSONWritesTheDocument(t *testing.T) {
	doc := sessionlist.Document{
		Schema:     clidoc.KindSessionList,
		Workspaces: []sessionlist.Workspace{{Root: "/w", Names: []string{"a"}, State: "ok"}},
		Sessions:   []sessionlist.Row{},
	}
	l := project(doc)
	l.Workspaces[0].Root, l.Workspaces[0].Names[0] = "/changed", "changed"
	var got strings.Builder
	if err := l.WriteJSON(&got); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want)+"\n" {
		t.Errorf("WriteJSON wrote %s, want %s", got.String(), want)
	}
}
