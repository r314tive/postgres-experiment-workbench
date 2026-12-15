//go:build !darwin && !linux

package pathguard

import "fmt"

func publishStagedFileOutside(_, _, _, _ string, _ int64) (FilePublication, error) {
	return FilePublication{}, fmt.Errorf("descriptor-pinned file publication is supported only on Darwin and Linux")
}
