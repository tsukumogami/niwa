package niwa

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// launchOf is what ReadLaunchRecords returns for s.
func launchOf(s fixturews.Session) LaunchRecord {
	return LaunchRecord{DispatchID: s.DispatchID, Instance: s.Instance, Agent: "claude", SessionID: s.ID}
}

// texts is every string and byte slice reachable from v, unexported fields
// included.
func texts(v reflect.Value) []string {
	var found []string
	switch v.Kind() {
	case reflect.String:
		return []string{v.String()}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return texts(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return []string{string(v.Bytes())}
		}
		for i := range v.Len() {
			found = append(found, texts(v.Index(i))...)
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			found = append(append(found, texts(key)...), texts(v.MapIndex(key))...)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			found = append(found, texts(v.Field(i))...)
		}
	}
	return found
}

// Each dispatch has one record, and nothing in it is the caller key the file
// holds.
func TestLaunchRecords(t *testing.T) {
	w := inside(t)
	for root, sessions := range map[string][]fixturews.Session{w.Root: {w.Running, w.Stopped}, w.Other: {w.OtherSession}} {
		got, err := ReadLaunchRecords(t.Context(), root)
		must(t, err)
		var want []LaunchRecord
		for _, s := range sessions {
			want = append(want, launchOf(s))
		}
		if !slices.Equal(got.Records, want) || len(got.Unread) != 0 {
			t.Errorf("%s: got %+v, want the records %+v and none unread", root, *got, want)
		}
		encoded, err := json.Marshal(got)
		must(t, err)
		held := append(texts(reflect.ValueOf(got)), string(encoded))
		if len(held) != 4*len(sessions)+1 {
			t.Fatalf("the walk found %d texts, so it misses some: %q", len(held), held)
		}
		for _, s := range sessions {
			file, err := os.ReadFile(fixturews.LaunchPath(s))
			must(t, err)
			if s.CallerKey == "" || !strings.Contains(string(file), s.CallerKey) {
				t.Fatalf("%s: the launch record's file doesn't hold the caller key:\n%s", s.Instance, file)
			}
			for _, text := range held {
				if strings.Contains(text, s.CallerKey) {
					t.Errorf("%s: the caller key came back in %q", s.Instance, text)
				}
			}
		}
	}
}

// A refresh of the configuration moves .niwa aside and leaves the store.
func TestLaunchRecordsDuringARefresh(t *testing.T) {
	w := inside(t)
	config := filepath.Join(w.Root, ".niwa")
	must(t, os.Rename(config, config+".prev"))
	got, err := ReadLaunchRecords(t.Context(), w.Root)
	must(t, err)
	if want := []LaunchRecord{launchOf(w.Running), launchOf(w.Stopped)}; !slices.Equal(got.Records, want) {
		t.Errorf("got %+v, want %+v", got.Records, want)
	}
}

// A record whose instance name or session id isn't one comes back without it.
func TestLaunchRecordThatNamesNoInstanceOrSession(t *testing.T) {
	w := inside(t)
	path := fixturews.LaunchPath(w.Running)
	body, err := os.ReadFile(path)
	must(t, err)
	want := []LaunchRecord{{DispatchID: w.Running.DispatchID, Agent: "claude"}, launchOf(w.Stopped)}
	for _, name := range []string{"../elsewhere", `fixture\u001b[2J`} {
		damaged := strings.NewReplacer(w.Running.Instance, name, w.Running.ID, "../"+w.Running.ID).Replace(string(body))
		must(t, os.WriteFile(path, []byte(damaged), 0o600))
		got, err := ReadLaunchRecords(t.Context(), w.Root)
		must(t, err)
		if !slices.Equal(got.Records, want) || len(got.Unread) != 0 {
			t.Errorf("name %s: got %+v, want the records %+v", name, *got, want)
		}
	}
}

func TestLaunchRecordsOfAWorkspaceThatLaunchedNothing(t *testing.T) {
	w := inside(t)
	for _, leave := range []func(string) error{func(dir string) error { return os.Mkdir(dir, 0o700) }, func(string) error { return nil }} {
		must(t, os.RemoveAll(workspace.LaunchDir(w.Root)))
		must(t, leave(workspace.LaunchDir(w.Root)))
		if l, err := ReadLaunchRecords(t.Context(), w.Root); err != nil || len(l.Records)+len(l.Unread) != 0 {
			t.Errorf("got %+v and %v, want an empty list", l, err)
		}
	}
}

