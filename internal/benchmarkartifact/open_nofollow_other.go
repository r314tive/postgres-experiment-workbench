//go:build !darwin && !linux

package benchmarkartifact

import "os"

func openArtifactNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}
