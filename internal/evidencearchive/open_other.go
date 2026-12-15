//go:build !darwin && !linux

package evidencearchive

import (
	"errors"
	"os"
)

func openArchive(string) (*os.File, error) {
	return nil, errors.New("archive verification requires Linux or macOS")
}
