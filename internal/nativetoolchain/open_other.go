//go:build !darwin && !linux

package nativetoolchain

import "os"

func openReadOnlyNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}
