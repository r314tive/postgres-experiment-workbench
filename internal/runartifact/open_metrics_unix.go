//go:build darwin || linux

package runartifact

import (
	"os"
	"syscall"
)

func openMetrics(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
