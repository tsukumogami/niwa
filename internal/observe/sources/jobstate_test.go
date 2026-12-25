package sources

import (
	"os"
	"path/filepath"
	"testing"
)

const askSession = "aaaaaaaa-1111-4111-8111-111111111111"

// writeJobState writes jobs/<id>/state.json under a new jobs directory and
// returns the directory.
func writeJobState(t *testing.T, body string) string {
	t.Helper()
	jobs := t.TempDir()
	dir := filepath.Join(jobs, askSession[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestReadAsk(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want Ask
	}{
		"a question open":   {`{"sessionId":"` + askSession + `","state":"stopped","needsAsk":{"id":"q1","text":"which one?"}}`, AskAsked},
		"no question":       {`{"sessionId":"` + askSession + `","state":"working"}`, AskNone},
		"a null question":   {`{"sessionId":"` + askSession + `","needsAsk":null}`, AskNone},
		"not an object":     {`{"sessionId":"` + askSession + `","needsAsk":"yes"}`, AskUnreadable},
		"another session's": {`{"sessionId":"bbbbbbbb-2222-4222-8222-222222222222","needsAsk":{"id":"q1"}}`, AskUnreadable},
		"doesn't decode":    {`{"sessionId":`, AskUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ReadAsk(writeJobState(t, tc.body), askSession); got != tc.want {
				t.Fatalf("ReadAsk = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadJobBlock(t *testing.T) {
	head := `{"sessionId":"` + askSession + `",`
	for name, tc := range map[string]struct {
		body string
		want JobBlock
	}{
		"a block object":              {head + `"state":"working","block":{"reason":"approve this"}}`, JobBlockRecord},
		"block, state blocked":        {head + `"state":"blocked","block":{"reason":"approve this"}}`, JobBlockRecord},
		"block, needs, state blocked": {head + `"state":"blocked","tempo":"blocked","needs":"an answer","block":{"reason":"approve this"}}`, JobBlockRecord},
		"state blocked":               {head + `"state":"blocked"}`, JobBlockStateBlocked},
		"tempo blocked":               {head + `"state":"working","tempo":"blocked"}`, JobBlockStateBlocked},
		"state blocked, empty needs":  {head + `"state":"blocked","needs":"","block":null}`, JobBlockStateBlocked},
		"needs a person":              {head + `"state":"working","needs":"a decision on the schema"}`, JobBlockNeeds},
		"needs, tempo blocked":        {head + `"state":"working","tempo":"blocked","needs":"a decision on the schema"}`, JobBlockNeeds},
		"needs, state blocked":        {head + `"state":"blocked","needs":"a decision on the schema"}`, JobBlockNeeds},
		"tempo not a string":          {head + `"state":"blocked","tempo":3}`, JobBlockUnreadable},
		"nothing held":                {head + `"state":"working","tempo":"active"}`, JobBlockNone},
		"null fields":                 {head + `"state":"working","block":null,"needs":null,"tempo":null}`, JobBlockNone},
		"empty needs":                 {head + `"state":"working","needs":""}`, JobBlockNone},
		"block not an object":         {head + `"block":"yes"}`, JobBlockUnreadable},
		"state not a string":          {head + `"state":7}`, JobBlockUnreadable},
		"needs not a string":          {head + `"needs":["a"]}`, JobBlockUnreadable},
		"another session's":           {`{"sessionId":"bbbbbbbb-2222-4222-8222-222222222222","state":"blocked"}`, JobBlockUnreadable},
		"doesn't decode":              {`{"sessionId":`, JobBlockUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			if _, got := ReadJob(writeJobState(t, tc.body), askSession); got != tc.want {
				t.Fatalf("ReadJob block = %q, want %q", got, tc.want)
			}
			if got := tc.want.Waits(); got != (tc.want == JobBlockRecord || tc.want == JobBlockNeeds) {
				t.Fatalf("%q.Waits() = %v", tc.want, got)
			}
		})
	}
	if ask, job := ReadJob(t.TempDir(), askSession); ask != AskNoEntry || job != JobBlockNoEntry {
		t.Fatalf("no entry: %q / %q", ask, job)
	}
	// A block field of the wrong type leaves needsAsk readable.
	if ask, job := ReadJob(writeJobState(t, head+`"block":3,"needsAsk":{"id":"q"}}`), askSession); ask != AskAsked || job != JobBlockUnreadable {
		t.Fatalf("a bad block field: %q / %q", ask, job)
	}
}

// TestReadJobRecordQueued reads the queued count as a count only when the job
// state gives a whole number that isn't negative, and never lets a count it
// can't read look like an empty queue.
func TestReadJobRecordQueued(t *testing.T) {
	head := `{"sessionId":"` + askSession + `",`
	for name, tc := range map[string]struct {
		body string
		want Queued
	}{
		"none queued":           {head + `"inFlight":{"tasks":2,"queued":0,"kinds":[]}}`, Queued{Known: true}},
		"three queued":          {head + `"inFlight":{"tasks":0,"queued":3}}`, Queued{Known: true, Count: 3}},
		"no inFlight":           {head + `"state":"done"}`, Queued{}},
		"a null inFlight":       {head + `"inFlight":null}`, Queued{}},
		"no queued":             {head + `"inFlight":{"tasks":1}}`, Queued{}},
		"a null queued":         {head + `"inFlight":{"queued":null}}`, Queued{}},
		"queued not a number":   {head + `"inFlight":{"queued":"1"}}`, Queued{}},
		"queued not whole":      {head + `"inFlight":{"queued":1.5}}`, Queued{}},
		"queued below zero":     {head + `"inFlight":{"queued":-1}}`, Queued{}},
		"inFlight not a object": {head + `"inFlight":[1]}`, Queued{}},
		"doesn't decode":        {`{"sessionId":`, Queued{}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ReadJobRecord(writeJobState(t, tc.body), askSession).Queued; got != tc.want {
				t.Fatalf("queued = %+v, want %+v", got, tc.want)
			}
		})
	}
	if got := ReadJobRecord(t.TempDir(), askSession); got.Queued.Known || got.Ask != AskNoEntry || got.Block != JobBlockNoEntry {
		t.Fatalf("no entry: %+v", got)
	}
	// A count of the wrong type leaves the rest of the record readable.
	got := ReadJobRecord(writeJobState(t, head+`"inFlight":3,"needsAsk":{"id":"q"},"block":{"reason":"r"}}`), askSession)
	if want := (JobRecord{Ask: AskAsked, Block: JobBlockRecord}); got != want {
		t.Fatalf("a bad inFlight: %+v, want %+v", got, want)
	}
}

func TestReadAskWithNoEntry(t *testing.T) {
	if got := ReadAsk(t.TempDir(), askSession); got != AskNoEntry {
		t.Fatalf("an empty jobs directory: %q, want %q", got, AskNoEntry)
	}
	if got := ReadAsk("", askSession); got != AskUnreadable {
		t.Fatalf("no jobs directory: %q, want %q", got, AskUnreadable)
	}
}

func TestReadAskRefusesASymlinkedState(t *testing.T) {
	jobs := t.TempDir()
	dir := filepath.Join(jobs, askSession[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(real, []byte(`{"sessionId":"`+askSession+`","needsAsk":{"id":"q"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	if got := ReadAsk(jobs, askSession); got != AskUnreadable {
		t.Fatalf("a symlinked state.json: %q, want %q", got, AskUnreadable)
	}
}

// TestReadResumedJobRecord reads a session that goes on under another id from
// the entry filed under its first one, and calls an entry that isn't there
// unreadable.
func TestReadResumedJobRecord(t *testing.T) {
	const running = "bbbbbbbb-2222-4222-8222-222222222222"
	unreadable := JobRecord{Ask: AskUnreadable, Block: JobBlockUnreadable}
	head := `{"sessionId":"` + askSession + `","resumeSessionId":"` + running + `"`
	for name, tc := range map[string]struct {
		body string
		want JobRecord
	}{
		"nothing asked":    {head + `,"inFlight":{"queued":2}}`, JobRecord{Ask: AskNone, Block: JobBlockNone, Queued: Queued{Known: true, Count: 2}}},
		"a question open":  {head + `,"needsAsk":{"id":"q1"}}`, JobRecord{Ask: AskAsked, Block: JobBlockNone}},
		"held for someone": {head + `,"block":{}}`, JobRecord{Ask: AskNone, Block: JobBlockRecord}},
		"no other id":      {`{"sessionId":"` + askSession + `"}`, unreadable},
		"doesn't decode":   {head, unreadable},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ReadResumedJobRecord(writeJobState(t, tc.body), running, askSession); got != tc.want {
				t.Fatalf("record = %+v, want %+v", got, tc.want)
			}
		})
	}
	if got := ReadResumedJobRecord(t.TempDir(), running, askSession); got != unreadable {
		t.Fatalf("with no entry the record = %+v, want it unreadable", got)
	}
}
