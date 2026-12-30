//go:build unix

package proc

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// waitForOwnSignal is how long DieOf waits for the signal that it sent to end
// the process. The system delivers it at once or not at all.
const waitForOwnSignal = time.Second

// DieOf ends the process with sig, as the system ends a program that does not
// handle the signal: the parent then sees a death by the signal and no exit
// code. Call it for a signal that the program caught, after the cleanup.
//
// It returns if the process lives on, which is so where the signal was ignored
// when the program started. The caller then exits with a code.
func DieOf(sig os.Signal) {
	number, ok := sig.(syscall.Signal)
	if !ok {
		return
	}
	signal.Reset(number)
	if err := syscall.Kill(syscall.Getpid(), number); err != nil {
		return
	}
	time.Sleep(waitForOwnSignal)
}
