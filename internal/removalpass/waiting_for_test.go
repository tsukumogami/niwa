package removalpass

import "testing"

// TestDecodeClaudeRowsReadsWaitingFor holds a row's waitingFor to the word the
// listing gives, and a listing whose waitingFor isn't a word to being read all
// the same: every removal reads the listing, and none needs this field.
func TestDecodeClaudeRowsReadsWaitingFor(t *testing.T) {
	for in, want := range map[string]string{
		`"permission prompt"`: "permission prompt",
		`null`:                "",
		`{}`:                  WaitingForUnreadable,
		`7`:                   WaitingForUnreadable,
	} {
		rows, err := DecodeClaudeRows([]byte(`[{"id":"a","sessionId":"a-1","waitingFor":` + in + `},{"id":"b"}]`))
		if err != nil || len(rows) != 2 {
			t.Errorf("waitingFor %s: rows = %+v, %v", in, rows, err)
			continue
		}
		if rows[0].WaitingFor != want || rows[1].WaitingFor != "" {
			t.Errorf("waitingFor %s reads %q and an absent one %q, want %q and none", in, rows[0].WaitingFor, rows[1].WaitingFor, want)
		}
	}
}
