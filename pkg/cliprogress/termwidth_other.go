//go:build !darwin && !linux

package cliprogress

import "os"

func terminalWidth(*os.File) int {
	return 0
}
