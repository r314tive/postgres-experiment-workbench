//go:build !darwin && !linux

package artifactbundle

import "os"

func openReadOnlyNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}
