package activity

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The tests in this file cover which permission answers count as a person's,
// in an entry whose entrypoint starts with sdk- and in any other.

// sdkOnce is a permissionDecision that counts in an SDK entry.
const sdkOnce = `{"decision":"accept","source":"user_temporary","grantScope":"once"}`

// decided is a tool result entry at ts with the given permissionDecision.
// entrypoint is a JSON value, or "" for an entry with no entrypoint.
func decided(ts, entrypoint, decision string) string {
	if entrypoint != "" {
		entrypoint = `,"entrypoint":` + entrypoint
	}
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":%s,"permissionDecision":%s%s}`+"\n",
		ts, resultMessage, decision, entrypoint)
}

func TestSDKAnswers(t *testing.T) {
	const old = `{"decision":"reject","source":"user_reject","reasonType":"x"}`
	cases := []struct {
		name       string
		entrypoint string
		decision   string
		want       bool
	}{
		{"all three fields as the rule has them", `"sdk-ts"`, sdkOnce, true},
		{"another sdk- entrypoint", `"sdk-py"`, sdkOnce, true},
		{"an sdk- entrypoint written with an escape", `"\u0073dk-ts"`, sdkOnce, true},

		{"source user_reject", `"sdk-ts"`, `{"decision":"reject","source":"user_reject","grantScope":"once"}`, false},
		{"source user_permanent", `"sdk-ts"`, `{"decision":"accept","source":"user_permanent","grantScope":"once"}`, false},
		{"source config", `"sdk-ts"`, `{"decision":"accept","source":"config","grantScope":"once"}`, false},
		{"no source", `"sdk-ts"`, `{"decision":"accept","grantScope":"once"}`, false},

		{"a reasonType", `"sdk-ts"`, `{"decision":"accept","source":"user_temporary","reasonType":"other","grantScope":"once"}`, false},
		{"an empty reasonType", `"sdk-ts"`, `{"decision":"accept","source":"user_temporary","reasonType":"","grantScope":"once"}`, false},
		{"a null reasonType", `"sdk-ts"`, `{"decision":"accept","source":"user_temporary","reasonType":null,"grantScope":"once"}`, false},

		{"grantScope session", `"sdk-ts"`, `{"decision":"accept","source":"user_temporary","grantScope":"session"}`, false},
		{"no grantScope", `"sdk-ts"`, `{"decision":"accept","source":"user_temporary"}`, false},

		// Any other entrypoint is read by its source alone.
		{"entrypoint cli", `"cli"`, old, true},
		{"entrypoint sdk with no dash", `"sdk"`, old, true},
		{"sdk- further into the entrypoint", `"my-sdk-ts"`, old, true},
		{"an empty entrypoint", `""`, old, true},
		{"no entrypoint", "", old, true},
		{"no entrypoint, source config", "", `{"decision":"accept","source":"config"}`, false},
	}
	at := mustTime(t, "2026-12-07T10:02:00Z")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := line(opening, "human", "human", "go") + decided("2026-12-07T10:02:00Z", tc.entrypoint, tc.decision)
			res, err := Scan(writeTranscript(t, content), MaxRead)
			if err != nil {
				t.Fatal(err)
			}
			want := Activity{State: StateNone}
			if tc.want {
				want = Activity{State: StateAt, At: at}
			}
			if got := Resolve(res, readNow); got.State != want.State || !got.At.Equal(want.At) {
				t.Errorf("got %+v, want %+v", got, want)
			}
			if len(res.Doubts) != 0 {
				t.Errorf("doubts = %v, want none", res.Doubts)
			}
		})
	}
}

// Each entry is judged by its own entrypoint, whatever the others in the file
// carry and whichever comes first.
func TestAnswersJudgedPerEntry(t *testing.T) {
	const reject = `{"decision":"reject","source":"user_reject"}`
	cli := decided("2026-12-07T10:01:00Z", `"cli"`, reject)
	bare := decided("2026-12-07T10:02:00Z", "", reject)
	passed := decided("2026-12-07T10:03:00Z", `"sdk-ts"`, sdkOnce)
	other := decided("2026-12-07T10:04:00Z", `"sdk-ts"`, reject)
	want := map[string]bool{"2026-12-07T10:01:00Z": true, "2026-12-07T10:02:00Z": true, "2026-12-07T10:03:00Z": true}
	for name, content := range map[string]string{
		"sdk entries last":  cli + bare + passed + other,
		"sdk entries first": other + passed + bare + cli,
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Scan(writeTranscript(t, content), MaxRead)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			for _, at := range res.Answers {
				got[at.UTC().Format(time.RFC3339)] = true
			}
			if len(res.Answers) != len(want) || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("answers at %v, want %v", got, want)
			}
		})
	}
}

