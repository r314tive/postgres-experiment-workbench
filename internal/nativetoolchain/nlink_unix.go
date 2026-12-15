//go:build darwin || linux

package nativetoolchain

import (
	"os"
	"syscall"
)

func fileHasMultipleLinks(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return !ok || uint64(stat.Nlink) != 1
}
