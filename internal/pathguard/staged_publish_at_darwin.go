//go:build darwin

package pathguard

import (
	"runtime"
	"syscall"
	"unsafe"
)

const (
	stagedDarwinSysOpenat   = 463
	stagedDarwinSysLinkat   = 471
	stagedDarwinSysUnlinkat = 472
)

func stagedOpenAt(directoryFD int, name string, flags int, mode uint32) (int, error) {
	namePointer, err := syscall.BytePtrFromString(name)
	if err != nil {
		return -1, err
	}
	fd, _, errno := syscall.Syscall6(stagedDarwinSysOpenat, uintptr(directoryFD), uintptr(unsafe.Pointer(namePointer)), uintptr(flags), uintptr(mode), 0, 0)
	runtime.KeepAlive(namePointer)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

func stagedLinkAt(directoryFD int, oldName, newName string) error {
	oldPointer, err := syscall.BytePtrFromString(oldName)
	if err != nil {
		return err
	}
	newPointer, err := syscall.BytePtrFromString(newName)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(stagedDarwinSysLinkat, uintptr(directoryFD), uintptr(unsafe.Pointer(oldPointer)), uintptr(directoryFD), uintptr(unsafe.Pointer(newPointer)), 0, 0)
	runtime.KeepAlive(oldPointer)
	runtime.KeepAlive(newPointer)
	if errno != 0 {
		return errno
	}
	return nil
}

func stagedUnlinkAt(directoryFD int, name string) error {
	namePointer, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall(stagedDarwinSysUnlinkat, uintptr(directoryFD), uintptr(unsafe.Pointer(namePointer)), 0)
	runtime.KeepAlive(namePointer)
	if errno != 0 {
		return errno
	}
	return nil
}
