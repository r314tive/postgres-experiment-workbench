//go:build !darwin && !linux

package artifactbundle

import "os"

func fileHasMultipleLinks(_ os.FileInfo) bool {
	return false
}
