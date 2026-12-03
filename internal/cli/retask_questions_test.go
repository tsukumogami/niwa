package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The question read's tests run a fake koto from PATH. It serves
// `session list` from list.json and `decisions open --at <pos>` from
// open-<pos>.json (no open question when there is none), logs each call's
// arguments and whether CLAUDE_CODE_SESSION_ID reached it, and fails, runs
// slow or answers "not found" for a position when fail-<pos>, slow-<pos> or
// missing-<pos> is there.
const fakeKotoScript = `#!/bin/sh
d=$(dirname "$0")
printf '%s|sid=%s\n' "$*" "${CLAUDE_CODE_SESSION_ID-unset}" >> "$d/calls.log"
case "$1 $2" in
"session list")
  cat "$d/list.json"
  ;;
"decisions open")
  pos=$4
  if [ -f "$d/slow-$pos" ]; then exec sleep 30; fi
  if [ -f "$d/fail-$pos" ]; then echo '{"code":"internal","message":"store locked"}'; exit 1; fi
  if [ -f "$d/missing-$pos" ]; then echo '{"code":"invalid_decision","message":"unknown session"}' >&2; exit 2; fi
  if [ -f "$d/open-$pos.json" ]; then cat "$d/open-$pos.json"; else echo '{"questions":[]}'; fi
  ;;
*) exit 64 ;;
esac
`

const qSID = "a1111111-1111-4111-8111-111111111111"

type fakeKoto struct {
	dir      string
	instance string
}

type kotoSession struct {
	ID           string `json:"id"`
	ExecutionDir string `json:"execution_dir"`
}

