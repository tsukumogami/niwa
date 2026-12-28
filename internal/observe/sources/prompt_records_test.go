package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestReadJobLookAgents: which subagents the job state shows at work, and
// that whatever doesn't settle it reads as unknown, never as none.
func TestReadJobLookAgents(t *testing.T) {
	head := `{"sessionId":"` + askSession + `","state":"working",`
	agent := `{"id":"a1","kind":"agent","startedAt":1}`
	for name, tc := range map[string]struct {
		body  string
		known bool
		want  []string
	}{
		"nothing in flight, no fan":      {head + `"inFlight":{"tasks":0,"queued":0,"kinds":[]}}`, true, nil},
		"nothing in flight, null fan":    {head + `"inFlight":{"tasks":0,"kinds":[]},"fan":null}`, true, nil},
		"one subagent":                   {head + `"inFlight":{"tasks":1,"kinds":["local_agent"]},"fan":[` + agent + `]}`, true, []string{"a1"}},
		"one of two done":                {head + `"inFlight":{"tasks":1,"kinds":["local_agent"]},"fan":[` + agent + `,{"id":"a2","kind":"agent","doneAt":2}]}`, true, []string{"a1"}},
		"all done":                       {head + `"inFlight":{"tasks":0,"kinds":[]},"fan":[{"id":"a2","kind":"agent","doneAt":2}]}`, true, nil},
		"a background shell":             {head + `"inFlight":{"tasks":1,"kinds":["local_bash"]},"fan":[{"id":"b1","kind":"shell"}]}`, true, nil},
		"a shell and a subagent":         {head + `"inFlight":{"tasks":2,"kinds":["local_bash","local_agent"]},"fan":[{"id":"b1","kind":"shell"},` + agent + `]}`, true, []string{"a1"}},
		"a monitor":                      {head + `"inFlight":{"tasks":1,"kinds":["monitor"]}}`, true, nil},
		"an armed self-wake":             {head + `"inFlight":{"tasks":1,"kinds":["session_cron"]}}`, true, nil},
		"a self-wake and a subagent":     {head + `"inFlight":{"tasks":2,"kinds":["session_cron","local_agent"]},"fan":[` + agent + `]}`, true, []string{"a1"}},
		"work of an unknown kind":        {head + `"inFlight":{"tasks":1,"kinds":["local_other"]}}`, false, nil},
		"an unknown kind and a subagent": {head + `"inFlight":{"tasks":2,"kinds":["local_agent","local_other"]},"fan":[` + agent + `]}`, false, nil},
		"an unknown kind in fan":         {head + `"inFlight":{"tasks":0,"kinds":[]},"fan":[{"id":"w1","kind":"other"}]}`, false, nil},
		"an unknown kind, done":          {head + `"inFlight":{"tasks":0,"kinds":[]},"fan":[{"id":"w1","kind":"other","doneAt":2}]}`, true, nil},
		"fan shows one, inFlight none":   {head + `"inFlight":{"tasks":0,"kinds":[]},"fan":[` + agent + `]}`, true, []string{"a1"}},
		"no inFlight":                    {head + `"fan":[]}`, false, nil},
		"a null inFlight":                {head + `"inFlight":null}`, false, nil},
		"inFlight not an object":         {head + `"inFlight":3}`, false, nil},
		"no tasks":                       {head + `"inFlight":{"kinds":[]}}`, false, nil},
		"no kinds":                       {head + `"inFlight":{"tasks":0}}`, false, nil},
		"kinds not a list":               {head + `"inFlight":{"tasks":0,"kinds":"none"}}`, false, nil},
		"a count with no kinds":          {head + `"inFlight":{"tasks":1,"kinds":[]}}`, false, nil},
		"a subagent counted, no fan":     {head + `"inFlight":{"tasks":1,"kinds":["local_agent"]}}`, false, nil},
		"a subagent counted, fan done":   {head + `"inFlight":{"tasks":1,"kinds":["local_agent"]},"fan":[{"id":"a2","kind":"agent","doneAt":2}]}`, false, nil},
		"two counted, one in fan":        {head + `"inFlight":{"tasks":2,"kinds":["local_agent"]},"fan":[` + agent + `]}`, false, nil},
		"fan not a list":                 {head + `"inFlight":{"tasks":0,"kinds":[]},"fan":{}}`, false, nil},
		"a fan entry with no kind":       {head + `"inFlight":{"tasks":0,"kinds":[]},"fan":[{"id":"x"}]}`, false, nil},
		"a subagent in fan with no id":   {head + `"inFlight":{"tasks":1,"kinds":["local_agent"]},"fan":[{"kind":"agent"}]}`, false, nil},
		"another session's":              {`{"sessionId":"bbbbbbbb-2222-4222-8222-222222222222","inFlight":{"tasks":0,"kinds":[]}}`, false, nil},
		"a job state that isn't decoded": {`{"sessionId":`, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := ReadJobLook(writeJobState(t, tc.body), askSession, askSession).Agents
			if got.Known != tc.known || !slices.Equal(got.Working, tc.want) {
				t.Fatalf("agents = %+v, want known %v working %v", got, tc.known, tc.want)
			}
		})
	}
	if got := ReadJobLook(t.TempDir(), askSession, askSession); got.Agents.Known || got.Ask != AskUnreadable {
		t.Fatalf("no entry: %+v", got)
	}
	jobs := writeJobState(t, head+`"block":{"questions":[]},"needsAsk":{"id":"q"},"inFlight":{"tasks":0,"kinds":[]}}`)
	if got := ReadJobLook(jobs, askSession, askSession); got.Ask != AskAsked || got.Block != JobBlockRecord || !got.Agents.Known {
		t.Fatalf("the record beside the agents: %+v", got)
	}
}

