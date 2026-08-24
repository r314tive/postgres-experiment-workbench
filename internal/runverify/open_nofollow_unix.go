//go:build darwin || linux

package runverify

import (
	"fmt"
	"os"
	"syscall"
)

func openRunVerifyNoFollow(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("open run verification input returned an invalid descriptor")
	}
	return file, nil
}
