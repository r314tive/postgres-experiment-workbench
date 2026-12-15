//go:build !darwin && !linux

package runverify

import "os"

func openRunVerifyNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}
