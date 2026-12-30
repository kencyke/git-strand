//go:build !unix

package proc

import "os"

// DieOf returns: the system has no way for a process to end itself with a
// signal. The caller then exits with a code.
func DieOf(os.Signal) {}