func TestLaunchRecordRefusals(t *testing.T) {
	w := inside(t)
	t.Chdir(filepath.Dir(w.Root))
	for name, root := range map[string]string{
		"empty": "", "relative": filepath.Base(w.Root), "no workspace": filepath.Dir(w.Root), "nothing there": w.Root + "-absent",
	} {
		if l, err := ReadLaunchRecords(t.Context(), root); l != nil || reasonOf(err) != "workspace-unknown" {
			t.Errorf("%s: got %v and %v, want the reason workspace-unknown", name, l, err)
		}
	}
	for name, damage := range map[string]func(store string){
		"another mode": func(store string) { must(t, os.Chmod(store, 0o755)) },
		"a symlink": func(store string) {
			must(t, os.Rename(store, store+"-real"))
			must(t, os.Symlink(store+"-real", store))
		},
		"a file": func(store string) {
			must(t, os.RemoveAll(store))
			must(t, os.WriteFile(store, nil, 0o600))
		},
	} {
		w := fixturews.New(t)
		damage(workspace.LaunchDir(w.Root))
		if l, err := ReadLaunchRecords(t.Context(), w.Root); l != nil || reasonOf(err) != "failed" {
			t.Errorf("%s: got %v and %v, want an error alone", name, l, err)
		}
	}
}

// A file that gives no record is named beside the records, with a word that
// says why.
func TestUnreadLaunchRecords(t *testing.T) {
	w := inside(t)
	const planted = "planted text"
	id := func(n int) string { return fmt.Sprintf("a0000000-0000-4000-8000-%012d", n) }
	path := func(name string) string { return filepath.Join(workspace.LaunchDir(w.Root), name) }
	record := func(n int, schema, more string) string {
		return fmt.Sprintf(`{"schema":%q,"dispatch_id":%q,"session_name":%q%s}`, schema, id(n), planted, more)
	}
	name, version, _ := strings.Cut(workspace.LaunchRecordSchema, "/v")
	if version != "1" {
		t.Fatalf("launch records have the schema %s; this test writes the next one as v2", workspace.LaunchRecordSchema)
	}
	later := name + "/v2"
	want := []UnreadRecord{}
	for n, c := range []struct{ body, reason string }{
		{planted, UnreadMalformed},
		{"null", UnreadMalformed},
		{record(2, workspace.LaunchRecordSchema, "")[:60], UnreadMalformed},
		{record(3, planted, ""), UnreadMalformed},
		{record(99, workspace.LaunchRecordSchema, ""), UnreadMalformed},
		{record(5, later, ""), UnreadLater},
		// A later niwa may give a member another type.
		{record(6, later, `,"env":"`+planted+`"`), UnreadLater},
		{planted + strings.Repeat(" ", 1<<20), UnreadTooLarge},
	} {
		must(t, os.WriteFile(path(id(n)+".json"), []byte(c.body), 0o600))
		want = append(want, UnreadRecord{Name: id(n) + ".json", Reason: c.reason, LaterNiwa: c.reason == UnreadLater})
	}
	must(t, os.Symlink(fixturews.LaunchPath(w.Running), path(id(20)+".json")))
	must(t, os.WriteFile(path(id(21)+".json"), []byte(planted), 0o644))
	must(t, os.WriteFile(path("notes.txt"), []byte(planted), 0o600))
	want = append(want, UnreadRecord{Name: id(20) + ".json", Reason: UnreadFileChecks},
		UnreadRecord{Name: id(21) + ".json", Reason: UnreadFileChecks}, UnreadRecord{Name: "notes.txt", Reason: UnreadName})

	got, err := ReadLaunchRecords(t.Context(), w.Root)
	must(t, err)
	if records := []LaunchRecord{launchOf(w.Running), launchOf(w.Stopped)}; !slices.Equal(got.Records, records) {
		t.Errorf("got the records %+v, want %+v", got.Records, records)
	}
	if !slices.Equal(got.Unread, want) {
		t.Errorf("got unread\n%+v\nwant\n%+v", got.Unread, want)
	}
	for _, text := range texts(reflect.ValueOf(got)) {
		if strings.Contains(text, "planted") {
			t.Errorf("text from a file came back in %q", text)
		}
	}
}

func TestLaunchRecordsWhoseContextEnds(t *testing.T) {
	w := inside(t)
	endsAnywhere(t, func(ctx context.Context) (bool, error) {
		l, err := ReadLaunchRecords(ctx, w.Root)
		return l != nil, err
	})
}
