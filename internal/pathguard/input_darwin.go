package pathguard

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// OpenInputAt walks a relative path from a caller-owned directory descriptor.
// Each lookup is a single component, so O_NOFOLLOW applies to every hop.
func OpenInputAt(root *os.File, name string) (*os.File, error) {
	if !fs.ValidPath(name) || name == "." {
		return nil, fmt.Errorf("invalid input path")
	}
	dir := root
	parts := strings.Split(name, "/")
	for i, part := range parts {
		flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= syscall.O_DIRECTORY
		}
		fd, err := stagedOpenAt(int(dir.Fd()), part, flags, 0)
		if dir != root {
			dir.Close()
		}
		if err != nil {
			return nil, err
		}
		dir = os.NewFile(uintptr(fd), part)
	}
	info, err := dir.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		dir.Close()
		return nil, fmt.Errorf("expected a single-link regular file")
	}
	return dir, nil
}
