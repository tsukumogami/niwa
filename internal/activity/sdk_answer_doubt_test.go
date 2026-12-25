package activity

import (
	"testing"
	"time"
)

// An answer in an SDK session that isn't a person's puts no turn in doubt and
// moves no time a caller waits from: after an ambiguous claim the doubt stays at
// the turn that caused it, and with no such turn there is nothing to wait for.
// One that is a person's and has a usable time settles the claim, as an answer
// elsewhere does. Without one the claim stays ambiguous, and the answer may be
// as new as the transcript's last write.
func TestSDKAnswerBesideADoubt(t *testing.T) {
	sent, answered := ago(time.Hour), stamp(ago(30*time.Minute))
	const refused = `{"decision":"reject","source":"user_reject"}`
	opened := typedAt(ago(5 * time.Hour))
	pair := opened + typedAt(sent.Add(5*time.Second)) + typedAt(sent.Add(time.Minute))
	ambiguous := Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim}
	for name, tc := range map[string]struct {
		content string
		want    Activity
		doubt   time.Time
		maybe   time.Time
	}{
		"doesn't count, after a doubt": {
			pair + decided(answered, `"sdk-ts"`, refused),
			ambiguous, sent.Add(time.Minute), time.Time{},
		},
		"doesn't count and has no time, after a doubt": {
			pair + decided("not a time", `"sdk-ts"`, refused),
			ambiguous, sent.Add(time.Minute), time.Time{},
		},
		"doesn't count, with no doubt": {
			opened + decided(answered, `"sdk-ts"`, refused),
			Activity{State: StateNone}, time.Time{}, time.Time{},
		},
		"counts, after a doubt": {
			pair + decided(answered, `"sdk-ts"`, sdkOnce),
			Activity{State: StateAt, At: ago(30 * time.Minute)}, time.Time{}, time.Time{},
		},
		"counts and has no time, after a doubt": {
			pair + decided("not a time", `"sdk-ts"`, sdkOnce),
			ambiguous, sent.Add(time.Minute), readNow,
		},
	} {
		t.Run(name, func(t *testing.T) {
			ledger := ProgramEntries(sent)
			res := scanWritten(t, tc.content, readNow)
			a := Resolve(res, readNow, ledger...)
			if a.State != tc.want.State || a.Reason != tc.want.Reason || !a.At.Equal(tc.want.At) {
				t.Fatalf("activity = %+v, want %+v", a, tc.want)
			}
			if got := LatestDoubt(res, a, readNow, ledger...); !got.Equal(tc.doubt) {
				t.Errorf("turn in doubt at %v, want %v", got, tc.doubt)
			}
			if got := MaybeNewer(res, a, readNow, ledger...); !got.Equal(tc.maybe) {
				t.Errorf("maybe active at %v, want %v", got, tc.maybe)
			}
		})
	}
}
