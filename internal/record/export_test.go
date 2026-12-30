package record

import (
	"testing"
	"time"
)

// SetCheckLimit has the check of a record given up after limit, until t ends.
func SetCheckLimit(t *testing.T, limit time.Duration) {
	t.Helper()
	was := checkLimit
	checkLimit = limit
	t.Cleanup(func() { checkLimit = was })
}

// SetMaxNote has a note take size bytes at most, until t ends.
func SetMaxNote(t *testing.T, size int) {
	t.Helper()
	was := maxNote
	maxNote = size
	t.Cleanup(func() { maxNote = was })
}
