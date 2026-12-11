//go:build windows

package storage

import (
	"fmt"
	"os"
)

// Windows does not provide portable directory fsync via os.File.Sync. The safe
// default therefore fails closed; callers can explicitly opt into weaker
// directory durability with LocalBackendOptions.UnsafeSkipDirectorySync.
func syncStorageDirectory(root *os.Root) error {
	return fmt.Errorf("directory sync is unavailable on windows")
}

func syncStorageDirectoryPath(path string) error {
	return fmt.Errorf("directory sync is unavailable on windows")
}
