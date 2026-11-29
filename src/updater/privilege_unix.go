//go:build !windows

package updater

import "os"

// StartedElevated reports whether this process began with Unix root privileges.
func StartedElevated() bool { return os.Geteuid() == 0 }
