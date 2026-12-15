//go:build !darwin && !linux

package benchmarkaa

import "os"

func fileHasMultipleLinks(_ os.FileInfo) bool {
	return false
}
