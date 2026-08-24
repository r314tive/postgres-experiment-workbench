//go:build darwin || linux

package benchmarkaa

import (
	"fmt"
	"os"
	"syscall"
)

func openAASourceNoFollow(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("open A/A source returned an invalid descriptor")
	}
	return file, nil
}
