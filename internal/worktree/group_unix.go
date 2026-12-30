//go:build unix

package worktree

import (
	"io/fs"
	"syscall"
)

// groupOf returns the group of the file that info is of.
func groupOf(info fs.FileInfo) group {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return group{}
	}
	return group{id: stat.Gid, known: true}
}