// decisionVariants are permissionDecision members with every mix of values the
// rule reads, and values of other JSON types.
func decisionVariants() []string {
	var out []string
	for _, source := range []string{"", `"source":""`, `"source":"user_temporary"`, `"source":"user_reject"`, `"source":"user_"`, `"source":"config"`, `"source":"hook"`, `"source":null`} {
		for _, reason := range []string{"", `"reasonType":"mode"`, `"reasonType":""`, `"reasonType":null`, `"reasonType":5`, `"reasonType":{"a":1}`} {
			for _, scope := range []string{"", `"grantScope":"once"`, `"grantScope":"session"`, `"grantScope":null`, `"grantScope":5`, `"grantScope":{"a":1}`} {
				var members []string
				for _, m := range []string{source, reason, scope} {
					if m != "" {
						members = append(members, m)
					}
				}
				out = append(out, `{`+strings.Join(members, ",")+`}`)
			}
		}
	}
	return out
}

// The scan reads a permission answer in two places: judge, for the activity,
// and isDoubt, for a release. On an entry with no time both say whether it is
// a person's answer, so they have to say the same.
func TestBothReadersAgreeOnAnswers(t *testing.T) {
	var p projector
	answers := 0
	for _, entrypoint := range []string{"", `"cli"`, `"sdk-ts"`, `5`} {
		for _, decision := range decisionVariants() {
			l := []byte(strings.TrimSpace(decided("not a time", entrypoint, decision)))
			e, ok := decodeLine(&p, l, false)
			_, kind := judge(e, ok)
			answered := kind == lineUndatedAnswer
			if answered {
				answers++
			}
			if doubt := isDoubt(&p, l, e, false); !ok || doubt != answered {
				t.Errorf("%s: read %t, judge says answer %t, isDoubt says %t", l, ok, answered, doubt)
			}
		}
	}
	if answers == 0 {
		t.Error("no variant is an answer")
	}
}

// An entry with another entrypoint, or none, is a person's answer exactly when
// its source begins with user_, whatever its other members hold.
func TestOtherEntrypointsReadBySourceAlone(t *testing.T) {
	var p projector
	for _, entrypoint := range []string{"", `"cli"`, `"claude-desktop"`, `"sdk"`, `"SDK-ts"`, `""`, `null`, `5`, `true`, `[]`, `{"a":1}`} {
		for _, decision := range decisionVariants() {
			l := []byte(strings.TrimSpace(decided("2026-12-07T10:02:00Z", entrypoint, decision)))
			var bySource struct {
				PermissionDecision struct {
					Source string `json:"source"`
				} `json:"permissionDecision"`
			}
			if err := json.Unmarshal(l, &bySource); err != nil {
				t.Fatal(err)
			}
			want := lineOther
			if strings.HasPrefix(bySource.PermissionDecision.Source, "user_") {
				want = lineAnswer
			}
			if _, kind := turnOf(&p, l, false); kind != want {
				t.Errorf("%s: kind %d, want %d", l, kind, want)
			}
		}
	}
}

// A field of the rule holding a value of a type it isn't written with leaves
// the line readable. In an SDK entry the answer then doesn't count.
func TestUnexpectedTypesLeaveTheLineReadable(t *testing.T) {
	var p projector
	for _, v := range []string{`5`, `{"a":1}`, `["once"]`, `true`} {
		for name, l := range map[string]string{
			"reasonType": decided("2026-12-07T10:02:00Z", `"sdk-ts"`, `{"source":"user_temporary","grantScope":"once","reasonType":`+v+`}`),
			"grantScope": decided("2026-12-07T10:02:00Z", `"sdk-ts"`, `{"source":"user_temporary","grantScope":`+v+`}`),
		} {
			if _, kind := turnOf(&p, []byte(strings.TrimSpace(l)), false); kind != lineOther {
				t.Errorf("%s %s: kind %d, want %d", name, v, kind, lineOther)
			}
		}
		// An entrypoint that isn't text doesn't start with sdk-.
		l := decided("2026-12-07T10:02:00Z", v, `{"source":"user_reject"}`)
		if _, kind := turnOf(&p, []byte(strings.TrimSpace(l)), false); kind != lineAnswer {
			t.Errorf("entrypoint %s: kind %d, want %d", v, kind, lineAnswer)
		}
	}
}

// Released reads the same rule: an SDK entry's answer releases only when it
// counts.
func TestReleasedReadsSDKAnswers(t *testing.T) {
	after := stamp(stoppedAt.Add(time.Minute))
	for name, tc := range map[string]struct {
		line string
		want Release
	}{
		"an answer that counts":               {decided(after, `"sdk-ts"`, sdkOnce), WasReleased},
		"an answer that doesn't":              {decided(after, `"sdk-ts"`, `{"source":"user_reject"}`), NotReleased},
		"an undated answer that counts":       {decided("not a time", `"sdk-ts"`, sdkOnce), CantTell},
		"an undated answer that doesn't":      {decided("not a time", `"sdk-ts"`, `{"source":"user_reject"}`), NotReleased},
		"the same refusal with no entrypoint": {decided(after, "", `{"source":"user_reject"}`), WasReleased},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Scan(writeTranscript(t, line(opening, "human", "human", "go")+tc.line), MaxRead)
			if err != nil {
				t.Fatal(err)
			}
			if got := Released(res, stoppedAt, readNow); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
