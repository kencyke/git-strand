package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadAllReturnsAllOfTheInput(t *testing.T) {
	got, err := readAll(t.Context(), strings.NewReader("{\"seed\":1}\n"))
	if err != nil || got != "{\"seed\":1}\n" {
		t.Errorf("readAll = %q, %v", got, err)
	}
}

// A terminal gives no end of input to a user who has changed their mind, and
// the interrupt ends the context only. What ended it is what readAll reports.
func TestReadAllEndsWhenTheUserInterruptsAnInputThatDoesNot(t *testing.T) {
	interrupted := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	in, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	cancel(interrupted)
	if _, err := readAll(ctx, in); !errors.Is(err, interrupted) {
		t.Errorf("readAll = %v, want %v", err, interrupted)
	}
}
