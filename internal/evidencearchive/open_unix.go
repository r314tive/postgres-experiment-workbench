//go:build darwin || linux

package evidencearchive

import (
	"os"
	"syscall"
)

func openArchive(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
