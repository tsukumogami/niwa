package removalpass

import (
	"context"
	"testing"
	"time"
)

// WithRetaskReads is withRetaskReads, as Run calls it for a pass.
var WithRetaskReads = withRetaskReads

// SetRetaskReadLimit makes limit the time to read back until t ends.
func SetRetaskReadLimit(t *testing.T, limit time.Duration) {
	t.Helper()
	was := retaskReadLimit
	retaskReadLimit = limit
	t.Cleanup(func() { retaskReadLimit = was })
}

// SpendRetaskReads uses up what ctx has left.
func SpendRetaskReads(ctx context.Context) { retaskReadsIn(ctx).left = 0 }

// CountRecordLookups counts how often the agents' session records are looked
// up until t ends.
func CountRecordLookups(t *testing.T) *int {
	t.Helper()
	n, was := new(int), CallerRecordsHome
	CallerRecordsHome = func() string { *n++; return was() }
	t.Cleanup(func() { CallerRecordsHome = was })
	return n
}