// newFakeKoto installs the fake koto first on PATH, alone, and makes an
// instance directory the read is asked about.
func newFakeKoto(t *testing.T) *fakeKoto {
	t.Helper()
	k := &fakeKoto{dir: t.TempDir(), instance: filepath.Join(t.TempDir(), "rs+work-0123abcd")}
	if err := os.WriteFile(filepath.Join(k.dir, "koto"), []byte(fakeKotoScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(k.instance, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", k.dir+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "should-not-reach-koto")
	return k
}

func (k *fakeKoto) list(t *testing.T, sessions ...kotoSession) {
	t.Helper()
	data, err := json.Marshal(sessions)
	if err != nil {
		t.Fatal(err)
	}
	k.file(t, "list.json", string(data))
}

func (k *fakeKoto) file(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(k.dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// openPerson makes pos hold one open question for a person.
func (k *fakeKoto) openPerson(t *testing.T, pos string) {
	k.file(t, "open-"+pos+".json", `{"questions":[{"id":"q1","addressee":{"typed":true,"kind":"person","handle":"owner"}}]}`)
}

func (k *fakeKoto) calls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(k.dir, "calls.log"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

func anchor(suffix string) string { return "anchor-" + qSID + suffix }

func TestPersonQuestionsLinkedSessionWithCleanAnchor(t *testing.T) {
	k := newFakeKoto(t)
	resolved, err := filepath.EvalSymlinks(k.instance)
	if err != nil {
		t.Fatal(err)
	}
	// The linked session's directory comes back resolved (/private on
	// macOS) and the instance path doesn't: they still match.
	k.list(t,
		kotoSession{ID: anchor(""), ExecutionDir: "/elsewhere"},
		kotoSession{ID: "work-on-niwa-1", ExecutionDir: filepath.Join(resolved, "public", "niwa")},
	)
	k.openPerson(t, "work-on-niwa-1")
	q, err := readPersonQuestions(context.Background(), qSID, k.instance)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if q.Open != 1 || q.Positions != 2 {
		t.Errorf("read = %+v, want one open question over two positions", q)
	}
	if calls := k.calls(t); strings.Contains(calls, "should-not-reach-koto") || !strings.Contains(calls, "sid=unset") {
		t.Errorf("koto saw the Claude Code session id:\n%s", calls)
	}
}

func TestPersonQuestionsCountsOnlyPersons(t *testing.T) {
	k := newFakeKoto(t)
	k.list(t, kotoSession{ID: anchor("")})
	k.file(t, "open-"+anchor("")+".json", `{"questions":[
		{"id":"q1","addressee":{"kind":"agent"}},
		{"id":"q2","addressee":{"kind":"agent"},"addressees":[{"kind":"agent"},{"kind":"person"}]},
		{"id":"q3","addressee":{"kind":"decider"}}]}`)
	q, err := readPersonQuestions(context.Background(), qSID, k.instance)
	if err != nil || q.Open != 1 {
		t.Errorf("read = %+v, %v; want the one question that passed through a person", q, err)
	}
}

// TestPersonQuestionsReadsKotosOwnShape: the elements koto's decisions open
// prints (src/decisions/questions.rs element, src/decisions/body.rs
// Recipient::to_json): a typed person recipient counts, typed session and
// anchor ones don't, and an untyped one, which every recipient written
// before koto typed them is, might be a person, so it counts.
func TestPersonQuestionsReadsKotosOwnShape(t *testing.T) {
	k := newFakeKoto(t)
	k.list(t, kotoSession{ID: anchor("")})
	k.file(t, "open-"+anchor("")+".json", `{"v":1,"at":"`+anchor("")+`","questions":[
		{"identity":"a","session":"s1","id":"q1","recipient":{"typed":true,"kind":"session","name":"s1"},
		 "addressee":{"typed":true,"kind":"session","name":"s1"},"addressees":[{"typed":true,"kind":"session","name":"s1"}],"relation":"below"},
		{"identity":"b","session":"s1","id":"q2","recipient":{"typed":true,"kind":"anchor","name":"a1"},
		 "addressee":{"typed":true,"kind":"anchor","name":"a1"},"addressees":[{"typed":true,"kind":"anchor","name":"a1"}],"relation":"below"},
		{"identity":"c","session":"s1","id":"q3","recipient":{"typed":true,"kind":"person","handle":"owner"},
		 "addressee":{"typed":true,"kind":"person","handle":"owner"},"addressees":[{"typed":true,"kind":"person","handle":"owner"}],"relation":"below"},
		{"identity":"d","session":"s1","id":"q4","recipient":{"typed":false,"value":"owner"},
		 "addressee":{"typed":false,"value":"owner"},"addressees":[{"typed":false,"value":"owner"}],"relation":"below"}]}`)
	q, err := readPersonQuestions(context.Background(), qSID, k.instance)
	if err != nil || q.Open != 2 {
		t.Errorf("read = %+v, %v; want the typed person question and the untyped one", q, err)
	}
}

// TestPersonQuestionsRefusesAReadWithNoQuestionsKey: output that parses but
// carries no questions list isn't koto saying nothing is open.
func TestPersonQuestionsRefusesAReadWithNoQuestionsKey(t *testing.T) {
	k := newFakeKoto(t)
	k.list(t, kotoSession{ID: anchor("")})
	k.file(t, "open-"+anchor("")+".json", `{"v":1,"at":"`+anchor("")+`","open":[]}`)
	_, err := readPersonQuestions(context.Background(), qSID, k.instance)
	if err == nil || !strings.Contains(err.Error(), "carry no questions list") {
		t.Errorf("read err = %v; want a refusal naming the missing questions list", err)
	}
}

func TestPersonQuestionsSiblingInstanceIsNotRead(t *testing.T) {
	k := newFakeKoto(t)
	sibling := k.instance + "-x"
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	k.list(t,
		kotoSession{ID: anchor("")},
		kotoSession{ID: "sibling-run", ExecutionDir: sibling},
		kotoSession{ID: "old-run-closed", ExecutionDir: k.instance},
		kotoSession{ID: "relative-run", ExecutionDir: "rs+work-0123abcd"},
	)
	k.openPerson(t, "sibling-run")
	k.openPerson(t, "old-run-closed")
	q, err := readPersonQuestions(context.Background(), qSID, k.instance)
	if err != nil || q.Open != 0 || q.Positions != 1 {
		t.Errorf("read = %+v, %v; want only the anchor read, nothing open", q, err)
	}
	for _, not := range []string{"sibling-run", "old-run-closed", "relative-run"} {
		if strings.Contains(k.calls(t), "--at "+not+" ") {
			t.Errorf("%s was read:\n%s", not, k.calls(t))
		}
	}
}

func TestPersonQuestionsReadsTheNewestAnchor(t *testing.T) {
	k := newFakeKoto(t)
	k.list(t,
		kotoSession{ID: anchor("")},
		kotoSession{ID: anchor("-s2")},
		kotoSession{ID: anchor("-s10")},
		kotoSession{ID: anchor("-s3-closed")},
		kotoSession{ID: anchor("-sx")},
	)
	k.openPerson(t, anchor("-s10"))
	q, err := readPersonQuestions(context.Background(), qSID, k.instance)
	if err != nil || q.Open != 1 || q.Positions != 1 {
		t.Fatalf("read = %+v, %v; want the newest anchor's open question", q, err)
	}
	calls := k.calls(t)
	if !strings.Contains(calls, "--at "+anchor("-s10")+" ") || strings.Contains(calls, "--at "+anchor("-s2")+" ") {
		t.Errorf("want only anchor -s10 read:\n%s", calls)
	}
}

func TestPersonQuestionsRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*testing.T, *fakeKoto)
		want  string
	}{
		{
			name:  "koto not found",
			setup: func(t *testing.T, _ *fakeKoto) { t.Setenv("PATH", t.TempDir()) },
			want:  "couldn't read open questions: koto not found",
		},
		{
			name:  "no anchor listed",
			setup: func(t *testing.T, k *fakeKoto) { k.list(t, kotoSession{ID: "work-on-x", ExecutionDir: k.instance}) },
			want:  "couldn't read open questions: koto holds no anchor " + anchor("") + " for this session",
		},
		{
			name: "the anchor not found at the read",
			setup: func(t *testing.T, k *fakeKoto) {
				k.list(t, kotoSession{ID: anchor("-s4")})
				k.file(t, "missing-"+anchor("-s4"), "")
			},
			want: "couldn't read open questions: koto holds no anchor " + anchor("-s4") + " for this session",
		},
		{
			name: "a failed read",
			setup: func(t *testing.T, k *fakeKoto) {
				k.list(t, kotoSession{ID: anchor("")}, kotoSession{ID: "run-1", ExecutionDir: k.instance})
				k.file(t, "fail-run-1", "")
			},
			want: "couldn't read open questions (reading the open questions at run-1: koto exited 1 (internal))",
		},
		{
			name:  "a list that doesn't parse",
			setup: func(t *testing.T, k *fakeKoto) { k.file(t, "list.json", "not json") },
			want:  "couldn't read open questions (koto's session list doesn't parse",
		},
		{
			name: "more positions than retask reads",
			setup: func(t *testing.T, k *fakeKoto) {
				s := []kotoSession{{ID: anchor("")}}
				for i := 0; i < retaskQuestionMaxPositions; i++ {
					s = append(s, kotoSession{ID: fmt.Sprintf("run-%d", i), ExecutionDir: k.instance})
				}
				k.list(t, s...)
			},
			want: fmt.Sprintf("couldn't read open questions (%d koto sessions to read, more than the %d retask reads)", retaskQuestionMaxPositions+1, retaskQuestionMaxPositions),
		},
		{
			name: "a late read",
			setup: func(t *testing.T, k *fakeKoto) {
				savedCall, savedAll := retaskQuestionCallBound, retaskQuestionBound
				t.Cleanup(func() { retaskQuestionCallBound, retaskQuestionBound = savedCall, savedAll })
				retaskQuestionCallBound, retaskQuestionBound = time.Second, 2*time.Second
				k.list(t, kotoSession{ID: anchor("")})
				k.file(t, "slow-"+anchor(""), "")
			},
			want: "couldn't read open questions within 2s (koto slow; retry)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := newFakeKoto(t)
			tc.setup(t, k)
			start := time.Now()
			_, err := readPersonQuestions(context.Background(), qSID, k.instance)
			if err == nil {
				t.Fatal("read succeeded; want a failure")
			}
			if got := questionRefusalReason(err); !strings.HasPrefix(got, tc.want) {
				t.Errorf("reason = %q, want it to start %q", got, tc.want)
			}
			if el := time.Since(start); el > 10*time.Second {
				t.Errorf("the read took %s", el)
			}
		})
	}
}

func TestQuestionReadBounds(t *testing.T) {
	if retaskQuestionCallWindow != 10*time.Second || retaskQuestionWindow != 20*time.Second || retaskQuestionMaxPositions != 8 {
		t.Errorf("bounds %s, %s, %d; want 10s per call, 20s in all and 8 positions", retaskQuestionCallWindow, retaskQuestionWindow, retaskQuestionMaxPositions)
	}
}

// TestRetaskRefusesAnOpenPersonQuestion: retask refuses awaiting-input when
// the worker's koto workflows hold a question for a person, or when the read
// can't say they don't, naming /shirabe:pending and claude attach, and
// stopping and waking nothing, under any flag.
func TestRetaskRefusesAnOpenPersonQuestion(t *testing.T) {
	cases := []struct {
		name string
		q    personQuestions
		err  error
		want string
	}{
		{"an open person question", personQuestions{Open: 1, Positions: 2}, nil, "has 1 open question(s) addressed to a person in its koto workflows"},
		{"koto not found", personQuestions{}, errQuestionsKotoMissing, "couldn't read open questions: koto not found"},
		{"a late read", personQuestions{}, errQuestionsLate, "couldn't read open questions within 20s (koto slow; retry)"},
	}
	for _, tc := range cases {
		for _, mod := range []struct {
			name string
			fn   func(*retaskFixture, *retaskSetup)
		}{{"stopped", stoppedWorker}, {"live idle", nil}} {
			t.Run(tc.name+"/"+mod.name, func(t *testing.T) {
				rf := newRetaskFixture(t, mod.fn)
				saved := personQuestionsFunc
				t.Cleanup(func() { personQuestionsFunc = saved })
				var asked string
				personQuestionsFunc = func(_ context.Context, sid, inst string) (personQuestions, error) {
					asked = sid + " " + inst
					return tc.q, tc.err
				}
				for _, flags := range [][]string{nil, {"--" + retaskInterruptFlag}} {
					args := append(flags, resumeTestInstance, retaskTestPrompt)
					_, _, _, err := runRetaskCommandLine(t, args)
					msg := assertRefusal(t, err, resumeTestInstance, retaskAwaitingInput)
					for _, w := range []string{tc.want, "/shirabe:pending", "claude attach " + retaskTestShort} {
						if !strings.Contains(msg, w) {
							t.Errorf("refusal lacks %q: %s", w, msg)
						}
					}
				}
				if want := resumeTestSessionID + " " + rf.instancePath(); asked != want {
					t.Errorf("the read was asked about %q, want %q", asked, want)
				}
				rf.assertNoAction(t)
			})
		}
	}
}

// TestRetaskRefusesASessionWithNoKotoAnchor: a worker koto holds no anchor
// for is refused awaiting-input with text of its own. It names the missing
// anchor and the koto-skills SessionStart hook that creates one, and sends
// the person to claude attach. It doesn't say to retry or that koto was slow,
// since neither would change it. It stops and wakes nothing, under any flag.
func TestRetaskRefusesASessionWithNoKotoAnchor(t *testing.T) {
	anchor := "anchor-" + resumeTestSessionID
	for _, mod := range []struct {
		name string
		fn   func(*retaskFixture, *retaskSetup)
	}{{"stopped", stoppedWorker}, {"live idle", nil}} {
		t.Run(mod.name, func(t *testing.T) {
			rf := newRetaskFixture(t, mod.fn)
			saved := personQuestionsFunc
			t.Cleanup(func() { personQuestionsFunc = saved })
			personQuestionsFunc = func(context.Context, string, string) (personQuestions, error) {
				return personQuestions{}, &questionsAnchorMissingError{anchor: anchor}
			}
			for _, flags := range [][]string{nil, {"--" + retaskInterruptFlag}} {
				args := append(flags, resumeTestInstance, retaskTestPrompt)
				_, _, _, err := runRetaskCommandLine(t, args)
				msg := assertRefusal(t, err, resumeTestInstance, retaskAwaitingInput)
				for _, w := range []string{
					"session " + resumeTestSessionID + " holds no koto anchor (koto has no " + anchor + ")",
					"koto-skills plugin's SessionStart hook creates one",
					"attach to it with claude attach " + retaskTestShort,
				} {
					if !strings.Contains(msg, w) {
						t.Errorf("refusal lacks %q: %s", w, msg)
					}
				}
				for _, w := range []string{"Retry", "within 20s", "koto slow"} {
					if strings.Contains(msg, w) {
						t.Errorf("refusal says %q, which can't help a session with no anchor: %s", w, msg)
					}
				}
			}
			rf.assertNoAction(t)
		})
	}
}
