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
