//go:build !darwin

package pathguard

import (
	"fmt"
	"os"
)

func OpenInputAt(*os.File, string) (*os.File, error) {
	return nil, fmt.Errorf("file-backed SQL review requires macOS")
}
