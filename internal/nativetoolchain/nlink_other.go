//go:build !darwin && !linux

package nativetoolchain

import "os"

func fileHasMultipleLinks(_ os.FileInfo) bool {
	return false
}
