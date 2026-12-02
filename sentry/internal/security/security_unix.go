//go:build linux || darwin

package security

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// checkOwner verifies that the file is owned by the given user name.
// Uses syscall.Stat_t on Unix platforms.
func checkOwnerUnix(path string, info os.FileInfo, expectedUser string) (bool, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, nil
	}

	// Convert UID to user name via /etc/passwd lookup
	username := lookupUID(stat.Uid)
	return username == expectedUser, nil
}

// lookupUID converts a numeric UID to a username from /etc/passwd.
func lookupUID(uid uint32) string {
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.Split(line, ":")
		if len(parts) < 3 {
			continue
		}
		var fileUID uint32
		if _, err := fmt.Sscanf(parts[2], "%d", &fileUID); err == nil && fileUID == uid {
			return parts[0]
		}
	}
	return ""
}

func init() {
	checkOwner = checkOwnerUnix
}
