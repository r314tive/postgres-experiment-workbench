//go:build !darwin && !linux

package benchmarkaa

import "os"

func openAASourceNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}