// TestReadPromptRecord: the verdict, the time and the flag come from one read,
// and a time or flag that is missing or of another type reads as not given.
func TestReadPromptRecord(t *testing.T) {
	head := `{"sessionId":"` + askSession + `","status":"waiting","waitingFor":"permission prompt"`
	for name, tc := range map[string]struct {
		body string
		want PromptRecord
	}{
		"complete":                  {head + `,"statusUpdatedAt":1798387436192,"unwatched":true}`, PromptRecord{StatusRecordPermission, "permission prompt", 1798387436192, true}},
		"a terminal attached":       {head + `,"statusUpdatedAt":5}`, PromptRecord{StatusRecordPermission, "permission prompt", 5, false}},
		"unwatched false":           {head + `,"statusUpdatedAt":5,"unwatched":false}`, PromptRecord{StatusRecordPermission, "permission prompt", 5, false}},
		"unwatched as text":         {head + `,"statusUpdatedAt":5,"unwatched":"true"}`, PromptRecord{StatusRecordPermission, "permission prompt", 5, false}},
		"no time":                   {head + `,"unwatched":true}`, PromptRecord{StatusRecordPermission, "permission prompt", 0, true}},
		"a null time":               {head + `,"statusUpdatedAt":null,"unwatched":true}`, PromptRecord{StatusRecordPermission, "permission prompt", 0, true}},
		"a time as text":            {head + `,"statusUpdatedAt":"5","unwatched":true}`, PromptRecord{StatusRecordPermission, "permission prompt", 0, true}},
		"a time below zero":         {head + `,"statusUpdatedAt":-5,"unwatched":true}`, PromptRecord{StatusRecordPermission, "permission prompt", 0, true}},
		"another wait":              {`{"sessionId":"` + askSession + `","status":"waiting","waitingFor":"input needed","statusUpdatedAt":5,"unwatched":true}`, PromptRecord{StatusRecordOther, "input needed", 5, true}},
		"busy with a stale wait":    {`{"sessionId":"` + askSession + `","status":"busy","waitingFor":"input needed","statusUpdatedAt":5,"unwatched":true}`, PromptRecord{StatusRecordOther, "", 5, true}},
		"a wait that is no text":    {`{"sessionId":"` + askSession + `","status":"waiting","waitingFor":{"k":1},"statusUpdatedAt":5,"unwatched":true}`, PromptRecord{StatusRecordOther, "", 5, true}},
		"another session's":         {`{"sessionId":"b","status":"waiting","waitingFor":"permission prompt","statusUpdatedAt":5,"unwatched":true}`, PromptRecord{Status: StatusRecordUnreadable}},
		"a record that doesn't end": {head, PromptRecord{Status: StatusRecordUnreadable}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "7.json"), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadPromptRecord(dir, 7, askSession)
			if got != tc.want {
				t.Fatalf("record = %+v, want %+v", got, tc.want)
			}
			if (err != nil) != (tc.want.Status == StatusRecordUnreadable) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if got, err := ReadPromptRecord(t.TempDir(), 7, askSession); err != nil || got != (PromptRecord{Status: StatusRecordNone}) {
		t.Fatalf("no record: %+v, %v", got, err)
	}
}
