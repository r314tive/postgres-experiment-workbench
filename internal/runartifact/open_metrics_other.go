//go:build !darwin && !linux

package runartifact

import "os"

func openMetrics(path string) (*os.File, error) {
	return os.Open(path)
}
