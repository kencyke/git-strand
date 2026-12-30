//go:build !unix

package worktree

import "io/fs"

// groupOf returns no group: the system has none for a file, or tells it in
// another way.
func groupOf(fs.FileInfo) group { return group{} }
